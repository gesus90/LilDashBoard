package main

import (
	"bufio"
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
	"strings"
	"sync"
	"time"
)

const (
	auditMaxFileBytes = 256 << 10 // 256 KiB je Datei
	auditMaxBackups   = 3         // gesamt höchstens ~1 MiB (aktiv + 3 Rotationen)
	auditShown        = 100       // Einträge in den Einstellungen
)

var (
	auditEvents = words("chat.login chat.login_failed chat.logout chat.expired chat.code chat.deleted terminal.start terminal.login " +
		"terminal.login_failed terminal.logout terminal.expired settings.changed settings.migrated")
	auditScopes   = words("chat terminal settings")
	auditOutcomes = words("ok failed rate_limited expired")
	auditReasons  = words("invalid_code invalid_request rate_limit limit ssh_start ssh_auth_or_conn ssh_exit closed logout revoked " +
		"devices idle shortened restart error session_days")
	auditChangeKeyPattern = regexp.MustCompile(`^[a-z][a-zA-Z0-9._]{0,31}$`)
	auditChangeValPattern = regexp.MustCompile(`^[a-zA-Z0-9._:, >-]{1,64}$`)
)

func words(list string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(list) {
		out[word] = true
	}
	return out
}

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
	if !auditEvents[ev.Event] || !auditScopes[ev.Scope] || ev.Outcome != "" && !auditOutcomes[ev.Outcome] || ev.Reason != "" && !auditReasons[ev.Reason] {
		return auditEvent{}, false
	}
	ev.Time = now.UTC().Format("2006-01-02T15:04:05.000Z")
	ip, _ := netip.ParseAddr(ev.Peer)
	ev.Peer = peerString(ip)
	changes := map[string]string{}
	for k, v := range ev.Changes {
		if auditChangeKeyPattern.MatchString(k) && auditChangeValPattern.MatchString(v) {
			changes[k] = v
		}
	}
	ev.Changes = changes // leer fehlt es im Protokoll
	return ev, true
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
	if err := privateDir(dir, "log"); err != nil {
		return nil, err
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

// auditFileSize liefert 0, wenn es die Datei noch nicht gibt.
func auditFileSize(path string) (int64, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	if !fi.Mode().IsRegular() || !private(fi) {
		return 0, errors.New("expected a private log file owned by the service user")
	}
	return fi.Size(), nil
}

func (a *auditLog) openActiveLocked() (err error) {
	if a.size, err = auditFileSize(a.path); err != nil {
		return err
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
	return nil
}

func (a *auditLog) rotateLocked() error {
	a.file.Close()
	a.file = nil
	os.Remove(a.backupPath(a.maxBackups))
	for i := a.maxBackups - 1; i >= 0; i-- {
		src := a.path
		if i > 0 {
			src = a.backupPath(i)
		}
		if err := os.Rename(src, a.backupPath(i+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return a.openActiveLocked()
}

func (a *auditLog) record(ev auditEvent) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	clean, ok := sanitizeAuditEvent(ev, a.now())
	line, err := json.Marshal(clean)
	if !ok || err != nil || a.closed {
		return
	}
	line = append(line, '\n')
	if a.file == nil && a.openActiveLocked() != nil {
		return
	}
	if a.size > 0 && a.size+int64(len(line)) > a.maxBytes && a.rotateLocked() != nil {
		return
	}
	if n, err := a.file.Write(line); err == nil {
		a.size += int64(n)
	}
}

func (a *auditLog) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	if a.file != nil {
		a.file.Close()
		a.file = nil
	}
}

func (a *auditLog) readFileEvents(path string) (out []auditEvent) {
	if size, err := auditFileSize(path); err != nil || size == 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	lines := bufio.NewScanner(io.LimitReader(f, a.maxBytes+4096))
	lines.Buffer(nil, 8192)
	for lines.Scan() {
		var ev auditEvent
		if json.Unmarshal(lines.Bytes(), &ev) == nil && auditEvents[ev.Event] && auditScopes[ev.Scope] {
			out = append(out, ev)
		}
	}
	return out
}

// recent liefert die letzten Einträge, den neuesten zuerst.
func (a *auditLog) recent(limit int) []auditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	entries := []auditEvent{}
	for i, path := 0, a.path; i <= a.maxBackups && len(entries) < limit; i++ {
		if i > 0 {
			path = a.backupPath(i)
		}
		list := a.readFileEvents(path)
		slices.Reverse(list)
		entries = append(entries, list...)
	}
	return entries[:min(len(entries), limit)]
}

func (a *auditLog) handleGet(gate *terminalServer, auth *authStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !gate.checkGet(w, r, "/api/log") {
			return
		}
		_, rec, _, ok := auth.signedIn(w, r)
		if !ok {
			return
		}
		if !rec.Chat && auth.hasChat {
			http.Error(w, "chat login required", http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Entries    []auditEvent `json:"entries"`
			MaxBytes   int64        `json:"maxBytes"`
			MaxBackups int          `json:"maxBackups"`
		}{a.recent(auditShown), a.maxBytes, a.maxBackups})
	}
}
