package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func terminalRequest(path string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host, r.RemoteAddr = "localhost:8080", "127.0.0.1:12345"
	r.Header.Set("Origin", "http://"+r.Host)
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	return r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local))
}

func TestTerminalAccess(t *testing.T) {
	s := &terminalServer{host: "dash.example.test"}
	for _, tc := range []struct {
		remote string
		allow  bool
	}{
		{"127.0.0.1:1", true}, {"[::1]:1", true}, {"[::ffff:127.0.0.1]:1", true},
		{"10.0.0.1:1", true}, {"172.31.255.255:1", true}, {"192.168.0.1:1", true},
		{"100.64.0.0:1", true}, {"100.127.255.255:1", true}, {"[fd7a:115c:a1e0::1]:1", true},
		{"100.63.255.255:1", false}, {"100.128.0.0:1", false}, {"[fe80::1]:1", false},
		{"203.0.113.1:1", false}, {"[2001:db8::1]:1", false}, {"[::ffff:203.0.113.1]:1", false},
		{"0.0.0.0:1", false}, {"127.0.0.1", false}, {"localhost:1", false}, {"", false},
	} {
		r := terminalRequest("/")
		r.Host, r.RemoteAddr = "dash.example.test:8080", tc.remote
		if _, ok := s.peer(r); ok != tc.allow {
			t.Errorf("peer %s: got %t", tc.remote, ok)
		}
	}
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto",
		"X-Real-IP", "CF-Connecting-IP", "CF-Ray", "CF-Visitor", "CDN-Loop", "Via", "True-Client-IP", "X-Original-URL", "Tailscale-User-Login", "X-Envoy-External-Address"} {
		r := terminalRequest("/api/terminal")
		r.Header.Set(h, "")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("accepted proxy header %q", h)
		}
	}
	for _, tc := range []struct{ host, origin string }{
		{"localhost:8080", ""}, {"localhost:8080", "null"}, {"localhost:8080", "https://localhost:8080"},
		{"localhost:8080", "http://localhost:8081"}, {"localhost:8080", "http://localhost:8080/"},
		{"localhost:8080", "http://127.0.0.1:8080"}, {"localhost:8080", "http://user@localhost:8080"},
		{"localhost:8081", "http://localhost:8081"}, {"localhost", "http://localhost"},
		{"127.0.0.2:8080", "http://127.0.0.2:8080"}, {"other.example:8080", "http://other.example:8080"},
		{"dash.example.test.evil:8080", "http://dash.example.test.evil:8080"},
	} {
		r := terminalRequest("/api/terminal")
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("host %q, origin %q: %d", tc.host, tc.origin, w.Code)
		}
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Add("Origin", "http://localhost:8080") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.URL.RawQuery = "user=guest" },
		func(r *http.Request) { r.RemoteAddr = "203.0.113.1:1234" },
		func(r *http.Request) { *r = *r.WithContext(context.Background()) },
	} {
		r := terminalRequest("/api/terminal")
		change(r)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("expected 403, got %d", w.Code)
		}
	}
	r := terminalRequest("/api/terminal")
	r.TLS = &tls.ConnectionState{}
	r.Host = "[::1]"
	r.Header.Set("Origin", "https://[::1]")
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.IPv6loopback, Port: 443}))
	if _, ok := s.peer(r); !ok || !sameOrigin(r) {
		t.Error("direct HTTPS with IPv6 and default port denied")
	}
}

func TestTerminalOptionalAndDemo(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var s *terminalServer
		if enabled {
			s = &terminalServer{}
		}
		h := newHandler(&collector{}, &firmwareService{}, nil, s, nil)
		for _, path := range []string{"/", "/terminal.html", "/api/terminal"} {
			for _, proxy := range []bool{false, true} {
				r := terminalRequest(path)
				if proxy {
					r.Header.Set("X-Forwarded-For", "127.0.0.1")
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if path == "/" {
					if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `href="#terminal"`) != (enabled && !proxy) ||
						strings.Contains(w.Body.String(), "new WebSocket") != (enabled && !proxy) ||
						strings.Contains(w.Header().Get("Content-Security-Policy"), "unsafe-inline") {
						t.Errorf("unexpected dashboard: enabled=%t proxy=%t", enabled, proxy)
					}
				} else if !enabled && w.Code != http.StatusNotFound {
					t.Errorf("disabled %s: %d", path, w.Code)
				} else if enabled && proxy && w.Code != http.StatusForbidden {
					t.Errorf("proxied %s: %d", path, w.Code)
				} else if enabled && !proxy && path == "/terminal.html" && (w.Code != 200 || !strings.Contains(w.Body.String(), xtermJS)) {
					t.Error("renderer missing")
				}
			}
		}
	}
	demo, _ := buildPage(true, false, chatDisabled)
	for _, want := range []string{`href="#terminal"`, "connect-src 'none'", "guest@demo", "disableStdin: !demo", "case 'whoami':", "case 'clear':"} {
		if !bytes.Contains(demo, []byte(want)) {
			t.Errorf("missing from demo: %q", want)
		}
	}
	for _, bad := range []string{"new WebSocket", "/api/terminal", `id="term-form"`, `type="password"`} {
		if bytes.Contains(demo, []byte(bad)) {
			t.Errorf("unexpected in demo: %q", bad)
		}
	}
}

func TestTerminalSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH client not installed")
	}
	file := filepath.Join(t.TempDir(), "host.pub")
	for _, raw := range []string{"", "ssh-ed25519 invalid", "ssh-ed25519 AA==", "ssh-ed25519 AA==\nextra"} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if s, err := newTerminal(22, file, ""); err == nil {
			s.close()
			t.Fatal("accepted malformed public key")
		}
	}
	// Künstliche Testdaten, der Client wird nur nach der Konfiguration gefragt.
	key := "ssh-ed25519 " + base64.StdEncoding.EncodeToString([]byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20"+strings.Repeat("x", 32)))
	if err := os.WriteFile(file, []byte(key+" comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"*.example", "host:80", "example/other", "host..example", "-host", "a@b", "host."} {
		if s, err := newTerminal(22, file, bad); err == nil {
			s.close()
			t.Errorf("accepted DNS name %q", bad)
		}
	}
	s, err := newTerminal(2222, file, "dash.example.test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	raw, err := os.ReadFile(s.knownHosts)
	if err != nil || string(raw) != "localhost "+key+"\n" {
		t.Fatal("incorrect host pin")
	}
	t.Setenv("SSH_AUTH_SOCK", "unused")
	t.Setenv("SSH_ASKPASS", "unused")
	cmd := s.command("user-1")
	if !reflect.DeepEqual(cmd.Env, []string{"PATH=/usr/bin:/bin", "TERM=xterm-256color", "LANG=C.UTF-8", "SSH_ASKPASS_REQUIRE=never"}) {
		t.Error("unexpected SSH environment")
	}
	cmd.Args = append([]string{cmd.Args[0], "-G"}, cmd.Args[1:]...)
	config, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"user user-1", "hostname 127.0.0.1", "port 2222", "requesttty force",
		"escapechar none", "preferredauthentications password", "pubkeyauthentication false",
		"identityagent none", "identityfile none", "identitiesonly yes", "nohostauthenticationforlocalhost no", "clearallforwardings yes", "forwardagent no",
		"numberofpasswordprompts 1", "stricthostkeychecking true", "userknownhostsfile " + s.knownHosts,
		"globalknownhostsfile /dev/null", "hostkeyalias localhost"} {
		if !strings.Contains("\n"+string(config), "\n"+want+"\n") {
			t.Errorf("missing SSH option %q", want)
		}
	}
	s.close()
	if _, err := os.Stat(s.knownHosts); !os.IsNotExist(err) {
		t.Fatal("known_hosts file left behind")
	}
}

func TestTerminalLimits(t *testing.T) {
	s := &terminalServer{}
	now := time.Now()
	ip := netip.MustParseAddr("127.0.0.1")
	connect := func(client netip.Addr, allowed bool) *websocket.Conn {
		t.Helper()
		ws := &websocket.Conn{}
		if s.admit(ws, client, now) != allowed {
			t.Fatalf("admit %s, expected %t", client, allowed)
		}
		return ws
	}
	a, b := connect(ip, true), connect(ip, true)
	connect(ip, false)
	c, d := connect(ip.Next(), true), connect(ip.Next(), true)
	connect(ip.Next().Next(), false)
	for _, ws := range []*websocket.Conn{a, b, c, d} {
		s.release(ws)
	}
	for range 3 {
		s.release(connect(ip, true))
	}
	connect(ip, false)
	for n := 0; n < 23; n++ {
		ip = ip.Next()
		s.release(connect(ip, true))
	}
	connect(ip.Next(), false)
	now = now.Add(5 * time.Minute)
	s.release(connect(ip, true))
	s.close()
	connect(ip, false)
}

func dialTerminal(t *testing.T, s *terminalServer) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	t.Cleanup(s.close)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/terminal",
		http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	return ws
}

func readTerminal(t *testing.T, ws *websocket.Conn, end string) {
	t.Helper()
	var got []byte
	for !bytes.HasSuffix(got, []byte(end)) {
		kind, data, err := ws.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage {
			t.Fatalf("read: %v, type %d after %q", err, kind, got)
		}
		got = append(got, data...)
		if err := ws.WriteMessage(websocket.TextMessage, []byte("ack")); err != nil {
			t.Fatal(err)
		}
	}
	if string(got) != end {
		t.Fatalf("got %q, want %q", got, end)
	}
}

func TestTerminalProtocol(t *testing.T) {
	for _, name := range []string{"", "-oProxyCommand", "--", "a@b", "a b", "a\n", "a;id", "a/b", strings.Repeat("x", 65)} {
		if terminalUser.MatchString(name) {
			t.Errorf("accepted username %q", name)
		}
	}
	for _, hello := range []string{
		`{"user":"-p","cols":80,"rows":24}`, `{"user":"a","cols":80,"rows":0}`,
		`{"user":"a","cols":1001,"rows":24}`, `{"user":"a","cols":-1,"rows":24}`, "invalid",
	} {
		s := &terminalServer{command: func(string) *exec.Cmd {
			t.Error("unexpected process launch")
			return exec.Command("false")
		}}
		ws := dialTerminal(t, s)
		if err := ws.WriteMessage(websocket.TextMessage, []byte(hello)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
			t.Errorf("expected policy violation: %v", err)
		}
	}
}

func TestTerminalPTY(t *testing.T) {
	if _, err := exec.LookPath("stty"); err != nil {
		t.Skip("stty not installed")
	}
	for _, action := range []string{"disconnect", "shutdown", "idle", "bad-resize", "oversize"} {
		t.Run(action, func(t *testing.T) {
			var child *exec.Cmd
			s := &terminalServer{idle: time.Minute, command: func(user string) *exec.Cmd {
				if user != "user-1" {
					t.Errorf("unexpected username %q", user)
				}
				// Keine Anmeldung. Die Test-PTY liest nur die Maße und spiegelt Bytes.
				child = exec.Command("sh", "-c", "stty raw -echo && stty size && read line && stty size && exec cat")
				return child
			}}
			if action == "idle" {
				s.idle = 350 * time.Millisecond
			}
			ws := dialTerminal(t, s)
			send := func(kind int, msg string) {
				t.Helper()
				if err := ws.WriteMessage(kind, []byte(msg)); err != nil {
					t.Fatal(err)
				}
			}
			send(websocket.TextMessage, `{"user":"user-1","cols":80,"rows":24}`)
			readTerminal(t, ws, "24 80\n")
			send(websocket.TextMessage, `{"cols":126,"rows":35}`)
			send(websocket.BinaryMessage, "\n")
			readTerminal(t, ws, "35 126\n")
			const sample = "\x03\x1b[31mü猫\x1b[0m\x00\xff"
			send(websocket.BinaryMessage, sample)
			readTerminal(t, ws, sample)
			switch action {
			case "disconnect":
				ws.Close()
			case "shutdown":
				s.close()
				if _, _, err := ws.ReadMessage(); err == nil {
					t.Error("open socket after shutdown")
				}
			default:
				code := 4001
				switch action {
				case "bad-resize":
					send(websocket.TextMessage, `{"cols":190,"rows":900}`)
					code = websocket.ClosePolicyViolation
				case "oversize":
					send(websocket.BinaryMessage, strings.Repeat("x", (32<<10)+1))
					code = websocket.CloseMessageTooBig
				}
				if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, code) {
					t.Errorf("expected close code %d, got %v", code, err)
				}
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				s.mu.Lock()
				active := len(s.active)
				s.mu.Unlock()
				if active == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("terminal did not release its slot")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if child == nil || child.ProcessState == nil {
				t.Error("child was not reaped")
			}
		})
	}
}

// Wenn Node vorhanden ist, die echte Eingabelogik auch ohne Browser prüfen.
// Der Export selbst benötigt weder Node noch einen Server.
func TestTerminalDemoCommands(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not installed")
	}
	cmd := exec.Command(node, "-")
	cmd.Stdin = strings.NewReader(terminalDemo + `
const assert = require('assert');
const paste = {}, t = key => key;
const data = { mem: { used: 50 * 1024 ** 3 }, uptime: 86400, load: [1, 2, 3] };
let output = '';
const type = start({cols: 80, write: s => output += s, onResize() {}, focus() {}});
function run(keys, expected) {
  output = '';
  type(keys);
  type('\r');
  assert(output.includes(expected), keys + ' -> ' + JSON.stringify(output));
}
run('help', 'whoami');
run('ls', 'archive/');
run('pwd', '/demo');
run('whoami', '\r\nguest\r\n');
run('uname -a', 'x86_64');
run('df -h', '42%');
run('free', '128G');
run('uptime', 'load average');
run('clear', '\x1b[2J');
run('missing', 'term.unknown');
type('who');
type('\t');
run('', '\r\nguest\r\n');
run('\x1b[A', '\r\nguest\r\n');
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
