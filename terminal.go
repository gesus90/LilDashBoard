package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

const (
	terminalBufferCap = 512 << 10 // begrenzter Ausgabepuffer je SSH-Sitzung (nur im RAM)
	terminalChunkCap  = 16 << 10
	terminalQueueCap  = 16
	terminalIDBytes   = 16
	terminalIDPath    = "/api/terminal/sessions/"
)

var (
	terminalUser      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
	terminalDNS       = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	terminalIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	tailnetIPv4       = netip.MustParsePrefix("100.64.0.0/10")
)

func validatePrivateHost(host string) error {
	if host != "" {
		for _, label := range strings.Split(host, ".") {
			if len(host) > 253 || !terminalDNS.MatchString(label) {
				return errors.New("expected a DNS name for -terminal-host")
			}
		}
	}
	return nil
}

// Der Browser kann weder das SSH-Ziel noch das Programm oder dessen Optionen
// wählen. Den öffentlichen Hostschlüssel lokal lesen, nie vom Netz übernehmen.
func newTerminal(port int, publicKey, host string, auth *authStore) (*terminalServer, error) {
	if port < 1 || port > 65535 {
		return nil, errors.New("invalid terminal SSH port")
	}
	if err := validatePrivateHost(host); err != nil {
		return nil, err
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(publicKey)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	fields := bytes.Fields(raw)
	if len(fields) < 2 || bytes.ContainsAny(raw, "\r\n") {
		return nil, errors.New("expected one OpenSSH public host key")
	}
	key, err := base64.StdEncoding.DecodeString(string(fields[1]))
	if err != nil || len(key) < 4+len(fields[0]) || int(binary.BigEndian.Uint32(key)) != len(fields[0]) ||
		!bytes.Equal(key[4:4+len(fields[0])], fields[0]) {
		return nil, errors.New("invalid SSH host key")
	}
	// Fester Pfadpräfix ohne OpenSSH-Platzhalter, Leerzeichen oder Variablen.
	file, err := os.CreateTemp("/tmp", "lildashboard-known-hosts-*")
	if err != nil {
		return nil, err
	}
	_, err = fmt.Fprintf(file, "localhost %s %s\n", fields[0], fields[1])
	if err = errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return nil, err
	}
	s := &terminalServer{host: host, knownHosts: file.Name(), auth: auth}
	s.command = func(user string) *exec.Cmd {
		// Insbesondere keine ~/.ssh/config, Agenten, Escape-Kommandos, lokalen
		// Weiterleitungen oder Umgebungsvariablen des Dashboard-Dienstes.
		cmd := exec.Command(ssh, "-F", "/dev/null", "-tt", "-e", "none", "-a", "-x",
			"-o", "HostKeyAlias=localhost", "-o", "StrictHostKeyChecking=yes", "-o", "NoHostAuthenticationForLocalhost=no",
			"-o", "UserKnownHostsFile="+s.knownHosts, "-o", "GlobalKnownHostsFile=/dev/null",
			"-o", "UpdateHostKeys=no", "-o", "ClearAllForwardings=yes",
			"-o", "IdentityAgent=none", "-o", "IdentityFile=none", "-o", "IdentitiesOnly=yes", "-o", "PubkeyAuthentication=no",
			"-o", "PreferredAuthentications=password", "-o", "KbdInteractiveAuthentication=no",
			"-o", "PasswordAuthentication=yes", "-o", "NumberOfPasswordPrompts=1",
			"-o", "SendEnv=LANG", "-o", "ConnectTimeout=10",
			"-p", strconv.Itoa(port), "-l", user, "127.0.0.1")
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color", "LANG=C.UTF-8", "SSH_ASKPASS_REQUIRE=never"}
		return cmd
	}
	if auth != nil {
		auth.addRevokeHook(s.revokeSessions)
	}
	return s, nil
}

type terminalServer struct {
	host, knownHosts string
	auth             *authStore
	bufCap           int // 0 = terminalBufferCap
	command          func(string) *exec.Cmd

	mu       sync.Mutex
	stopped  bool
	sessions map[string]*ptySession
	attempts []terminalAttempt
	wg       sync.WaitGroup
}

type terminalAttempt struct {
	ip netip.Addr
	at time.Time
}

type terminalSessionInfo struct {
	ID       string `json:"id"`
	User     string `json:"user"`
	Created  int64  `json:"created"`
	LastUsed int64  `json:"lastUsed"`
	Attached bool   `json:"attached"`
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
}

// ringBuffer hält höchstens cap Bytes der jüngsten PTY-Ausgabe im Arbeitsspeicher.
type ringBuffer struct {
	buf  []byte
	head int
	full bool
}

func newRingBuffer(size int) ringBuffer {
	return ringBuffer{buf: make([]byte, size)}
}

func (r *ringBuffer) write(p []byte) {
	n := len(r.buf)
	if n == 0 || len(p) == 0 {
		return
	}
	if len(p) >= n {
		copy(r.buf, p[len(p)-n:])
		r.head = 0
		r.full = true
		return
	}
	end := r.head + len(p)
	if end <= n {
		copy(r.buf[r.head:], p)
		if end == n {
			r.head = 0
			r.full = true
		} else {
			r.head = end
		}
		return
	}
	first := n - r.head
	copy(r.buf[r.head:], p[:first])
	copy(r.buf, p[first:])
	r.head = end - n
	r.full = true
}

func (r *ringBuffer) bytes() []byte {
	if !r.full {
		return slices.Clone(r.buf[:r.head])
	}
	out := make([]byte, len(r.buf))
	n := copy(out, r.buf[r.head:])
	copy(out[n:], r.buf[:r.head])
	skip := 0
	for skip < 3 && skip < len(out) && out[skip]&0xC0 == 0x80 {
		skip++
	}
	return out[skip:]
}

// ptySession hält den SSH-Prozess unabhängig von einer WebSocket-Verbindung.
// Passwörter werden niemals gespeichert oder durchsucht.
type ptySession struct {
	id        string
	ownerHash string
	user      string
	peerIP    netip.Addr
	created   time.Time
	cmd       *exec.Cmd
	pt        *os.File
	done      chan struct{}

	mu         sync.Mutex // Sperrreihenfolge: terminalServer.mu -> ptySession.mu -> terminalClient.mu
	cols       uint16
	rows       uint16
	lastUsed   time.Time
	ring       ringBuffer
	attached   *terminalClient
	exited     bool
	exitCode   int
	killed     bool
	killReason string
}

func (ps *ptySession) info() terminalSessionInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return terminalSessionInfo{
		ID:       ps.id,
		User:     ps.user,
		Created:  ps.created.UnixMilli(),
		LastUsed: ps.lastUsed.UnixMilli(),
		Attached: ps.attached != nil,
		Cols:     ps.cols,
		Rows:     ps.rows,
	}
}

func (ps *ptySession) touch(now time.Time, cols, rows uint16) {
	ps.mu.Lock()
	ps.lastUsed = now
	if cols > 0 && rows > 0 {
		ps.cols, ps.rows = cols, rows
	}
	ps.mu.Unlock()
}

func (ps *ptySession) kill(code int, reason string) {
	ps.mu.Lock()
	ps.killed = true
	if ps.killReason == "" {
		ps.killReason = reason
	}
	c := ps.attached
	ps.attached = nil
	ps.mu.Unlock()
	if c != nil {
		c.close(code)
	}
	if ps.cmd.Process != nil {
		_ = ps.cmd.Process.Kill()
	}
	_ = ps.pt.Close()
}

type terminalClient struct {
	ws      *websocket.Conn
	replay  []byte
	pending chan struct{}
	done    chan struct{}
	once    sync.Once

	mu        sync.Mutex
	cond      *sync.Cond
	queue     [][]byte
	closed    bool
	closeCode int
}

func newTerminalClient(ws *websocket.Conn, replay []byte) *terminalClient {
	c := &terminalClient{
		ws:      ws,
		replay:  replay,
		pending: make(chan struct{}, terminalQueueCap),
		done:    make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *terminalClient) close(code int) {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.closeCode = code
		c.queue = nil
		c.mu.Unlock()
		close(c.done)
		c.cond.Broadcast()
		finishTerminal(c.ws, code)
		_ = c.ws.Close()
	})
}

func (c *terminalClient) enqueue(chunk []byte) {
	c.mu.Lock()
	for len(c.queue) >= terminalQueueCap && !c.closed {
		c.cond.Wait()
	}
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.queue = append(c.queue, chunk)
	c.mu.Unlock()
	c.cond.Signal()
}

func (c *terminalClient) nextChunk() ([]byte, bool) {
	c.mu.Lock()
	for len(c.queue) == 0 && !c.closed {
		c.cond.Wait()
	}
	if c.closed {
		c.mu.Unlock()
		return nil, false
	}
	chunk := c.queue[0]
	c.queue[0] = nil
	c.queue = c.queue[1:]
	c.mu.Unlock()
	c.cond.Signal()
	return chunk, true
}

func (c *terminalClient) writeChunk(chunk []byte) bool {
	for len(chunk) > 0 {
		n := min(len(chunk), terminalChunkCap)
		select {
		case c.pending <- struct{}{}:
		case <-c.done:
			return false
		}
		c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if c.ws.WriteMessage(websocket.BinaryMessage, chunk[:n]) != nil {
			c.close(websocket.CloseGoingAway)
			return false
		}
		chunk = chunk[n:]
	}
	return true
}

// Nur der unmittelbare TCP-Partner zählt. Proxy-Hinweise sperren den Zugang
// auch bei leerem Wert oder einem lokalen Tunnel mit Loopback als Gegenstelle.
func (s *terminalServer) peer(r *http.Request) (netip.Addr, bool) {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	ip := remote.Addr().Unmap()
	if err != nil || ip.Zone() != "" || !(ip.IsLoopback() || ip.IsPrivate() || tailnetIPv4.Contains(ip)) {
		return netip.Addr{}, false
	}
	for name := range r.Header {
		h := strings.ToLower(name)
		if strings.HasPrefix(h, "x-forwarded") || strings.HasPrefix(h, "cf-") ||
			strings.HasPrefix(h, "x-original-") || strings.HasPrefix(h, "x-proxy-") ||
			h == "forwarded" || h == "via" || h == "x-real-ip" || h == "true-client-ip" ||
			strings.HasPrefix(h, "x-envoy-") || strings.HasPrefix(h, "tailscale-") ||
			h == "cdn-loop" || h == "x-client-ip" || h == "proxy-connection" {
			return netip.Addr{}, false
		}
	}
	// Origin == Host allein reicht bei DNS-Rebinding nicht. Keine Auflösung des
	// Host-Headers, stattdessen Zieladresse und Port der angenommenen Verbindung.
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	dst := local.AddrPort().Addr().Unmap()
	matches := func(name string) bool {
		if name == "" {
			return false
		}
		if (local.Port == 80 && r.TLS == nil) || (local.Port == 443 && r.TLS != nil) {
			return strings.EqualFold(r.Host, strings.TrimSuffix(net.JoinHostPort(name, ""), ":"))
		}
		return strings.EqualFold(r.Host, net.JoinHostPort(name, strconv.Itoa(local.Port)))
	}
	return ip, matches(dst.String()) || (dst.IsLoopback() && ip.IsLoopback() && matches("localhost")) || matches(s.host)
}

// Kein Vertrauen in Forwarded-Header. Nur der exakte Ursprung einschließlich
// Protokoll und Port darf gemeinsame Einstellungen ändern oder sich verbinden.
func sameOrigin(r *http.Request) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	origin := r.Header.Get("Origin")
	site := r.Header.Get("Sec-Fetch-Site")
	if len(r.Header.Values("Origin")) != 1 || (site != "" && site != "same-origin") ||
		!strings.EqualFold(origin, scheme+"://"+r.Host) {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && u.User == nil && u.Hostname() != "" && strings.EqualFold(u.Host, r.Host) && !strings.HasSuffix(u.Host, ":")
}

func (s *terminalServer) checkGet(w http.ResponseWriter, r *http.Request, path string) (netip.Addr, bool) {
	ip, ok := s.peer(r)
	sites := r.Header.Values("Sec-Fetch-Site")
	if !ok || r.URL.RequestURI() != path || len(sites) > 1 || (len(sites) == 1 && sites[0] != "" && sites[0] != "same-origin") ||
		(len(r.Header.Values("Origin")) > 0 && !sameOrigin(r)) {
		http.Error(w, "access denied", http.StatusForbidden)
		return netip.Addr{}, false
	}
	return ip, true
}

func (s *terminalServer) checkMutate(w http.ResponseWriter, r *http.Request, path string) (netip.Addr, bool) {
	ip, ok := s.peer(r)
	if !ok || !sameOrigin(r) || len(r.Header.Values("Sec-Fetch-Site")) > 1 || r.URL.RequestURI() != path {
		http.Error(w, "access denied", http.StatusForbidden)
		return netip.Addr{}, false
	}
	return ip, true
}

func (s *terminalServer) checkWS(w http.ResponseWriter, r *http.Request, path string) (netip.Addr, bool) {
	return s.checkMutate(w, r, path)
}

// allowAttempt zählt Anmeldeversuche in fünf Minuten (5 je IP, 30 insgesamt).
func (s *terminalServer) allowAttempt(ip netip.Addr, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return false
	}
	s.attempts = slices.DeleteFunc(s.attempts, func(a terminalAttempt) bool {
		return now.Sub(a.at) >= 5*time.Minute
	})
	var attempts int
	for _, a := range s.attempts {
		if a.ip == ip {
			attempts++
		}
	}
	if attempts >= 5 || len(s.attempts) >= 30 {
		return false
	}
	s.attempts = append(s.attempts, terminalAttempt{ip, now})
	return true
}

// admitSession reserviert einen Platz für eine neue SSH-Sitzung (auch getrennte
// Sitzungen zählen mit: höchstens 2 je IP und 4 insgesamt, 5 Starts je IP / 30 insgesamt in 5 min).
func (s *terminalServer) admitSession(id string, ip netip.Addr, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || len(s.sessions) >= 4 {
		return false
	}
	var count, attempts int
	for _, ps := range s.sessions {
		if ps.peerIP == ip {
			count++
		}
	}
	s.attempts = slices.DeleteFunc(s.attempts, func(a terminalAttempt) bool {
		return now.Sub(a.at) >= 5*time.Minute
	})
	for _, a := range s.attempts {
		if a.ip == ip {
			attempts++
		}
	}
	if count >= 2 || attempts >= 5 || len(s.attempts) >= 30 {
		return false
	}
	if s.sessions == nil {
		s.sessions = make(map[string]*ptySession)
	}
	s.attempts = append(s.attempts, terminalAttempt{ip, now})
	s.sessions[id] = &ptySession{id: id, peerIP: ip}
	return true
}

func (s *terminalServer) dropReservation(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

func (s *terminalServer) countByOwner(ownerHash string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ps := range s.sessions {
		if ps.ownerHash == ownerHash {
			n++
		}
	}
	return n
}

func (s *terminalServer) migrateOwner(oldHash, newHash string) {
	if oldHash == "" || newHash == "" || oldHash == newHash {
		return
	}
	s.mu.Lock()
	for _, ps := range s.sessions {
		if ps.ownerHash == oldHash {
			ps.ownerHash = newHash
		}
	}
	s.mu.Unlock()
}

func (s *terminalServer) revokeSessions(hashes []string, code int) {
	var victims []*ptySession
	s.mu.Lock()
	for _, ps := range s.sessions {
		if ps.cmd == nil {
			continue
		}
		for _, h := range hashes {
			if ps.ownerHash == h {
				victims = append(victims, ps)
				break
			}
		}
	}
	s.mu.Unlock()
	reason := "shutdown"
	switch code {
	case 4001:
		reason = "expired"
	case 1000:
		reason = "logout"
	}
	for _, ps := range victims {
		ps.kill(code, reason)
	}
}

// net/http wartet beim Herunterfahren nicht auf übernommene WebSockets oder PTYs.
func (s *terminalServer) close() {
	s.mu.Lock()
	s.stopped = true
	var victims []*ptySession
	for _, ps := range s.sessions {
		if ps.cmd != nil {
			victims = append(victims, ps)
		}
	}
	s.mu.Unlock()
	for _, ps := range victims {
		ps.kill(websocket.CloseGoingAway, "shutdown")
	}
	s.wg.Wait()
	if s.knownHosts != "" {
		os.Remove(s.knownHosts)
	}
}

type terminalSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

func (size terminalSize) valid() bool {
	return size.Cols >= 2 && size.Cols <= 1000 && size.Rows >= 1 && size.Rows <= 500
}

func (size terminalSize) winsize() *pty.Winsize {
	return &pty.Winsize{Cols: size.Cols, Rows: size.Rows}
}

func newTerminalID() (string, error) {
	var raw [terminalIDBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *terminalServer) now() time.Time {
	if s.auth != nil && s.auth.now != nil {
		return s.auth.now()
	}
	return time.Now()
}

func (s *terminalServer) bufferCap() int {
	if s.bufCap > 0 {
		return s.bufCap
	}
	return terminalBufferCap
}

func decodeTerminalStart(body []byte) (user string, size terminalSize, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return "", terminalSize{}, false
	}
	var seenUser, seenCols, seenRows bool
	for dec.More() {
		k, err := dec.Token()
		key, isStr := k.(string)
		if err != nil || !isStr {
			return "", terminalSize{}, false
		}
		switch key {
		case "user":
			if seenUser || dec.Decode(&user) != nil {
				return "", terminalSize{}, false
			}
			seenUser = true
		case "cols":
			if seenCols || dec.Decode(&size.Cols) != nil {
				return "", terminalSize{}, false
			}
			seenCols = true
		case "rows":
			if seenRows || dec.Decode(&size.Rows) != nil {
				return "", terminalSize{}, false
			}
			seenRows = true
		default:
			return "", terminalSize{}, false
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF ||
		!seenUser || !seenCols || !seenRows || !terminalUser.MatchString(user) || !size.valid() {
		return "", terminalSize{}, false
	}
	return user, size, true
}

// handleList liefert nur die laufenden/getrennten SSH-Sitzungen des eigenen Tokens.
func (s *terminalServer) handleList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.checkGet(w, r, "/api/terminal/sessions"); !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_, rec, _, present, valid := s.auth.lookup(r)
	if !valid {
		if present {
			clearSessionCookie(w, r)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	list := make([]terminalSessionInfo, 0)
	s.mu.Lock()
	for _, ps := range s.sessions {
		if ps.cmd != nil && ps.ownerHash == rec.Hash {
			list = append(list, ps.info())
		}
	}
	s.mu.Unlock()
	slices.SortFunc(list, func(a, b terminalSessionInfo) int {
		if a.Created < b.Created {
			return -1
		}
		if a.Created > b.Created {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Sessions []terminalSessionInfo `json:"sessions"`
	}{Sessions: list})
}

// handleStart startet eine SSH-PTY serverseitig und gibt ihr eine Kennung zurück.
// Der Browser verbindet sich anschließend per WebSocket mit {"attach": id, ...}.
func (s *terminalServer) handleStart(w http.ResponseWriter, r *http.Request) {
	ip, ok := s.checkMutate(w, r, "/api/terminal/sessions")
	if !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "terminal unavailable", http.StatusServiceUnavailable)
		return
	}
	body, ok := readStrictJSON(w, r, 512)
	if !ok {
		return
	}
	peer := peerString(ip)
	user, size, ok := decodeTerminalStart(body)
	if !ok {
		s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: "failed", Peer: peer, Reason: "invalid_request"})
		http.Error(w, "invalid login request", http.StatusBadRequest)
		return
	}
	id, err := newTerminalID()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	now := s.now()
	if !s.admitSession(id, ip, now) {
		s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: "rate_limited", Peer: peer, Reason: "limit"})
		http.Error(w, "too many sessions or login attempts", http.StatusTooManyRequests)
		return
	}
	rec, _, created, err := s.auth.issueOrReuseTerminal(w, r)
	if err != nil {
		s.dropReservation(id)
		s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: "failed", Peer: peer, Reason: "ssh_start"})
		http.Error(w, "could not create session", http.StatusInternalServerError)
		return
	}
	cmd := s.command(user)
	pt, err := pty.StartWithSize(cmd, size.winsize())
	if err != nil {
		s.dropReservation(id)
		if created {
			s.auth.revokeIfNoChat(rec.Hash, 1000)
			clearSessionCookie(w, r)
		}
		s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: "failed", Peer: peer, Reason: "ssh_start"})
		http.Error(w, "could not start ssh", http.StatusInternalServerError)
		return
	}
	ps := &ptySession{
		id:        id,
		ownerHash: rec.Hash,
		user:      user,
		peerIP:    ip,
		created:   now,
		lastUsed:  now,
		cols:      size.Cols,
		rows:      size.Rows,
		cmd:       cmd,
		pt:        pt,
		ring:      newRingBuffer(s.bufferCap()),
		done:      make(chan struct{}),
	}
	s.mu.Lock()
	if s.stopped {
		delete(s.sessions, id)
		s.mu.Unlock()
		ps.kill(websocket.CloseGoingAway, "shutdown")
		_ = cmd.Wait()
		if created {
			s.auth.revokeIfNoChat(rec.Hash, 1000)
			clearSessionCookie(w, r)
		}
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	s.sessions[id] = ps
	s.wg.Add(1)
	s.mu.Unlock()

	s.auth.audit.record(auditEvent{Event: "terminal.start", Scope: "terminal", Outcome: "ok", Peer: peer})
	go s.runPTY(ps)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(ps.info())
}

// handleDelete beendet genau eine eigene (aktive oder verwaiste) SSH-Sitzung.
func (s *terminalServer) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, terminalIDPath)
	if !terminalIDPattern.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if _, ok := s.checkMutate(w, r, terminalIDPath+id); !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_, rec, _, present, valid := s.auth.lookup(r)
	if !valid {
		if present {
			clearSessionCookie(w, r)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	ps := s.sessions[id]
	if ps == nil || ps.cmd == nil || ps.ownerHash != rec.Hash {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	s.mu.Unlock()
	ps.kill(websocket.CloseNormalClosure, "closed")
	<-ps.done
	if !rec.Chat && s.countByOwner(rec.Hash) == 0 {
		s.auth.revokeIfNoChat(rec.Hash, websocket.CloseNormalClosure)
		clearSessionCookie(w, r)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *terminalServer) runPTY(ps *ptySession) {
	buf := make([]byte, terminalChunkCap)
	for {
		n, err := ps.pt.Read(buf)
		if n > 0 {
			chunk := slices.Clone(buf[:n])
			ps.mu.Lock()
			ps.ring.write(chunk)
			c := ps.attached
			ps.mu.Unlock()
			if c != nil {
				c.enqueue(chunk)
			}
		}
		if err != nil {
			break
		}
	}
	if ps.cmd.Process != nil {
		_ = ps.cmd.Process.Kill()
	}
	_ = ps.pt.Close()
	_ = ps.cmd.Wait()
	exitCode := -1
	if ps.cmd.ProcessState != nil {
		exitCode = ps.cmd.ProcessState.ExitCode()
	}
	closeCode := websocket.CloseNormalClosure
	if exitCode == 255 {
		closeCode = websocket.CloseInternalServerErr // SSH-Verbindungs- oder Anmeldefehler
	}
	ps.mu.Lock()
	ps.exited = true
	ps.exitCode = exitCode
	c := ps.attached
	ps.attached = nil
	killed := ps.killed
	killReason := ps.killReason
	ps.mu.Unlock()

	s.mu.Lock()
	delete(s.sessions, ps.id)
	stopped := s.stopped
	s.mu.Unlock()

	if c != nil && !killed {
		c.close(closeCode)
	}
	if !stopped && s.auth != nil && s.auth.audit != nil {
		peer := peerString(ps.peerIP)
		if exitCode == 255 && !killed {
			s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: "failed", Peer: peer, Reason: "ssh_auth_or_conn"})
		} else if killReason == "closed" {
			s.auth.audit.record(auditEvent{Event: "terminal.logout", Scope: "terminal", Outcome: "ok", Peer: peer, Reason: "closed"})
		} else if killReason == "" {
			s.auth.audit.record(auditEvent{Event: "terminal.logout", Scope: "terminal", Outcome: "ok", Peer: peer, Reason: "ssh_exit"})
		}
	}
	if !stopped && s.auth != nil && s.countByOwner(ps.ownerHash) == 0 {
		s.auth.revokeIfNoChat(ps.ownerHash, closeCode)
	}
	close(ps.done)
	s.wg.Done()
}

func (s *terminalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.checkWS(w, r, "/api/terminal"); !ok {
		return
	}
	if s.auth == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token, rec, days, present, valid := s.auth.lookup(r)
	if !valid {
		if present {
			clearSessionCookie(w, r)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hdr := http.Header{}
	hdr.Add("Set-Cookie", (&http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   rec.cookieMaxAge(days, s.now()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	}).String())
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	ws, err := up.Upgrade(w, r, hdr)
	if err != nil {
		return
	}
	ws.SetReadLimit(512)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, data, err := ws.ReadMessage()
	var hello struct {
		Attach string `json:"attach"`
		terminalSize
	}
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &hello) != nil ||
		!terminalIDPattern.MatchString(hello.Attach) || !hello.valid() {
		finishTerminal(ws, websocket.ClosePolicyViolation)
		ws.Close()
		return
	}
	s.mu.Lock()
	ps := s.sessions[hello.Attach]
	if s.stopped || ps == nil || ps.cmd == nil || ps.ownerHash != rec.Hash {
		s.mu.Unlock()
		finishTerminal(ws, 4000)
		ws.Close()
		return
	}
	s.mu.Unlock()

	now := s.now()
	if _, _, ok := s.auth.touch(rec.Hash, now); !ok {
		finishTerminal(ws, 4001)
		ws.Close()
		return
	}

	ps.mu.Lock()
	if ps.exited || ps.killed {
		ps.mu.Unlock()
		finishTerminal(ws, 4000)
		ws.Close()
		return
	}
	prev := ps.attached
	replay := ps.ring.bytes()
	client := newTerminalClient(ws, replay)
	ps.attached = client
	ps.lastUsed = now
	ps.cols, ps.rows = hello.Cols, hello.Rows
	ps.mu.Unlock()
	if prev != nil {
		prev.close(4004)
	}
	_ = pty.Setsize(ps.pt, hello.winsize())
	s.wg.Add(1)
	defer s.wg.Done()
	s.bridgeClient(ps, client, rec.Hash)
}

func finishTerminal(ws *websocket.Conn, code int) {
	ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

// Binärnachrichten sind unveränderte PTY-Bytes (auch mitten in UTF-8).
// Text steuert nur die Fenstergröße und bestätigt verarbeitete Ausgabeblöcke.
// Ein Verbindungsabbruch löst nur den Client; die SSH-Sitzung läuft weiter.
func (s *terminalServer) bridgeClient(ps *ptySession, c *terminalClient, ownerHash string) {
	c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if c.ws.WriteMessage(websocket.TextMessage, []byte(`{"attached":true}`)) != nil {
		s.detachClient(ps, c, websocket.CloseGoingAway)
		return
	}
	c.ws.SetReadLimit(32 << 10)
	alive := func(string) error { return c.ws.SetReadDeadline(time.Now().Add(time.Minute)) }
	alive("")
	c.ws.SetPongHandler(alive)
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			kind, data, err := c.ws.ReadMessage()
			if err != nil {
				c.close(websocket.CloseGoingAway)
				return
			}
			if kind == websocket.BinaryMessage && len(data) > 0 {
				now := s.now()
				if _, _, ok := s.auth.touch(ownerHash, now); !ok {
					c.close(4001)
					return
				}
				ps.touch(now, 0, 0)
				ps.pt.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := ps.pt.Write(data); err != nil {
					c.close(websocket.CloseGoingAway)
					return
				}
				continue
			}
			if kind == websocket.TextMessage {
				if string(data) == "ack" {
					select {
					case <-c.pending:
						continue
					default:
						continue
					}
				}
				var size terminalSize
				if json.Unmarshal(data, &size) == nil && size.valid() && pty.Setsize(ps.pt, size.winsize()) == nil {
					now := s.now()
					if _, _, ok := s.auth.touch(ownerHash, now); !ok {
						c.close(4001)
						return
					}
					ps.touch(now, size.Cols, size.Rows)
					continue
				}
			}
			c.close(websocket.ClosePolicyViolation)
			return
		}
	})
	wg.Go(func() {
		if len(c.replay) > 0 && !c.writeChunk(c.replay) {
			return
		}
		c.replay = nil
		for {
			chunk, ok := c.nextChunk()
			if !ok {
				return
			}
			if !c.writeChunk(chunk) {
				return
			}
		}
	})
loop:
	for {
		select {
		case <-c.done:
			break loop
		case <-ping.C:
			if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				c.close(websocket.CloseGoingAway)
				break loop
			}
		}
	}
	s.detachClient(ps, c, websocket.CloseGoingAway)
	wg.Wait()
	s.auth.flush()
}

func (s *terminalServer) detachClient(ps *ptySession, c *terminalClient, code int) {
	ps.mu.Lock()
	if ps.attached == c {
		ps.attached = nil
	}
	ps.mu.Unlock()
	c.close(code)
}
