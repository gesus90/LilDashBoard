package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// OpenCode, Codex, Claude Code und agy laufen mit den Rechten des Dienstkontos. Nur dieses Konto darf
// sich anmelden. Der Einmalcode ist lokal (auch per SSH) lesbar und gehört
// weder in die URL noch in Cookies. Nach gültigem Einmalcode hält ein gehashtes
// Sitzungstoken (HttpOnly-Cookie) die Anmeldung aufrecht. Während eines Chats gibt es keinen Code.
type chatServer struct {
	gate       terminalServer
	dir        *os.File
	auth       *authStore
	ownsAuth   bool
	migrateSSH func(oldHash, newHash string)
	options    chatOptions

	mu      sync.Mutex
	code    string
	stopped bool
	conn    *chatConn
	wg      sync.WaitGroup
}

type chatConn struct {
	hash       string
	ws         *websocket.Conn
	cancel     context.CancelFunc
	done       chan struct{}
	durationCh chan struct{}

	mu         sync.Mutex
	closeCode  int
	superseded bool
}

func (c *chatConn) stop(code int, superseded bool) {
	c.mu.Lock()
	if c.closeCode == 0 {
		c.closeCode = code
	}
	if superseded {
		c.superseded = true
	}
	c.mu.Unlock()
	c.cancel()
}

func (c *chatConn) reason() (code int, superseded bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeCode, c.superseded
}

func newChat(host, home, router, zai, agy, codex, claude string, shared *authStore) (*chatServer, error) {
	if err := validatePrivateHost(host); err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("chat needs an absolute home directory")
	}
	path := filepath.Join(home, ".local/share/lildashboard/chat")
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("expected a private chat directory owned by the service user")
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, errors.New("chat directory already in use")
	}
	ownsAuth := false
	auth := shared
	if auth == nil {
		auth, err = openAuth(home, true, false)
		if err != nil {
			dir.Close()
			return nil, err
		}
		ownsAuth = true
	}
	s := &chatServer{
		gate:     terminalServer{host: host},
		dir:      dir,
		auth:     auth,
		ownsAuth: ownsAuth,
		options:  chatOptions{cwd: cwd, home: home, root: path, router: router, zai: zai, agy: agy, codex: codex, claude: claude},
	}
	auth.addRevokeHook(s.revokeSessions)
	auth.addDurationHook(s.notifyDuration)
	if err := s.issue(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *chatServer) close() {
	s.mu.Lock()
	s.stopped = true
	conn := s.conn
	if conn != nil {
		conn.stop(websocket.CloseGoingAway, false)
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.gate.close()
	if s.dir != nil {
		os.Remove(filepath.Join(s.dir.Name(), "login"))
		s.dir.Close()
	}
	if s.ownsAuth && s.auth != nil {
		s.auth.close()
	}
}

func (s *chatServer) revokeSessions(hashes []string, code int) {
	s.mu.Lock()
	conn := s.conn
	if conn != nil {
		for _, h := range hashes {
			if conn.hash == h {
				conn.stop(code, false)
				break
			}
		}
	}
	s.mu.Unlock()
}

func (s *chatServer) notifyDuration(_ int) {
	s.mu.Lock()
	conn := s.conn
	if conn != nil {
		select {
		case conn.durationCh <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}

func (s *chatServer) issue() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.conn != nil {
		return nil
	}
	code := rand.Text()
	f, err := os.CreateTemp(s.dir.Name(), ".login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.WriteString(code + "\n")
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir.Name(), "login")); err != nil {
		return err
	}
	s.code = code
	return nil
}

func (s *chatServer) clearCode() {
	s.mu.Lock()
	defer s.mu.Unlock()
	os.Remove(filepath.Join(s.dir.Name(), "login"))
	s.code = ""
}

func (s *chatServer) login(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" || subtle.ConstantTimeCompare([]byte(s.code), []byte(code)) != 1 {
		return false
	}
	if os.Remove(filepath.Join(s.dir.Name(), "login")) != nil {
		return false
	}
	s.code = ""
	return true
}

func decodeLoginCode(body []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return "", false
	}
	seen := false
	var code string
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || key != "code" || seen || dec.Decode(&code) != nil {
			return "", false
		}
		seen = true
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF || !seen {
		return "", false
	}
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 128 {
		return "", false
	}
	return code, true
}

// handleLogin tauscht den lokalen Einmalcode einmalig gegen ein gehashtes
// Sitzungstoken (HttpOnly, SameSite=Strict, Secure bei HTTPS).
func (s *chatServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip, ok := s.gate.checkMutate(w, r, "/api/chat/login")
	if !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "chat unavailable", http.StatusServiceUnavailable)
		return
	}
	body, ok := readStrictJSON(w, r, 256)
	if !ok {
		return
	}
	peer := peerString(ip)
	code, ok := decodeLoginCode(body)
	if !ok {
		s.auth.audit.record(auditEvent{Event: "chat.login_failed", Scope: "chat", Outcome: "failed", Peer: peer, Reason: "invalid_request"})
		http.Error(w, "invalid login code", http.StatusBadRequest)
		return
	}
	if !s.gate.allowAttempt(ip, s.auth.now()) {
		s.auth.audit.record(auditEvent{Event: "chat.login_failed", Scope: "chat", Outcome: "rate_limited", Peer: peer, Reason: "rate_limit"})
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	if !s.login(code) {
		s.auth.audit.record(auditEvent{Event: "chat.login_failed", Scope: "chat", Outcome: "failed", Peer: peer, Reason: "invalid_code"})
		http.Error(w, "invalid code", http.StatusUnauthorized)
		return
	}
	rec, days, oldHash, err := s.auth.issueChat(w, r)
	if err != nil {
		_ = s.issue()
		s.auth.audit.record(auditEvent{Event: "chat.login_failed", Scope: "chat", Outcome: "failed", Peer: peer, Reason: "error"})
		http.Error(w, "could not create session", http.StatusInternalServerError)
		return
	}
	s.auth.audit.record(auditEvent{Event: "chat.login", Scope: "chat", Outcome: "ok", Peer: peer})
	if oldHash != "" {
		if s.migrateSSH != nil {
			s.migrateSSH(oldHash, rec.Hash)
		}
		s.mu.Lock()
		if s.conn != nil && s.conn.hash == oldHash {
			s.conn.stop(4004, true)
		}
		s.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.auth.infoFor(rec, days))
}

func (s *chatServer) acquireConn(conn *chatConn) (ok bool, replaced bool) {
	for range 2 {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return false, false
		}
		old := s.conn
		if old == nil {
			s.conn = conn
			s.wg.Add(1)
			s.mu.Unlock()
			return true, replaced
		}
		if old.hash != conn.hash {
			s.mu.Unlock()
			return false, false
		}
		// Gleiche Sitzung (z.B. Neuladen oder zweiter Tab): alte Verbindung
		// sauber beenden, bevor die neue CLIs startet.
		old.stop(4004, true)
		replaced = true
		s.mu.Unlock()
		select {
		case <-old.done:
		case <-time.After(5 * time.Second):
			return false, true
		}
	}
	return false, replaced
}

func (s *chatServer) releaseConn(conn *chatConn) {
	s.mu.Lock()
	if s.conn == conn {
		s.conn = nil
	}
	stopped := s.stopped
	s.mu.Unlock()
	_, superseded := conn.reason()
	if !superseded && !stopped {
		if s.issue() != nil {
			log.Print("chat: could not renew login code")
		}
	}
	close(conn.done)
	s.wg.Done()
}

func (s *chatServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.gate.checkWS(w, r, "/api/chat"); !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token, rec, days, present, valid := s.auth.lookup(r)
	if !valid || !rec.Chat {
		if present && !valid {
			clearSessionCookie(w, r)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hdr := http.Header{}
	cookie := (&http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   rec.cookieMaxAge(days, s.auth.now()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	}).String()
	hdr.Add("Set-Cookie", cookie)
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	ws, err := up.Upgrade(w, r, hdr)
	if err != nil {
		return
	}
	defer ws.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := &chatConn{
		hash:       rec.Hash,
		ws:         ws,
		cancel:     cancel,
		done:       make(chan struct{}),
		durationCh: make(chan struct{}, 1),
	}
	if ok, _ := s.acquireConn(conn); !ok {
		finishTerminal(ws, websocket.CloseTryAgainLater)
		return
	}
	defer s.releaseConn(conn)
	s.clearCode()

	rec, days, ok := s.auth.touch(conn.hash, s.auth.now())
	if !ok || !rec.Chat {
		finishTerminal(ws, 4001)
		return
	}

	commands := make(chan chatCommand, 4)
	ws.SetReadLimit(64 << 10)
	alive := func(string) error { return ws.SetReadDeadline(time.Now().Add(time.Minute)) }
	alive("")
	ws.SetPongHandler(alive)
	go func() {
		defer cancel()
		for {
			var cmd chatCommand
			kind, data, err := ws.ReadMessage()
			if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &cmd) != nil {
				return
			}
			select {
			case commands <- cmd:
			case <-ctx.Done():
				return
			}
		}
	}()
	chat := &chatSession{options: s.options, write: func(message []byte) error {
		ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		err := ws.WriteMessage(websocket.TextMessage, message)
		if err != nil {
			cancel()
		}
		return err
	}}
	updates := make(chan agentEvent, 256)
	defer func() {
		cancel()
		chat.stop()
		s.auth.flush()
	}()
	events, err := chat.start(ctx, updates)
	if err != nil || chat.init() != nil || chat.send("session", s.auth.infoFor(rec, days)) != nil {
		finishTerminal(ws, 4002)
		return
	}
	timeout := time.NewTimer(time.Hour)
	timeout.Stop()
	defer timeout.Stop()
	var timeoutCh <-chan time.Time
	resetTimer := func() (sessionRecord, int, bool) {
		cur, curDays, valid := s.auth.get(conn.hash)
		if !valid || !cur.Chat {
			return sessionRecord{}, curDays, false
		}
		if !timeout.Stop() {
			select {
			case <-timeout.C:
			default:
			}
		}
		if curDays == 0 {
			timeoutCh = nil
			return cur, curDays, true
		}
		rem := time.UnixMilli(cur.expiresAt(curDays)).Sub(s.auth.now())
		if rem <= 0 {
			timeoutCh = nil
			return sessionRecord{}, curDays, false
		}
		timeout.Reset(rem)
		timeoutCh = timeout.C
		return cur, curDays, true
	}
	if _, _, ok := resetTimer(); !ok {
		finishTerminal(ws, 4001)
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			if code, _ := conn.reason(); code != 0 {
				finishTerminal(ws, code)
			}
			return
		case <-timeoutCh:
			if s.auth.expireIfNeeded(conn.hash, s.auth.now()) {
				finishTerminal(ws, 4001)
				return
			}
			if _, _, ok := resetTimer(); !ok {
				finishTerminal(ws, 4001)
				return
			}
		case <-conn.durationCh:
			cur, curDays, ok := resetTimer()
			if !ok {
				finishTerminal(ws, 4001)
				return
			}
			if chat.send("session", s.auth.infoFor(cur, curDays)) != nil {
				return
			}
		case <-ping.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		case cmd := <-commands:
			if _, _, ok := s.auth.touch(conn.hash, s.auth.now()); !ok {
				finishTerminal(ws, 4001)
				return
			}
			if _, _, ok := resetTimer(); !ok {
				finishTerminal(ws, 4001)
				return
			}
			if err := chat.command(cmd); err != nil {
				why := "request"
				if errors.Is(err, errAgySlash) {
					why = "agySlash"
				}
				if errors.Is(err, errForked) {
					why = "forked"
				}
				if chat.send("error", why) != nil {
					return
				}
			}
		case event, ok := <-events:
			err := errOpenCodeGone
			if ok {
				err = chat.event(event)
			}
			if err != nil && ctx.Err() == nil { // sonst ist nur der Browser weg
				log.Printf("chat: closed after an OpenCode error (%v)", err)
				finishTerminal(ws, 4003)
				return
			}
		case update := <-updates:
			if chat.agentEvent(update) != nil && ctx.Err() == nil {
				log.Printf("chat: closed after an agent error (%s)", update.Kind)
				finishTerminal(ws, 4003)
				return
			}
		}
	}
}

// start ruft die CLIs gleichzeitig auf. Fehlt eine, nennt ihre Gruppe in
// der Modellauswahl den Grund, und die anderen bleiben nutzbar.
func (c *chatSession) start(ctx context.Context, updates chan<- agentEvent) (events <-chan chatEvent, err error) {
	if err = os.MkdirAll(c.options.directory(), 0700); err != nil {
		return nil, err
	}
	if c.store, err = openChatStore(filepath.Join(c.options.directory(), "agents.json")); err != nil {
		return nil, err
	}
	c.agents = map[string]chatAgent{}
	c.readLogins()
	var codex *codexAgent
	var claude *claudeAgent
	var agy *agyAgent
	var codexOffline, claudeOffline, agyOffline string
	var wait sync.WaitGroup
	wait.Go(func() { c.api, c.offline = openCodeOr(ctx, c.options) })
	wait.Go(func() { codex, codexOffline = startCodex(ctx, c.options, updates) })
	wait.Go(func() { agy, agyOffline = startAgy(ctx, c.options, updates) })
	wait.Go(func() { claude, claudeOffline = startClaude(ctx, c.options, updates) })
	wait.Wait()
	c.providers = []chatProvider{
		{ID: "codex", Reason: codexOffline, Models: []chatModel{}},
		{ID: "claude", Reason: claudeOffline, Models: []chatModel{}},
		{ID: "agy", Reason: agyOffline, Models: []chatModel{}},
	}
	if codex != nil {
		c.agents["codex"], c.providers[0] = codex, codex.provider
	}
	if claude != nil {
		c.agents["claude"], c.providers[1] = claude, claude.provider
	}
	if agy != nil {
		c.agents["agy"], c.providers[2] = agy, agy.provider
	}
	c.readLogins() // der Start kann Token erneuert haben
	if c.api == nil {
		return nil, ctx.Err()
	}
	return c.api.events(ctx)
}

func openCodeOr(ctx context.Context, o chatOptions) (*openCode, string) {
	if _, err := exec.LookPath("opencode"); err != nil {
		return nil, "nocli"
	}
	api, err := startOpenCode(ctx, o)
	if errors.Is(err, errRules) {
		return nil, "rules"
	} else if err != nil {
		return nil, "nostart"
	}
	return api, ""
}

func (c *chatSession) stop() {
	var wait sync.WaitGroup
	for _, agent := range c.agents {
		wait.Go(agent.stop)
	}
	if c.api != nil {
		if _, s := c.agent(c.current); c.busy && s == nil {
			// Die Browserverbindung ist schon weg. OpenCode kann Werkzeuge in
			// eigenen Prozessgruppen starten, daher vor SIGTERM selbst abbrechen.
			cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
			if r, err := c.api.request(cleanup, "POST", "/session/"+c.current+"/abort", nil); err == nil {
				r.Close()
			}
			stop()
		}
		c.api.stop()
	}
	wait.Wait()
}
