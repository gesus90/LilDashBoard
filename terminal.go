package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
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

var (
	terminalUser = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
	terminalDNS  = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	tailnetIPv4  = netip.MustParsePrefix("100.64.0.0/10")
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
func newTerminal(port int, publicKey, host string) (*terminalServer, error) {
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
	s := &terminalServer{host: host, knownHosts: file.Name(), idle: 15 * time.Minute}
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
	return s, nil
}

type terminalServer struct {
	host, knownHosts string
	idle             time.Duration
	command          func(string) *exec.Cmd

	mu       sync.Mutex
	stopped  bool
	active   map[*websocket.Conn]netip.Addr
	attempts []terminalAttempt
	wg       sync.WaitGroup
}

type terminalAttempt struct {
	ip netip.Addr
	at time.Time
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

// Ein Passwortversuch je SSH-Prozess. Auch erfolgreiche Verbindungen zählen,
// damit weder Eingaben noch Ausgaben nach Anmeldedaten durchsucht werden.
func (s *terminalServer) admit(ws *websocket.Conn, ip netip.Addr, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || len(s.active) >= 4 {
		return false
	}
	var sessions, attempts int
	for _, peer := range s.active {
		if peer == ip {
			sessions++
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
	if sessions >= 2 || attempts >= 5 || len(s.attempts) >= 30 {
		return false
	}
	if s.active == nil {
		s.active = make(map[*websocket.Conn]netip.Addr)
	}
	s.attempts = append(s.attempts, terminalAttempt{ip, now})
	s.active[ws] = ip
	s.wg.Add(1)
	return true
}

func (s *terminalServer) release(ws *websocket.Conn) {
	s.mu.Lock()
	delete(s.active, ws)
	s.mu.Unlock()
	s.wg.Done()
}

// net/http wartet beim Herunterfahren nicht auf übernommene WebSockets.
func (s *terminalServer) close() {
	s.mu.Lock()
	s.stopped = true
	for ws := range s.active {
		ws.Close()
	}
	s.mu.Unlock()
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

func (s *terminalServer) upgrade(w http.ResponseWriter, r *http.Request, path string) *websocket.Conn {
	ip, ok := s.peer(r)
	if !ok || !sameOrigin(r) || len(r.Header.Values("Sec-Fetch-Site")) > 1 || r.URL.RequestURI() != path {
		http.Error(w, "access denied", http.StatusForbidden)
		return nil
	}
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return nil
	}
	if !s.admit(ws, ip, time.Now()) {
		finishTerminal(ws, websocket.CloseTryAgainLater)
		ws.Close()
		return nil
	}
	return ws
}

func (s *terminalServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws := s.upgrade(w, r, "/api/terminal")
	if ws == nil {
		return
	}
	defer ws.Close()
	defer s.release(ws)
	ws.SetReadLimit(512)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, data, err := ws.ReadMessage()
	var hello struct {
		User string `json:"user"`
		terminalSize
	}
	if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &hello) != nil ||
		!terminalUser.MatchString(hello.User) || !hello.valid() {
		finishTerminal(ws, websocket.ClosePolicyViolation)
		return
	}
	cmd := s.command(hello.User)
	pt, err := pty.StartWithSize(cmd, hello.winsize())
	if err != nil {
		finishTerminal(ws, websocket.CloseInternalServerErr)
		return
	}
	bridgeTerminal(ws, pt, cmd, s.idle)
}

func finishTerminal(ws *websocket.Conn, code int) {
	ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

// Binärnachrichten sind unveränderte PTY-Bytes (auch mitten in UTF-8).
// Text steuert nur die Fenstergröße und bestätigt verarbeitete Ausgabeblöcke.
func bridgeTerminal(ws *websocket.Conn, pt *os.File, cmd *exec.Cmd, idle time.Duration) {
	ws.SetReadLimit(32 << 10)
	alive := func(string) error { return ws.SetReadDeadline(time.Now().Add(time.Minute)) }
	alive("")
	ws.SetPongHandler(alive)
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	timeout := time.NewTimer(idle)
	defer timeout.Stop()

	// Höchstens 16 Blöcke vor xterm.js. Auch lange Ausgaben bleiben so begrenzt.
	pending := make(chan struct{}, 16)
	done := make(chan struct{})
	ended := make(chan int, 2)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				ended <- websocket.CloseGoingAway
				return
			}
			if kind == websocket.BinaryMessage && len(data) > 0 {
				timeout.Reset(idle)
				pt.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := pt.Write(data); err != nil {
					ended <- websocket.CloseGoingAway
					return
				}
				continue
			}
			if kind == websocket.TextMessage {
				if string(data) == "ack" {
					select {
					case <-pending:
						continue
					default:
					}
				}
				var size terminalSize
				if json.Unmarshal(data, &size) == nil && size.valid() && pty.Setsize(pt, size.winsize()) == nil {
					continue
				}
			}
			ended <- websocket.ClosePolicyViolation
			return
		}
	})
	wg.Go(func() {
		buf := make([]byte, 16<<10)
		for {
			n, err := pt.Read(buf)
			if n > 0 {
				select {
				case pending <- struct{}{}:
				case <-done:
					return
				}
				ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if ws.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
					ended <- websocket.CloseGoingAway
					return
				}
			}
			if err != nil {
				ended <- websocket.CloseNormalClosure
				return
			}
		}
	})
	var code int
	for code == 0 {
		select {
		case code = <-ended:
		case <-timeout.C:
			code = 4001
		case <-ping.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				code = websocket.CloseGoingAway
			}
		}
	}
	close(done)
	cmd.Process.Kill()
	pt.Close()
	cmd.Wait()
	if code == websocket.CloseNormalClosure && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 255 {
		code = websocket.CloseInternalServerErr // SSH-Verbindungs- oder Anmeldefehler
	}
	// Beide Operationen sind auch bei parallelem Lesen/Schreiben erlaubt.
	finishTerminal(ws, code)
	ws.Close()
	wg.Wait()
}
