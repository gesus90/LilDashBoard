package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// browser ist ein Gerät mit eigenem Cookie, wie ein getrenntes Browserprofil.
type browser struct {
	t      *testing.T
	base   string
	agent  string
	cookie *http.Cookie
}

func (b *browser) do(method, path, body string) (status int, answer string) {
	b.t.Helper()
	status, answer, err := b.try(method, path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	return status, answer
}

// try darf auch in anderen Goroutinen laufen.
func (b *browser) try(method, path, body string) (status int, answer string, err error) {
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", b.base)
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", b.agent)
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			if b.cookie = c; c.MaxAge < 0 {
				b.cookie = nil
			}
		}
	}
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), err
}

func (b *browser) want(status int, method, path, body string) string {
	b.t.Helper()
	got, answer := b.do(method, path, body)
	if got != status {
		b.t.Fatalf("%s %s: %d %s, want %d", method, path, got, answer, status)
	}
	return answer
}

func (b *browser) info() (info sessionInfo) {
	b.t.Helper()
	json.Unmarshal([]byte(b.want(200, "GET", "/api/session", "")), &info)
	return info
}

func (b *browser) id() string { return b.device().ID }

func (b *browser) device() deviceInfo {
	b.t.Helper()
	for _, d := range b.devices() {
		if d.Current {
			return d
		}
	}
	b.t.Fatal("own device missing from the list")
	return deviceInfo{}
}

func (b *browser) devices() []deviceInfo {
	b.t.Helper()
	var list struct{ Devices []deviceInfo }
	json.Unmarshal([]byte(b.want(200, "GET", "/api/devices", "")), &list)
	return list.Devices
}

func (b *browser) dial(path string) (*websocket.Conn, int, error) {
	hdr := http.Header{"Origin": {b.base}}
	if b.cookie != nil {
		hdr.Set("Cookie", b.cookie.Name+"="+b.cookie.Value)
	}
	ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(b.base, "http")+path, hdr)
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	if err == nil {
		b.t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	}
	return ws, status, err
}

// shell startet eine SSH-Sitzung und verbindet sich damit.
func (b *browser) shell(user string, cols, rows uint16) (*shellConn, terminalSessionInfo) {
	b.t.Helper()
	var info terminalSessionInfo
	json.Unmarshal([]byte(b.want(201, "POST", "/api/terminal/sessions", fmt.Sprintf(`{"user":%q,"cols":%d,"rows":%d}`, user, cols, rows))), &info)
	return b.attach(info.ID, cols, rows, false), info
}

func (b *browser) shells() (ids []string) {
	b.t.Helper()
	var list struct{ Sessions []terminalSessionInfo }
	json.Unmarshal([]byte(b.want(200, "GET", "/api/terminal/sessions", "")), &list)
	for _, s := range list.Sessions {
		ids = append(ids, s.ID)
	}
	return ids
}

func (b *browser) attach(id string, cols, rows uint16, watch bool) *shellConn {
	b.t.Helper()
	ws, status, err := b.dial("/api/terminal")
	if err != nil {
		b.t.Fatal(status, err)
	}
	ws.WriteJSON(map[string]any{"attach": id, "cols": cols, "rows": rows, "watch": watch})
	return &shellConn{t: b.t, ws: ws}
}

// shellConn ist ein verbundenes Terminal. Es bestätigt Ausgabe wie die Seite.
type shellConn struct {
	t     *testing.T
	ws    *websocket.Conn
	out   string
	state terminalState
	seen  []terminalState
}

func (c *shellConn) next() error {
	kind, data, err := c.ws.ReadMessage()
	if err != nil {
		return err
	}
	if kind == websocket.TextMessage {
		c.state = terminalState{}
		if err := json.Unmarshal(data, &c.state); err != nil {
			return err
		}
		c.seen = append(c.seen, c.state)
		return nil
	}
	c.out += string(data)
	return c.ws.WriteMessage(websocket.TextMessage, []byte("ack"))
}

func (c *shellConn) until(what string, done func() bool) {
	c.t.Helper()
	for !done() {
		if err := c.next(); err != nil {
			c.t.Fatalf("waiting for %s: %v after %q, state %+v", what, err, c.out, c.state)
		}
	}
}

func (c *shellConn) expect(text string) {
	c.t.Helper()
	c.until(text, func() bool { return strings.Contains(c.out, text) })
}

func (c *shellConn) size(cols, rows uint16, lead bool) {
	c.t.Helper()
	c.until(fmt.Sprintf("%dx%d lead=%t", cols, rows, lead), func() bool {
		return c.state.terminalSize == terminalSize{cols, rows} && c.state.Lead == lead && !c.state.Attached
	})
}

func (c *shellConn) send(text string) {
	c.t.Helper()
	if err := c.ws.WriteMessage(websocket.BinaryMessage, []byte(text)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *shellConn) closed(code int) {
	c.t.Helper()
	for {
		if err := c.next(); err != nil {
			if !websocket.IsCloseError(err, code) {
				c.t.Fatalf("expected close code %d, got %v", code, err)
			}
			return
		}
	}
}

// Nachgestelltes ssh: fragt nach einem Passwort und startet erst nach dem richtigen den
// LocalCommand als Kindprozess. Danach spiegelt es jede Zeile.
func TestSSHProcess(t *testing.T) {
	if at := slices.Index(os.Args, "--"); at < 0 || len(os.Args) < at+3 || os.Args[at+1] != "ssh" {
		return
	}
	in := bufio.NewReader(os.Stdin)
	fmt.Print("password: ")
	line, _ := in.ReadString('\n')
	if strings.TrimSpace(line) != "right" {
		fmt.Println("Permission denied")
		os.Exit(255)
	}
	exec.Command("/bin/sleep", "5").Run()
	fmt.Println("welcome")
	for {
		line, err := in.ReadString('\n')
		if err != nil || strings.TrimSpace(line) == "exit" {
			os.Exit(0)
		}
		if n := 0; strings.HasPrefix(line, "flood") {
			fmt.Sscanf(line, "flood %d", &n)
			block := bytes.Repeat([]byte("x"), 1<<10)
			for range n {
				os.Stdout.Write(block)
			}
			fmt.Println("flooded")
			continue
		}
		fmt.Printf("got %s\n", strings.TrimSpace(line))
	}
}

// dashTest ist ein Dashboard mit LilChat und Terminal, ohne echte CLIs und ohne echtes SSH.
type dashTest struct {
	t      *testing.T
	home   string
	auth   *authStore
	audit  *auditLog
	chat   *chatServer // nil ohne -chat
	term   *terminalServer
	server *httptest.Server
}

const testAccount = "owner"

func newDashTest(t *testing.T, home string, withChat bool) *dashTest {
	t.Helper()
	d := &dashTest{t: t, home: home}
	var err error
	if d.audit, err = openAudit(home); err != nil {
		t.Fatal(err)
	}
	settings := newSettingsStore(home, d.audit)
	if d.auth, err = openAuthWithStores(home, withChat, true, settings, d.audit); err != nil {
		t.Fatal(err)
	}
	d.auth.account = testAccount
	if withChat {
		t.Setenv("PATH", home) // kein Agent installiert
		if d.chat, err = newChat("", home, "off", "off", "off", "off", "off", d.auth); err != nil {
			t.Fatal(err)
		}
		d.chat.linger = [2]time.Duration{}
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d.term = &terminalServer{auth: d.auth, watch: 5 * time.Millisecond, command: func(user string) *exec.Cmd {
		return exec.Command(binary, "-test.run=^TestSSHProcess$", "--", "ssh", user)
	}}
	d.auth.addRevokeHook(d.term.recheck)
	d.server = httptest.NewServer(newHandler(&collector{}, settings, nil, d.term, d.chat, ""))
	t.Cleanup(d.close)
	return d
}

func (d *dashTest) close() {
	if d.server == nil {
		return
	}
	d.term.close()
	if d.chat != nil {
		d.chat.close()
	}
	d.server.Close()
	d.auth.close()
	d.audit.close()
	d.server = nil
}

func (d *dashTest) browser(agent string) *browser {
	return &browser{t: d.t, base: d.server.URL, agent: agent}
}

func (d *dashTest) code() string {
	d.t.Helper()
	file := filepath.Join(d.home, ".local/share/lildashboard/chat/login")
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if code := readString(file); code != "" {
			return code
		}
	}
	d.t.Fatal("no login code")
	return ""
}

func (d *dashTest) chatBrowser(agent string) *browser {
	d.t.Helper()
	d.forgive()
	b := d.browser(agent)
	b.want(200, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, d.code()))
	return b
}

// consoleBrowser meldet sich mit dem SSH-Passwort an.
func (d *dashTest) consoleBrowser(agent, user string) (*browser, *shellConn, terminalSessionInfo) {
	d.t.Helper()
	d.forgive()
	b := d.browser(agent)
	c, info := b.shell(user, 80, 24)
	c.expect("password: ")
	c.send("right\n")
	c.expect("welcome")
	c.until("login", func() bool { return slices.ContainsFunc(c.seen, func(s terminalState) bool { return s.Login }) })
	return b, c, info
}

// forgive hebt die Grenzen je Adresse auf. Im Test kommen alle Geräte von derselben.
func (d *dashTest) forgive() {
	gates := []*terminalServer{d.term}
	if d.chat != nil {
		gates = append(gates, &d.chat.gate)
	}
	for _, s := range gates {
		s.mu.Lock()
		s.attempts = nil
		for _, ps := range s.sessions {
			ps.peerIP = netip.Addr{}
		}
		s.mu.Unlock()
	}
}

// eventually wartet auf etwas, das gleich nebenher passiert.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

// testClock verstellt die Uhr der Anmeldungen.
type testClock struct{ offset atomic.Int64 }

func newTestClock(a *authStore) *testClock {
	c := &testClock{}
	a.mu.Lock()
	a.now = func() time.Time { return time.Now().Add(time.Duration(c.offset.Load())) }
	a.mu.Unlock()
	return c
}

func (c *testClock) Add(d time.Duration) { c.offset.Add(int64(d)) }

func wantClose(t *testing.T, err error, code int) {
	t.Helper()
	if !websocket.IsCloseError(err, code) {
		t.Fatalf("expected close code %d, got %v", code, err)
	}
}
