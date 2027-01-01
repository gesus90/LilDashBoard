package main

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	terminalIDBytes    = 16
	terminalIDPath     = "/api/terminal/sessions/"
	terminalSessionCap = 10 // SSH-Sitzungen insgesamt, je angemeldetem Gerät eine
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
	s := &terminalServer{host: host, knownHosts: file.Name(), auth: auth, watch: 100 * time.Millisecond}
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
			// Startet erst nach erfolgreicher Anmeldung, siehe loginChild. Ohne Dashboard ginge es nach 5 s weiter.
			"-o", "PermitLocalCommand=yes", "-o", "LocalCommand=exec sleep 5",
			"-p", strconv.Itoa(port), "-l", user, "127.0.0.1")
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color", "LANG=C.UTF-8", "SSH_ASKPASS_REQUIRE=never"}
		return cmd
	}
	if auth != nil {
		auth.bindHost(string(fields[1]))
		auth.addRevokeHook(s.recheck)
	}
	return s, nil
}

// systemKeys sind die öffentlichen Hostschlüssel dieses Rechners. Nur sein eigener SSH-Server weist
// das Dienstkonto aus. In einem Container kann ein gleichnamiger Benutzer jemand anderes sein,
// LilChat und Konsole haben dann nichts miteinander zu tun.
var systemKeys = "/etc/ssh/ssh_host_*_key.pub"

func ownHostKey(key string) bool {
	files, _ := filepath.Glob(systemKeys)
	return slices.ContainsFunc(files, func(file string) bool {
		f := strings.Fields(readString(file))
		return len(f) > 1 && f[1] == key
	})
}

type terminalServer struct {
	host, knownHosts string
	auth             *authStore
	bufCap           int           // 0 = terminalBufferCap
	watch            time.Duration // so oft wird auf die SSH-Anmeldung geprüft, 0 = nie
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
	Clients  int    `json:"clients"` // verbundene Browser
	Device   string `json:"device"`  // dort gestartet, leer = unbekannt
	Own      bool   `json:"own"`     // auf diesem Gerät gestartet
	Waiting  bool   `json:"waiting"` // SSH fragt noch nach dem Passwort
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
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

// admitSession reserviert einen Platz für eine neue SSH-Sitzung. Passwortabfragen kann jeder im
// privaten Netz öffnen, davon gibt es höchstens 2 je IP und 4 insgesamt, dazu 5 Starts je IP und
// 30 insgesamt in 5 min. Sitzungen nach dem richtigen Passwort zählen nur für terminalSessionCap,
// auch getrennte.
func (s *terminalServer) admitSession(id string, ip netip.Addr, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || len(s.sessions) >= terminalSessionCap {
		return false
	}
	var open, here, attempts int
	for _, ps := range s.sessions {
		if ps.waiting() {
			if open++; ps.peerIP == ip {
				here++
			}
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
	if here >= 2 || open >= 4 || attempts >= 5 || len(s.attempts) >= 30 {
		return false
	}
	if s.sessions == nil {
		s.sessions = make(map[string]*ptySession)
	}
	s.attempts = append(s.attempts, terminalAttempt{ip, now})
	ps := newPTYSession(id)
	ps.peerIP = ip
	s.sessions[id] = ps
	return true
}

func (s *terminalServer) dropReservation(id string) {
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
}

func (s *terminalServer) countByOwner(device string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ps := range s.sessions {
		if ps.owner == device {
			n++
		}
	}
	return n
}

// visible: Eine Sitzung sieht jedes Gerät, das für denselben Linux-Benutzer angemeldet ist. Bis
// zum richtigen Passwort genügt, dass dieses Gerät sie gestartet hat.
func (s *terminalServer) visible(ps *ptySession, rec sessionRecord) bool {
	own, shared := ps.access()
	return own && rec.ID != "" && ps.owner == rec.ID || shared && s.auth.may(rec, ps.user)
}

func (s *terminalServer) running() (list []*ptySession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ps := range s.sessions {
		if ps.cmd != nil {
			list = append(list, ps)
		}
	}
	return list
}

func (s *terminalServer) find(id string, rec sessionRecord) *ptySession {
	s.mu.Lock()
	ps := s.sessions[id]
	s.mu.Unlock()
	if ps == nil || ps.cmd == nil || !s.visible(ps, rec) {
		return nil
	}
	return ps
}

// recheck folgt jeder Änderung an den Anmeldungen ids. Es trennt Browser, die eine Sitzung nicht
// mehr sehen dürfen, und beendet Sitzungen, die danach kein Gerät mehr erreicht. Auf den
// anderen Geräten läuft alles weiter.
func (s *terminalServer) recheck(ids []string, code int) {
	for _, ps := range s.running() {
		ps.mu.Lock()
		clients := slices.Clone(ps.clients)
		ps.mu.Unlock()
		for _, c := range clients {
			if !slices.Contains(ids, c.device) {
				continue
			}
			if rec, _, ok := s.auth.get(c.device); !ok || code == closeRenewed || !s.visible(ps, rec) {
				ps.drop(c, code)
			}
		}
		if code != closeRenewed && !s.reachable(ps) {
			reason := "logout"
			if code == closeExpired {
				reason = "expired"
			}
			ps.kill(code, reason)
		}
	}
}

func (s *terminalServer) reachable(ps *ptySession) bool {
	s.auth.mu.Lock()
	list := slices.Clone(s.auth.sessions)
	s.auth.mu.Unlock()
	return slices.ContainsFunc(list, func(rec sessionRecord) bool { return s.visible(ps, rec) })
}

// net/http wartet beim Herunterfahren nicht auf übernommene WebSockets oder PTYs.
func (s *terminalServer) close() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	for _, ps := range s.running() {
		ps.kill(websocket.CloseGoingAway, "shutdown")
	}
	s.wg.Wait()
	if s.knownHosts != "" {
		os.Remove(s.knownHosts)
	}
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

// handleList liefert die SSH-Sitzungen, die dieses Gerät sehen darf. Eine Passwortabfrage, die erst
// zur Anmeldung führt, meldet sie nur ohne Kennung. Die kennt allein die Seite, die sie gestartet
// hat. Sonst könnte ein Fremder jemandem sein Cookie unterschieben, dessen Terminal verbände sich
// von selbst mit der Abfrage des Fremden, und der wäre nach dem Passwort mit angemeldet.
func (s *terminalServer) handleList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.checkGet(w, r, "/api/terminal/sessions"); !ok {
		return
	}
	rec, _, _, ok := s.login(w, r)
	if !ok {
		return
	}
	list, waiting := make([]terminalSessionInfo, 0), false
	for _, ps := range s.running() {
		if !s.visible(ps, rec) {
			continue
		}
		if _, shared := ps.access(); shared {
			list = append(list, ps.info(rec.ID))
		} else {
			waiting = true
		}
	}
	slices.SortFunc(list, func(a, b terminalSessionInfo) int {
		return cmp.Or(cmp.Compare(a.Created, b.Created), strings.Compare(a.ID, b.ID))
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Sessions []terminalSessionInfo `json:"sessions"`
		Waiting  bool                  `json:"waiting"` // dazu eine offene Passwortabfrage
	}{list, waiting})
}

// login genügt für die eigene Sitzung schon vor der Passworteingabe, siehe visible.
func (s *terminalServer) login(w http.ResponseWriter, r *http.Request) (rec sessionRecord, token string, days int, ok bool) {
	if s.auth != nil {
		token, rec, days, ok = s.auth.lookup(r)
	}
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
	return rec, token, days, ok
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
	fail := func(outcome, reason, text string, status int) {
		s.auth.audit.record(auditEvent{Event: "terminal.login_failed", Scope: "terminal", Outcome: outcome, Peer: peer, Reason: reason})
		http.Error(w, text, status)
	}
	user, size, ok := decodeTerminalStart(body)
	if !ok {
		fail("failed", "invalid_request", "invalid login request", http.StatusBadRequest)
		return
	}
	if !s.auth.room(r) {
		fail("failed", "devices", "too many devices", http.StatusConflict)
		return
	}
	id, err := newTerminalID()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	now := s.now()
	if !s.admitSession(id, ip, now) {
		fail("rate_limited", "limit", "too many sessions or login attempts", http.StatusTooManyRequests)
		return
	}
	rec, err := s.auth.startTerminal(w, r, user)
	if err != nil {
		s.dropReservation(id)
		fail("failed", "ssh_start", "could not create session", http.StatusInternalServerError)
		return
	}
	ps := newPTYSession(id)
	ps.owner, ps.device, ps.trusted = rec.ID, rec.Device, s.auth.may(rec, user)
	ps.user, ps.peerIP, ps.created, ps.lastUsed = user, ip, now, now
	ps.size, ps.ring = size, newRingBuffer(s.bufferCap())
	ps.cmd = s.command(user)
	if ps.pt, err = pty.StartWithSize(ps.cmd, size.winsize()); err != nil {
		s.dropReservation(id)
		s.auth.dropUnproven(rec.ID, websocket.CloseNormalClosure)
		fail("failed", "ssh_start", "could not start ssh", http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	if s.stopped {
		delete(s.sessions, id)
		s.mu.Unlock()
		ps.kill(websocket.CloseGoingAway, "shutdown")
		_ = ps.cmd.Wait()
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	s.sessions[id] = ps
	s.wg.Add(1)
	if s.watch > 0 {
		s.wg.Go(func() { s.watchLogin(ps) })
	}
	s.mu.Unlock()

	s.auth.audit.record(auditEvent{Event: "terminal.start", Scope: "terminal", Outcome: "ok", Peer: peer})
	go s.runPTY(ps)
	// Eine Abmeldung in der Zwischenzeit hätte diese Sitzung noch nicht gefunden.
	if !s.reachable(ps) {
		ps.kill(closeExpired, "logout")
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(ps.info(rec.ID))
}

// watchLogin wartet, bis ssh das Passwort angenommen hat oder endet.
func (s *terminalServer) watchLogin(ps *ptySession) {
	tick := time.NewTicker(s.watch)
	defer tick.Stop()
	for n := 0; ; n++ {
		select {
		case <-ps.done:
			return
		case <-tick.C:
			if ps.loginChild(n%10 == 0) { // alle Prozesse zu durchsuchen ist teuer
				s.loggedIn(ps)
				return
			}
		}
	}
}

// loggedIn gilt nach einer erfolgreichen SSH-Anmeldung. Das Gerät ist damit selbst angemeldet.
func (s *terminalServer) loggedIn(ps *ptySession) {
	first, err := s.auth.prove(ps.owner, ps.user, ps.trusted)
	if err != nil {
		log.Printf("terminal: login not stored: %v", err)
	} else if first {
		s.auth.audit.record(auditEvent{Event: "terminal.login", Scope: "terminal", Outcome: "ok", Peer: peerString(ps.peerIP)})
	}
	ps.mu.Lock()
	ps.proven, ps.lone = true, err != nil
	ps.tellAllLocked(terminalState{Login: true})
	ps.mu.Unlock()
}

// handleDelete beendet genau eine SSH-Sitzung, die dieses Gerät sehen darf.
func (s *terminalServer) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, terminalIDPath)
	if !terminalIDPattern.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if _, ok := s.checkMutate(w, r, terminalIDPath+id); !ok {
		return
	}
	rec, _, _, ok := s.login(w, r)
	if !ok {
		return
	}
	ps := s.find(id, rec)
	if ps == nil {
		http.NotFound(w, r)
		return
	}
	ps.kill(websocket.CloseNormalClosure, "closed")
	<-ps.done
	if _, _, ok := s.auth.get(rec.ID); !ok { // nie angemeldet, siehe runPTY
		clearSessionCookie(w, r)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *terminalServer) runPTY(ps *ptySession) {
	buf := make([]byte, terminalChunkCap)
	for {
		n, err := ps.pt.Read(buf)
		if n > 0 {
			ps.deliver(slices.Clone(buf[:n]))
		}
		if err != nil {
			break
		}
	}
	ps.mu.Lock()
	ps.exited = true
	killed, killReason := ps.killed, ps.killReason
	ps.mu.Unlock()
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

	s.mu.Lock()
	delete(s.sessions, ps.id)
	stopped := s.stopped
	s.mu.Unlock()

	ps.end(closeCode)
	if !stopped && s.auth != nil {
		record := func(event, outcome, reason string) {
			s.auth.audit.record(auditEvent{Event: event, Scope: "terminal", Outcome: outcome, Peer: peerString(ps.peerIP), Reason: reason})
		}
		switch {
		case exitCode == 255 && !killed:
			record("terminal.login_failed", "failed", "ssh_auth_or_conn")
		case killReason == "closed":
			record("terminal.logout", "ok", "closed")
		case killReason == "":
			record("terminal.logout", "ok", "ssh_exit")
		}
		if s.countByOwner(ps.owner) == 0 {
			s.auth.dropUnproven(ps.owner, closeCode)
		}
	}
	close(ps.done)
	s.wg.Done()
}

func (s *terminalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.checkWS(w, r, "/api/terminal"); !ok {
		return
	}
	rec, token, days, ok := s.login(w, r)
	if !ok {
		return
	}
	hdr := http.Header{"Set-Cookie": {sessionCookie(r, token, rec.cookieMaxAge(days, s.now())).String()}}
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	ws, err := up.Upgrade(w, r, hdr)
	if err != nil {
		return
	}
	refuse := func(code int) {
		finishTerminal(ws, code)
		ws.Close()
	}
	ws.SetReadLimit(512)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, data, err := ws.ReadMessage()
	var hello struct {
		Attach string `json:"attach"`
		Watch  bool   `json:"watch"`
		terminalSize
	}
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &hello) != nil ||
		!terminalIDPattern.MatchString(hello.Attach) || !hello.valid() {
		refuse(websocket.ClosePolicyViolation)
		return
	}
	ps := s.find(hello.Attach, rec)
	if ps == nil {
		refuse(closeNoSession)
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		refuse(websocket.CloseGoingAway)
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	c := &terminalClient{ws: ws, device: rec.ID, done: make(chan struct{}), want: hello.terminalSize}
	now := s.now()
	if code := ps.attach(c, hello.Watch, now); code != 0 {
		refuse(code)
		return
	}
	// Erst eintragen, dann noch einmal prüfen. Eine Abmeldung dazwischen hätte diese
	// Verbindung sonst übersehen.
	if code := s.confirm(ps, rec, now); code != 0 {
		ps.drop(c, code)
		c.shut(code)
		return
	}
	s.bridge(ps, c)
}

func (s *terminalServer) confirm(ps *ptySession, rec sessionRecord, now time.Time) (code int) {
	cur, _, ok := s.auth.touch(rec.ID, now)
	switch {
	case !ok || !s.visible(ps, cur):
		return closeExpired
	case cur.Hash != rec.Hash:
		return closeRenewed
	}
	return 0
}

// Binärnachrichten sind unveränderte PTY-Bytes (auch mitten in UTF-8). Text enthält die
// Fenstergröße dieses Browsers oder bestätigt einen verarbeiteten Ausgabeblock.
// Ein Verbindungsabbruch löst nur diesen Browser, die SSH-Sitzung läuft weiter.
func (s *terminalServer) bridge(ps *ptySession, c *terminalClient) {
	c.ws.SetReadLimit(32 << 10)
	alive := func(string) error { return c.ws.SetReadDeadline(time.Now().Add(time.Minute)) }
	alive("")
	c.ws.SetPongHandler(alive)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			kind, data, err := c.ws.ReadMessage()
			if err != nil {
				ps.drop(c, websocket.CloseGoingAway)
				return
			}
			if kind == websocket.TextMessage && string(data) == "ack" {
				ps.ack(c)
				continue
			}
			var size struct {
				terminalSize
				Claim bool `json:"claim"` // der Benutzer hat sich gerade diesem Fenster zugewandt
			}
			if kind == websocket.TextMessage && (json.Unmarshal(data, &size) != nil || !size.valid()) {
				ps.drop(c, websocket.ClosePolicyViolation)
				return
			}
			now := s.now()
			if _, _, ok := s.auth.touch(c.device, now); !ok {
				ps.drop(c, closeExpired)
				return
			}
			if kind == websocket.TextMessage {
				ps.resize(c, size.terminalSize, size.Claim, now)
			} else if len(data) > 0 && ps.input(c, data, now) != nil {
				ps.drop(c, websocket.CloseGoingAway)
				return
			}
		}
	})
	wg.Go(func() {
		for {
			f, ok := ps.next(c)
			if !ok {
				return
			}
			kind := websocket.BinaryMessage
			if f.text {
				kind = websocket.TextMessage
			}
			c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if c.ws.WriteMessage(kind, f.data) != nil {
				ps.drop(c, websocket.CloseGoingAway)
				return
			}
		}
	})
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for open := true; open; {
		select {
		case <-c.done:
			open = false
		case <-ping.C:
			if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				ps.drop(c, websocket.CloseGoingAway)
			}
		}
	}
	c.shut(websocket.CloseGoingAway) // wartet, bis die Meldung verschickt ist
	wg.Wait()
	s.auth.flush()
}
