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
	"os/user"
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
	maxDevices            = 10 // angemeldete Browser, eine neue Anmeldung verdrängt keinen davon
	maxDeviceUsers        = 8  // Linux-Benutzer je Browser
	sessionCookieName     = "lildashboard_session"
	sessionTokenBytes     = 32
	sessionTokenLen       = 43 // base64.RawURLEncoding von 32 Byte
	unlimitedCookieMaxAge = 400 * 86400
	sessionTouchFlush     = time.Minute
	sessionSweepEvery     = 30 * time.Second
)

// Gründe, aus denen der Server einen WebSocket schließt, neben den üblichen Codes. Bei 1001,
// 4003, 4005 und 4006 verbindet sich die Seite von selbst neu.
const (
	closeNoSession = 4000 // diese SSH-Sitzung gibt es hier nicht (mehr)
	closeExpired   = 4001
	closeNoStart   = 4002 // die Agenten starten nicht
	closeCrashed   = 4003 // ein Agent ist ausgefallen
	closeRenewed   = 4005 // neues Token, offene Verbindungen müssen es vorweisen
	closeRefresh   = 4006 // die Agenten starten auf Wunsch neu
	closeRevoked   = 4007 // abgemeldet, hier oder von einem anderen Gerät aus
)

var (
	sessionTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	sessionHashPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sessionDaysPattern  = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})$`)
	deviceIDPattern     = regexp.MustCompile(`^[0-9a-f]{16}$`)
	errTooManyDevices   = errors.New("too many devices")
	errSignedOut        = errors.New("signed out meanwhile")
)

type authData struct {
	Days     *int            `json:"days,omitempty"`
	Host     string          `json:"host,omitempty"` // SSH-Server, für den die Benutzer gelten, siehe bindHost
	Sessions []sessionRecord `json:"sessions,omitempty"`
}

// sessionRecord ist ein Browser. Jeder meldet sich selbst an und hat ein eigenes Token,
// von dem nur der SHA-256-Hash gespeichert wird, niemals das Token selbst. Wechselt das
// Token, bleibt die Kennung gleich.
type sessionRecord struct {
	ID       string    `json:"id,omitempty"` // öffentlich, steht in der Geräteliste
	Hash     string    `json:"hash"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"lastUsed"`
	Device   string    `json:"device,omitempty"` // grob wie "Firefox · Linux"
	Chat     bool      `json:"chat,omitempty"`   // Einmalcode, also Zugriff auf das Dienstkonto
	Terminal bool      `json:"terminal,omitempty"`
	Users    []string  `json:"users,omitempty"` // Linux-Benutzer mit geprüftem SSH-Passwort
	Secure   bool      `json:"secure,omitempty"`
}

// signedIn gilt erst nach einem Beweis. Wer nur ein Terminal geöffnet und noch kein
// Passwort eingegeben hat, sieht allein diese eine Sitzung. So ein Eintrag steht nur im
// Arbeitsspeicher, zählt nicht als Gerät und endet mit der SSH-Sitzung.
func (s sessionRecord) signedIn() bool { return s.Chat || len(s.Users) > 0 }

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
	Authenticated   bool     `json:"authenticated"`
	Pending         bool     `json:"pending,omitempty"` // Terminal offen, Passwort noch nicht geprüft
	Chat            bool     `json:"chat,omitempty"`
	CanChat         bool     `json:"canChat,omitempty"` // LilChat ist ohne Code zu öffnen
	Terminal        bool     `json:"terminal,omitempty"`
	Users           []string `json:"users,omitempty"` // Konsolen dieser Benutzer sind sichtbar
	HasChat         bool     `json:"hasChat"`
	HasTerminal     bool     `json:"hasTerminal"`
	Days            *int     `json:"days,omitempty"`
	ExpiresAt       int64    `json:"expiresAt,omitempty"`
	CanEditDuration bool     `json:"canEditDuration,omitempty"`
}

type authStore struct {
	dir            *os.File
	path           string
	account        string // Linux-Name des Dienstkontos, leer = die Konsole sagt nichts über es aus
	host           string
	hasChat        bool
	hasTerminal    bool
	settings       *settingsStore
	audit          *auditLog
	keepLegacyDays bool
	now            func() time.Time
	sweepEvery     time.Duration

	mu         sync.Mutex
	days       int
	sessions   []sessionRecord
	dirty      bool
	lastSave   time.Time
	closed     bool
	stopCh     chan struct{}
	wg         sync.WaitGroup
	onRevoke   []func(ids []string, code int)
	onDuration []func(days int)
}

// serviceAccount ist der Linux-Benutzer, mit dessen Rechten das Dashboard läuft.
func serviceAccount() string {
	if u, err := user.Current(); err == nil && u.Uid == strconv.Itoa(os.Geteuid()) && terminalUser.MatchString(u.Username) {
		return u.Username
	}
	return ""
}

func openAuth(home string, hasChat, hasTerminal bool) (*authStore, error) {
	return openAuthWithStores(home, hasChat, hasTerminal, newSettingsStore(home, nil), nil)
}

func openAuthWithStores(home string, hasChat, hasTerminal bool, settings *settingsStore, audit *auditLog) (*authStore, error) {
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
		settings:    settings,
		audit:       audit,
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

func (a *authStore) recordExpired(expired []sessionRecord, reason string) {
	if a.audit == nil {
		return
	}
	for _, s := range expired {
		if s.Chat {
			a.audit.record(auditEvent{
				Event:   "chat.expired",
				Scope:   "chat",
				Outcome: "expired",
				Reason:  reason,
			})
		}
		if s.Terminal {
			a.audit.record(auditEvent{
				Event:   "terminal.expired",
				Scope:   "terminal",
				Outcome: "expired",
				Reason:  reason,
			})
		}
	}
}

func (a *authStore) saveCurrentLocked() error {
	var data authData
	for _, s := range a.sessions {
		if s.signedIn() {
			data.Sessions = append(data.Sessions, s)
		}
		if len(s.Users) > 0 {
			data.Host = a.host
		}
	}
	if a.keepLegacyDays || a.settings == nil {
		d := a.days
		data.Days = &d
	}
	return a.saveDataLocked(data)
}

func (a *authStore) load() error {
	days := defaultSessionDays
	daysFromSettings := false
	if a.settings != nil {
		if d, ok := a.settings.sessionDays(); ok {
			days = d
			daysFromSettings = true
		}
	}
	fi, err := os.Lstat(a.path)
	if errors.Is(err, os.ErrNotExist) {
		a.days = days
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
	var parsed authData
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return errors.New("invalid session file")
	}
	if parsed.Days != nil && (*parsed.Days < 0 || *parsed.Days > maxSessionDays) || parsed.Host != "" && !sessionHashPattern.MatchString(parsed.Host) {
		return errors.New("invalid session file")
	}
	a.host = parsed.Host
	rewritten := false
	if daysFromSettings {
		if parsed.Days != nil {
			rewritten = true
		}
	} else if parsed.Days != nil {
		days = *parsed.Days
		if a.settings != nil && !a.settings.hasStorageError() {
			if _, _, err := a.settings.setSessionDays(days); err == nil {
				rewritten = true
				if a.audit != nil {
					a.audit.record(auditEvent{
						Event:   "settings.migrated",
						Scope:   "settings",
						Outcome: "ok",
						Reason:  "session_days",
						Changes: map[string]string{"sessionDays": strconv.Itoa(days)},
					})
				}
			} else {
				a.keepLegacyDays = true
			}
		} else {
			a.keepLegacyDays = true
		}
	}
	now := a.now()
	var kept, expiredIdle, expiredRestart []sessionRecord
	seen := make(map[string]bool, 2*len(parsed.Sessions))
	for _, s := range parsed.Sessions {
		if s.ID == "" { // bis v1.8.8
			if s.ID, err = newDeviceID(); err != nil {
				return err
			}
			rewritten = true
		}
		if !sessionHashPattern.MatchString(s.Hash) || !deviceIDPattern.MatchString(s.ID) || s.Created.IsZero() || s.LastUsed.IsZero() ||
			(!s.Chat && !s.Terminal) || seen[s.Hash] || seen[s.ID] || len(s.Users) > maxDeviceUsers ||
			slices.ContainsFunc(s.Users, func(name string) bool { return !terminalUser.MatchString(name) }) {
			return errors.New("invalid session record")
		}
		seen[s.Hash], seen[s.ID] = true, true
		s.Device, s.Terminal = cleanDevice(s.Device), len(s.Users) > 0
		switch {
		case s.expired(days, now):
			expiredIdle = append(expiredIdle, s)
		case !s.signedIn(): // Terminal bis v1.8.8, das Passwort wurde nie geprüft
			s.Terminal = true
			expiredRestart = append(expiredRestart, s)
		default:
			kept = append(kept, s)
		}
	}
	a.days = days
	a.sessions = kept
	a.lastSave = now
	if rewritten || len(expiredIdle) > 0 || len(expiredRestart) > 0 {
		if err := a.saveCurrentLocked(); err != nil {
			return err
		}
	}
	a.recordExpired(expiredIdle, "idle")
	a.recordExpired(expiredRestart, "restart")
	return nil
}

// bindHost nennt den Hostschlüssel des SSH-Servers, den die Konsole benutzt. Geprüfte Benutzer gelten
// nur für ihn: Auf einem anderen, etwa in einem Container, kann derselbe Name jemand anderes sein.
// Auch das Dienstkonto weist nur der SSH-Server dieses Rechners aus.
func (a *authStore) bindHost(key string) {
	sum := sha256.Sum256([]byte(key))
	host := hex.EncodeToString(sum[:])
	a.mu.Lock()
	var kept, gone []sessionRecord
	for _, s := range a.sessions {
		if len(s.Users) > 0 && a.host != host {
			gone = append(gone, sessionRecord{Terminal: true})
			s.Users, s.Terminal = nil, false
		}
		if s.signedIn() {
			kept = append(kept, s)
		}
	}
	a.sessions, a.host = kept, host
	if len(gone) > 0 {
		if err := a.storeLocked(a.now()); err != nil {
			log.Printf("auth: could not persist the new SSH host: %v", err)
		}
	}
	if a.account = ""; ownHostKey(key) {
		a.account = serviceAccount()
	}
	a.mu.Unlock()
	a.recordExpired(gone, "restart")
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
		if err := a.saveCurrentLocked(); err != nil {
			log.Printf("auth: could not flush session file: %v", err)
		} else {
			a.dirty = false
		}
	}
	a.mu.Unlock()
	a.dir.Close()
}

// addRevokeHook meldet Geräte, deren Anmeldung endete, kleiner wurde oder ein neues Token hat.
func (a *authStore) addRevokeHook(fn func(ids []string, code int)) {
	a.mu.Lock()
	a.onRevoke = append(a.onRevoke, fn)
	a.mu.Unlock()
}

func (a *authStore) addDurationHook(fn func(days int)) {
	a.mu.Lock()
	a.onDuration = append(a.onDuration, fn)
	a.mu.Unlock()
}

func (a *authStore) notifyRevoke(ids []string, code int) {
	if len(ids) == 0 {
		return
	}
	a.mu.Lock()
	hooks := slices.Clone(a.onRevoke)
	a.mu.Unlock()
	for _, fn := range hooks {
		fn(ids, code)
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

func newDeviceID() (string, error) {
	var raw [8]byte
	_, err := rand.Read(raw[:])
	return hex.EncodeToString(raw[:]), err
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

// indexLocked sucht nach der Kennung, die bei einem neuen Token gleich bleibt.
func (a *authStore) indexLocked(id string) int {
	return slices.IndexFunc(a.sessions, func(s sessionRecord) bool { return id != "" && s.ID == id })
}

func sessionCookie(r *http.Request, token string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/api",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
	}
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	http.SetCookie(w, sessionCookie(r, token, maxAge))
}

// Nur beim Abmelden und für abgelaufene Anmeldungen. Ein unbekanntes Token kann gerade erst
// durch ein neues ersetzt worden sein, und der Browser hätte es dann mit gelöscht.
func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, sessionCookie(r, "", -1))
}

// accounts sind die Linux-Benutzer, für die sich dieses Gerät ausgewiesen hat. Den
// Einmalcode kann nur das Dienstkonto lesen, er steht deshalb für dieses.
func (a *authStore) accounts(rec sessionRecord) []string {
	list := slices.Clone(rec.Users)
	if rec.Chat && a.account != "" && !slices.Contains(list, a.account) {
		list = append(list, a.account)
	}
	return list
}

func (a *authStore) may(rec sessionRecord, name string) bool {
	return slices.Contains(a.accounts(rec), name)
}

// ownsChat: Dieses Gerät gehört dem Dienstkonto, mit dessen Rechten LilChat arbeitet.
func (a *authStore) ownsChat(rec sessionRecord) bool { return rec.Chat || a.may(rec, a.account) }

// sameUser gilt für Geräte desselben Benutzers. Nur sie sehen einander und dürfen
// einander abmelden.
func (a *authStore) sameUser(x, y sessionRecord) bool {
	return x.Chat && y.Chat || slices.ContainsFunc(a.accounts(x), func(name string) bool { return a.may(y, name) })
}

func (a *authStore) infoFor(rec sessionRecord, days int) sessionInfo {
	return sessionInfo{
		Authenticated:   rec.signedIn(),
		Pending:         !rec.signedIn(),
		Chat:            rec.Chat,
		CanChat:         a.hasChat && !rec.Chat && a.ownsChat(rec),
		Terminal:        rec.Terminal,
		Users:           a.accounts(rec),
		HasChat:         a.hasChat,
		HasTerminal:     a.hasTerminal,
		Days:            &days,
		ExpiresAt:       rec.expiresAt(days),
		CanEditDuration: rec.signedIn() && (rec.Chat || !a.hasChat),
	}
}

// storeLocked speichert den aktuellen Stand. Nach einem Fehler versucht es sweep erneut.
func (a *authStore) storeLocked(now time.Time) error {
	if err := a.saveCurrentLocked(); err != nil {
		a.dirty = true
		return err
	}
	a.dirty, a.lastSave = false, now
	return nil
}

// lookup prüft den Cookie ohne LastUsed zu verschieben (passive Statusabfragen).
func (a *authStore) lookup(r *http.Request) (token string, rec sessionRecord, days int, ok bool) {
	token, hash, _ := readSessionCookie(r)
	if hash == "" {
		return "", sessionRecord{}, 0, false
	}
	a.mu.Lock()
	idx := a.findLocked(hash)
	if idx < 0 {
		a.mu.Unlock()
		return "", sessionRecord{}, 0, false
	}
	rec, days = a.sessions[idx], a.days
	a.mu.Unlock()
	if rec.Secure && r.TLS == nil {
		return "", sessionRecord{}, 0, false
	}
	if now := a.now(); rec.expired(days, now) {
		a.expireIfNeeded(rec.ID, now)
		return "", sessionRecord{}, 0, false
	}
	return token, rec, days, true
}

func (a *authStore) get(id string) (rec sessionRecord, days int, ok bool) {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := a.indexLocked(id)
	if idx < 0 {
		return sessionRecord{}, 0, false
	}
	if rec = a.sessions[idx]; rec.expired(a.days, now) {
		return sessionRecord{}, a.days, false
	}
	return rec, a.days, true
}

// touch verschiebt den gleitenden Ablauf. Zu häufiges Schreiben wird gebündelt;
// close() sichert Änderungen beim Beenden.
func (a *authStore) touch(id string, now time.Time) (rec sessionRecord, days int, ok bool) {
	a.mu.Lock()
	idx := a.indexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return sessionRecord{}, 0, false
	}
	days = a.days
	if a.sessions[idx].expired(days, now) {
		a.mu.Unlock()
		a.expireIfNeeded(id, now)
		return sessionRecord{}, days, false
	}
	a.sessions[idx].LastUsed = now
	rec = a.sessions[idx]
	a.dirty = true
	if now.Sub(a.lastSave) >= sessionTouchFlush {
		_ = a.storeLocked(now)
	}
	a.mu.Unlock()
	return rec, days, true
}

// expireIfNeeded entfernt eine abgelaufene Anmeldung und meldet, ob sie weg ist.
func (a *authStore) expireIfNeeded(id string, now time.Time) bool {
	a.mu.Lock()
	idx := a.indexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return true
	}
	victim := a.sessions[idx]
	if !victim.expired(a.days, now) {
		a.mu.Unlock()
		return false
	}
	a.sessions = slices.Delete(slices.Clone(a.sessions), idx, idx+1)
	if err := a.storeLocked(now); err != nil {
		log.Printf("auth: could not persist expired session removal: %v", err)
	}
	a.mu.Unlock()
	a.recordExpired([]sessionRecord{victim}, "idle")
	a.notifyRevoke([]string{id}, closeExpired)
	return true
}

func (a *authStore) flush() {
	a.mu.Lock()
	if a.dirty {
		_ = a.storeLocked(a.now())
	}
	a.mu.Unlock()
}

// splitLocked trennt nach einer Sitzungsdauer abgelaufene Anmeldungen ab.
func (a *authStore) splitLocked(days int, now time.Time) (kept, expired []sessionRecord) {
	for _, s := range a.sessions {
		if s.expired(days, now) {
			expired = append(expired, s)
		} else {
			kept = append(kept, s)
		}
	}
	return kept, expired
}

func (a *authStore) sweep() {
	now := a.now()
	a.mu.Lock()
	kept, expired := a.splitLocked(a.days, now)
	a.sessions = kept
	if len(expired) > 0 || (a.dirty && now.Sub(a.lastSave) >= sessionTouchFlush) {
		if err := a.storeLocked(now); err != nil {
			log.Printf("auth: could not persist session sweep: %v", err)
		}
	}
	a.mu.Unlock()
	a.recordExpired(expired, "idle")
	a.notifyRevoke(deviceIDs(expired), closeExpired)
}

func deviceIDs(list []sessionRecord) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}

func (a *authStore) devicesLocked(now time.Time) (n int) {
	for _, s := range a.sessions {
		if s.signedIn() && !s.expired(a.days, now) {
			n++
		}
	}
	return n
}

// anyChat meldet, ob noch ein Gerät für LilChat angemeldet ist.
func (a *authStore) anyChat() bool {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(a.sessions, func(s sessionRecord) bool { return s.Chat && !s.expired(a.days, now) })
}

// room meldet, ob sich dieser Browser noch anmelden kann.
func (a *authStore) room(r *http.Request) bool {
	if _, rec, _, ok := a.lookup(r); ok && rec.signedIn() {
		return true
	}
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.devicesLocked(now) < maxDevices
}

// enroll meldet diesen Browser an oder erweitert seine Anmeldung. Er bekommt immer ein neues
// Token, damit ein untergeschobenes wertlos wird (Session-Fixation), und offene Verbindungen
// müssen sich damit neu ausweisen. Ist kein Platz mehr, verdrängt er kein anderes Gerät. Wer LilChat
// ohne Code öffnet (owner), muss genau in diesem Augenblick noch angemeldet sein. Sonst meldete sich
// ein Gerät, das gerade abgemeldet wird, damit selbst wieder an.
func (a *authStore) enroll(w http.ResponseWriter, r *http.Request, chat, owner bool) (rec sessionRecord, days int, err error) {
	token, hash, err := generateSessionToken()
	if err != nil {
		return sessionRecord{}, 0, err
	}
	id, err := newDeviceID()
	if err != nil {
		return sessionRecord{}, 0, err
	}
	now := a.now()
	_, old, _ := readSessionCookie(r)
	rec = sessionRecord{ID: id, Created: now, Device: deviceName(r.UserAgent())}
	a.mu.Lock()
	known, orig, next := false, a.sessions, slices.Clone(a.sessions)
	if idx := a.findLocked(old); old != "" && idx >= 0 {
		if s := a.sessions[idx]; (!s.Secure || r.TLS != nil) && !s.expired(a.days, now) {
			rec, known = s, true
			next = slices.Delete(next, idx, idx+1)
		}
	}
	if owner && !(known && a.ownsChat(rec)) {
		a.mu.Unlock()
		return sessionRecord{}, 0, errSignedOut
	}
	fresh := !rec.signedIn()
	rec.Hash, rec.LastUsed = hash, now
	rec.Secure = rec.Secure || r.TLS != nil
	rec.Chat = rec.Chat || chat
	if fresh && rec.signedIn() && a.devicesLocked(now) >= maxDevices {
		a.mu.Unlock()
		return sessionRecord{}, 0, errTooManyDevices
	}
	a.sessions = append(next, rec)
	days = a.days
	if err := a.storeLocked(now); err != nil {
		a.sessions = orig
		a.mu.Unlock()
		return sessionRecord{}, 0, err
	}
	a.mu.Unlock()
	if known {
		a.notifyRevoke([]string{rec.ID}, closeRenewed)
	}
	setSessionCookie(w, r, token, rec.cookieMaxAge(days, now))
	return rec, days, nil
}

// startTerminal liefert den Eintrag, zu dem eine neue SSH-Sitzung gehört. Gleich gibt jemand
// darin das Passwort von name ein. Nur wenn sich dieser Browser dafür schon ausgewiesen hat,
// behält er sein Token.
func (a *authStore) startTerminal(w http.ResponseWriter, r *http.Request, name string) (rec sessionRecord, err error) {
	if token, rec, _, ok := a.lookup(r); ok && a.may(rec, name) {
		now := a.now()
		if rec, days, ok := a.touch(rec.ID, now); ok {
			setSessionCookie(w, r, token, rec.cookieMaxAge(days, now))
			return rec, nil
		}
	}
	rec, _, err = a.enroll(w, r, false, false)
	return rec, err
}

// prove hält fest, dass auf diesem Gerät das SSH-Passwort von name eingegeben wurde. Erst
// damit ist es angemeldet und wird gespeichert. first gilt beim ersten Mal. War es beim Start der
// Sitzung schon für name angemeldet (known) und ist es nicht mehr, bekommt es nichts zurück: Die
// Abfrage sehen dann nur noch andere Geräte, und von dort kam das Passwort.
func (a *authStore) prove(id, name string, known bool) (first bool, err error) {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	idx := a.indexLocked(id)
	if known && (idx < 0 || !a.may(a.sessions[idx], name)) {
		return false, nil
	}
	if idx < 0 {
		return false, errors.New("login is gone")
	}
	rec := a.sessions[idx]
	if slices.Contains(rec.Users, name) {
		return false, nil
	}
	if !rec.signedIn() && a.devicesLocked(now) >= maxDevices {
		return false, errTooManyDevices
	}
	if len(rec.Users) >= maxDeviceUsers {
		return false, errors.New("too many users on this device")
	}
	rec.Users = append(slices.Clone(rec.Users), name)
	rec.Terminal, rec.LastUsed = true, now
	orig := a.sessions
	a.sessions = slices.Clone(orig)
	a.sessions[idx] = rec
	if err := a.storeLocked(now); err != nil {
		a.sessions = orig
		return false, err
	}
	return true, nil
}

// revoke beendet die Anmeldung eines Geräts. Auch wenn das Speichern scheitert, gilt das
// Token ab sofort nicht mehr.
func (a *authStore) revoke(id string, code int) (sessionRecord, bool) {
	return a.reduce(id, code, func(rec *sessionRecord) bool {
		rec.Chat, rec.Users = false, nil
		return true
	})
}

// dropUnproven entfernt den Eintrag eines Browsers, der nie ein Passwort eingegeben hat.
func (a *authStore) dropUnproven(id string, code int) bool {
	_, ok := a.reduce(id, code, func(rec *sessionRecord) bool { return !rec.signedIn() })
	return ok
}

// dismiss meldet für by ein anderes Gerät desselben Benutzers ab. Hat sich dort auch noch
// ein anderer Linux-Benutzer angemeldet, bleibt dessen Teil bestehen.
func (a *authStore) dismiss(by sessionRecord, id string) (gone sessionRecord, ok bool) {
	return a.reduce(id, closeRevoked, func(rec *sessionRecord) bool {
		if !rec.signedIn() || !a.sameUser(by, *rec) {
			return false
		}
		if a.ownsChat(by) {
			rec.Chat = false
		}
		rec.Users = slices.DeleteFunc(slices.Clone(rec.Users), func(name string) bool { return a.may(by, name) })
		return true
	})
}

// reduce nimmt einem Gerät Rechte. Bleibt keines übrig, verschwindet der Eintrag. gone nennt,
// was entfallen ist.
func (a *authStore) reduce(id string, code int, change func(*sessionRecord) bool) (gone sessionRecord, ok bool) {
	now := a.now()
	a.mu.Lock()
	idx := a.indexLocked(id)
	if idx < 0 {
		a.mu.Unlock()
		return sessionRecord{}, false
	}
	gone = a.sessions[idx]
	rest := gone
	if !change(&rest) {
		a.mu.Unlock()
		return sessionRecord{}, false
	}
	next := slices.Clone(a.sessions)
	if rest.Terminal = len(rest.Users) > 0; rest.signedIn() {
		next[idx] = rest
	} else {
		next = slices.Delete(next, idx, idx+1)
	}
	a.sessions = next
	if err := a.storeLocked(now); err != nil {
		log.Printf("auth: could not persist revocation: %v", err)
	}
	a.mu.Unlock()
	gone.Chat = gone.Chat && !rest.Chat
	gone.Users = slices.DeleteFunc(slices.Clone(gone.Users), func(name string) bool { return slices.Contains(rest.Users, name) })
	gone.Terminal = len(gone.Users) > 0
	a.notifyRevoke([]string{id}, code)
	return gone, true
}

func (a *authStore) setDays(days int) error {
	if days < 0 || days > maxSessionDays {
		return errors.New("days must be between 0 and 365")
	}
	if a.settings != nil {
		if _, _, err := a.settings.setSessionDays(days); err != nil {
			return err
		}
	}
	now := a.now()
	a.mu.Lock()
	kept, expired := a.splitLocked(days, now)
	origDays, origSessions, origKeep := a.days, a.sessions, a.keepLegacyDays
	a.days = days
	a.sessions = kept
	if a.settings != nil {
		a.keepLegacyDays = false
	}
	if err := a.storeLocked(now); err != nil {
		a.days, a.sessions, a.keepLegacyDays = origDays, origSessions, origKeep
		a.mu.Unlock()
		return err
	}
	a.mu.Unlock()
	a.recordExpired(expired, "shortened")
	a.notifyRevoke(deviceIDs(expired), closeExpired)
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

// signedIn liefert das angemeldete Gerät hinter einer Anfrage, sonst antwortet es mit 401.
func (a *authStore) signedIn(w http.ResponseWriter, r *http.Request) (token string, rec sessionRecord, days int, ok bool) {
	if a != nil {
		if token, rec, days, ok = a.lookup(r); ok && rec.signedIn() {
			return token, rec, days, true
		}
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
	return "", sessionRecord{}, 0, false
}

func (a *authStore) handleStatus(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkGet(w, r, "/api/session"); !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		token, rec, days, ok := a.lookup(r)
		if !ok {
			json.NewEncoder(w).Encode(sessionInfo{HasChat: a.hasChat, HasTerminal: a.hasTerminal})
			return
		}
		if rec.Device == "" {
			a.describe(rec.ID, deviceName(r.UserAgent()))
		}
		setSessionCookie(w, r, token, rec.cookieMaxAge(days, a.now()))
		json.NewEncoder(w).Encode(a.infoFor(rec, days))
	}
}

// describe ergänzt den Namen eines Geräts, das sich vor v1.8.9 angemeldet hat.
func (a *authStore) describe(id, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if idx := a.indexLocked(id); idx >= 0 && name != "" {
		a.sessions[idx].Device, a.dirty = name, true
	}
}

func (a *authStore) handleDuration(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, ok := gate.checkMutate(w, r, "/api/session/duration")
		if !ok {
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
		token, rec, oldDays, ok := a.signedIn(w, r)
		if !ok {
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
		if oldDays != days {
			a.audit.record(auditEvent{
				Event:   "settings.changed",
				Scope:   "settings",
				Outcome: "ok",
				Peer:    peerString(ip),
				Changes: map[string]string{
					"sessionDays": formatTransition(strconv.Itoa(oldDays), strconv.Itoa(days), true),
				},
			})
		}
		// Prüfen, ob die eigene Sitzung durch das Verkürzen sofort abgelaufen ist.
		rec, days, stillValid := a.get(rec.ID)
		w.Header().Set("Content-Type", "application/json")
		if !stillValid {
			clearSessionCookie(w, r)
			json.NewEncoder(w).Encode(sessionInfo{HasChat: a.hasChat, HasTerminal: a.hasTerminal})
			return
		}
		setSessionCookie(w, r, token, rec.cookieMaxAge(days, a.now()))
		json.NewEncoder(w).Encode(a.infoFor(rec, days))
	}
}

func (a *authStore) handleLogout(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, ok := gate.checkMutate(w, r, "/api/logout")
		if !ok || !emptyObject(w, r) {
			return
		}
		if _, rec, _, ok := a.lookup(r); ok {
			if gone, ok := a.revoke(rec.ID, closeRevoked); ok {
				a.recordLogout(gone, peerString(ip), "logout")
			}
		}
		clearSessionCookie(w, r)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *authStore) recordLogout(gone sessionRecord, peer, reason string) {
	if gone.Chat {
		a.audit.record(auditEvent{Event: "chat.logout", Scope: "chat", Outcome: "ok", Peer: peer, Reason: reason})
	}
	if gone.Terminal {
		a.audit.record(auditEvent{Event: "terminal.logout", Scope: "terminal", Outcome: "ok", Peer: peer, Reason: reason})
	}
}

// emptyObject nimmt nur {} an, für Aufrufe ohne Angaben.
func emptyObject(w http.ResponseWriter, r *http.Request) bool {
	body, ok := readStrictJSON(w, r, 64)
	if ok && !bytes.Equal(bytes.TrimSpace(body), []byte("{}")) {
		http.Error(w, "no parameters allowed", http.StatusBadRequest)
		return false
	}
	return ok
}
