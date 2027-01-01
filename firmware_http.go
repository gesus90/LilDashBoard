package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

type firmwareService struct {
	ctx      context.Context
	path     string
	settings *settingsStore
	audit    *auditLog
	check    func(ctx context.Context, newest time.Time) firmwareResult // nil = abgeschaltet

	writeMu               sync.Mutex // serialisiert Dateizugriffe, ohne Leser beim Sync zu blockieren
	mu                    sync.Mutex
	state                 firmwareSettings
	pending, storageError bool
}

func newFirmware(ctx context.Context, home string, check func(context.Context, time.Time) firmwareResult) *firmwareService {
	return newFirmwareWithStore(ctx, newSettingsStore(home, nil), nil, check)
}

func newFirmwareWithStore(ctx context.Context, store *settingsStore, audit *auditLog, check func(context.Context, time.Time) firmwareResult) *firmwareService {
	f := &firmwareService{ctx: ctx, settings: store, audit: audit, check: check}
	if store != nil {
		f.path = store.path
		state, storageErr := store.firmware()
		f.state = state
		if storageErr || store.path == "" {
			f.storageError = true
		}
	} else {
		f.state = firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}}
		f.storageError = true
	}
	return f
}

// Kurze Intervalle bemerken auch Zeitsprünge und Aufwachen aus dem Standby.
func (f *firmwareService) run() {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		f.start(time.Now(), false)
		select {
		case <-f.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (f *firmwareService) start(now time.Time, manual bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.check == nil || f.pending || now.Before(f.state.Last.Add(checkInterval)) || f.ctx.Err() != nil {
		return false
	}
	if !manual {
		if next := f.state.next(); next.IsZero() || next.After(now) {
			return false
		}
	}
	f.pending = true
	go f.runCheck(f.state.Catalog)
	return true
}

func (f *firmwareService) runCheck(newest time.Time) {
	result := f.check(f.ctx, newest)
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	f.mu.Lock()
	if f.ctx.Err() != nil {
		f.pending = false
		f.mu.Unlock()
		return
	}
	next := f.state // Plan kann sich während der Prüfung geändert haben
	f.mu.Unlock()

	next.Last, next.Reason, next.Results, next.Catalog = time.Now(), result.Reason, result.Drives, result.Catalog
	failed := f.saveFirmware(next) != nil
	f.mu.Lock()
	f.state, f.storageError, f.pending = next, failed, false
	f.mu.Unlock()
}

func (f *firmwareService) saveFirmware(next firmwareSettings) error {
	if f.settings != nil {
		f.settings.mu.Lock()
		if f.path != "" && f.settings.path != f.path {
			f.settings.path = f.path
		}
		f.settings.mu.Unlock()
		return f.settings.setFirmware(next)
	}
	return next.save(f.path)
}

func (f *firmwareService) results() (map[string]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.Results, f.check != nil && !f.state.Last.IsZero() // nach der Veröffentlichung unveränderlich
}

func (f *firmwareService) change(s firmwareSchedule) bool {
	return f.changeWithPeer(s, "")
}

func (f *firmwareService) changeWithPeer(s firmwareSchedule, peer string) bool {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	f.mu.Lock()
	next, storageError := f.state, f.storageError
	f.mu.Unlock()
	old := next.Schedule
	changed := old.Mode != s.Mode || old.Day != s.Day || old.Time != s.Time || !slices.Equal(old.Weekdays, s.Weekdays)
	if changed {
		next.Schedule, next.Since = s, time.Now()
	} else if !storageError {
		return true
	}
	if f.saveFirmware(next) != nil {
		return false
	}
	f.mu.Lock()
	f.state, f.storageError = next, false
	f.mu.Unlock()
	if changed && f.audit != nil {
		f.audit.record(auditEvent{
			Event:   "settings.changed",
			Scope:   "firmware",
			Outcome: "ok",
			Peer:    peer,
			Changes: map[string]string{
				"firmware.schedule": formatTransition(formatScheduleSummary(old), formatScheduleSummary(s), true),
			},
		})
	}
	return true
}

func (f *firmwareService) status(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	s, pending, storageError := f.state, f.pending, f.storageError
	f.mu.Unlock()
	format := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format("2006-01-02 15:04 MST")
	}
	now := time.Now()
	retry := ""
	if until := s.Last.Add(checkInterval); until.After(now) {
		retry = format(until)
	}
	if f.check == nil {
		// Der gespeicherte Zeitplan ruht, bis der Check wieder eingeschaltet ist.
		s, retry = firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}, Reason: "disabled"}, ""
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Schedule     firmwareSchedule `json:"schedule"`
		Server       string           `json:"server"`
		Last         string           `json:"last"`
		Next         string           `json:"next"`
		Retry        string           `json:"retry,omitempty"`
		Reason       string           `json:"reason,omitempty"`
		Catalog      string           `json:"catalog,omitempty"`
		Pending      bool             `json:"pending"`
		StorageError bool             `json:"storageError,omitempty"`
	}{
		Schedule: s.Schedule, Server: format(now), Last: format(s.Last), Next: format(s.next()),
		Retry: retry, Reason: s.Reason, Catalog: format(s.Catalog), Pending: pending, StorageError: storageError,
	})
}

// Kein Vertrauen in Forwarded-Header. Nur der exakte Ursprung einschließlich
// Protokoll und Port darf prüfen oder den gemeinsamen Zeitplan ändern.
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

func (f *firmwareService) write(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "same origin required", http.StatusForbidden)
		return
	}
	if f.check == nil {
		http.Error(w, "firmware check is turned off", http.StatusForbidden)
		return
	}
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || len(r.Header.Values("Content-Type")) != 1 || media != "application/json" ||
		(len(params) != 0 && (len(params) != 1 || !strings.EqualFold(params["charset"], "utf-8"))) ||
		r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512))
	if err != nil {
		http.Error(w, "invalid body", http.StatusRequestEntityTooLarge)
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		http.Error(w, "unexpected parameters", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPost {
		if !bytes.Equal(bytes.TrimSpace(body), []byte("{}")) {
			http.Error(w, "no parameters allowed", http.StatusBadRequest)
			return
		}
		if !f.start(time.Now(), true) {
			http.Error(w, "check already running or too soon", http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	s, ok := decodeSchedule(body)
	if !ok {
		http.Error(w, "invalid schedule", http.StatusBadRequest)
		return
	}
	peer := ""
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		peer = host
	}
	if !f.changeWithPeer(s, peer) {
		http.Error(w, "cannot save schedule", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
