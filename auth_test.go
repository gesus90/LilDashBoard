package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// enrolled meldet ein neues Gerät ohne HTTP-Server an.
func enrolled(t *testing.T, auth *authStore, chat bool, user string) (sessionRecord, *http.Cookie) {
	t.Helper()
	w := httptest.NewRecorder()
	rec, _, err := auth.enroll(w, terminalRequest("/api/chat/login"), chat, false)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		if _, err := auth.prove(rec.ID, user, false); err != nil {
			t.Fatal(err)
		}
		rec, _, _ = auth.get(rec.ID)
	}
	return rec, w.Result().Cookies()[0]
}

func signedInWith(auth *authStore, ck *http.Cookie) (sessionRecord, bool) {
	r := terminalRequest("/api/session")
	r.AddCookie(ck)
	_, rec, _, ok := auth.lookup(r)
	return rec, ok && rec.signedIn()
}

func TestAuthTokenHashingAndPerms(t *testing.T) {
	home := t.TempDir()
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()

	rec, ck := enrolled(t, auth, true, "")
	if auth.daysValue() != defaultSessionDays {
		t.Fatalf("default days = %d, want %d", auth.daysValue(), defaultSessionDays)
	}
	if ck.Name != sessionCookieName || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api" || ck.MaxAge != 5*86400 {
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
	if _, _, err := auth.enroll(w, tlsReq, true, false); err != nil {
		t.Fatal(err)
	}
	ck := w.Result().Cookies()[0]
	if !ck.Secure {
		t.Fatal("Secure must be true over HTTPS")
	}
	// Presenting a TLS-issued cookie over plain HTTP must be rejected.
	if _, ok := signedInWith(auth, ck); ok {
		t.Fatal("accepted HTTPS session cookie over HTTP")
	}
	// Presenting it over HTTPS succeeds.
	tlsCheck := terminalRequest("/api/session")
	tlsCheck.TLS = &tls.ConnectionState{}
	tlsCheck.AddCookie(ck)
	if _, _, _, ok := auth.lookup(tlsCheck); !ok {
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
	auth.addRevokeHook(func(ids []string, code int) {
		revoked = append(revoked, ids...)
		revokedCode = code
	})
	defer auth.close()

	rec, ck := enrolled(t, auth, true, "")

	// Slide at day 4: expires at day 9 (not day 5).
	now = now.Add(4 * 24 * time.Hour)
	if _, _, ok := auth.touch(rec.ID, now); !ok {
		t.Fatal("touch at day 4 failed")
	}
	now = now.Add(4 * 24 * time.Hour) // day 8
	if _, ok := signedInWith(auth, ck); !ok {
		t.Fatal("sliding expiration failed at day 8")
	}

	// Set duration to 0 (unlimited): never expires even after 10 years.
	if err := auth.setDays(0); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * 365 * 24 * time.Hour)
	if _, ok := signedInWith(auth, ck); !ok {
		t.Fatal("unlimited session expired")
	}
	if _, curDays, ok := auth.get(rec.ID); !ok || curDays != 0 {
		t.Fatal("expected days=0")
	}
	if got := rec.cookieMaxAge(0, now); got != unlimitedCookieMaxAge {
		t.Fatalf("unlimited cookie max-age = %d", got)
	}

	// Shortening from 0 to 1 day expires existing session immediately because LastUsed was >1 day ago.
	if err := auth.setDays(1); err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != rec.ID || revokedCode != closeExpired {
		t.Fatalf("shortening did not immediately revoke session: %v code=%d", revoked, revokedCode)
	}
	if _, ok := signedInWith(auth, ck); ok {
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

// Jede bewiesene Anmeldung übersteht einen Neustart bis zur Sitzungsdauer, auch die an der
// Konsole. Eine offene Passwortabfrage ist keine und stand nie auf der Festplatte.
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
	chatRec, chatCookie := enrolled(t, auth1, true, "")
	termRec, termCookie := enrolled(t, auth1, false, "owner")
	openRec, openCookie := enrolled(t, auth1, false, "")
	if raw := readString(auth1.path); strings.Contains(raw, openRec.ID) || !strings.Contains(raw, termRec.ID) {
		t.Fatal("only proven logins belong on disk: ", raw)
	}

	// Touch chat session right before restart (buffered in memory, flushed by close).
	now = now.Add(2 * time.Second)
	auth1.touch(chatRec.ID, now)
	auth1.close()

	// Simulated service restart.
	auth2, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(29 * 24 * time.Hour)
	auth2.now = func() time.Time { return later }
	defer auth2.close()
	if auth2.daysValue() != 30 {
		t.Fatalf("days lost on restart: %d", auth2.daysValue())
	}
	if got, ok := signedInWith(auth2, chatCookie); !ok || got.ID != chatRec.ID || !got.LastUsed.Equal(now) {
		t.Fatalf("chat session lost or lastUsed not flushed on restart: ok=%v got=%+v", ok, got)
	}
	if got, ok := signedInWith(auth2, termCookie); !ok || !slices.Equal(got.Users, []string{"owner"}) || !got.Terminal {
		t.Fatalf("terminal login lost on restart: ok=%v got=%+v", ok, got)
	}
	if _, ok := signedInWith(auth2, openCookie); ok {
		t.Fatal("an open password prompt became a login")
	}
	later = now.Add(31 * 24 * time.Hour)
	for _, ck := range []*http.Cookie{chatCookie, termCookie} {
		if _, ok := signedInWith(auth2, ck); ok {
			t.Fatal("login outlived the session duration")
		}
	}
}

// Die Datei aus v1.8.8 kennt weder Kennung noch geprüfte Benutzer. LilChat bleibt angemeldet, ein
// Terminal ohne geprüftes Passwort nicht. Umgekehrt muss v1.8.8 die neue Datei lesen können.
func TestAuthUpdateFrom188(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".local/share/lildashboard/auth")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	entry := func(token, rights string) string {
		return fmt.Sprintf(`{"hash":%q,"created":"2027-01-01T10:00:00Z","lastUsed":%q,%s}`, hashSessionToken(token), time.Now().UTC().Format(time.RFC3339), rights)
	}
	tokens := []string{strings.Repeat("a", 43), strings.Repeat("b", 43), strings.Repeat("c", 43)}
	old := `{"sessions":[` + entry(tokens[0], `"chat":true`) + "," + entry(tokens[1], `"terminal":true`) + "," + entry(tokens[2], `"chat":true,"terminal":true`) + `]}`
	if err := os.WriteFile(filepath.Join(dir, "sessions.json"), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	ids := map[string]bool{}
	for i, token := range tokens {
		rec, ok := signedInWith(auth, &http.Cookie{Name: sessionCookieName, Value: token})
		if ok != (i != 1) || rec.Terminal || ok && !deviceIDPattern.MatchString(rec.ID) {
			t.Errorf("token %d: signed in %t, %+v", i, ok, rec)
		}
		ids[rec.ID] = true
	}
	if len(ids) != 3 { // zwei Kennungen und die leere
		t.Error("ids must be unique")
	}
	enrolled(t, auth, false, "owner")
	var file struct {
		Sessions []struct {
			Chat, Terminal bool
		}
	}
	if err := json.Unmarshal([]byte(readString(auth.path)), &file); err != nil || len(file.Sessions) != 3 {
		t.Fatal(err, file)
	}
	for _, s := range file.Sessions {
		if !s.Chat && !s.Terminal {
			t.Error("v1.8.8 would refuse to start with this file")
		}
	}
}

// Ein neues Gerät verdrängt kein anderes, auch nicht, wenn viele gleichzeitig kommen.
func TestDeviceLimit(t *testing.T) {
	home := t.TempDir()
	auth, err := openAuth(home, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	_, first := enrolled(t, auth, true, "")
	results := make(chan error, 40)
	for i := range cap(results) {
		go func() {
			if i%2 == 0 {
				_, _, err := auth.enroll(httptest.NewRecorder(), terminalRequest("/api/chat/login"), true, false)
				results <- err
				return
			}
			rec, _, err := auth.enroll(httptest.NewRecorder(), terminalRequest("/api/terminal/sessions"), false, false)
			if err == nil {
				_, err = auth.prove(rec.ID, "owner", false)
			}
			results <- err
		}()
	}
	added := 1
	for range cap(results) {
		if err := <-results; err == nil {
			added++
		} else if err != errTooManyDevices {
			t.Error(err)
		}
	}
	if added != maxDevices {
		t.Errorf("%d devices signed in, want %d", added, maxDevices)
	}
	if _, ok := signedInWith(auth, first); !ok {
		t.Error("the first device was logged out")
	}
	if got := strings.Count(readString(auth.path), `"hash"`); got != maxDevices {
		t.Errorf("%d devices on disk", got)
	}
	// Wer schon angemeldet ist, darf weiter Rechte dazubekommen. Nach einer Abmeldung ist Platz.
	r := terminalRequest("/api/chat/login")
	r.AddCookie(first)
	if rec, _, err := auth.enroll(httptest.NewRecorder(), r, true, false); err != nil {
		t.Error(err)
	} else if auth.revoke(rec.ID, 1000); !auth.room(terminalRequest("/api/session")) {
		t.Error("no room after a logout")
	}
}

// Ein untergeschobenes Token darf nach der Anmeldung nichts mehr wert sein, und wer damit
// verbunden war, fliegt raus.
func TestTokenFixation(t *testing.T) {
	auth, err := openAuth(t.TempDir(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	renewed := 0
	auth.addRevokeHook(func(ids []string, code int) {
		if code == closeRenewed {
			renewed += len(ids)
		}
	})
	_, planted := enrolled(t, auth, false, "")
	_, other := enrolled(t, auth, false, "mallory")
	for i, ck := range []*http.Cookie{planted, other} {
		r := terminalRequest("/api/terminal/sessions")
		r.AddCookie(ck)
		w := httptest.NewRecorder()
		rec, err := auth.startTerminal(w, r, "owner")
		if err != nil {
			t.Fatal(err)
		}
		auth.prove(rec.ID, "owner", false)
		if _, ok := signedInWith(auth, ck); ok || renewed != i+1 {
			t.Errorf("planted token %d still works", i)
		}
		if got, ok := signedInWith(auth, w.Result().Cookies()[0]); !ok || !auth.may(got, "owner") {
			t.Errorf("new token %d does not work", i)
		}
	}
	// Für denselben Benutzer ist kein neues Token nötig.
	_, ck := enrolled(t, auth, false, "owner")
	r := terminalRequest("/api/terminal/sessions")
	r.AddCookie(ck)
	if _, err := auth.startTerminal(httptest.NewRecorder(), r, "owner"); err != nil || renewed != 2 {
		t.Fatal(err, renewed)
	}
	if _, ok := signedInWith(auth, ck); !ok {
		t.Fatal("token changed for no reason")
	}
}

// LilChat ohne Code öffnet nur, wer genau dann noch angemeldet ist. Sonst meldete sich ein Gerät, das
// gerade abgemeldet wird, mit einer gleichzeitigen Anfrage selbst wieder an.
func TestChatWithoutCode(t *testing.T) {
	auth, err := openAuth(t.TempDir(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	auth.account = "owner"
	open := func(ck *http.Cookie) (*http.Cookie, error) {
		r, w := terminalRequest("/api/chat/console"), httptest.NewRecorder()
		if ck != nil {
			r.AddCookie(ck)
		}
		_, _, err := auth.enroll(w, r, true, true)
		if err != nil {
			if len(w.Result().Cookies()) != 0 {
				t.Error("cookie without a login")
			}
			return nil, err
		}
		return w.Result().Cookies()[0], nil
	}
	_, guest := enrolled(t, auth, false, "guest")
	_, prompt := enrolled(t, auth, false, "")
	desk, ck := enrolled(t, auth, false, "owner")
	both, err := open(ck)
	if rec, ok := signedInWith(auth, both); err != nil || !ok || !rec.Chat || rec.ID != desk.ID {
		t.Fatalf("%v, %+v", err, rec)
	}
	auth.revoke(desk.ID, closeRevoked)
	for i, ck := range []*http.Cookie{nil, guest, prompt, ck, both} {
		if _, err := open(ck); err != errSignedOut {
			t.Errorf("cookie %d: got %v", i, err)
		}
	}
	if auth.anyChat() {
		t.Error("signed in without proof")
	}
}

// Ein Passwort gilt nur für den SSH-Server, der es geprüft hat. Auf einem anderen kann derselbe Name
// jemand anderes sein, und ohne Konsole öffnet er auch LilChat nicht.
func TestSSHHostChange(t *testing.T) {
	home := t.TempDir()
	start := func(key string) *authStore {
		auth, err := openAuth(home, true, true)
		if err != nil {
			t.Fatal(err)
		}
		if key != "" {
			auth.bindHost(key)
		}
		return auth
	}
	auth := start("container")
	_, console := enrolled(t, auth, false, "owner")
	_, both := enrolled(t, auth, true, "owner")
	_, chat := enrolled(t, auth, true, "")
	auth.close()
	for _, tc := range []struct {
		host          string
		console, user bool
	}{{"container", true, true}, {"", true, true}, {"container", true, true}, {"host", false, false}, {"container", false, false}} {
		auth = start(tc.host)
		rec, ok := signedInWith(auth, console)
		if ok != tc.console || auth.ownsChat(rec) {
			t.Errorf("%q: console %t, %+v", tc.host, ok, rec)
		}
		if rec, ok := signedInWith(auth, both); !ok || !rec.Chat || rec.Terminal != tc.user || (len(rec.Users) > 0) != tc.user {
			t.Errorf("%q: %+v", tc.host, rec)
		}
		if _, ok := signedInWith(auth, chat); !ok {
			t.Errorf("%q: LilChat login lost", tc.host)
		}
		auth.close()
	}
}

// Nur Geräte desselben Linux-Benutzers sehen einander und können einander abmelden.
func TestDevicesOfTheSameUser(t *testing.T) {
	auth, err := openAuth(t.TempDir(), true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	auth.account = "owner"
	chat, _ := enrolled(t, auth, true, "")
	console, _ := enrolled(t, auth, false, "owner")
	guest, _ := enrolled(t, auth, false, "guest")
	open, _ := enrolled(t, auth, false, "")
	both, bothCookie := enrolled(t, auth, true, "owner")
	if _, err := auth.prove(both.ID, "guest", false); err != nil {
		t.Fatal(err)
	}
	sees := func(rec sessionRecord) (ids []string) {
		rec, _, _ = auth.get(rec.ID)
		for _, d := range auth.devices(rec) {
			ids = append(ids, d.ID)
			if slices.Contains(d.Users, "guest") && !auth.may(rec, "guest") || (d.Chat || slices.Contains(d.Users, "owner")) && !auth.may(rec, "owner") {
				t.Errorf("%s learns about another user on %s", rec.ID, d.ID)
			}
		}
		slices.Sort(ids)
		return ids
	}
	sorted := func(recs ...sessionRecord) []string { return slices.Sorted(slices.Values(deviceIDs(recs))) }
	for _, tc := range []struct {
		who  sessionRecord
		want []string
	}{
		{chat, sorted(chat, console, both)}, {console, sorted(chat, console, both)}, {guest, sorted(guest, both)}, {both, sorted(chat, console, guest, both)},
	} {
		if got := sees(tc.who); !slices.Equal(got, tc.want) {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
	if auth.sameUser(open, open) {
		t.Error("an open password prompt belongs to nobody")
	}
	for _, id := range []string{chat.ID, console.ID, open.ID, "0000000000000000", ""} {
		if _, ok := auth.dismiss(guest, id); ok {
			t.Error("guest logged out a foreign device")
		}
	}
	// Auf einem gemeinsamen Browser endet nur der eigene Teil.
	gone, ok := auth.dismiss(guest, both.ID)
	if rest, in := signedInWith(auth, bothCookie); !ok || !slices.Equal(gone.Users, []string{"guest"}) || !in || !slices.Equal(rest.Users, []string{"owner"}) {
		t.Errorf("unexpected rest %+v after %+v", rest, gone)
	}
	if _, ok := auth.dismiss(console, chat.ID); !ok {
		t.Error("the service account must reach its chat devices")
	}
	if _, _, ok := auth.get(chat.ID); ok {
		t.Error("device survived the remote logout")
	}
}

func TestDeviceName(t *testing.T) {
	for agent, want := range map[string]string{
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36":                                      "Chrome · Linux",
		"Mozilla/5.0 (Linux; Android 16; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36":                      "Chrome · Android",
		"Mozilla/5.0 (Linux; Android 16; SM-S931B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/29.0 Chrome/136.0.0.0 Mobile Safari/537.36": "Samsung Internet · Android",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36 Edg/143.0.0.0":              "Edge · Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Mobile/15E148 Safari/604.1":    "Safari · iPhone",
		"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:146.0) Gecko/20100101 Firefox/146.0":                                                             "Firefox · Linux",
		"curl/8.14 <script>alert(1)</script>": "", "": "",
	} {
		if got := deviceName(agent); got != want || cleanDevice(got) != want {
			t.Errorf("%q: got %q, want %q", agent, got, want)
		}
	}
	if got := cleanDevice("Chrome · <b>"); got != "" {
		t.Error(got)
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
	d := newDashTest(t, t.TempDir(), true)
	h := d.server.Config.Handler

	// Origin / proxy / query guards on all routes that need a login or create one.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/session"},
		{http.MethodPut, "/api/session/duration"},
		{http.MethodPost, "/api/logout"},
		{http.MethodGet, "/api/devices"},
		{http.MethodDelete, "/api/devices/0123456789abcdef"},
		{http.MethodPost, "/api/devices/code"},
		{http.MethodPost, "/api/chat/login"},
		{http.MethodPost, "/api/chat/console"},
		{http.MethodGet, "/api/terminal/sessions"},
		{http.MethodPost, "/api/terminal/sessions"},
		{http.MethodDelete, "/api/terminal/sessions/0123456789abcdef0123456789abcdef"},
	} {
		for _, mutate := range []func(*http.Request){
			func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
			func(r *http.Request) { r.Header.Set("Origin", "http://localhost:9999") },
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
	nobody := d.browser("")
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/devices", ""}, {"DELETE", "/api/devices/0123456789abcdef", "{}"}, {"POST", "/api/devices/code", "{}"}, {"POST", "/api/chat/console", "{}"},
		{"PUT", "/api/session/duration", `{"days":0}`}, {"GET", "/api/terminal/sessions", ""}, {"GET", "/api/log", ""},
	} {
		nobody.want(http.StatusUnauthorized, tc.method, tc.path, tc.body)
	}

	// An open password prompt is no login: only this one session, nothing else.
	prompt := d.browser("")
	term, info := prompt.shell("owner", 80, 24)
	term.expect("password: ")
	if got := prompt.info(); got.Authenticated || !got.Pending || got.CanChat || got.CanEditDuration || len(got.Users) != 0 {
		t.Fatalf("unproven browser counts as signed in: %+v", got)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/devices", ""}, {"POST", "/api/devices/code", "{}"}, {"POST", "/api/chat/console", "{}"}, {"PUT", "/api/session/duration", `{"days":0}`}, {"GET", "/api/log", ""},
	} {
		prompt.want(http.StatusUnauthorized, tc.method, tc.path, tc.body)
	}
	if _, status, err := prompt.dial("/api/chat"); err == nil || status != http.StatusUnauthorized {
		t.Fatal("unproven browser opened LilChat")
	}
	if got := prompt.want(200, "GET", "/api/terminal/sessions", ""); strings.TrimSpace(got) != `{"sessions":[],"waiting":true}` {
		t.Fatal("only the page that started the prompt knows its id: ", got)
	}

	// Another user's console login neither opens LilChat nor changes the shared duration.
	guest, guestTerm, guestInfo := d.consoleBrowser("", "guest")
	if _, status, err := guest.dial("/api/chat"); err == nil || status != http.StatusUnauthorized {
		t.Fatal("console login of another user opened LilChat")
	}
	guest.want(http.StatusForbidden, "POST", "/api/chat/console", "{}")
	guest.want(http.StatusForbidden, "POST", "/api/devices/code", "{}")
	guest.want(http.StatusForbidden, "PUT", "/api/session/duration", `{"days":0}`)
	guest.want(http.StatusForbidden, "GET", "/api/log", "")
	guest.want(http.StatusNotFound, "DELETE", "/api/terminal/sessions/"+info.ID, "{}")

	// LilChat login on the same browser: new token, same device, same SSH session.
	old := *guest.cookie
	guest.want(200, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, d.code()))
	guestTerm.closed(closeRenewed)
	if guest.cookie.Value == old.Value {
		t.Fatal("chat login did not rotate the token")
	}
	stale := d.browser("")
	stale.cookie = &old
	stale.want(http.StatusUnauthorized, "GET", "/api/terminal/sessions", "")
	if !stale.info().Authenticated && stale.cookie == nil {
		t.Fatal("answer to a replaced token deletes the new cookie")
	}
	if got := guest.shells(); !slices.Equal(got, []string{guestInfo.ID}) {
		t.Fatalf("SSH session lost after chat login: %+v", got)
	}
	guest.want(200, "PUT", "/api/session/duration", `{"days":365}`)
	if d.auth.daysValue() != 365 {
		t.Fatal("chat login could not update the duration")
	}

	// Logout revokes the token and ends the SSH session nobody else can reach.
	used := *guest.cookie
	guest.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	stale.cookie = &used
	if stale.info().Authenticated {
		t.Fatal("revoked cookie still authenticated")
	}
	stale.want(http.StatusUnauthorized, "GET", "/api/terminal/sessions", "")
	eventually(t, "end of the SSH session", func() bool { return len(d.term.running()) == 1 })
	prompt.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	eventually(t, "end of the password prompt", func() bool { return len(d.term.running()) == 0 })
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

// Mehrere Tabs desselben Browsers bestehen nebeneinander. Die Sitzungsdauer gilt für alle.
func TestChatTabsAndDuration(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	now := newTestClock(d.auth)
	b := d.chatBrowser("")
	code := readString(filepath.Join(d.chat.dir.Name(), "login"))
	if code == "" {
		t.Fatal("no code for the next device")
	}
	tab := func() *chatDevice {
		c := &chatDevice{browser: b}
		c.connect()
		c.read("ready", "sessions", "session")
		return c
	}
	one := tab()
	if readString(filepath.Join(d.chat.dir.Name(), "login")) != "" {
		t.Fatal("agents could read a login code")
	}
	two := tab()
	shell, _ := b.shell(testAccount, 80, 24)
	shell.expect("password: ")

	for _, days := range []int{0, 30} {
		b.want(200, "PUT", "/api/session/duration", fmt.Sprintf(`{"days":%d}`, days))
		for _, c := range []*chatDevice{one, two} {
			if got := c.read("session"); !strings.Contains(got, fmt.Sprintf(`"days":%d`, days)) {
				t.Fatalf("expected live update to %d days, got %s", days, got)
			}
		}
	}

	// Nach zwei Tagen ohne Nutzung auf einen Tag verkürzt: Alles endet sofort.
	now.Add(48 * time.Hour)
	b.want(200, "PUT", "/api/session/duration", `{"days":1}`)
	for _, c := range []*chatDevice{one, two} {
		c.gone(closeExpired)
	}
	shell.closed(closeExpired)
	eventually(t, "end of the SSH session", func() bool { return len(d.term.running()) == 0 })
	d.browser("").want(http.StatusUnauthorized, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, code))
}
