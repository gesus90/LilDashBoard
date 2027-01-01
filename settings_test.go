package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSettingsLoadAndUnknownFields(t *testing.T) {
	home := t.TempDir()
	audit, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.close()

	path := filepath.Join(home, ".config/lildashboard/settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	// Legacy v1.6.4 firmware fields plus unknown user/future fields.
	initial := `{
  "schedule": {"mode": "daily"},
  "since": "2027-01-01T08:00:00Z",
  "last": "2027-01-01T09:00:00Z",
  "reason": "missing",
  "results": {"nvme0n1": "update"},
  "customPlugin": {"nested": [1, 2, 3], "note": "keep-me"},
  "futureFlag": true
}`
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}

	st := newSettingsStore(home, audit)
	if st.hasStorageError() {
		t.Fatal("unexpected storage error on valid legacy file")
	}
	fw, storageErr := st.firmware()
	if storageErr || fw.Schedule.Mode != "daily" || fw.Reason != "" || fw.Results["nvme0n1"] != "update" {
		t.Fatalf("unexpected firmware state: %+v err=%v", fw, storageErr)
	}

	// UI patch preserves firmware and unknown fields and enforces 0600.
	lang, theme := "de", "dark"
	proc := processPrefs{By: "ram", Dir: -1, Kernel: false}
	term := terminalPrefs{Mono: true}
	_, changes, err := st.applyPatch(settingsPatch{Lang: &lang, Theme: &theme, Processes: &proc, Terminal: &term})
	if err != nil || len(changes) != 6 {
		t.Fatalf("applyPatch failed: err=%v changes=%v", err, changes)
	}
	// Session duration update preserves everything else.
	if _, _, err := st.setSessionDays(30); err != nil {
		t.Fatal(err)
	}
	// Firmware update preserves UI prefs, sessionDays, and unknown fields.
	fwSvc := newFirmwareWithStore(context.Background(), st, audit, noCheck)
	if !fwSvc.change(firmwareSchedule{Mode: "weekly", Time: "09:30", Weekdays: []int{3, 5}}) {
		t.Fatal("firmware change failed")
	}

	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("settings.json must be 0600, err=%v mode=%v", err, fi.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if string(m["futureFlag"]) != "true" || !strings.Contains(string(m["customPlugin"]), "keep-me") {
		t.Fatalf("unknown fields lost: %s", raw)
	}
	if string(m["sessionDays"]) != "30" || string(m["lang"]) != `"de"` || string(m["theme"]) != `"dark"` {
		t.Fatalf("new fields missing: %s", raw)
	}
	if !strings.Contains(string(m["schedule"]), `"weekly"`) || !strings.Contains(string(m["results"]), `"update"`) {
		t.Fatalf("firmware fields lost: %s", raw)
	}
	tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".settings.json-*"))
	if len(tmp) != 0 {
		t.Fatalf("orphan temp files: %v", tmp)
	}
}

func TestSettingsCorruptFileNotOverwritten(t *testing.T) {
	badFiles := []struct {
		name string
		body string
	}{
		{"invalid_json", `{not json`},
		{"array_root", `[]`},
		{"dup_key", `{"lang":"de","lang":"en"}`},
		{"trailing", `{"lang":"de"} {}`},
		{"bad_version", `{"version":99}`},
		{"bad_lang", `{"lang":"xx"}`},
		{"bad_theme", `{"theme":"blue"}`},
		{"bad_proc_col", `{"processes":{"by":"cmd","dir":1,"kernel":true}}`},
		{"bad_proc_dir", `{"processes":{"by":"cpu","dir":2,"kernel":true}}`},
		{"bad_term", `{"terminal":{"mono":"yes"}}`},
		{"bad_days", `{"sessionDays":999}`},
		{"bad_schedule_missing_since", `{"schedule":{"mode":"daily"}}`},
	}
	for _, tc := range badFiles {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".config/lildashboard/settings.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			st := newSettingsStore(home, nil)
			if !st.hasStorageError() {
				t.Fatal("expected storageError=true")
			}
			lang := "de"
			if _, _, err := st.applyPatch(settingsPatch{Lang: &lang}); err == nil {
				t.Fatal("expected applyPatch to refuse corrupt file")
			}
			if _, _, err := st.setSessionDays(10); err == nil {
				t.Fatal("expected setSessionDays to refuse corrupt file")
			}
			fw := newFirmwareWithStore(context.Background(), st, nil, noCheck)
			if fw.change(firmwareSchedule{Mode: "daily"}) {
				t.Fatal("expected firmware.change to refuse corrupt file")
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != tc.body {
				t.Fatalf("corrupt file was modified! before=%q after=%q err=%v", tc.body, string(after), err)
			}
		})
	}

	// Symlink must also be refused without touching the target file.
	t.Run("symlink", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "target.json")
		if err := os.WriteFile(target, []byte(`{"lang":"en"}`), 0600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, ".config/lildashboard/settings.json")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		st := newSettingsStore(home, nil)
		if !st.hasStorageError() {
			t.Fatal("expected storageError on symlink")
		}
		lang := "de"
		if _, _, err := st.applyPatch(settingsPatch{Lang: &lang}); err == nil {
			t.Fatal("expected refusal on symlink")
		}
		got, _ := os.ReadFile(target)
		if string(got) != `{"lang":"en"}` {
			t.Fatalf("symlink target modified: %s", got)
		}
	})
}

func TestSettingsConcurrentWriters(t *testing.T) {
	home := t.TempDir()
	st := newSettingsStore(home, nil)
	path := st.path
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"unknownKeep":"yes"}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Parallel goroutines sharing one store.
	var wg sync.WaitGroup
	wg.Add(6)
	go func() {
		defer wg.Done()
		for _, v := range []string{"en", "de", "fr", "es", "de"} {
			s := v
			if _, _, err := st.applyPatch(settingsPatch{Lang: &s}); err != nil {
				t.Errorf("lang: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for _, v := range []string{"light", "dark", "system", "dark"} {
			s := v
			if _, _, err := st.applyPatch(settingsPatch{Theme: &s}); err != nil {
				t.Errorf("theme: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 6 {
			p := processPrefs{By: "ram", Dir: -1, Kernel: i%2 == 0}
			if _, _, err := st.applyPatch(settingsPatch{Processes: &p}); err != nil {
				t.Errorf("processes: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 6 {
			tm := terminalPrefs{Mono: i%2 == 1}
			if _, _, err := st.applyPatch(settingsPatch{Terminal: &tm}); err != nil {
				t.Errorf("terminal: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for _, d := range []int{1, 10, 0, 30, 14} {
			if _, _, err := st.setSessionDays(d); err != nil {
				t.Errorf("days: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for _, m := range []string{"off", "daily", "off", "daily"} {
			fw := firmwareSettings{Schedule: firmwareSchedule{Mode: m}}
			if m != "off" {
				fw.Since = time.Now()
			}
			if err := st.setFirmware(fw); err != nil {
				t.Errorf("firmware: %v", err)
			}
		}
	}()
	wg.Wait()

	// Parallel independent store instances simulating separate processes (flock).
	stA := newSettingsStore(home, nil)
	stB := newSettingsStore(home, nil)
	var wg2 sync.WaitGroup
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		for range 10 {
			s := "it"
			if _, _, err := stA.applyPatch(settingsPatch{Lang: &s}); err != nil {
				t.Errorf("stA: %v", err)
			}
		}
	}()
	go func() {
		defer wg2.Done()
		for range 10 {
			if _, _, err := stB.setSessionDays(42); err != nil {
				t.Errorf("stB: %v", err)
			}
		}
	}()
	wg2.Wait()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := readSettingsFile(path)
	if err != nil {
		t.Fatalf("final file invalid: %v (%s)", err, raw)
	}
	if string(parsed.raw["unknownKeep"]) != `"yes"` {
		t.Fatalf("lost unknown field: %s", raw)
	}
	if parsed.ui.Lang == nil || *parsed.ui.Lang != "it" || parsed.ui.Theme == nil || *parsed.ui.Theme != "dark" ||
		parsed.ui.Processes == nil || parsed.ui.Terminal == nil || parsed.sessionDays == nil || *parsed.sessionDays != 42 ||
		parsed.fw.Schedule.Mode != "daily" {
		t.Fatalf("lost fields under concurrency: %s", raw)
	}
}

func TestSettingsHTTPGuardsAndValidation(t *testing.T) {
	home := t.TempDir()
	audit, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.close()
	st := newSettingsStore(home, audit)
	fw := newFirmwareWithStore(context.Background(), st, audit, noCheck)
	h := makeHandler(&collector{}, fw, nil, nil, nil, "nas.internal")

	// Seed internal/private fields that GET /api/settings must NEVER expose.
	if _, _, err := st.setSessionDays(77); err != nil {
		t.Fatal(err)
	}
	if err := st.setFirmware(firmwareSettings{
		Schedule: firmwareSchedule{Mode: "daily"},
		Since:    time.Now(),
		Results:  map[string]string{"nvme0n1": "SECRET_RESULT"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.update(func(cur *parsedSettings) (bool, error) {
		cur.raw["privateExtra"] = json.RawMessage(`"SECRET_UNKNOWN"`)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Host/Origin/network guards on PUT /api/settings and GET /api/settings.
	for _, tc := range []struct {
		method string
		mutate func(*http.Request)
		want   int
	}{
		{http.MethodGet, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") }, 403},
		{http.MethodGet, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{http.MethodGet, func(r *http.Request) { r.RemoteAddr = "203.0.113.10:1234" }, 403},
		{http.MethodGet, func(r *http.Request) { r.URL.RawQuery = "a=1" }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Origin", "https://localhost:8080") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8081") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Via", "1.1 proxy") }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("CF-Connecting-IP", "1.2.3.4") }, 403},
		{http.MethodPut, func(r *http.Request) { r.RemoteAddr = "203.0.113.10:1234" }, 403},
		{http.MethodPut, func(r *http.Request) {
			r.Host = "evil.example:8080"
			r.Header.Set("Origin", "http://evil.example:8080")
		}, 403},
		{http.MethodPut, func(r *http.Request) { r.URL.RawQuery = "x=1" }, 403},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{http.MethodPut, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }, 415},
		{http.MethodDelete, func(r *http.Request) {}, 405},
	} {
		r := terminalRequest("/api/settings")
		r.Method = tc.method
		if tc.method == http.MethodPut {
			r.Body = http.MaxBytesReader(nil, ioNop(`{"theme":"dark"}`), 100)
			r.Header.Set("Content-Type", "application/json")
		}
		tc.mutate(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s guard: got %d, want %d", tc.method, w.Code, tc.want)
		}
	}

	// -terminal-host allows direct access even without -chat/-terminal.
	hostReq := terminalRequest("/api/settings")
	hostReq.Host = "nas.internal:8080"
	hostReq.Header.Set("Origin", "http://nas.internal:8080")
	wHost := httptest.NewRecorder()
	h.ServeHTTP(wHost, hostReq)
	if wHost.Code != 200 {
		t.Fatalf("expected -terminal-host allowed, got %d", wHost.Code)
	}
	for _, secret := range []string{"sessionDays", "77", "SECRET_RESULT", "SECRET_UNKNOWN", "results", "schedule"} {
		if strings.Contains(wHost.Body.String(), secret) {
			t.Errorf("GET /api/settings leaked %q: %s", secret, wHost.Body.String())
		}
	}

	// Strict payload validation on PUT /api/settings.
	for _, bad := range []string{
		`{}`,
		`[]`,
		`{"theme":"dark"} {}`,
		`{"theme":"dark","theme":"light"}`,
		`{"Theme":"dark"}`,
		`{"theme":"purple"}`,
		`{"theme":null}`,
		`{"lang":"klingon"}`,
		`{"sessionDays":10}`,
		`{"schedule":{"mode":"off"}}`,
		`{"version":1}`,
		`{"extra":"x"}`,
		`{"processes":{"by":"cpu","dir":1}}`,
		`{"processes":{"by":"cpu","dir":2,"kernel":true}}`,
		`{"processes":{"by":"cpu","dir":1.0,"kernel":true}}`,
		`{"processes":{"by":"cmd","dir":1,"kernel":true}}`,
		`{"processes":{"by":"cpu","dir":1,"kernel":"true"}}`,
		`{"processes":{"by":"cpu","dir":1,"kernel":true,"extra":1}}`,
		`{"terminal":{"mono":"true"}}`,
		`{"terminal":{"mono":true,"extra":1}}`,
		`{"theme":"dark"` + strings.Repeat(" ", 520) + `}`,
	} {
		r := terminalRequest("/api/settings")
		r.Method = http.MethodPut
		r.Header.Set("Content-Type", "application/json")
		r.Body = ioNop(bad)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 400
		if len(bad) > 512 {
			want = 413
		}
		if w.Code != want {
			t.Errorf("bad body %q: got %d, want %d", bad[:min(len(bad), 40)], w.Code, want)
		}
	}

	// Valid partial updates keep untouched fields.
	put := func(body string) *httptest.ResponseRecorder {
		r := terminalRequest("/api/settings")
		r.Method = http.MethodPut
		r.Header.Set("Content-Type", "application/json")
		r.Body = ioNop(body)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := put(`{"theme":"dark"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"theme":"dark"`) {
		t.Fatalf("theme put: %d %s", w.Code, w.Body.String())
	}
	if w := put(`{"lang":"de"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"theme":"dark"`) || !strings.Contains(w.Body.String(), `"lang":"de"`) {
		t.Fatalf("lang put lost theme: %d %s", w.Code, w.Body.String())
	}
	// Repeat identical value -> no duplicate audit entry.
	before := len(audit.recent(50))
	if w := put(`{"lang":"de"}`); w.Code != 200 {
		t.Fatalf("repeat put: %d", w.Code)
	}
	if after := len(audit.recent(50)); after != before {
		t.Fatalf("duplicate audit entry recorded: before=%d after=%d", before, after)
	}

	// Page served via proxy omits /api/settings and /api/log endpoints.
	proxyReq := terminalRequest("/")
	proxyReq.Header.Set("Via", "1.1 proxy")
	wProxy := httptest.NewRecorder()
	h.ServeHTTP(wProxy, proxyReq)
	if bytes.Contains(wProxy.Body.Bytes(), []byte(`api/settings`)) {
		t.Fatal("proxied page must not include api/settings")
	}
	directReq := terminalRequest("/")
	wDirect := httptest.NewRecorder()
	h.ServeHTTP(wDirect, directReq)
	if !bytes.Contains(wDirect.Body.Bytes(), []byte(`api/settings`)) {
		t.Fatal("direct page missing api/settings")
	}
}

func TestSettingsSessionDaysMigration(t *testing.T) {
	// Case 1: Migrate days=30 from sessions.json to settings.json, preserving firmware & unknown fields.
	t.Run("migrate_and_preserve", func(t *testing.T) {
		home := t.TempDir()
		audit, err := openAudit(home)
		if err != nil {
			t.Fatal(err)
		}
		defer audit.close()

		settingsPath := filepath.Join(home, ".config/lildashboard/settings.json")
		if err := os.MkdirAll(filepath.Dir(settingsPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settingsPath, []byte(`{"schedule":{"mode":"daily"},"since":"2027-01-01T08:00:00Z","unknown":"stay"}`), 0600); err != nil {
			t.Fatal(err)
		}
		authPath := filepath.Join(home, ".local/share/lildashboard/auth/sessions.json")
		if err := os.MkdirAll(filepath.Dir(authPath), 0700); err != nil {
			t.Fatal(err)
		}
		hash := strings.Repeat("a", 64)
		nowStr := time.Now().UTC().Format(time.RFC3339)
		legacyAuth := fmt.Sprintf(`{"days":30,"sessions":[{"hash":%q,"created":%q,"lastUsed":%q,"chat":true}]}`, hash, nowStr, nowStr)
		if err := os.WriteFile(authPath, []byte(legacyAuth), 0600); err != nil {
			t.Fatal(err)
		}

		st := newSettingsStore(home, audit)
		auth, err := openAuthWithStores(home, true, true, st, audit)
		if err != nil {
			t.Fatal(err)
		}
		defer auth.close()
		if auth.daysValue() != 30 {
			t.Fatalf("days = %d, want 30", auth.daysValue())
		}
		if _, _, ok := auth.get(hash); !ok {
			t.Fatal("existing chat session lost during migration")
		}
		// settings.json now holds sessionDays=30 + old fields.
		sRaw, _ := os.ReadFile(settingsPath)
		if !strings.Contains(string(sRaw), `"sessionDays": 30`) || !strings.Contains(string(sRaw), `"unknown": "stay"`) || !strings.Contains(string(sRaw), `"daily"`) {
			t.Fatalf("settings.json migration incomplete: %s", sRaw)
		}
		// sessions.json no longer carries legacy days.
		aRaw, _ := os.ReadFile(authPath)
		if strings.Contains(string(aRaw), `"days"`) {
			t.Fatalf("sessions.json still contains legacy days: %s", aRaw)
		}
		// Audit recorded migration.
		evs := audit.recent(10)
		if len(evs) == 0 || evs[0].Event != "settings.migrated" || evs[0].Changes["sessionDays"] != "30" {
			t.Fatalf("expected settings.migrated audit event, got %+v", evs)
		}
	})

	// Case 2: Migrate days=0 (unlimited).
	t.Run("migrate_zero", func(t *testing.T) {
		home := t.TempDir()
		authPath := filepath.Join(home, ".local/share/lildashboard/auth/sessions.json")
		if err := os.MkdirAll(filepath.Dir(authPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(authPath, []byte(`{"days":0}`), 0600); err != nil {
			t.Fatal(err)
		}
		st := newSettingsStore(home, nil)
		auth, err := openAuthWithStores(home, true, false, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer auth.close()
		if d, ok := st.sessionDays(); !ok || d != 0 || auth.daysValue() != 0 {
			t.Fatalf("days=0 lost: settings=(%d,%v) auth=%d", d, ok, auth.daysValue())
		}
	})

	// Case 3: settings.json takes precedence over legacy sessions.json.
	t.Run("settings_precedence", func(t *testing.T) {
		home := t.TempDir()
		settingsPath := filepath.Join(home, ".config/lildashboard/settings.json")
		os.MkdirAll(filepath.Dir(settingsPath), 0700)
		os.WriteFile(settingsPath, []byte(`{"sessionDays":14}`), 0600)
		authPath := filepath.Join(home, ".local/share/lildashboard/auth/sessions.json")
		os.MkdirAll(filepath.Dir(authPath), 0700)
		os.WriteFile(authPath, []byte(`{"days":30}`), 0600)
		st := newSettingsStore(home, nil)
		auth, err := openAuthWithStores(home, true, false, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer auth.close()
		if auth.daysValue() != 14 {
			t.Fatalf("days = %d, want 14", auth.daysValue())
		}
		aRaw, _ := os.ReadFile(authPath)
		if strings.Contains(string(aRaw), `"days"`) {
			t.Fatalf("expected legacy days removed: %s", aRaw)
		}
	})

	// Case 4: Corrupt settings.json is never overwritten and sessions.json keeps legacy days.
	t.Run("corrupt_settings_keeps_legacy", func(t *testing.T) {
		home := t.TempDir()
		settingsPath := filepath.Join(home, ".config/lildashboard/settings.json")
		os.MkdirAll(filepath.Dir(settingsPath), 0700)
		os.WriteFile(settingsPath, []byte(`{corrupt`), 0600)
		authPath := filepath.Join(home, ".local/share/lildashboard/auth/sessions.json")
		os.MkdirAll(filepath.Dir(authPath), 0700)
		os.WriteFile(authPath, []byte(`{"days":21}`), 0600)
		st := newSettingsStore(home, nil)
		auth, err := openAuthWithStores(home, true, false, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer auth.close()
		if auth.daysValue() != 21 {
			t.Fatalf("days = %d, want 21", auth.daysValue())
		}
		if err := auth.setDays(10); err == nil {
			t.Fatal("expected setDays to fail when settings.json is corrupt")
		}
		if auth.daysValue() != 21 {
			t.Fatalf("in-memory days changed on failed save: %d", auth.daysValue())
		}
		if raw, _ := os.ReadFile(settingsPath); string(raw) != `{corrupt` {
			t.Fatalf("corrupt settings.json overwritten: %q", raw)
		}
		if raw, _ := os.ReadFile(authPath); !strings.Contains(string(raw), `"days":21`) {
			t.Fatalf("legacy days lost from sessions.json: %s", raw)
		}
	})
}

func TestDemoNoSettingsOrLogAPI(t *testing.T) {
	demo, csp := buildPage(true, false, chatLive)
	if !strings.Contains(csp, "connect-src 'none'") {
		t.Fatal("demo CSP must deny network")
	}
	for _, bad := range []string{"api/settings", "api/log", "api/session", "events.jsonl", "settings.json"} {
		if bytes.Contains(demo, []byte(bad)) {
			t.Errorf("found %q in static demo", bad)
		}
	}
	if !bytes.Contains(demo, []byte(`id="activity-log"`)) || !bytes.Contains(demo, []byte(`log.demo`)) {
		t.Fatal("demo missing activity log view")
	}
}

type nopStringCloser struct{ *strings.Reader }

func (nopStringCloser) Close() error { return nil }

func ioNop(s string) nopStringCloser { return nopStringCloser{strings.NewReader(s)} }
