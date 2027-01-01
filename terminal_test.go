package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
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

func TestSameOrigin(t *testing.T) {
	const own = "http://localhost:12000"
	request := func(origin string) *http.Request {
		r := httptest.NewRequest(http.MethodPut, own+"/api/settings", nil)
		r.Header.Set("Origin", origin)
		return r
	}
	if !sameOrigin(request(own)) {
		t.Error("own origin denied")
	}
	for _, origin := range []string{"", "null", own + "/", "https://localhost:12000", "http://localhost:12001",
		"http://localhost:", "http://user@localhost:12000", "http://example.org"} {
		r := request(origin)
		r.Header.Set("X-Forwarded-Host", "example.org")
		if sameOrigin(r) {
			t.Errorf("accepted %q", origin)
		}
	}
	twice := request(own)
	twice.Header.Add("Origin", own)
	if sameOrigin(twice) {
		t.Error("accepted two origins")
	}
}

func TestTerminalOptionalAndDemo(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var s *terminalServer
		if enabled {
			s = &terminalServer{}
		}
		h := newHandler(&collector{}, nil, nil, s, nil)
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
		if s, err := newTerminal(22, file, "", nil); err == nil {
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
		if s, err := newTerminal(22, file, bad, nil); err == nil {
			s.close()
			t.Errorf("accepted DNS name %q", bad)
		}
	}
	// Nur der SSH-Server dieses Rechners weist das Dienstkonto aus.
	auth, err := openAuth(t.TempDir(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(auth.close)
	known := systemKeys
	t.Cleanup(func() { systemKeys = known })
	if auth.account != "" {
		t.Error("nobody has proven the service account yet")
	}
	for _, own := range []bool{true, false} {
		account := ""
		if systemKeys = filepath.Join(t.TempDir(), "*.pub"); own {
			systemKeys, account = filepath.Join(filepath.Dir(file), "*.pub"), serviceAccount()
		}
		s, err := newTerminal(2222, file, "", auth)
		if err != nil {
			t.Fatal(err)
		}
		s.close()
		if auth.account != account {
			t.Errorf("own host key %t, service account %q", own, auth.account)
		}
	}
	s, err := newTerminal(2222, file, "dash.example.test", nil)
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
		"permitlocalcommand yes", "localcommand exec sleep 5",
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
	admit := func(id string, client netip.Addr, allowed bool) {
		t.Helper()
		if s.admitSession(id, client, now) != allowed {
			t.Fatalf("admit %s %s, expected %t", id, client, allowed)
		}
	}
	admit("s1", ip, true)
	admit("s2", ip, true)
	admit("s3", ip, false)
	admit("s4", ip.Next(), true)
	admit("s5", ip.Next(), true)
	admit("s6", ip.Next().Next(), false)
	for _, id := range []string{"s1", "s2", "s4", "s5"} {
		s.dropReservation(id)
	}
	for i := range 3 {
		id := fmt.Sprintf("r%d", i)
		admit(id, ip, true)
		s.dropReservation(id)
	}
	admit("over", ip, false)
	for n := 0; n < 23; n++ {
		ip = ip.Next()
		id := fmt.Sprintf("p%d", n)
		admit(id, ip, true)
		s.dropReservation(id)
	}
	admit("total-over", ip.Next(), false)
	now = now.Add(5 * time.Minute)
	admit("after-window", ip, true)
	s.dropReservation("after-window")
	// Nach dem richtigen Passwort zählt eine Sitzung nicht mehr als offene Abfrage.
	for n := range terminalSessionCap {
		if n%5 == 0 {
			now = now.Add(5 * time.Minute)
		}
		id := fmt.Sprintf("in%d", n)
		admit(id, ip, true)
		s.sessions[id].proven = true
	}
	now = now.Add(5 * time.Minute)
	admit("eleventh", ip, false)
	s.sessions = nil
	s.close()
	admit("after-close", ip, false)
}

func startTerminalTest(t *testing.T, serverURL, user string, cols, rows uint16) (terminalSessionInfo, *http.Cookie) {
	t.Helper()
	body := fmt.Sprintf(`{"user":%q,"cols":%d,"rows":%d}`, user, cols, rows)
	req, err := http.NewRequest(http.MethodPost, serverURL+"/api/terminal/sessions", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", serverURL)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start terminal status %d", resp.StatusCode)
	}
	var info terminalSessionInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	var outCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			outCookie = c
		}
	}
	if outCookie == nil || !outCookie.HttpOnly || outCookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("missing HttpOnly SameSite=Strict cookie")
	}
	return info, outCookie
}

func dialTerminal(t *testing.T, serverURL string, cookie *http.Cookie) *websocket.Conn {
	t.Helper()
	hdr := http.Header{"Origin": {serverURL}, "Cookie": {cookie.Name + "=" + cookie.Value}}
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(serverURL, "http")+"/api/terminal", hdr)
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
		if err != nil {
			t.Fatalf("read: %v after %q", err, got)
		}
		if kind == websocket.TextMessage && strings.Contains(string(data), `"lead":`) {
			continue // Größe und Führung, siehe shellConn
		}
		if kind != websocket.BinaryMessage {
			t.Fatalf("read: type %d %q after %q", kind, data, got)
		}
		got = append(got, data...)
		if err := ws.WriteMessage(websocket.TextMessage, []byte("ack")); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Contains(got, []byte(end)) {
		t.Fatalf("got %q, want suffix %q", got, end)
	}
}

func TestTerminalProtocol(t *testing.T) {
	for _, name := range []string{"", "-oProxyCommand", "--", "a@b", "a b", "a\n", "a;id", "a/b", strings.Repeat("x", 65)} {
		if terminalUser.MatchString(name) {
			t.Errorf("accepted username %q", name)
		}
	}
	auth, err := openAuth(t.TempDir(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	s := &terminalServer{auth: auth, command: func(string) *exec.Cmd {
		t.Error("unexpected process launch")
		return exec.Command("false")
	}}
	srv := httptest.NewServer(newHandler(&collector{}, nil, nil, s, nil))
	defer srv.Close()
	defer s.close()
	for _, body := range []string{
		`{"user":"-p","cols":80,"rows":24}`, `{"user":"a","cols":80,"rows":0}`,
		`{"user":"a","cols":1001,"rows":24}`, `{"user":"a","cols":-1,"rows":24}`, "invalid",
	} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/terminal/sessions", strings.NewReader(body))
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("body %q: status %d, want 400", body, resp.StatusCode)
		}
	}
	// Unauthenticated WS dial is rejected before upgrade.
	if _, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/terminal", http.Header{"Origin": {srv.URL}}); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("accepted unauthenticated terminal websocket")
	}
}

func TestTerminalPTY(t *testing.T) {
	if _, err := exec.LookPath("stty"); err != nil {
		t.Skip("stty not installed")
	}
	for _, action := range []string{"detach-reattach", "end", "shutdown", "bad-resize", "oversize"} {
		t.Run(action, func(t *testing.T) {
			auth, err := openAuth(t.TempDir(), false, true)
			if err != nil {
				t.Fatal(err)
			}
			defer auth.close()
			var child *exec.Cmd
			s := &terminalServer{auth: auth, command: func(user string) *exec.Cmd {
				if user != "user-1" {
					t.Errorf("unexpected username %q", user)
				}
				// Keine Anmeldung. Die Test-PTY liest nur die Maße und spiegelt Bytes.
				child = exec.Command("sh", "-c", "stty raw -echo && stty size && read line && stty size && exec cat")
				return child
			}}
			srv := httptest.NewServer(newHandler(&collector{}, nil, nil, s, nil))
			defer srv.Close()
			defer s.close()
			info, cookie := startTerminalTest(t, srv.URL, "user-1", 80, 24)
			ws := dialTerminal(t, srv.URL, cookie)
			send := func(conn *websocket.Conn, kind int, msg string) {
				t.Helper()
				if err := conn.WriteMessage(kind, []byte(msg)); err != nil {
					t.Fatal(err)
				}
			}
			send(ws, websocket.TextMessage, fmt.Sprintf(`{"attach":%q,"cols":80,"rows":24}`, info.ID))
			readTerminal(t, ws, "24 80\n")
			send(ws, websocket.TextMessage, `{"cols":126,"rows":35}`)
			send(ws, websocket.BinaryMessage, "\n")
			readTerminal(t, ws, "35 126\n")
			const sample = "\x03\x1b[31mü猫\x1b[0m\x00\xff"
			send(ws, websocket.BinaryMessage, sample)
			readTerminal(t, ws, sample)
			switch action {
			case "detach-reattach":
				// Closing WS must NOT kill SSH; reattaching replays the buffer!
				ws.Close()
				time.Sleep(50 * time.Millisecond)
				s.mu.Lock()
				alive := len(s.sessions)
				s.mu.Unlock()
				if alive != 1 || (child != nil && child.ProcessState != nil) {
					t.Fatal("SSH session died on websocket disconnect")
				}
				ws2 := dialTerminal(t, srv.URL, cookie)
				send(ws2, websocket.TextMessage, fmt.Sprintf(`{"attach":%q,"cols":100,"rows":30}`, info.ID))
				readTerminal(t, ws2, sample)
				send(ws2, websocket.BinaryMessage, "BACK")
				readTerminal(t, ws2, "BACK")
				// End session explicitly via DELETE.
				req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/terminal/sessions/"+info.ID, strings.NewReader("{}"))
				req.Header.Set("Origin", srv.URL)
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(cookie)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusNoContent {
					t.Fatalf("delete status %d", resp.StatusCode)
				}
			case "end":
				req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/terminal/sessions/"+info.ID, strings.NewReader("{}"))
				req.Header.Set("Origin", srv.URL)
				req.Header.Set("Content-Type", "application/json")
				req.AddCookie(cookie)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusNoContent {
					t.Fatalf("delete status %d", resp.StatusCode)
				}
			case "shutdown":
				s.close()
				if _, _, err := ws.ReadMessage(); err == nil {
					t.Error("open socket after shutdown")
				}
			default:
				code := websocket.ClosePolicyViolation
				if action == "bad-resize" {
					send(ws, websocket.TextMessage, `{"cols":190,"rows":900}`)
				} else {
					send(ws, websocket.BinaryMessage, strings.Repeat("x", (32<<10)+1))
					code = websocket.CloseMessageTooBig
				}
				if _, _, err := ws.ReadMessage(); !websocket.IsCloseError(err, code) {
					t.Errorf("expected close code %d, got %v", code, err)
				}
				// Protocol violation detaches only; explicit close cleans up.
				s.close()
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				s.mu.Lock()
				active := len(s.sessions)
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

// Das SSH-Passwort macht das Gerät zum angemeldeten Gerät, nicht schon die Passwortabfrage.
func TestTerminalLoginProof(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	wrong := d.browser("")
	c, _ := wrong.shell("owner", 80, 24)
	c.expect("password: ")
	c.send("wrong\n")
	c.closed(websocket.CloseInternalServerErr)
	if wrong.info().Authenticated {
		t.Fatal("signed in with a wrong password")
	}
	wrong.want(http.StatusUnauthorized, "GET", "/api/devices", "")
	eventually(t, "the unproven entry is gone", func() bool {
		d.auth.mu.Lock()
		defer d.auth.mu.Unlock()
		return len(d.auth.sessions) == 0
	})

	right, c, _ := d.consoleBrowser("Mozilla/5.0 (X11; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0", "owner")
	if got := right.info(); !got.Authenticated || !got.Terminal || !got.CanEditDuration || !slices.Equal(got.Users, []string{"owner"}) {
		t.Fatalf("%+v", got)
	}
	// Die Anmeldung bleibt auch ohne laufende SSH-Sitzung bestehen.
	c.send("exit\n")
	c.closed(websocket.CloseNormalClosure)
	if got := right.device(); got.Name != "Firefox · Linux" || got.Chat || !slices.Equal(got.Users, []string{"owner"}) {
		t.Fatalf("%+v", got)
	}
	log := readString(d.audit.path)
	for _, want := range []string{"terminal.login_failed", "terminal.login\"", "terminal.logout"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %s in the log", want)
		}
	}
	for _, secret := range []string{"owner", "right", "wrong", right.cookie.Value} {
		if strings.Contains(log, secret) || secret != "owner" && strings.Contains(readString(d.auth.path), secret) {
			t.Errorf("%q was stored", secret)
		}
	}
}

// Beide Wege finden nur das eigene Kind, auch wenn sein Name Klammern enthält.
func TestChildOf(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(t.TempDir(), "a) S 1 (b")
	if err := os.Symlink(binary, tool); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `"$0" "$@"; exit 0`, tool, "-test.run=^TestSSHProcess$", "--", "ssh", "user")
	if _, err := cmd.StdinPipe(); err != nil { // wartet auf ein Passwort
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	var child int
	eventually(t, "a child process", func() bool { child = scanChild(cmd.Process.Pid); return child > 0 })
	defer syscall.Kill(child, syscall.SIGKILL)
	if pid, known := childOf(cmd.Process.Pid); known && pid != child {
		t.Errorf("found %d and %d", pid, child)
	}
	if got := scanChild(child); got != 0 {
		t.Errorf("the child has none itself, got %d", got)
	}
}

// Ein Fremder darf weder eine Sitzung sehen noch einem angemeldeten Gerät seine Passwortabfrage
// unterschieben. Sonst tippte dort jemand sein Passwort ein, und der Fremde läse mit.
func TestTerminalStrangers(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	desk, _, work := d.consoleBrowser("", "owner")
	stranger := d.browser("")
	_, trap := stranger.shell("owner", 80, 24)
	guest, _, other := d.consoleBrowser("", "guest")
	for _, tc := range []struct {
		name string
		who  *browser
		want string
		list []string
	}{{"desk", desk, work.ID, []string{work.ID}}, {"stranger", stranger, trap.ID, nil}, {"guest", guest, other.ID, []string{other.ID}}} {
		if got := tc.who.shells(); !slices.Equal(got, tc.list) {
			t.Errorf("%s sees %v, want only %s", tc.name, got, tc.list)
		}
		tc.who.attach(tc.want, 80, 24, true).until("output", func() bool { return true })
		for _, id := range []string{work.ID, trap.ID, other.ID} {
			if id == tc.want {
				continue
			}
			tc.who.attach(id, 80, 24, false).closed(closeNoSession)
			tc.who.want(http.StatusNotFound, "DELETE", terminalIDPath+id, "{}")
		}
	}
	if len(d.term.running()) != 3 {
		t.Error("a foreign session ended")
	}
}

// Ein Fremder öffnet eine Passwortabfrage und schiebt jemandem sein Cookie unter, etwa über einen
// anderen Dienst auf demselben Rechner. Dessen Terminal darf nichts erfahren, womit es sich von
// selbst mit der fremden Abfrage verbindet, und die eigene Anmeldung nützt dem Fremden nichts.
func TestTerminalPlantedPrompt(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	stranger := d.browser("")
	_, trap := stranger.shell(testAccount, 80, 24)
	victim := d.browser("")
	victim.cookie = stranger.cookie
	got := victim.want(200, "GET", "/api/terminal/sessions", "")
	if strings.Contains(got, trap.ID) || !strings.Contains(got, `"sessions":[]`) || !strings.Contains(got, `"waiting":true`) {
		t.Fatal(got)
	}
	c, _ := victim.shell(testAccount, 80, 24)
	c.expect("password: ")
	c.send("right\n")
	c.expect("welcome")
	eventually(t, "the victim is signed in", func() bool { return victim.info().Authenticated })
	if len(victim.shells()) != 1 {
		t.Error("a proven session belongs in the list")
	}
	if info := stranger.info(); info.Authenticated || info.Pending {
		t.Errorf("the stranger shares the login: %+v", info)
	}
	stranger.want(http.StatusUnauthorized, "POST", "/api/chat/console", "{}")
}

// Auf einem Browser sind zwei Linux-Benutzer angemeldet. Meldet der eine sich dort von seinem
// Schreibtisch aus ab, hilft auch eine dort noch offene Passwortabfrage nicht wieder hinein.
func TestTerminalSharedBrowser(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	kiosk, _, _ := d.consoleBrowser("", "guest")
	c, _ := kiosk.shell("owner", 80, 24)
	c.send("right\n")
	eventually(t, "both are signed in", func() bool { return len(kiosk.info().Users) == 2 })
	d.forgive()
	prompt, open := kiosk.shell("owner", 80, 24)
	prompt.expect("password: ")
	desk, _, _ := d.consoleBrowser("", "owner")
	if !slices.Contains(desk.shells(), open.ID) {
		t.Fatal("started by a signed-in device, so the others may see it")
	}
	desk.want(http.StatusNoContent, "DELETE", devicePath+kiosk.id(), "{}")
	prompt.closed(closeRevoked)
	join := desk.attach(open.ID, 80, 24, false)
	join.expect("password: ")
	join.send("right\n")
	join.expect("welcome")
	join.until("login", func() bool { return slices.ContainsFunc(join.seen, func(s terminalState) bool { return s.Login }) })
	if got := kiosk.info().Users; !slices.Equal(got, []string{"guest"}) {
		t.Errorf("signed in again as %v", got)
	}
	if slices.Contains(kiosk.shells(), open.ID) {
		t.Error("the kiosk still sees the session")
	}
	kiosk.attach(open.ID, 80, 24, false).closed(closeNoSession)
}

// Jeder kann eine Passwortabfrage öffnen und ihre Größe beliebig oft ändern. Ein hängendes Gerät
// darf dabei keinen Speicher sammeln.
func TestTerminalFrozenQueue(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	stranger := d.browser("")
	one, info := stranger.shell("owner", 80, 24)
	one.expect("password: ")
	frozen := stranger.attach(info.ID, 80, 24, true)
	frozen.until("start", func() bool { return len(frozen.seen) > 0 })
	ps := d.term.running()[0]
	ps.mu.Lock()
	c := ps.clients[1]
	c.unacked = terminalQueueCap // es bestätigt nichts mehr
	c.pushLocked(terminalFrame{data: []byte("x")})
	ps.mu.Unlock()
	for i := range 3000 {
		one.ws.WriteJSON(map[string]any{"cols": 81 + i%2, "rows": 24, "claim": true})
	}
	one.ws.WriteJSON(map[string]any{"cols": 99, "rows": 24, "claim": true})
	one.size(99, 24, true)
	ps.mu.Lock()
	if len(c.queue) != 2 || !strings.Contains(string(c.queue[1].data), `"cols":99`) || c.waiting != c.queue[0].cost()+c.queue[1].cost() {
		t.Errorf("%d blocks with %d bytes are waiting", len(c.queue), c.waiting)
	}
	ps.mu.Unlock()
	// Einzelne Zeichen brauchen mehr Platz, als sie lang sind.
	var slow terminalClient
	for range terminalLagCap / 32 {
		slow.pushLocked(terminalFrame{data: []byte("x")})
	}
	if slow.waiting <= terminalLagCap {
		t.Errorf("only %d bytes counted", slow.waiting)
	}
	// Ein Ereignis geht dabei nie verloren.
	var c2 terminalClient
	for _, f := range []terminalFrame{{text: true, event: true}, {text: true}, {text: true}, {text: true, event: true}, {text: true}} {
		c2.pushLocked(f)
	}
	if len(c2.queue) != 3 || !c2.queue[0].event || !c2.queue[1].event {
		t.Errorf("%+v", c2.queue)
	}
}

// Zwei Geräte an derselben Sitzung: gleiche Ausgabe, beide tippen, das zuletzt benutzte
// bestimmt die Größe.
func TestTerminalShared(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	desk, one, info := d.consoleBrowser("", "owner")
	phone, two, own := d.consoleBrowser("", "owner")
	if got := phone.shells(); len(got) != 2 || !slices.Contains(got, info.ID) {
		t.Fatal("phone does not see the session of the desk: ", got)
	}
	one.send("first\n")
	one.expect("got first")
	one.size(80, 24, true)

	join := phone.attach(info.ID, 40, 20, false)
	join.until("start", func() bool { return len(join.seen) > 0 })
	if first := join.seen[0]; !first.Attached || first.terminalSize != (terminalSize{80, 24}) {
		t.Fatalf("old output needs its old size, got %+v", first)
	}
	join.expect("got first")
	join.size(40, 20, true)
	one.size(40, 20, false)

	// Beide sehen jede Ausgabe in derselben Reihenfolge, und keine Zeile geht verloren.
	for i := range 20 {
		for _, c := range []*shellConn{one, join} {
			c.send(fmt.Sprintf("line %d\n", i))
			one.expect(fmt.Sprintf("got line %d\r\n", i))
			join.expect(fmt.Sprintf("got line %d\r\n", i))
			one.out, join.out = "", ""
		}
	}
	one.send("mine\n")
	join.size(80, 24, false)

	// Ein Fenster in neuer Größe zählt erst, wenn es führt. Anklicken genügt.
	join.ws.WriteJSON(map[string]any{"cols": 44, "rows": 22})
	join.ws.WriteJSON(map[string]any{"cols": 45, "rows": 23, "claim": true})
	join.size(45, 23, true)
	one.size(45, 23, false)
	for _, s := range one.seen {
		if s.Cols == 44 {
			t.Error("a passive window changed the size")
		}
	}
	// Ein zweiter Tab, der sich im Hintergrund neu verbindet, übernimmt nicht.
	tab := desk.attach(info.ID, 100, 30, true)
	tab.size(45, 23, false)
	// Geht das führende Gerät, folgt das zuletzt benutzte.
	join.ws.Close()
	one.size(80, 24, true)
	tab.size(80, 24, false)

	// Abmelden betrifft nur das eigene Gerät.
	desk.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	one.closed(closeRevoked)
	tab.closed(closeRevoked)
	if got := phone.shells(); len(got) != 2 {
		t.Fatal("logout of one device ended a shared session: ", got)
	}
	join = phone.attach(info.ID, 40, 20, false)
	join.expect("got mine")
	join.send("still here\n")
	join.expect("got still here")
	two.send("me too\n")
	two.expect("got me too")
	phone.want(http.StatusNoContent, "DELETE", terminalIDPath+own.ID, "{}")
	two.closed(websocket.CloseNormalClosure)
	// Mit dem letzten Gerät endet auch die Sitzung.
	phone.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	join.closed(closeRevoked)
	eventually(t, "end of all sessions", func() bool { return len(d.term.running()) == 0 })
}

// Ein Gerät, das nichts mehr abnimmt, hält die anderen nicht auf.
func TestTerminalSlowDevice(t *testing.T) {
	d := newDashTest(t, t.TempDir(), false)
	desk, one, info := d.consoleBrowser("", "owner")
	frozen := desk.attach(info.ID, 80, 24, true)
	frozen.until("start", func() bool { return len(frozen.seen) > 0 })
	one.send("flood 6000\n") // mehr als terminalLagCap
	one.expect("flooded")
	ps := d.term.running()[0]
	eventually(t, "the frozen device is cut off", func() bool { return ps.info("").Clients == 1 })
	again := desk.attach(info.ID, 80, 24, true)
	again.expect("flooded")
}

// Abmelden und Verbinden gleichzeitig: Keine Verbindung überlebt ihre Anmeldung.
func TestRevokeWhileConnecting(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	keep := d.chatBrowser("")
	_, info := keep.shell(testAccount, 80, 24)
	hello := fmt.Sprintf(`{"attach":%q,"cols":80,"rows":24}`, info.ID)
	for range 25 {
		d.forgive()
		var invite struct{ Code string }
		json.Unmarshal([]byte(keep.want(200, "POST", "/api/devices/code", "{}")), &invite)
		b := d.browser("")
		b.want(200, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, invite.Code))
		id := b.id()
		var wait sync.WaitGroup
		for _, path := range []string{"/api/chat", "/api/chat", "/api/terminal", "/api/terminal"} {
			wait.Go(func() {
				ws, _, err := b.dial(path)
				if err != nil {
					return
				}
				defer ws.Close()
				if path == "/api/terminal" {
					ws.WriteMessage(websocket.TextMessage, []byte(hello))
				}
				for {
					if _, _, err := ws.ReadMessage(); err != nil {
						return
					}
				}
			})
		}
		wait.Go(func() {
			other := *keep
			if status, _, err := other.try("DELETE", devicePath+id, "{}"); err != nil || status != http.StatusNoContent {
				t.Error("dismiss: ", status, err)
			}
		})
		wait.Wait()
		if _, _, ok := d.auth.get(id); ok {
			t.Fatal("device still signed in")
		}
	}
	d.chat.mu.Lock()
	for c := range d.chat.conns {
		if c.ctx.Err() == nil {
			t.Error("chat connection outlived its login")
		}
	}
	d.chat.mu.Unlock()
	if ps := d.term.running(); len(ps) != 1 || ps[0].info("").Clients != 1 {
		t.Error("terminal connection outlived its login, or the session of the other device ended")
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
	cmd.Stdin = strings.NewReader(`
const assert = require('assert');
const paste = {}, t = key => key;
const durationDialog = { open: false, close() {}, querySelector: () => ({}), addEventListener() {} };
function setSessionInfo() {}
const data = { mem: { used: 50 * 1024 ** 3 }, uptime: 86400, load: [1, 2, 3] };
` + terminalDemo + `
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
