package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditPermsAndFailClosed(t *testing.T) {
	home := t.TempDir()
	a, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	a.record(auditEvent{Event: "chat.login", Scope: "chat", Outcome: "ok", Peer: "127.0.0.1"})
	a.close()

	dirInfo, err := os.Stat(a.dir)
	if err != nil || dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("log dir must be 0700, err=%v mode=%v", err, dirInfo.Mode().Perm())
	}
	fi, err := os.Stat(a.path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("events.jsonl must be 0600, err=%v mode=%v", err, fi.Mode().Perm())
	}

	// World-readable log file must fail closed on startup.
	if err := os.Chmod(a.path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := openAudit(home); err == nil {
		t.Fatal("accepted world-readable events.jsonl")
	}

	// Symlink must fail closed.
	home2 := t.TempDir()
	target := filepath.Join(home2, "real.jsonl")
	os.WriteFile(target, nil, 0600)
	logDir := filepath.Join(home2, ".local/share/lildashboard/log")
	os.MkdirAll(logDir, 0700)
	os.Symlink(target, filepath.Join(logDir, "events.jsonl"))
	if _, err := openAudit(home2); err == nil {
		t.Fatal("accepted symlink events.jsonl")
	}
}

func TestAuditRotationAndBoundedSize(t *testing.T) {
	home := t.TempDir()
	a, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	a.maxBytes = 400
	a.maxBackups = 3
	base := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := range 35 {
		a.now = func() time.Time { return base.Add(time.Duration(i) * time.Second) }
		a.record(auditEvent{
			Event:   "settings.changed",
			Scope:   "settings",
			Outcome: "ok",
			Peer:    "127.0.0.1",
			Changes: map[string]string{"theme": "light -> dark"},
		})
	}
	// Active + 3 backups exist, all 0600, none exceed maxBytes, no 4th backup.
	for _, p := range []string{a.path, a.backupPath(1), a.backupPath(2), a.backupPath(3)} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing rotated file %s: %v", p, err)
		}
		if fi.Mode().Perm() != 0600 {
			t.Fatalf("%s mode %v, want 0600", p, fi.Mode().Perm())
		}
		if fi.Size() > a.maxBytes {
			t.Fatalf("%s size %d exceeds maxBytes %d", p, fi.Size(), a.maxBytes)
		}
	}
	if _, err := os.Stat(a.backupPath(4)); !os.IsNotExist(err) {
		t.Fatal("exceeded maxBackups")
	}
	// Append a corrupted line and ensure recent() skips it and reads newest-first across backups.
	f, _ := os.OpenFile(a.path, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString("{broken json\n")
	f.Close()

	list := a.recent(10)
	if len(list) != 7 {
		t.Fatalf("recent len = %d, want 7 (3 backups x 2 + 1 active)", len(list))
	}
	if list[0].Time != base.Add(34*time.Second).UTC().Format("2006-01-02T15:04:05.000Z") ||
		list[len(list)-1].Time != base.Add(28*time.Second).UTC().Format("2006-01-02T15:04:05.000Z") {
		t.Fatalf("unexpected rotated time window: first=%s last=%s", list[0].Time, list[len(list)-1].Time)
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Time < list[i].Time {
			t.Fatalf("entries not sorted newest-first: %s before %s", list[i-1].Time, list[i].Time)
		}
	}
}

func TestAuditSanitizationNoSecrets(t *testing.T) {
	home := t.TempDir()
	a, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()

	a.record(auditEvent{Event: "invalid.event", Scope: "chat"})
	a.record(auditEvent{Event: "chat.login", Scope: "unknown"})
	a.record(auditEvent{Event: "chat.login", Scope: "chat", Reason: "SECRET_PASSWORD"})
	a.record(auditEvent{
		Event:   "settings.changed",
		Scope:   "settings",
		Outcome: "ok",
		Peer:    "not-an-ip\nINJECTED",
		Changes: map[string]string{
			"theme":     "dark",
			"bad\nkey":  "SECRET_VALUE",
			"token":     "abc/def=ghi",
			"lang":      "de\nINJECTED",
			"valid_key": "ok",
		},
	})
	raw, _ := os.ReadFile(a.path)
	s := string(raw)
	for _, forbidden := range []string{"SECRET", "INJECTED", "invalid.event", "abc/def=ghi"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("forbidden string %q leaked into log: %s", forbidden, s)
		}
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 valid line, got %d: %s", len(lines), s)
	}
	var ev auditEvent
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Peer != "" || len(ev.Changes) != 2 || ev.Changes["theme"] != "dark" || ev.Changes["valid_key"] != "ok" {
		t.Fatalf("unexpected sanitized event: %+v", ev)
	}
}

// Bis v1.8.5 standen auch Änderungen am Firmware-Zeitplan im Protokoll.
func TestAuditSkipsOldFirmwareEntries(t *testing.T) {
	home := t.TempDir()
	a, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	a.record(auditEvent{Event: "chat.login", Scope: "chat", Outcome: "ok"})
	old := `{"time":"2027-01-01T09:00:00.000Z","event":"settings.changed","scope":"firmware","outcome":"ok","changes":{"firmware.schedule":"off -> daily"}}` + "\n"
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(old)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	a.record(auditEvent{Event: "chat.logout", Scope: "chat", Outcome: "ok"})
	if got := a.recent(10); len(got) != 2 || got[0].Event != "chat.logout" || got[1].Event != "chat.login" {
		t.Fatalf("got %+v", got)
	}
}

func TestAuditLogHTTPSecurity(t *testing.T) {
	home := t.TempDir()
	audit, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.close()
	st := newSettingsStore(home, audit)
	auth, err := openAuthWithStores(home, true, true, st, audit)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.close()
	chat, err := newChat("", home, "off", "off", "off", "off", "off", auth)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()
	term := &terminalServer{auth: auth, command: func(string) *exec.Cmd { return exec.Command("true") }}
	h := newHandler(&collector{}, st, nil, term, chat, "")

	// Unauthenticated -> 401.
	wUnauth := httptest.NewRecorder()
	h.ServeHTTP(wUnauth, terminalRequest("/api/log"))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/log = %d, want 401", wUnauth.Code)
	}

	// Guards -> 403.
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.RemoteAddr = "203.0.113.9:1234" },
		func(r *http.Request) { r.URL.RawQuery = "limit=10" },
	} {
		r := terminalRequest("/api/log")
		mutate(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("expected 403, got %d", w.Code)
		}
	}

	// An open password prompt is no login -> 401.
	wTerm := httptest.NewRecorder()
	termRec, err := auth.startTerminal(wTerm, terminalRequest("/api/terminal/sessions"), "demo")
	if err != nil {
		t.Fatal(err)
	}
	termCookie := wTerm.Result().Cookies()[0]
	log := func(h http.Handler, ck *http.Cookie) int {
		r := terminalRequest("/api/log")
		r.AddCookie(ck)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if code := log(h, termCookie); code != http.StatusUnauthorized {
		t.Fatalf("unproven terminal cookie got %d, want 401", code)
	}
	if _, err := auth.prove(termRec.ID, "demo", false); err != nil {
		t.Fatal(err)
	}

	// Terminal-only cookie when -chat is enabled -> 403.
	reqTerm := terminalRequest("/api/log")
	reqTerm.AddCookie(termCookie)
	wTermLog := httptest.NewRecorder()
	h.ServeHTTP(wTermLog, reqTerm)
	if wTermLog.Code != http.StatusForbidden {
		t.Fatalf("terminal-only cookie with -chat enabled got %d, want 403", wTermLog.Code)
	}

	// Chat cookie -> 200.
	wChat := httptest.NewRecorder()
	if _, _, err := auth.enroll(wChat, terminalRequest("/api/chat/login"), true, false); err != nil {
		t.Fatal(err)
	}
	chatCookie := wChat.Result().Cookies()[0]
	audit.record(auditEvent{Event: "chat.login", Scope: "chat", Outcome: "ok", Peer: "127.0.0.1"})
	reqChat := terminalRequest("/api/log")
	reqChat.AddCookie(chatCookie)
	wChatLog := httptest.NewRecorder()
	h.ServeHTTP(wChatLog, reqChat)
	if wChatLog.Code != http.StatusOK || !strings.Contains(wChatLog.Body.String(), `"chat.login"`) {
		t.Fatalf("chat cookie /api/log got %d: %s", wChatLog.Code, wChatLog.Body.String())
	}

	// Terminal-only mode (no -chat): a proven terminal login is allowed to read /api/log.
	home2 := t.TempDir()
	audit2, _ := openAudit(home2)
	defer audit2.close()
	st2 := newSettingsStore(home2, audit2)
	auth2, _ := openAuthWithStores(home2, false, true, st2, audit2)
	defer auth2.close()
	term2 := &terminalServer{auth: auth2, command: func(string) *exec.Cmd { return exec.Command("true") }}
	h2 := newHandler(&collector{}, st2, nil, term2, nil, "")
	wT2 := httptest.NewRecorder()
	rec2, err := auth2.startTerminal(wT2, terminalRequest("/api/terminal/sessions"), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if code := log(h2, wT2.Result().Cookies()[0]); code != http.StatusUnauthorized {
		t.Fatalf("log readable without a password, got %d", code)
	}
	auth2.prove(rec2.ID, "demo", false)
	if code := log(h2, wT2.Result().Cookies()[0]); code != http.StatusOK {
		t.Fatalf("terminal-only mode /api/log got %d, want 200", code)
	}
}

func TestAuditLogIntegrationLifecycle(t *testing.T) {
	home := t.TempDir()
	audit, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.close()
	st := newSettingsStore(home, audit)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	auth, err := openAuthWithStores(home, true, true, st, audit)
	if err != nil {
		t.Fatal(err)
	}
	auth.now = func() time.Time { return now }
	defer auth.close()
	chat, err := newChat("", home, "off", "off", "off", "off", "off", auth)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()

	sshMode := "fail"
	term := &terminalServer{auth: auth, command: func(string) *exec.Cmd {
		if sshMode == "fail" {
			return exec.Command("sh", "-c", "exit 255")
		}
		return exec.Command("sh", "-c", "exec sleep 10")
	}}
	auth.addRevokeHook(term.recheck)
	h := newHandler(&collector{}, st, nil, term, chat, "")

	do := func(method, path, body string, ck *http.Cookie) *httptest.ResponseRecorder {
		r := terminalRequest(path)
		r.Method = method
		r.Header.Set("Content-Type", "application/json")
		r.Body = ioNop(body)
		if ck != nil {
			r.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// 1. LilChat failed logins (bad request + wrong code with fake secret).
	do("POST", "/api/chat/login", `{"wrong":1}`, nil)
	do("POST", "/api/chat/login", `{"code":"SUPER_SECRET_WRONG_CODE"}`, nil)
	codeBytes, _ := os.ReadFile(filepath.Join(home, ".local/share/lildashboard/chat/login"))
	goodCode := strings.TrimSpace(string(codeBytes))

	// 2. LilChat successful login.
	wLogin := do("POST", "/api/chat/login", `{"code":"`+goodCode+`"}`, nil)
	if wLogin.Code != 200 {
		t.Fatalf("chat login failed: %d %s", wLogin.Code, wLogin.Body.String())
	}
	ck := wLogin.Result().Cookies()[0]

	// 3. Settings changes: UI, session duration.
	if w := do("PUT", "/api/settings", `{"theme":"dark","lang":"de"}`, nil); w.Code != 200 {
		t.Fatalf("settings put failed: %d", w.Code)
	}
	if w := do("PUT", "/api/session/duration", `{"days":30}`, ck); w.Code != 200 {
		t.Fatalf("duration put failed: %d", w.Code)
	}

	// 4. Terminal invalid input containing fake password, SSH exit 255, start & delete.
	do("POST", "/api/terminal/sessions", `{"user":"bad user SECRET_PASS","cols":80,"rows":24}`, ck)
	wFailSSH := do("POST", "/api/terminal/sessions", `{"user":"demo","cols":80,"rows":24}`, ck)
	if wFailSSH.Code != 201 {
		t.Fatalf("start fail ssh: %d", wFailSSH.Code)
	}
	ck = wFailSSH.Result().Cookies()[0]
	time.Sleep(150 * time.Millisecond)
	sshMode = "stay"
	wStart := do("POST", "/api/terminal/sessions", `{"user":"demo","cols":80,"rows":24}`, ck)
	if wStart.Code != 201 {
		t.Fatalf("start stay ssh: %d", wStart.Code)
	}
	var started terminalSessionInfo
	json.Unmarshal(wStart.Body.Bytes(), &started)
	ck = wStart.Result().Cookies()[0] // neues Token vor jeder Passworteingabe
	if wDel := do("DELETE", "/api/terminal/sessions/"+started.ID, `{}`, ck); wDel.Code != 204 {
		t.Fatalf("delete ssh: %d", wDel.Code)
	}

	// 5. Logout revokes chat session.
	if wOut := do("POST", "/api/logout", `{}`, ck); wOut.Code != 204 {
		t.Fatalf("logout failed: %d", wOut.Code)
	}

	// Verify log contents and absence of ANY secrets or raw code/token/username.
	raw, err := os.ReadFile(audit.path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{"SUPER_SECRET_WRONG_CODE", goodCode, ck.Value, "SECRET_PASS", `"demo"`} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q leaked into events.jsonl:\n%s", secret, text)
		}
	}
	for _, want := range []string{
		`"chat.login_failed"`, `"chat.login"`, `"chat.logout"`,
		`"terminal.login_failed"`, `"ssh_auth_or_conn"`, `"terminal.start"`, `"terminal.logout"`, `"closed"`,
		`"settings.changed"`, `"theme"`, `"lang"`, `"sessionDays"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in events.jsonl:\n%s", want, text)
		}
	}
}
