package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const (
	auditMaxFileBytes = 256 << 10 // 256 KiB je Datei
	auditMaxBackups   = 3         // gesamt höchstens ~1 MiB (aktiv + 3 Rotationen)
	auditDefaultLimit = 100
	auditMaxLimit     = 200
)

var (
	validAuditEvents = map[string]bool{
		"chat.login":            true,
		"chat.login_failed":     true,
		"chat.logout":           true,
		"chat.expired":          true,
		"terminal.start":        true,
		"terminal.login_failed": true,
		"terminal.logout":       true,
		"terminal.expired":      true,
		"settings.changed":      true,
		"settings.migrated":     true,
	}
	validAuditScopes = map[string]bool{
		"chat":     true,
		"terminal": true,
		"settings": true,
		"firmware": true,
	}
	validAuditOutcomes = map[string]bool{
		"":             true,
		"ok":           true,
		"failed":       true,
		"rate_limited": true,
		"expired":      true,
	}
	validAuditReasons = map[string]bool{
		"":                 true,
		"invalid_code":     true,
		"invalid_request":  true,
		"rate_limit":       true,
		"limit":            true,
		"ssh_start":        true,
		"ssh_auth_or_conn": true,
		"ssh_exit":         true,
		"closed":           true,
		"logout":           true,
		"idle":             true,
		"shortened":        true,
		"evicted":          true,
		"restart":          true,
		"error":            true,
		"session_days":     true,
	}
	auditChangeKeyPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9._]{0,31}$`)
	auditChangeValPattern = regexp.MustCompile(`^[a-zA-Z0-9._:, >-]{1,64}$`)
)

// auditEvent enthält ausschließlich feste Ereigniskürzel, die IP und geprüfte
// Einstellungswerte. Passwörter, Tokens, Codes, Keys, Benutzernamen sowie Chat-
// oder Terminalinhalte gehören niemals ins Protokoll.
type auditEvent struct {
	Time    string            `json:"time"`
	Event   string            `json:"event"`
	Scope   string            `json:"scope"`
	Outcome string            `json:"outcome,omitempty"`
	Peer    string            `json:"peer,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Changes map[string]string `json:"changes,omitempty"`
}

func sanitizeAuditEvent(ev auditEvent, now time.Time) (auditEvent, bool) {
	if !validAuditEvents[ev.Event] || !validAuditScopes[ev.Scope] ||
		!validAuditOutcomes[ev.Outcome] || !validAuditReasons[ev.Reason] {
		return auditEvent{}, false
	}
	out := auditEvent{
		Time:    now.UTC().Format("2006-01-02T15:04:05.000Z"),
		Event:   ev.Event,
		Scope:   ev.Scope,
		Outcome: ev.Outcome,
		Reason:  ev.Reason,
	}
	if ev.Peer != "" {
		if ip, err := netip.ParseAddr(ev.Peer); err == nil {
			out.Peer = ip.Unmap().WithZone("").String()
		}
	}
	if len(ev.Changes) > 0 {
		clean := make(map[string]string, len(ev.Changes))
		for k, v := range ev.Changes {
			if auditChangeKeyPattern.MatchString(k) && auditChangeValPattern.MatchString(v) {
				clean[k] = v
			}
		}
		if len(clean) > 0 {
			out.Changes = clean
		}
	}
	return out, true
}

// auditLog schreibt fortlaufende Ereignisse als JSONL (Modus 0600) in
// ~/.local/share/lildashboard/log/events.jsonl mit Größenbegrenzung und Rotation.
type auditLog struct {
	dir        string
	path       string
	maxBytes   int64
	maxBackups int
	now        func() time.Time

	mu     sync.Mutex
	file   *os.File
	size   int64
	closed bool
}

func openAudit(home string) (*auditLog, error) {
	if !filepath.IsAbs(home) {
		return nil, errors.New("audit log needs an absolute home directory")
	}
	dir := filepath.Join(home, ".local/share/lildashboard/log")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("expected a private log directory owned by the service user")
	}
	a := &auditLog{
		dir:        dir,
		path:       filepath.Join(dir, "events.jsonl"),
		maxBytes:   auditMaxFileBytes,
		maxBackups: auditMaxBackups,
		now:        time.Now,
	}
	if err := a.openActiveLocked(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *auditLog) backupPath(n int) string {
	return filepath.Join(a.dir, "events."+strconv.Itoa(n)+".jsonl")
}

func checkPrivateLogFile(path string) (int64, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return 0, true, errors.New("expected a private log file owned by the service user")
	}
	return fi.Size(), true, nil
}

func (a *auditLog) openActiveLocked() error {
	size, exists, err := checkPrivateLogFile(a.path)
	if err != nil {
		return err
	}
	if !exists {
		size = 0
	}
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	a.file = f
	a.size = size
	return nil
}

func (a *auditLog) rotateLocked() error {
	if a.file != nil {
		_ = a.file.Close()
		a.file = nil
	}
	if a.maxBackups > 0 {
		_ = os.Remove(a.backupPath(a.maxBackups))
		for i := a.maxBackups - 1; i >= 1; i-- {
			src, dst := a.backupPath(i), a.backupPath(i+1)
			if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := os.Rename(a.path, a.backupPath(1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		_ = os.Remove(a.path)
	}
	return a.openActiveLocked()
}

func (a *auditLog) record(ev auditEvent) {
	if a == nil {
		return
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	clean, ok := sanitizeAuditEvent(ev, now)
	if !ok {
		return
	}
	line, err := json.Marshal(clean)
	if err != nil || bytes.ContainsAny(line, "\r\n") {
		return
	}
	line = append(line, '\n')
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	if a.file == nil {
		if err := a.openActiveLocked(); err != nil {
			return
		}
	}
	if a.maxBytes > 0 && a.size > 0 && a.size+int64(len(line)) > a.maxBytes {
		if err := a.rotateLocked(); err != nil {
			return
		}
	}
	n, err := a.file.Write(line)
	if err == nil {
		a.size += int64(n)
	}
}

func (a *auditLog) close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.closed = true
	if a.file != nil {
		_ = a.file.Close()
		a.file = nil
	}
	a.mu.Unlock()
}

func (a *auditLog) readFileEvents(path string, capBytes int64) []auditEvent {
	size, exists, err := checkPrivateLogFile(path)
	if err != nil || !exists || size == 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if capBytes <= 0 {
		capBytes = auditMaxFileBytes
	}
	raw, err := io.ReadAll(io.LimitReader(f, capBytes+4096))
	if err != nil {
		return nil
	}
	var out []auditEvent
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 8192)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev auditEvent
		if json.Unmarshal(line, &ev) != nil || !validAuditEvents[ev.Event] || !validAuditScopes[ev.Scope] {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func (a *auditLog) recent(limit int) []auditEvent {
	if a == nil {
		return []auditEvent{}
	}
	if limit <= 0 {
		limit = auditDefaultLimit
	}
	if limit > auditMaxLimit {
		limit = auditMaxLimit
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	capBytes := a.maxBytes
	paths := make([]string, 0, a.maxBackups+1)
	paths = append(paths, a.path)
	for i := 1; i <= a.maxBackups; i++ {
		paths = append(paths, a.backupPath(i))
	}

	entries := make([]auditEvent, 0, min(limit, 32))
	for _, p := range paths {
		if len(entries) >= limit {
			break
		}
		list := a.readFileEvents(p, capBytes)
		slices.Reverse(list)
		for _, ev := range list {
			entries = append(entries, ev)
			if len(entries) >= limit {
				break
			}
		}
	}
	return entries
}

func (a *auditLog) handleGet(gate *terminalServer, auth *authStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkGet(w, r, "/api/log"); !ok {
			return
		}
		if auth == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, rec, _, present, valid := auth.lookup(r)
		if !valid {
			if present {
				clearSessionCookie(w, r)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !rec.Chat && auth.hasChat {
			http.Error(w, "chat login required", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Entries    []auditEvent `json:"entries"`
			MaxBytes   int64        `json:"maxBytes"`
			MaxBackups int          `json:"maxBackups"`
		}{
			Entries:    a.recent(auditDefaultLimit),
			MaxBytes:   a.maxBytes,
			MaxBackups: a.maxBackups,
		})
	}
}
