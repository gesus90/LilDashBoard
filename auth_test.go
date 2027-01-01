package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAuthTokenHashingAndPerms(t *testing.T) {
	home := t.TempDir()
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()

	req := terminalRequest("/api/chat/login")
	w := httptest.NewRecorder()
	rec, days, _, err := auth.issueChat(w, req)
	if err != nil {
		t.Fatal(err)
	}
	if days != defaultSessionDays {
		t.Fatalf("default days = %d, want %d", days, defaultSessionDays)
	}
	resp := w.Result()
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			ck = c
		}
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api" || ck.MaxAge != 5*86400 {
		t.Fatalf("unexpected cookie: %+v", ck)
	}
	if ck.Secure {
		t.Fatal("Secure must be false over HTTP")
	}
	if len(ck.Value) != sessionTokenLen {
		t.Fatalf("token len = %d, want %d", len(ck.Value), sessionTokenLen)
	}
	fi, err := os.Stat(auth.path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("session file must be 0600, err=%v mode=%v", err, fi.Mode().Perm())
	}
	raw, err := os.ReadFile(auth.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), ck.Value) {
		t.Fatal("raw token found in session file!")
	}
	if !strings.Contains(string(raw), rec.Hash) {
		t.Fatal("token hash missing from session file")
	}
	// Wrong permissions on session file must fail closed on startup.
	if err := os.Chmod(auth.path, 0644); err != nil {
		t.Fatal(err)
	}
	auth.close()
	if _, err := openAuth(home, true, true); err == nil {
		t.Fatal("accepted world-readable session file")
	}
}

func TestAuthSecureCookieNoDowngrade(t *testing.T) {
	auth, err := openAuth(t.TempDir(), true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	tlsReq := terminalRequest("/api/chat/login")
	tlsReq.TLS = &tls.ConnectionState{}
	w := httptest.NewRecorder()
	if _, _, _, err := auth.issueChat(w, tlsReq); err != nil {
		t.Fatal(err)
	}
	ck := w.Result().Cookies()[0]
	if !ck.Secure {
		t.Fatal("Secure must be true over HTTPS")
	}
	// Presenting a TLS-issued cookie over plain HTTP must be rejected.
	httpReq := terminalRequest("/api/session")
	httpReq.AddCookie(ck)
	if _, _, _, _, ok := auth.lookup(httpReq); ok {
		t.Fatal("accepted HTTPS session cookie over HTTP")
	}
	// Presenting it over HTTPS succeeds.
	tlsCheck := terminalRequest("/api/session")
	tlsCheck.TLS = &tls.ConnectionState{}
	tlsCheck.AddCookie(ck)
	if _, _, _, _, ok := auth.lookup(tlsCheck); !ok {
		t.Fatal("rejected valid HTTPS session cookie over HTTPS")
	}
}

func TestAuthExpirySlidingZeroAndShorten(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	auth.now = func() time.Time { return now }
	var revoked []string
	var revokedCode int
	auth.addRevokeHook(func(hashes []string, code int) {
		revoked = append(revoked, hashes...)
		revokedCode = code
	})
	defer auth.close()

	w := httptest.NewRecorder()
	rec, days, _, err := auth.issueChat(w, terminalRequest("/api/chat/login"))
	if err != nil || days != 5 {
		t.Fatal("issueChat failed")
	}
	ck := w.Result().Cookies()[0]

	// Slide at day 4: expires at day 9 (not day 5).
	now = now.Add(4 * 24 * time.Hour)
	if _, _, ok := auth.touch(rec.Hash, now); !ok {
		t.Fatal("touch at day 4 failed")
	}
	now = now.Add(4 * 24 * time.Hour) // day 8
	check := terminalRequest("/api/session")
	check.AddCookie(ck)
	if _, _, _, _, ok := auth.lookup(check); !ok {
		t.Fatal("sliding expiration failed at day 8")
	}

	// Set duration to 0 (unlimited): never expires even after 10 years.
	if err := auth.setDays(0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * 365 * 24 * time.Hour)
	if _, _, _, _, ok := auth.lookup(check); !ok {
		t.Fatal("unlimited session expired")
	}
	if _, curDays, ok := auth.get(rec.Hash); !ok || curDays != 0 {
		t.Fatal("expected days=0")
	}
	if got := rec.cookieMaxAge(0, now); got != unlimitedCookieMaxAge {
		t.Fatalf("unlimited cookie max-age = %d", got)
	}

	// Shortening from 0 to 1 day expires existing session immediately because LastUsed was >1 day ago.
	if err := auth.setDays(1); err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != rec.Hash || revokedCode != 4001 {
		t.Fatalf("shortening did not immediately revoke session: %v code=%d", revoked, revokedCode)
	}
	if _, _, _, _, ok := auth.lookup(check); ok {
		t.Fatal("expired session still accepted")
	}

	// Invalid duration values are rejected.
	for _, bad := range []int{-1, 366, 9999} {
		if err := auth.setDays(bad); err == nil {
			t.Errorf("accepted invalid days=%d", bad)
		}
	}
	// Boundary values 0, 1, 365 succeed.
	for _, good := range []int{0, 1, 365} {
		if err := auth.setDays(good); err != nil {
			t.Errorf("rejected valid days=%d: %v", good, err)
		}
	}
}

func TestAuthRestartPersistence(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth1, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	auth1.now = func() time.Time { return now }
	if err := auth1.setDays(30); err != nil {
		t.Fatal(err)
	}
	wChat := httptest.NewRecorder()
	chatRec, _, _, err := auth1.issueChat(wChat, terminalRequest("/api/chat/login"))
	if err != nil {
		t.Fatal(err)
	}
	chatCookie := wChat.Result().Cookies()[0]

	wTerm := httptest.NewRecorder()
	termRec, _, _, err := auth1.issueOrReuseTerminal(wTerm, terminalRequest("/api/terminal/sessions"))
	if err != nil {
		t.Fatal(err)
	}
	termCookie := wTerm.Result().Cookies()[0]

	// Touch chat session right before restart (buffered in memory, flushed by close).
	now = now.Add(2 * time.Second)
	auth1.touch(chatRec.Hash, now)
	auth1.close()

	// Simulated service restart.
	auth2, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	auth2.now = func() time.Time { return now.Add(10 * 24 * time.Hour) }
	defer auth2.close()
	if auth2.daysValue() != 30 {
		t.Fatalf("days lost on restart: %d", auth2.daysValue())
	}
	reqChat := terminalRequest("/api/session")
	reqChat.AddCookie(chatCookie)
	if _, got, days, _, ok := auth2.lookup(reqChat); !ok || got.Hash != chatRec.Hash || days != 30 || !got.LastUsed.Equal(now) {
		t.Fatalf("chat session lost or lastUsed not flushed on restart: ok=%v got=%+v", ok, got)
	}
	// Terminal-only session must be pruned on service restart because SSH died.
	reqTerm := terminalRequest("/api/session")
	reqTerm.AddCookie(termCookie)
	if _, _, _, _, ok := auth2.lookup(reqTerm); ok {
		t.Fatalf("terminal-only session %s survived service restart", termRec.Hash)
	}
}

func TestDecodeDaysValidation(t *testing.T) {
	for _, valid := range []struct {
		body string
		want int
	}{
		{`{"days":0}`, 0}, {`{"days":1}`, 1}, {`{"days":5}`, 5}, {`{"days":365}`, 365},
		{` { "days" : 30 } `, 30},
	} {
		if got, ok := decodeDays([]byte(valid.body)); !ok || got != valid.want {
			t.Errorf("%q -> got (%d, %v), want (%d, true)", valid.body, got, ok, valid.want)
		}
	}
	for _, bad := range []string{
		`{}`, `{"days":-1}`, `{"days":366}`, `{"days":5.0}`, `{"days":5.5}`, `{"days":1e1}`,
		`{"days":05}`, `{"days":"5"}`, `{"days":null}`, `{"days":true}`, `{"days":5,"extra":1}`,
		`{"days":5,"days":1}`, `{"Days":5}`, `{"days":5} {}`, `[]`, ``,
	} {
		if _, ok := decodeDays([]byte(bad)); ok {
			t.Errorf("accepted invalid body %q", bad)
		}
	}
}

func TestAuthAndTerminalHTTPGuards(t *testing.T) {
	home := t.TempDir()
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	chat, err := newChat("", home, "off", "off", "off", "off", "off", auth)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()
	term := &terminalServer{auth: auth, command: func(string) *exec.Cmd {
		return exec.Command("/bin/sh", "-c", "exec cat")
	}}
	auth.addRevokeHook(term.revokeSessions)
	chat.migrateSSH = term.migrateOwner
	h := newHandler(&collector{}, &firmwareService{}, nil, term, chat)
	srv := httptest.NewServer(h)
	defer srv.Close()

	// Origin / proxy / query guards on all new routes.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/session"},
		{http.MethodPut, "/api/session/duration"},
		{http.MethodPost, "/api/logout"},
		{http.MethodPost, "/api/chat/login"},
		{http.MethodGet, "/api/terminal/sessions"},
		{http.MethodPost, "/api/terminal/sessions"},
		{http.MethodDelete, "/api/terminal/sessions/0123456789abcdef0123456789abcdef"},
	} {
		for _, mutate := range []func(*http.Request){
			func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
			func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") },
			func(r *http.Request) { r.RemoteAddr = "203.0.113.5:1234" },
			func(r *http.Request) { r.URL.RawQuery = "x=1" },
		} {
			r := terminalRequest(tc.path)
			r.Method = tc.method
			mutate(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s %s: expected 403, got %d", tc.method, tc.path, w.Code)
			}
		}
	}

	// Start a terminal session WITHOUT LilChat login (Terminal-only token).
	termInfo, termCookie := startTerminalTest(t, srv.URL, "user-a", 80, 24, nil)

	// Terminal-only token MUST NOT access LilChat WS or change shared duration when -chat is enabled.
	if _, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/chat", http.Header{"Origin": {srv.URL}, "Cookie": {termCookie.Name + "=" + termCookie.Value}}); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("terminal-only cookie accessed LilChat!")
	}
	durReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/session/duration", strings.NewReader(`{"days":0}`))
	durReq.Header.Set("Origin", srv.URL)
	durReq.Header.Set("Content-Type", "application/json")
	durReq.AddCookie(termCookie)
	durResp, _ := http.DefaultClient.Do(durReq)
	durResp.Body.Close()
	if durResp.StatusCode != http.StatusForbidden {
		t.Fatalf("terminal-only cookie changed chat duration: %d", durResp.StatusCode)
	}

	// Another client CANNOT see or delete termInfo!
	_, otherCookie := startTerminalTest(t, srv.URL, "user-b", 80, 24, nil)
	delOther, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/terminal/sessions/"+termInfo.ID, strings.NewReader("{}"))
	delOther.Header.Set("Origin", srv.URL)
	delOther.Header.Set("Content-Type", "application/json")
	delOther.AddCookie(otherCookie)
	delResp, _ := http.DefaultClient.Do(delOther)
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNotFound {
		t.Fatalf("other session deleted victim SSH: %d", delResp.StatusCode)
	}

	// Logging into LilChat with the Terminal-only cookie rotates the token AND migrates the SSH session!
	code := readString(filepath.Join(chat.dir.Name(), "login"))
	loginReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/chat/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	loginReq.Header.Set("Origin", srv.URL)
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.AddCookie(termCookie)
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("chat upgrade login failed: %d", loginResp.StatusCode)
	}
	var chatCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == sessionCookieName {
			chatCookie = c
		}
	}
	if chatCookie == nil || chatCookie.Value == termCookie.Value {
		t.Fatal("chat login did not rotate session token")
	}
	// Old terminal cookie must no longer work.
	listOld, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/terminal/sessions", nil)
	listOld.AddCookie(termCookie)
	oldResp, _ := http.DefaultClient.Do(listOld)
	oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old rotated cookie still accepted: %d", oldResp.StatusCode)
	}
	// New chat cookie sees migrated SSH session and can edit duration.
	listNew, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/terminal/sessions", nil)
	listNew.AddCookie(chatCookie)
	newResp, _ := http.DefaultClient.Do(listNew)
	var listed struct {
		Sessions []terminalSessionInfo `json:"sessions"`
	}
	json.NewDecoder(newResp.Body).Decode(&listed)
	newResp.Body.Close()
	if len(listed.Sessions) != 1 || listed.Sessions[0].ID != termInfo.ID {
		t.Fatalf("SSH session not migrated after chat login: %+v", listed.Sessions)
	}
	// Edit duration to 365 days via new chat cookie.
	durReq2, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/session/duration", strings.NewReader(`{"days":365}`))
	durReq2.Header.Set("Origin", srv.URL)
	durReq2.Header.Set("Content-Type", "application/json")
	durReq2.AddCookie(chatCookie)
	durResp2, _ := http.DefaultClient.Do(durReq2)
	durResp2.Body.Close()
	if durResp2.StatusCode != http.StatusOK || auth.daysValue() != 365 {
		t.Fatalf("chat cookie could not update duration: %d", durResp2.StatusCode)
	}
	// Logout revokes cookie AND kills the owned SSH session!
	logoutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/logout", strings.NewReader("{}"))
	logoutReq.Header.Set("Origin", srv.URL)
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.AddCookie(chatCookie)
	logoutResp, _ := http.DefaultClient.Do(logoutReq)
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status %d", logoutResp.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for term.countByOwner(hashSessionToken(chatCookie.Value)) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if term.countByOwner(hashSessionToken(chatCookie.Value)) != 0 {
		t.Fatal("logout did not terminate owned SSH session")
	}
	// Revoked cookie fails on /api/session (authenticated=false) and /api/terminal/sessions (401).
	sessCheck, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/session", nil)
	sessCheck.AddCookie(chatCookie)
	scResp, _ := http.DefaultClient.Do(sessCheck)
	var sc sessionInfo
	json.NewDecoder(scResp.Body).Decode(&sc)
	scResp.Body.Close()
	if sc.Authenticated {
		t.Fatal("revoked cookie still authenticated")
	}
	// Second logout of otherCookie cleans up user-b's SSH session.
	logout2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/logout", strings.NewReader("{}"))
	logout2.Header.Set("Origin", srv.URL)
	logout2.Header.Set("Content-Type", "application/json")
	logout2.AddCookie(otherCookie)
	r2, _ := http.DefaultClient.Do(logout2)
	r2.Body.Close()
}

func TestRingBufferWrapAndUTF8(t *testing.T) {
	rb := newRingBuffer(8)
	rb.write([]byte("abcd"))
	if string(rb.bytes()) != "abcd" {
		t.Fatalf("got %q", rb.bytes())
	}
	rb.write([]byte("efgh"))
	if string(rb.bytes()) != "abcdefgh" {
		t.Fatalf("got %q", rb.bytes())
	}
	rb.write([]byte("ij"))
	if string(rb.bytes()) != "cdefghij" {
		t.Fatalf("got %q", rb.bytes())
	}
	// Overwrite with UTF-8 sequence split mid-character ("ü" = C3 BC).
	rb2 := newRingBuffer(5)
	rb2.write([]byte("abü")) // 4 bytes
	rb2.write([]byte("xy"))  // wraps over "a", wait -> buffer holds "büxy" (5 bytes: b C3 BC x y)
	if string(rb2.bytes()) != "büxy" {
		t.Fatalf("got %q", rb2.bytes())
	}
	rb2.write([]byte("z")) // drops 'b' -> starts at C3 BC x y z
	rb2.write([]byte("!")) // drops C3 -> starts at BC (continuation byte), must skip BC -> "xyz!"
	if !bytes.Equal(rb2.bytes(), []byte("xyz!")) {
		t.Fatalf("expected UTF-8 continuation skipped to xyz!, got %q", rb2.bytes())
	}
}

func TestChatSupersedeDurationAndRevoke(t *testing.T) {
	home := t.TempDir()
	var clock atomic.Int64
	clock.Store(time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	auth.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	defer auth.close()

	chat, err := newChat("", home, "off", "off", "off", "off", "off", auth)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()

	// Disable PATH so OpenCode/Codex/Claude aren't started during socket lifecycle test.
	t.Setenv("PATH", home)

	term := &terminalServer{auth: auth, command: func(string) *exec.Cmd {
		return exec.Command("/bin/sh", "-c", "exec cat")
	}}
	auth.addRevokeHook(term.revokeSessions)
	chat.migrateSSH = term.migrateOwner
	srv := httptest.NewServer(newHandler(&collector{}, &firmwareService{}, nil, term, chat))
	defer srv.Close()
	defer term.close()

	code := readString(filepath.Join(chat.dir.Name(), "login"))
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/chat/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var ck *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			ck = c
		}
	}
	if ck == nil {
		t.Fatal("missing cookie")
	}

	// Open first chat WS and start a detached SSH session with the same cookie.
	sshInfo, _ := startTerminalTest(t, srv.URL, "user-1", 80, 24, ck)
	dialChat := func(cookie *http.Cookie) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/chat", http.Header{"Origin": {srv.URL}, "Cookie": {cookie.Name + "=" + cookie.Value}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		return ws
	}
	readKinds := func(ws *websocket.Conn, want ...string) {
		t.Helper()
		for _, k := range want {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				t.Fatalf("read %s: %v", k, err)
			}
			var m struct{ Type string }
			if json.Unmarshal(raw, &m) != nil || m.Type != k {
				t.Fatalf("got %s, want %s", raw, k)
			}
		}
	}
	ws1 := dialChat(ck)
	readKinds(ws1, "ready", "sessions", "session")

	// Second tab with the same cookie supersedes ws1 (4004) without logging out.
	ws2 := dialChat(ck)
	if _, _, err := ws1.ReadMessage(); !websocket.IsCloseError(err, 4004) {
		t.Fatalf("expected ws1 superseded with 4004, got %v", err)
	}
	readKinds(ws2, "ready", "sessions", "session")

	// Changing duration to 0 pushes live "session" update to ws2.
	putDur := func(days int) *http.Response {
		t.Helper()
		r, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/session/duration", strings.NewReader(fmt.Sprintf(`{"days":%d}`, days)))
		r.Header.Set("Origin", srv.URL)
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(ck)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	r0 := putDur(0)
	r0.Body.Close()
	if r0.StatusCode != http.StatusOK {
		t.Fatalf("put days=0: %d", r0.StatusCode)
	}
	_, raw, err := ws2.ReadMessage()
	if err != nil || !strings.Contains(string(raw), `"type":"session"`) || !strings.Contains(string(raw), `"days":0`) {
		t.Fatalf("expected live session update days=0, got %q err=%v", raw, err)
	}

	// Advance clock 2 days (still alive under days=0), then shorten to 1 day:
	// BOTH ws2 (4001) AND the detached SSH session must terminate immediately!
	clock.Add(int64(2 * 24 * time.Hour))
	r1 := putDur(1)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("put days=1: %d", r1.StatusCode)
	}
	if _, _, err := ws2.ReadMessage(); !websocket.IsCloseError(err, 4001) {
		t.Fatalf("expected ws2 closed with 4001 after shorten, got %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for term.countByOwner(hashSessionToken(ck.Value)) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if term.countByOwner(hashSessionToken(ck.Value)) != 0 {
		t.Fatalf("detached SSH session %s survived expiry after shorten", sshInfo.ID)
	}

	// Original one-time code stays unusable.
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/chat/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	badReq.Header.Set("Origin", srv.URL)
	badReq.Header.Set("Content-Type", "application/json")
	badRes, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatal(err)
	}
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused one-time code returned %d", badRes.StatusCode)
	}
}
