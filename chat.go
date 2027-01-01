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
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// OpenCode, Codex, Claude Code und agy laufen mit den Rechten des Dienstkontos. Nur dieses Konto darf
// sich anmelden. Der Einmalcode ist lokal (auch per SSH) lesbar und gehört weder in die URL noch in
// Cookies. Nach gültigem Einmalcode hält ein gehashtes Sitzungstoken (HttpOnly-Cookie) die Anmeldung
// aufrecht. Solange Agenten laufen, liegt kein Code auf der Festplatte, sie könnten ihn sonst lesen
// und sich selbst etwas erlauben. Für weitere Geräte zeigt dann ein angemeldeter Browser einen Code,
// der nur im Arbeitsspeicher steht.
type chatServer struct {
	gate     terminalServer
	dir      *os.File
	auth     *authStore
	ownsAuth bool
	options  chatOptions
	linger   [2]time.Duration // Wartezeit ohne Browser: ohne und mit laufendem Auftrag
	fresh    time.Duration

	mu      sync.Mutex
	code    string
	pair    pairing
	stopped bool
	hub     *chatHub
	conns   map[*chatConn]bool
	wg      sync.WaitGroup
}

// pairing ist der Code für ein weiteres Gerät.
type pairing struct {
	code   string
	device string // hat ihn erzeugt
	until  time.Time
}

const (
	pairingFor      = 10 * time.Minute
	pairingAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // ohne leicht verwechselbare Zeichen
)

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
		linger:   [2]time.Duration{chatIdleLinger, chatBusyLinger},
		fresh:    chatFresh,
		conns:    map[*chatConn]bool{},
		options:  chatOptions{cwd: cwd, home: home, root: path, router: router, zai: zai, agy: agy, codex: codex, claude: claude},
	}
	auth.addRevokeHook(s.recheck)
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
	if s.hub != nil {
		s.hub.cancel()
	}
	for c := range s.conns {
		c.stop(websocket.CloseGoingAway)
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

// recheck folgt jeder Änderung an den Anmeldungen ids. Nur deren Verbindungen enden.
func (s *chatServer) recheck(ids []string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		if slices.Contains(ids, c.device) && (code == closeRenewed || !s.allowed(c.device)) {
			c.stop(code)
		}
	}
	// Ein abgemeldetes Gerät darf auch keinen Code hinterlassen.
	if s.pair.code != "" && slices.Contains(ids, s.pair.device) && !s.allowed(s.pair.device) {
		s.pair = pairing{}
	}
	// Mit dem letzten Gerät enden auch die Agenten, ohne auf ein Wiederkommen zu warten.
	if s.hub != nil && !s.auth.anyChat() {
		s.hub.cancel()
	}
}

func (s *chatServer) allowed(device string) bool {
	rec, _, ok := s.auth.get(device)
	return ok && rec.Chat
}

func (s *chatServer) notifyDuration(_ int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		select {
		case c.days <- struct{}{}:
		default:
		}
	}
}

// issue legt den nächsten Einmalcode ab, sofern keine Agenten laufen.
func (s *chatServer) issue() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.hub != nil {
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

func (s *chatServer) clearCodeLocked() {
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

// invite erzeugt den Code für ein weiteres Gerät. Ein früherer gilt dann nicht mehr.
func (s *chatServer) invite(device string) (code string, until time.Time) {
	raw := make([]byte, 8)
	rand.Read(raw) // bricht bei einem Fehler selbst ab
	for i, b := range raw {
		raw[i] = pairingAlphabet[int(b)%len(pairingAlphabet)]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pair = pairing{code: string(raw), device: device, until: s.auth.now().Add(pairingFor)}
	return string(raw[:4]) + "-" + string(raw[4:]), s.pair.until
}

// redeem nimmt so einen Code genau einmal an, auch klein oder ohne Strich geschrieben.
func (s *chatServer) redeem(code string) bool {
	code = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pair.code == "" || !s.auth.now().Before(s.pair.until) || !s.allowed(s.pair.device) ||
		subtle.ConstantTimeCompare([]byte(s.pair.code), []byte(code)) != 1 {
		return false
	}
	s.pair = pairing{}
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

// handleLogin tauscht einen Einmalcode gegen ein eigenes, gehasht gespeichertes Sitzungstoken
// (HttpOnly, SameSite=Strict, Secure bei HTTPS). Andere Geräte bleiben angemeldet.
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
	code, ok := decodeLoginCode(body)
	if !ok {
		s.refuse(w, ip, "failed", "invalid_request", "invalid login code", http.StatusBadRequest)
		return
	}
	if !s.gate.allowAttempt(ip, s.auth.now()) {
		s.refuse(w, ip, "rate_limited", "rate_limit", "too many attempts", http.StatusTooManyRequests)
		return
	}
	if !s.auth.room(r) { // der Code bleibt gültig
		s.refuse(w, ip, "failed", "devices", "too many devices", http.StatusConflict)
		return
	}
	if !s.login(code) && !s.redeem(code) {
		s.refuse(w, ip, "failed", "invalid_code", "invalid code", http.StatusUnauthorized)
		return
	}
	s.admit(w, r, ip, false)
	if err := s.issue(); err != nil {
		log.Print("chat: could not renew login code")
	}
}

// handleConsole öffnet LilChat ohne Code, wenn auf diesem Gerät schon das SSH-Passwort des
// Dienstkontos eingegeben wurde. Diese Anmeldung darf ohnehin mehr als der Chat.
func (s *chatServer) handleConsole(w http.ResponseWriter, r *http.Request) {
	ip, ok := s.gate.checkMutate(w, r, "/api/chat/console")
	if !ok || !emptyObject(w, r) {
		return
	}
	if _, rec, _, ok := s.auth.signedIn(w, r); !ok {
		return
	} else if !s.auth.ownsChat(rec) {
		http.Error(w, "other user", http.StatusForbidden)
		return
	}
	s.admit(w, r, ip, true)
}

func (s *chatServer) refuse(w http.ResponseWriter, ip netip.Addr, outcome, reason, text string, status int) {
	s.auth.audit.record(auditEvent{Event: "chat.login_failed", Scope: "chat", Outcome: outcome, Peer: peerString(ip), Reason: reason})
	http.Error(w, text, status)
}

func (s *chatServer) admit(w http.ResponseWriter, r *http.Request, ip netip.Addr, owner bool) {
	rec, days, err := s.auth.enroll(w, r, true, owner)
	if errors.Is(err, errSignedOut) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	} else if errors.Is(err, errTooManyDevices) {
		s.refuse(w, ip, "failed", "devices", "too many devices", http.StatusConflict)
		return
	} else if err != nil {
		s.refuse(w, ip, "failed", "error", "could not create session", http.StatusInternalServerError)
		return
	}
	s.auth.audit.record(auditEvent{Event: "chat.login", Scope: "chat", Outcome: "ok", Peer: peerString(ip)})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.auth.infoFor(rec, days))
}

// handleCode zeigt einem angemeldeten Browser den Code für ein weiteres Gerät.
func (s *chatServer) handleCode(w http.ResponseWriter, r *http.Request) {
	ip, ok := s.gate.checkMutate(w, r, devicePath+"code")
	if !ok || !emptyObject(w, r) {
		return
	}
	_, rec, _, ok := s.auth.signedIn(w, r)
	if !ok {
		return
	}
	if !rec.Chat {
		http.Error(w, "chat login required", http.StatusForbidden)
		return
	}
	code, until := s.invite(rec.ID)
	s.auth.audit.record(auditEvent{Event: "chat.code", Scope: "chat", Outcome: "ok", Peer: peerString(ip)})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chatFields{"code": code, "expiresAt": until.UnixMilli()})
}

// attach bringt den Browser in den gemeinsamen Chat und startet ihn bei Bedarf.
func (s *chatServer) attach(c *chatConn) (*chatHub, int) {
	for {
		s.mu.Lock()
		if s.stopped || c.ctx.Err() != nil { // vielleicht gerade abgemeldet, siehe recheck
			s.mu.Unlock()
			return nil, websocket.CloseGoingAway
		}
		h := s.hub
		if h == nil {
			h = newChatHub(s)
			s.hub = h
			s.clearCodeLocked()
			s.wg.Add(1)
			go h.run()
		}
		s.mu.Unlock()
		select {
		case h.join <- c:
		case <-h.done:
			if h.code == closeNoStart {
				return nil, h.code
			}
			continue // endete gerade, also von vorn
		case <-c.ctx.Done():
			return nil, 0
		}
		select {
		case <-c.joined:
			return h, 0
		case <-h.done:
			return nil, h.code
		}
	}
}

// ended gibt den Platz des Chats frei, nachdem alle Agenten beendet sind.
func (s *chatServer) ended(h *chatHub) {
	s.mu.Lock()
	s.hub = nil
	s.mu.Unlock()
	if s.issue() != nil {
		log.Print("chat: could not renew login code")
	}
	close(h.done)
	s.wg.Done()
}

func (s *chatServer) register(c *chatConn) (code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return websocket.CloseGoingAway
	}
	if len(s.conns) >= chatConnCap {
		return websocket.CloseTryAgainLater
	}
	s.conns[c] = true
	s.wg.Add(1)
	return 0
}

func (s *chatServer) unregister(c *chatConn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	s.wg.Done()
}

func (s *chatServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.gate.checkWS(w, r, "/api/chat"); !ok {
		return
	}
	token, rec, days, ok := s.auth.signedIn(w, r)
	if !ok {
		return
	}
	if !rec.Chat {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hdr := http.Header{"Set-Cookie": {sessionCookie(r, token, rec.cookieMaxAge(days, s.auth.now())).String()}}
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	ws, err := up.Upgrade(w, r, hdr)
	if err != nil {
		return
	}
	defer ws.Close()
	c := newChatConn(r.Context(), ws, rec)
	defer c.cancel()
	c.view.allowed = func() bool { return s.allowed(c.device) }
	if code := s.register(c); code != 0 {
		finishTerminal(ws, code)
		return
	}
	defer s.unregister(c)
	commands := make(chan chatCommand, 4)
	var wait sync.WaitGroup
	wait.Go(func() { c.reader(commands) })
	wait.Go(c.writer)
	s.serve(c, commands)
	c.cancel()
	if code := c.reason(); code != 0 {
		finishTerminal(ws, code)
	}
	ws.Close()
	wait.Wait()
	s.auth.flush()
}

// serve begleitet eine Verbindung bis zu ihrem Ende.
func (s *chatServer) serve(c *chatConn, commands <-chan chatCommand) {
	// Erst eingetragen, dann geprüft. Eine Abmeldung dazwischen hätte diese Verbindung sonst
	// übersehen.
	rec, days, ok := s.auth.touch(c.device, s.auth.now())
	if !ok || !rec.Chat {
		c.stop(closeExpired)
		return
	} else if rec.Hash != c.hash {
		c.stop(closeRenewed)
		return
	}
	hub, code := s.attach(c)
	if hub == nil {
		c.stop(code)
		return
	}
	defer func() {
		select {
		case hub.leave <- c:
		case <-hub.ctx.Done(): // das Ende der Agenten muss er nicht abwarten
		}
	}()
	c.send("session", s.auth.infoFor(rec, days))
	expiry := time.NewTimer(time.Hour)
	defer expiry.Stop()
	// watch stellt die Uhr auf den Ablauf der Anmeldung, bei 0 Tagen läuft sie nur leer mit.
	watch := func() (sessionRecord, int, bool) {
		rec, days, ok := s.auth.get(c.device)
		if !ok || !rec.Chat {
			c.stop(closeExpired)
			return rec, days, false
		}
		left := time.Hour
		if days > 0 {
			left = max(time.UnixMilli(rec.expiresAt(days)).Sub(s.auth.now()), 0)
		}
		expiry.Reset(left)
		return rec, days, true
	}
	if _, _, ok := watch(); !ok {
		return
	}
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-expiry.C:
			s.auth.expireIfNeeded(c.device, s.auth.now())
			if _, _, ok := watch(); !ok {
				return
			}
		case <-c.days:
			rec, days, ok := watch()
			if !ok {
				return
			}
			c.send("session", s.auth.infoFor(rec, days))
		case cmd := <-commands:
			if _, _, ok := s.auth.touch(c.device, s.auth.now()); !ok {
				c.stop(closeExpired)
				return
			}
			if _, _, ok := watch(); !ok {
				return
			}
			select {
			case hub.inbox <- chatInput{c, cmd}:
			case <-hub.ctx.Done():
			case <-c.ctx.Done():
			}
		}
	}
}

// start ruft die CLIs gleichzeitig auf. Fehlt eine, nennt ihre Gruppe in
// der Modellauswahl den Grund, und die anderen bleiben nutzbar.
func (c *chatSession) start(ctx context.Context, updates *agentQueue) (events <-chan chatEvent, err error) {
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
		// Die Browser sind schon weg. OpenCode kann Werkzeuge in eigenen Prozessgruppen
		// starten, daher vor SIGTERM selbst abbrechen.
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		var aborts sync.WaitGroup
		for id := range c.jobs {
			if c.store.find(id) != nil {
				continue
			}
			aborts.Go(func() {
				if r, err := c.api.request(cleanup, "POST", "/session/"+id+"/abort", nil); err == nil {
					r.Close()
				}
			})
		}
		aborts.Wait()
		stop()
		c.api.stop()
	}
	wait.Wait()
}
