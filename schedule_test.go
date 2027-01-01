package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduleNext(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	daily := firmwareSchedule{Mode: "daily"}
	custom := firmwareSchedule{Mode: "dailyAt", Time: "02:30"}
	weekly := firmwareSchedule{Mode: "weekly", Time: "14:15", Weekdays: []int{3, 5}}
	monthly := firmwareSchedule{Mode: "monthly", Time: "00:01", Day: 28}
	if !(firmwareSchedule{Mode: "off"}).next(time.Now()).IsZero() {
		t.Fatal("off")
	}
	for _, tc := range []struct {
		s           firmwareSchedule
		after, want string
	}{
		{daily, "2027-01-01T08:59:59+01:00", "2027-01-01T09:00:00+01:00"},
		{daily, "2027-01-01T09:00:00+01:00", "2027-01-02T09:00:00+01:00"},
		{weekly, "2027-01-01T14:15:00+01:00", "2027-01-06T14:15:00+01:00"},
		{weekly, "2027-01-06T22:00:00+01:00", "2027-01-08T14:15:00+01:00"},
		{monthly, "2027-01-29T00:01:00+01:00", "2027-02-28T00:01:00+01:00"},
		{monthly, "2027-12-28T00:01:00+01:00", "2028-01-28T00:01:00+01:00"},
		{custom, "2027-03-27T23:59:59+01:00", "2027-03-28T03:00:00+02:00"},
		{custom, "2027-03-28T03:00:00+02:00", "2027-03-29T02:30:00+02:00"},
		{custom, "2027-10-30T23:00:00+02:00", "2027-10-31T02:30:00+02:00"},
		{custom, "2027-10-31T02:30:00+02:00", "2027-11-01T02:30:00+01:00"},
		{custom, "2027-10-31T02:10:00+01:00", "2027-11-01T02:30:00+01:00"},
	} {
		after, err := time.Parse(time.RFC3339, tc.after)
		if err != nil {
			t.Fatal(err)
		}
		if got := tc.s.next(after.In(loc)).Format(time.RFC3339); got != tc.want {
			t.Errorf("%s after %s: got %s, want %s", tc.s.Mode, tc.after, got, tc.want)
		}
	}
}

func TestScheduleValidation(t *testing.T) {
	for _, body := range []string{
		`{}`, `[]`, `null`, `{"mode":"off"}{}`, `{"mode":"off"} x`, `{"mode":"off"`,
		`{"mode":"off","mode":"daily"}`, `{"Mode":"off"}`, `{"mode":"hourly"}`,
		`{"mode":"off","time":null}`, `{"mode":"off","weekdays":[]}`, `{"mode":"off","day":0}`,
		`{"mode":"daily","time":"09:00"}`, `{"mode":"dailyAt","time":"9:00"}`, `{"mode":"dailyAt","time":"24:00"}`,
		`{"mode":"dailyAt","time":"00:60"}`, `{"mode":"dailyAt","time":"09:00:30"}`, `{"mode":"dailyAt"}`,
		`{"mode":"weekly","time":"09:10","weekdays":[]}`, `{"mode":"weekly","time":"11:10","weekdays":[3,3]}`,
		`{"mode":"weekly","time":"14:00","weekdays":[8]}`, `{"mode":"weekly","time":"12:00","weekdays":[0]}`,
		`{"mode":"weekly","time":"12:00","weekdays":[null]}`, `{"mode":"weekly","time":"12:00","day":1}`,
		`{"mode":"monthly","time":"09:00","day":0}`, `{"mode":"monthly","time":"09:00","day":29}`,
		`{"mode":"monthly","time":"09:00","day":"1"}`, `{"mode":"monthly","day":1}`,
		`{"mode":"daily","url":"https://example.org"}`, `{"mode":"off","command":"foo"}`,
	} {
		if _, ok := decodeSchedule([]byte(body)); ok {
			t.Errorf("accepted %s", body)
		}
	}
}

const schedulePath = "/api/firmware/schedule"
const checkPath = "/api/firmware/check"
const dashboardOrigin = "http://localhost:12000"

func firmwareRequest(h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, dashboardOrigin+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", dashboardOrigin)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	h.ServeHTTP(w, r)
	return w
}

func noCheck(context.Context, time.Time) firmwareResult { return firmwareResult{} }

func TestFirmwareOff(t *testing.T) {
	home := t.TempDir()
	saved := firmwareSettings{Since: time.Now().AddDate(0, 0, -3), Last: time.Now().AddDate(0, 0, -3),
		Schedule: firmwareSchedule{Mode: "daily"}, Results: map[string]string{"key": "update"}}
	f := newFirmware(context.Background(), home, nil)
	if err := saved.save(f.path); err != nil {
		t.Fatal(err)
	}
	f = newFirmware(context.Background(), home, nil)
	h := newHandler(&collector{}, f, nil, nil, nil)
	if _, checked := f.results(); checked || f.start(time.Now(), false) || f.start(time.Now(), true) {
		t.Error("still active")
	}
	body := firmwareRequest(h, "GET", "/api/firmware", "").Body.String()
	if !strings.Contains(body, `"reason":"disabled"`) || !strings.Contains(body, `"next":""`) {
		t.Error("state not reported:", body)
	}
	for path, method := range map[string]string{checkPath: "POST", schedulePath: "PUT"} {
		if w := firmwareRequest(h, method, path, `{"mode":"off"}`); w.Code != 403 {
			t.Errorf("%s: got %d", path, w.Code)
		}
	}
	if s, err := loadSettings(f.path); err != nil || s.Schedule.Mode != "daily" {
		t.Error("lost the schedule")
	}
}

// Ein Plan aus v1.6.4 muss die Umstellung von fwupdmgr überstehen.
func TestOldSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	old := `{"schedule":{"mode":"daily"},"since":"2027-01-01T08:00:00Z","last":"2027-01-01T09:00:00Z","reason":"missing"}`
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := loadSettings(path); err != nil || s.Schedule.Mode != "daily" || s.Reason != "" || s.Last.IsZero() {
		t.Error("settings lost:", s, err)
	}
}

func TestFirmwareRoutes(t *testing.T) {
	home := t.TempDir()
	f := newFirmware(context.Background(), home, noCheck)
	h := newHandler(&collector{}, f, nil, nil, nil)
	const daily = `{"mode":"daily"}`
	for _, tc := range []struct {
		method, path, body string
		want               int
		headers            []string
	}{
		{"GET", schedulePath, "", 405, nil}, {"POST", schedulePath, daily, 405, nil}, {"DELETE", checkPath, "", 405, nil},
		{"PUT", schedulePath, daily, 403, []string{"Origin", ""}},
		{"PUT", schedulePath, daily, 403, []string{"Origin", "null"}},
		{"PUT", schedulePath, daily, 403, []string{"Origin", "https://localhost:12000"}},
		{"PUT", schedulePath, daily, 403, []string{"Origin", "http://localhost:12001"}},
		{"PUT", schedulePath, daily, 403, []string{"Origin", dashboardOrigin + "/"}},
		{"PUT", schedulePath, daily, 403, []string{"Origin", "http://example.org", "X-Forwarded-Host", "example.org"}},
		{"POST", checkPath, "{}", 403, []string{"Origin", "http://example.org"}},
		{"POST", checkPath, "{}", 403, []string{"Sec-Fetch-Site", "cross-site"}},
		{"POST", checkPath, `{"command":"update"}`, 400, nil},
		{"PUT", schedulePath, daily, 415, []string{"Content-Type", "text/plain"}},
		{"PUT", schedulePath, daily, 415, []string{"Content-Encoding", "gzip"}},
		{"PUT", schedulePath, daily + strings.Repeat(" ", 512), 413, nil},
		{"PUT", schedulePath + "?cmd=other", daily, 400, nil},
		{"PUT", schedulePath, `{"mode":"daily","url":"PRIVATE"}`, 400, nil},
		{"PUT", schedulePath, `{"mode":"daily","last":null}`, 400, nil},
	} {
		w := firmwareRequest(h, tc.method, tc.path, tc.body, tc.headers...)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "PRIVATE") {
			t.Errorf("%v: got %d", tc, w.Code)
		}
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Error("unexpected settings written")
	}
	for _, body := range []string{
		daily, `{"mode":"dailyAt","time":"23:59"}`, `{"mode":"monthly","day":28,"time":"00:00"}`,
		`{"mode":"weekly","time":"12:00","weekdays":[5,3]}`, `{"mode":"off"}`,
	} {
		if w := firmwareRequest(h, "PUT", schedulePath, body); w.Code != 204 {
			t.Fatalf("%s: got %d", body, w.Code)
		}
	}
	info, err := os.Stat(filepath.Join(home, ".config", "lildashboard", "settings.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("wrong settings path or permissions")
	}
	restored, err := loadSettings(f.path)
	if err != nil || restored.Schedule.Mode != "off" {
		t.Fatal("schedule not persisted")
	}
	if err := os.Mkdir(f.path+".dir", 0700); err != nil {
		t.Fatal(err)
	}
	f.path += ".dir" // Umbenennen muss scheitern, alter Plan bleibt im Speicher.
	if w := firmwareRequest(h, "PUT", schedulePath, daily); w.Code != 500 || f.state.Schedule.Mode != "off" {
		t.Fatal("failed write changed schedule")
	}
	tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(f.path), ".settings*"))
	if len(tmp) > 0 {
		t.Fatal("orphan temporary file")
	}
}

func waitForCheck(t *testing.T, f *firmwareService) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		f.mu.Lock()
		done := !f.pending
		f.mu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("check timed out")
}

func TestCheckSharedAndLimited(t *testing.T) {
	home := t.TempDir()
	f := newFirmware(context.Background(), home, noCheck)
	h := newHandler(&collector{}, f, nil, nil, nil)
	release := make(chan struct{})
	var calls atomic.Int32
	signed := time.Now().Add(-time.Hour).Truncate(time.Second)
	f.check = func(context.Context, time.Time) firmwareResult {
		calls.Add(1)
		<-release
		return firmwareResult{Drives: map[string]string{"key": "update"}, Catalog: signed}
	}
	for range 3 {
		w := firmwareRequest(h, "GET", "/api/firmware", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"mode":"off"`) {
			t.Fatal("initial state")
		}
	}
	if calls.Load() != 0 || f.start(time.Now(), false) {
		t.Fatal("off did not stay idle")
	}
	var wg sync.WaitGroup
	var started atomic.Int32
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch code := firmwareRequest(h, "POST", checkPath, "{}").Code; code {
			case 202:
				started.Add(1)
			case 429:
			default:
				t.Errorf("status %d", code)
			}
		}()
	}
	wg.Wait()
	w := firmwareRequest(h, "GET", "/api/firmware", "")
	if started.Load() != 1 || !strings.Contains(w.Body.String(), `"pending":true`) {
		t.Error("concurrent checks or blocked request")
	}
	f.change(firmwareSchedule{Mode: "daily"})
	close(release)
	waitForCheck(t, f)
	restarted := newFirmware(context.Background(), home, noCheck)
	cached, checked := restarted.results()
	if !restarted.state.Catalog.Equal(signed) || restarted.state.Schedule.Mode != "daily" || !checked || cached["key"] != "update" || calls.Load() != 1 || restarted.start(time.Now(), true) {
		t.Fatal("lost schedule, cached result or cooldown after restart")
	}
}

func TestMissedRuns(t *testing.T) {
	home := t.TempDir()
	f := newFirmware(context.Background(), home, noCheck)
	now := time.Now()
	f.state = firmwareSettings{Since: now.AddDate(0, 0, -12), Schedule: firmwareSchedule{Mode: "daily"}}
	if err := f.state.save(f.path); err != nil {
		t.Fatal(err)
	}
	f = newFirmware(context.Background(), home, noCheck)
	f.check = func(context.Context, time.Time) firmwareResult { return firmwareResult{Reason: "network"} }
	if !f.start(now, false) {
		t.Fatal("missed runs discarded")
	}
	waitForCheck(t, f)
	f = newFirmware(context.Background(), home, noCheck)
	if f.state.Last.IsZero() || f.state.Reason != "network" || f.start(time.Now(), false) || !f.state.next().After(time.Now()) {
		t.Fatal("replayed more than once")
	}
}

func TestScheduleCooldown(t *testing.T) {
	last := time.Date(2027, time.January, 8, 11, 0, 0, 0, time.Local)
	s := firmwareSettings{
		Since:    last.Add(time.Minute),
		Last:     last,
		Schedule: firmwareSchedule{Mode: "dailyAt", Time: "11:02"},
	}
	if !s.next().Equal(last.Add(checkInterval)) {
		t.Error("cooldown not respected:", s.next())
	}
}
