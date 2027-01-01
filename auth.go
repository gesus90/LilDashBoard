package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultSessionDays    = 5
	maxSessionDays        = 365
	maxStoredSessions     = 32
	sessionCookieName     = "lildashboard_session"
	sessionTokenBytes     = 32
	sessionTokenLen       = 43 // base64.RawURLEncoding von 32 Byte
	unlimitedCookieMaxAge = 400 * 86400
	sessionTouchFlush     = time.Minute
	sessionSweepEvery     = 30 * time.Second
)

var (
	sessionTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	sessionHashPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sessionDaysPattern  = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
)

type authData struct {
	Days     int             `json:"days"`
	Sessions []sessionRecord `json:"sessions,omitempty"`
}

// Nur der SHA-256-Hash des Sitzungstokens wird gespeichert, niemals das Token selbst.
type sessionRecord struct {
	Hash     string    `json:"hash"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed"`
	Chat     bool      `json:"chat,omitempty"`
	Terminal bool      `json:"terminal,omitempty"`
	Secure   bool      `json:"secure,omitempty"`
}

func (s sessionRecord) expired(days int, now time.Time) bool {
	if days == 0 {
		return false
	}
	return !now.Before(s.LastUsed.Add(time.Duration(days) * 24 * time.Hour))
}

func (s sessionRecord) expiresAt(days int) int64 {
	if days == 0 {
		return 0
	}
	return s.LastUsed.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
}

func (s sessionRecord) cookieMaxAge(days int, now time.Time) int {
	if days == 0 {
		return unlimitedCookieMaxAge
	}
	rem := int(s.LastUsed.Add(time.Duration(days) * 24 * time.Hour).Sub(now).Seconds())
	if rem < 1 {
		return 1
	}
	limit := days * 86400
	if rem > limit {
		return limit
	}
	return rem
}

type sessionInfo struct {
	Authenticated   bool  `json:"authenticated"`
	Chat            bool  `json:"chat,omitempty"`
	Terminal        bool  `json:"terminal,omitempty"`
	HasChat         bool  `json:"hasChat"`
	HasTerminal     bool  `json:"hasTerminal"`
	Days            *int  `json:"days,omitempty"`
	ExpiresAt       int64 `json:"expiresAt,omitempty"`
	CanEditDuration bool  `json:"canEditDuration,omitempty"`
	StorageError    bool  `json:"storageError,omitempty"`
}

type authStore struct {
	dir         *os.File
	path        string
	hasChat     bool
	hasTerminal bool
	now         func() time.Time
	sweepEvery  time.Duration

	mu         sync.Mutex
	days       int
	sessions   []sessionRecord
	dirty      bool
	lastSave   time.Time
	closed     bool
	stopCh     chan struct{}
	wg         sync.WaitGroup
	onRevoke   []func(hashes []string, code int)
	onDuration []func(days int)
}

func openAuth(home string, hasChat, hasTerminal bool) (*authStore, error) {
	if !filepath.IsAbs(home) {
		return nil, errors.New("session store needs an absolute home directory")
	}
	base := filepath.Join(home, ".local/share/lildashboard/auth")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(base)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("expected a private auth directory owned by the service user")
	}
	dir, err := os.Open(base)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, errors.New("auth directory already in use")
	}
	a := &authStore{
		dir:         dir,
		path:        filepath.Join(base, "sessions.json"),
		hasChat:     hasChat,
		hasTerminal: hasTerminal,
		now:         time.Now,
		sweepEvery:  sessionSweepEvery,
		days:        defaultSessionDays,
		stopCh:      make(chan struct{}),
	}
	if err := a.load(); err != nil {
		dir.Close()
		return nil, err
	}
	a.startSweeper()
	return a, nil
}

func (a *authStore) startSweeper() {
	if a.sweepEvery <= 0 {
		return
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		tick := time.NewTicker(a.sweepEvery)
		defer tick.Stop()
		for {
			select {
			case <-a.stopCh:
				return
			case <-tick.C:
				a.sweep()
			}
		}
	}()
}

func (a *authStore) load() error {
	fi, err := os.Lstat(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("expected a private session file owned by the service user")
	}
	f, err := os.Open(a.path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil || len(raw) >= 1<<20 {
		return errors.New("could not read session file")
	}
	var parsed struct {
		Days     *int            `json:"days"`
		Sessions []sessionRecord `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Days == nil || *parsed.Days < 0 || *parsed.Days > maxSessionDays {
		return errors.New("invalid session file")
	}
	now := a.now()
	days := *parsed.Days
	var kept []sessionRecord
	pruned := false
	seen := make(map[string]bool, len(parsed.Sessions))
	for _, s := range parsed.Sessions {
		if !sessionHashPattern.MatchString(s.Hash) || s.Created.IsZero() || s.LastUsed.IsZero() || (!s.Chat && !s.Terminal) || seen[s.Hash] {
			return errors.New("invalid session record")
		}
		seen[s.Hash] = true
		// SSH-Sitzungen enden bei einem Dienst-Neustart; reine Terminal-Tokens
		// ohne LilChat-Anmeldung werden deshalb beim Start verworfen.
		if s.expired(days, now) || !s.Chat {
			pruned = true
			continue
		}
		kept = append(kept, s)
	}
	a.days = days
	a.sessions = kept
	a.lastSave = now
	if pruned {
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
			return err
		}
	}
	return nil
}

func (a *authStore) saveDataLocked(data authData) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(a.dir.Name(), ".sessions-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.Write(append(raw, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return err
	}
	_ = a.dir.Sync()
	return nil
}

func (a *authStore) close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	close(a.stopCh)
	a.mu.Unlock()
	a.wg.Wait()
	a.mu.Lock()
	if a.dirty {
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
			log.Printf("auth: could not flush session file: %v", err)
		} else {
			a.dirty = false
		}
	}
	a.mu.Unlock()
	a.dir.Close()
}

func (a *authStore) addRevokeHook(fn func(hashes []string, code int)) {
	a.mu.Lock()
	a.onRevoke = append(a.onRevoke, fn)
	a.mu.Unlock()
}

func (a *authStore) addDurationHook(fn func(days int)) {
	a.mu.Lock()
	a.onDuration = append(a.onDuration, fn)
	a.mu.Unlock()
}

func (a *authStore) notifyRevoke(hashes []string, code int) {
	if len(hashes) == 0 {
		return
	}
	a.mu.Lock()
	hooks := slices.Clone(a.onRevoke)
	a.mu.Unlock()
	for _, fn := range hooks {
		fn(hashes, code)
	}
}

func (a *authStore) notifyDuration(days int) {
	a.mu.Lock()
	hooks := slices.Clone(a.onDuration)
	a.mu.Unlock()
	for _, fn := range hooks {
		fn(days)
	}
}

func generateSessionToken() (token, hash string, err error) {
	var raw [sessionTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(raw[:])
	return token, hashSessionToken(token), nil
}

func hashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func readSessionCookie(r *http.Request) (token, hash string, present bool) {
	var found []*http.Cookie
	for _, c := range r.Cookies() {
		if c.Name == sessionCookieName {
			found = append(found, c)
		}
	}
	if len(found) == 0 {
		return "", "", false
	}
	if len(found) != 1 || !sessionTokenPattern.MatchString(found[0].Value) {
		return "", "", true
	}
	return found[0].Value, hashSessionToken(found[0].Value), true
}

func (a *authStore) findLocked(hash string) int {
	found := -1
	hb := []byte(hash)
	for i := range a.sessions {
		if subtle.ConstantTimeCompare([]byte(a.sessions[i].Hash), hb) == 1 {
			found = i
		}
	}
	return found
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/api",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	})
}

func (a *authStore) infoFor(rec sessionRecord, days int) sessionInfo {
	return sessionInfo{
		Authenticated:   true,
		Chat:            rec.Chat,
		Terminal:        rec.Terminal,
		HasChat:         a.hasChat,
		HasTerminal:     a.hasTerminal,
		Days:            &days,
		ExpiresAt:       rec.expiresAt(days),
		CanEditDuration: rec.Chat || (!a.hasChat && rec.Terminal),
	}
}

// lookup prüft den Cookie ohne LastUsed zu verschieben (passive Statusabfragen).
func (a *authStore) lookup(r *http.Request) (token string, rec sessionRecord, days int, present, ok bool) {
	token, hash, present := readSessionCookie(r)
	if hash == "" {
		return "", sessionRecord{}, 0, present, false
	}
	now := a.now()
	var expired []string
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return "", sessionRecord{}, 0, true, false
	}
	candidate := a.sessions[idx]
	days = a.days
	if candidate.Secure && r.TLS == nil {
		a.mu.Unlock()
		return "", sessionRecord{}, 0, true, false
	}
	if candidate.expired(days, now) {
		a.sessions = slices.Delete(a.sessions, idx, idx+1)
		expired = []string{candidate.Hash}
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
			log.Printf("auth: could not persist expired session removal: %v", err)
			a.dirty = true
		} else {
			a.dirty = false
			a.lastSave = now
		}
		a.mu.Unlock()
		a.notifyRevoke(expired, 4001)
		return "", sessionRecord{}, 0, true, false
	}
	a.mu.Unlock()
	return token, candidate, days, true, true
}

func (a *authStore) get(hash string) (rec sessionRecord, days int, ok bool) {
	if hash == "" {
		return sessionRecord{}, 0, false
	}
	now := a.now()
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return sessionRecord{}, 0, false
	}
	rec, days = a.sessions[idx], a.days
	a.mu.Unlock()
	if rec.expired(days, now) {
		return sessionRecord{}, days, false
	}
	return rec, days, true
}

// touch verschiebt den gleitenden Ablauf. Zu häufiges Schreiben wird gebündelt;
// close() sichert Änderungen beim Beenden.
func (a *authStore) touch(hash string, now time.Time) (rec sessionRecord, days int, ok bool) {
	if hash == "" {
		return sessionRecord{}, 0, false
	}
	var expired []string
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return sessionRecord{}, 0, false
	}
	days = a.days
	if a.sessions[idx].expired(days, now) {
		expired = []string{a.sessions[idx].Hash}
		a.sessions = slices.Delete(a.sessions, idx, idx+1)
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
			a.dirty = true
		} else {
			a.dirty = false
			a.lastSave = now
		}
		a.mu.Unlock()
		a.notifyRevoke(expired, 4001)
		return sessionRecord{}, days, false
	}
	a.sessions[idx].LastUsed = now
	rec = a.sessions[idx]
	a.dirty = true
	if now.Sub(a.lastSave) >= sessionTouchFlush {
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err == nil {
			a.dirty = false
			a.lastSave = now
		}
	}
	a.mu.Unlock()
	return rec, days, true
}

func (a *authStore) expireIfNeeded(hash string, now time.Time) bool {
	var expired []string
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return true
	}
	if !a.sessions[idx].expired(a.days, now) {
		a.mu.Unlock()
		return false
	}
	expired = []string{a.sessions[idx].Hash}
	a.sessions = slices.Delete(a.sessions, idx, idx+1)
	if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
		a.dirty = true
	} else {
		a.dirty = false
		a.lastSave = now
	}
	a.mu.Unlock()
	a.notifyRevoke(expired, 4001)
	return true
}

func (a *authStore) flush() {
	a.mu.Lock()
	if a.dirty {
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err == nil {
			a.dirty = false
			a.lastSave = a.now()
		}
	}
	a.mu.Unlock()
}

func (a *authStore) sweep() {
	now := a.now()
	var expired []string
	a.mu.Lock()
	kept := a.sessions[:0:0]
	for _, s := range a.sessions {
		if s.expired(a.days, now) {
			expired = append(expired, s.Hash)
			continue
		}
		kept = append(kept, s)
	}
	changed := len(expired) > 0
	if changed || (a.dirty && now.Sub(a.lastSave) >= sessionTouchFlush) {
		if err := a.saveDataLocked(authData{Days: a.days, Sessions: kept}); err != nil {
			log.Printf("auth: could not persist session sweep: %v", err)
			a.dirty = true
		} else {
			a.dirty = false
			a.lastSave = now
		}
	}
	if changed {
		a.sessions = kept
	}
	a.mu.Unlock()
	a.notifyRevoke(expired, 4001)
}

func (a *authStore) evictLocked(now time.Time) (evicted []string) {
	kept := make([]sessionRecord, 0, len(a.sessions))
	for _, s := range a.sessions {
		if s.expired(a.days, now) {
			evicted = append(evicted, s.Hash)
			continue
		}
		kept = append(kept, s)
	}
	for len(kept) >= maxStoredSessions {
		oldest := 0
		for i := 1; i < len(kept); i++ {
			if kept[i].LastUsed.Before(kept[oldest].LastUsed) {
				oldest = i
			}
		}
		evicted = append(evicted, kept[oldest].Hash)
		kept = slices.Delete(kept, oldest, oldest+1)
	}
	a.sessions = kept
	return evicted
}

// issueChat legt nach gültigem Einmalcode immer ein neues Token an (Rotation
// gegen Session-Fixation). Ein bestehendes Terminal-Token derselben Sitzung wird ersetzt.
func (a *authStore) issueChat(w http.ResponseWriter, r *http.Request) (rec sessionRecord, days int, oldHash string, err error) {
	token, hash, err := generateSessionToken()
	if err != nil {
		return sessionRecord{}, 0, "", err
	}
	now := a.now()
	_, existingHash, _ := readSessionCookie(r)
	secure := r.TLS != nil
	var evicted []string
	a.mu.Lock()
	next := slices.Clone(a.sessions)
	hasTerminal := false
	if existingHash != "" {
		if idx := a.findLocked(existingHash); idx >= 0 {
			old := a.sessions[idx]
			if (!old.Secure || r.TLS != nil) && !old.expired(a.days, now) {
				oldHash = old.Hash
				hasTerminal = old.Terminal
				secure = secure || old.Secure
				next = slices.Delete(next, idx, idx+1)
			}
		}
	}
	// Abgelaufene Einträge und Überlauf vor dem Speichern entfernen.
	orig := a.sessions
	a.sessions = next
	evicted = a.evictLocked(now)
	rec = sessionRecord{Hash: hash, Created: now, LastUsed: now, Chat: true, Terminal: hasTerminal, Secure: secure}
	a.sessions = append(a.sessions, rec)
	days = a.days
	if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
		a.sessions = orig
		a.mu.Unlock()
		return sessionRecord{}, 0, "", err
	}
	a.dirty = false
	a.lastSave = now
	a.mu.Unlock()
	a.notifyRevoke(evicted, 4001)
	setSessionCookie(w, r, token, rec.cookieMaxAge(days, now))
	return rec, days, oldHash, nil
}

// issueOrReuseTerminal nutzt eine bestehende gültige Sitzung weiter oder legt
// eine reine Terminal-Sitzung (Chat=false) an.
func (a *authStore) issueOrReuseTerminal(w http.ResponseWriter, r *http.Request) (rec sessionRecord, days int, created bool, err error) {
	now := a.now()
	token, rec, days, _, ok := a.lookup(r)
	if ok {
		a.mu.Lock()
		idx := a.findLocked(rec.Hash)
		if idx >= 0 {
			orig := slices.Clone(a.sessions)
			a.sessions[idx].Terminal = true
			a.sessions[idx].LastUsed = now
			updated := a.sessions[idx]
			if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
				a.sessions = orig
				a.mu.Unlock()
				return sessionRecord{}, 0, false, err
			}
			a.dirty = false
			a.lastSave = now
			days = a.days
			a.mu.Unlock()
			setSessionCookie(w, r, token, updated.cookieMaxAge(days, now))
			return updated, days, false, nil
		}
		a.mu.Unlock()
	}
	token, hash, err := generateSessionToken()
	if err != nil {
		return sessionRecord{}, 0, false, err
	}
	a.mu.Lock()
	orig := slices.Clone(a.sessions)
	evicted := a.evictLocked(now)
	rec = sessionRecord{Hash: hash, Created: now, LastUsed: now, Terminal: true, Secure: r.TLS != nil}
	a.sessions = append(a.sessions, rec)
	days = a.days
	if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
		a.sessions = orig
		a.mu.Unlock()
		return sessionRecord{}, 0, false, err
	}
	a.dirty = false
	a.lastSave = now
	a.mu.Unlock()
	a.notifyRevoke(evicted, 4001)
	setSessionCookie(w, r, token, rec.cookieMaxAge(days, now))
	return rec, days, true, nil
}

func (a *authStore) revoke(hash string, code int) bool {
	if hash == "" {
		return false
	}
	now := a.now()
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return false
	}
	orig := slices.Clone(a.sessions)
	a.sessions = slices.Delete(a.sessions, idx, idx+1)
	if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
		a.sessions = orig
		a.mu.Unlock()
		log.Printf("auth: could not persist revocation: %v", err)
		return false
	}
	a.dirty = false
	a.lastSave = now
	a.mu.Unlock()
	a.notifyRevoke([]string{hash}, code)
	return true
}

func (a *authStore) revokeIfNoChat(hash string, code int) bool {
	if hash == "" {
		return false
	}
	now := a.now()
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 || a.sessions[idx].Chat {
		a.mu.Unlock()
		return false
	}
	orig := slices.Clone(a.sessions)
	a.sessions = slices.Delete(a.sessions, idx, idx+1)
	if err := a.saveDataLocked(authData{Days: a.days, Sessions: a.sessions}); err != nil {
		a.sessions = orig
		a.mu.Unlock()
		return false
	}
	a.dirty = false
	a.lastSave = now
	a.mu.Unlock()
	a.notifyRevoke([]string{hash}, code)
	return true
}

func (a *authStore) setDays(days int) error {
	if days < 0 || days > maxSessionDays {
		return errors.New("days must be between 0 and 365")
	}
	now := a.now()
	var expired []string
	a.mu.Lock()
	surviving := make([]sessionRecord, 0, len(a.sessions))
	for _, s := range a.sessions {
		if s.expired(days, now) {
			expired = append(expired, s.Hash)
			continue
		}
		surviving = append(surviving, s)
	}
	if err := a.saveDataLocked(authData{Days: days, Sessions: surviving}); err != nil {
		a.mu.Unlock()
		return err
	}
	a.days = days
	a.sessions = surviving
	a.dirty = false
	a.lastSave = now
	a.mu.Unlock()
	a.notifyRevoke(expired, 4001)
	a.notifyDuration(days)
	return nil
}

func (a *authStore) daysValue() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.days
}

// decodeDays akzeptiert exakt {"days": <Ganzzahl 0..365>}, keine Gleitkommazahlen,
// Strings, doppelten Felder oder Zusatzparameter.
func decodeDays(body []byte) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return 0, false
	}
	seen := false
	var raw json.RawMessage
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || key != "days" || seen || dec.Decode(&raw) != nil {
			return 0, false
		}
		seen = true
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF || !seen {
		return 0, false
	}
	text := strings.TrimSpace(string(raw))
	if !sessionDaysPattern.MatchString(text) {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 || n > maxSessionDays {
		return 0, false
	}
	return n, true
}

func readStrictJSON(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || len(r.Header.Values("Content-Type")) != 1 || media != "application/json" ||
		(len(params) != 0 && (len(params) != 1 || !strings.EqualFold(params["charset"], "utf-8"))) ||
		r.Header.Get("Content-Encoding") != "" {
		http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		http.Error(w, "invalid body", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return body, true
}

func (a *authStore) handleStatus(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkGet(w, r, "/api/session"); !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		token, rec, days, present, ok := a.lookup(r)
		if !ok {
			if present {
				clearSessionCookie(w, r)
			}
			json.NewEncoder(w).Encode(sessionInfo{Authenticated: false, HasChat: a.hasChat, HasTerminal: a.hasTerminal})
			return
		}
		setSessionCookie(w, r, token, rec.cookieMaxAge(days, a.now()))
		json.NewEncoder(w).Encode(a.infoFor(rec, days))
	}
}

func (a *authStore) handleDuration(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkMutate(w, r, "/api/session/duration"); !ok {
			return
		}
		body, ok := readStrictJSON(w, r, 64)
		if !ok {
			return
		}
		days, ok := decodeDays(body)
		if !ok {
			http.Error(w, "days must be an integer from 0 to 365", http.StatusBadRequest)
			return
		}
		token, rec, _, present, valid := a.lookup(r)
		if !valid {
			if present {
				clearSessionCookie(w, r)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !rec.Chat && a.hasChat {
			http.Error(w, "chat login required", http.StatusForbidden)
			return
		}
		if err := a.setDays(days); err != nil {
			http.Error(w, "could not save session duration", http.StatusInternalServerError)
			return
		}
		// Prüfen, ob die eigene Sitzung durch das Verkürzen sofort abgelaufen ist.
		rec, days, stillValid := a.get(rec.Hash)
		w.Header().Set("Content-Type", "application/json")
		if !stillValid {
			clearSessionCookie(w, r)
			json.NewEncoder(w).Encode(sessionInfo{Authenticated: false, HasChat: a.hasChat, HasTerminal: a.hasTerminal})
			return
		}
		setSessionCookie(w, r, token, rec.cookieMaxAge(days, a.now()))
		json.NewEncoder(w).Encode(a.infoFor(rec, days))
	}
}

func (a *authStore) handleLogout(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkMutate(w, r, "/api/logout"); !ok {
			return
		}
		body, ok := readStrictJSON(w, r, 64)
		if !ok {
			return
		}
		if !bytes.Equal(bytes.TrimSpace(body), []byte("{}")) {
			http.Error(w, "no parameters allowed", http.StatusBadRequest)
			return
		}
		_, hash, _ := readSessionCookie(r)
		if hash != "" {
			a.revoke(hash, 1000)
		}
		clearSessionCookie(w, r)
		w.WriteHeader(http.StatusNoContent)
	}
}
