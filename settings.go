package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
)

const (
	settingsFileVersion = 1
	settingsMaxBytes    = 1 << 20
)

var (
	errInvalidSettings = errors.New("invalid settings")
	errCorruptSettings = errors.New("settings file is corrupt")
	errNoHome          = errors.New("no home directory")
	validProcessCols   = []string{"pid", "name", "user", "cpu", "ram", "state", "threads", "age"}
)

type processPrefs struct {
	By     string `json:"by"`
	Dir    int    `json:"dir"`
	Kernel bool   `json:"kernel"`
}

type terminalPrefs struct {
	Mono bool `json:"mono"`
}

// uiSettings hält nur die auf allen Geräten geteilten Bedienvorlieben, nil heißt unverändert oder
// nie gewählt. Sitzungsdauer und unbekannte Felder bleiben hier außen vor.
type uiSettings struct {
	Lang         *string        `json:"lang,omitempty"`
	Theme        *string        `json:"theme,omitempty"` // Hell, Dunkel oder System
	Design       *string        `json:"design,omitempty"`
	Processes    *processPrefs  `json:"processes,omitempty"`
	Terminal     *terminalPrefs `json:"terminal,omitempty"`
	StorageError bool           `json:"storageError,omitempty"`
}

func decodeLang(raw json.RawMessage) (string, bool) {
	v, ok := strictValue[string](raw)
	return v, ok && (v == "system" || slices.Contains(languages, v))
}

func decodeTheme(raw json.RawMessage) (string, bool) {
	v, ok := strictValue[string](raw)
	return v, ok && slices.Contains([]string{"system", "light", "dark"}, v)
}

func decodeDesign(raw json.RawMessage) (string, bool) {
	v, ok := strictValue[string](raw)
	return v, ok && slices.Contains([]string{"classic", "gravity", "synchro"}, v)
}

func decodeProcessPrefs(raw json.RawMessage) (p processPrefs, ok bool) {
	obj, err := strictObject(raw)
	if err != nil || len(obj) != 3 {
		return p, false
	}
	var ok1, ok2 bool
	p.By, ok1 = strictValue[string](obj["by"])
	p.Kernel, ok2 = strictValue[bool](obj["kernel"])
	p.Dir = map[string]int{"1": 1, "-1": -1}[string(obj["dir"])]
	return p, ok1 && ok2 && p.Dir != 0 && slices.Contains(validProcessCols, p.By)
}

func decodeTerminalPrefs(raw json.RawMessage) (p terminalPrefs, ok bool) {
	obj, err := strictObject(raw)
	if err != nil || len(obj) != 1 {
		return p, false
	}
	p.Mono, ok = strictValue[bool](obj["mono"])
	return p, ok
}

// decodeSessionDays nimmt nur ganze Zahlen von 0 bis maxSessionDays an, auch nicht 5.0 oder 05.
func decodeSessionDays(raw json.RawMessage) (int, bool) {
	n, err := strconv.Atoi(string(raw))
	return n, err == nil && sessionDaysPattern.Match(raw) && n <= maxSessionDays
}

// field liest ein Feld, sofern es da ist.
func field[T any](obj map[string]json.RawMessage, key string, decode func(json.RawMessage) (T, bool)) (*T, bool) {
	raw, there := obj[key]
	if !there {
		return nil, true
	}
	v, ok := decode(raw)
	return &v, ok
}

// decodeUI liest die geteilten Vorlieben und übergeht alles andere.
func decodeUI(obj map[string]json.RawMessage) (ui uiSettings, ok bool) {
	var ok1, ok2, ok3, ok4, ok5 bool
	ui.Lang, ok1 = field(obj, "lang", decodeLang)
	ui.Theme, ok2 = field(obj, "theme", decodeTheme)
	ui.Processes, ok3 = field(obj, "processes", decodeProcessPrefs)
	ui.Terminal, ok4 = field(obj, "terminal", decodeTerminalPrefs)
	ui.Design, ok5 = field(obj, "design", decodeDesign)
	return ui, ok1 && ok2 && ok3 && ok4 && ok5
}

// decodeSettingsPatch sperrt zusätzlich sessionDays und unbekannte Felder.
func decodeSettingsPatch(body []byte) (uiSettings, bool) {
	obj, err := strictObject(body)
	if err != nil || len(obj) == 0 {
		return uiSettings{}, false
	}
	for key := range obj {
		if !slices.Contains([]string{"lang", "theme", "design", "processes", "terminal"}, key) {
			return uiSettings{}, false
		}
	}
	return decodeUI(obj)
}

type parsedSettings struct {
	raw   map[string]json.RawMessage
	ui    uiSettings
	days  *int // Sitzungsdauer
	files *fileLimits
}

// put übernimmt einen Wert, falls er neu ist. old ist der bisherige oder nil.
func put[T comparable](cur *parsedSettings, key string, at **T, next *T) (old *T, changed bool) {
	if old = *at; next == nil || old != nil && *old == *next {
		return old, false
	}
	cur.raw[key], _ = json.Marshal(next) // nur eigene Typen, das kann nicht scheitern
	*at = next
	return old, true
}

// readSettingsFile meldet mit exists, ob es die Datei gibt.
func readSettingsFile(path string) (cur parsedSettings, exists bool, err error) {
	cur.raw = map[string]json.RawMessage{}
	if path == "" {
		return cur, false, errNoHome
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return cur, false, nil
	} else if err != nil {
		return cur, false, err
	}
	if !fi.Mode().IsRegular() || !owned(fi) {
		return cur, true, errCorruptSettings
	}
	data, err := readLimited(path, settingsMaxBytes)
	if err != nil {
		return cur, true, err
	}
	if cur.raw, err = strictObject(data); err != nil {
		return cur, true, errCorruptSettings
	}
	version, ok1 := field(cur.raw, "version", strictValue[int])
	ui, ok2 := decodeUI(cur.raw)
	days, ok3 := field(cur.raw, "sessionDays", decodeSessionDays)
	limits, ok4 := field(cur.raw, "chatFiles", decodeFileLimits)
	cur.files = limits
	if !ok1 || !ok2 || !ok3 || !ok4 || version != nil && *version != settingsFileVersion {
		return cur, true, errInvalidSettings
	}
	cur.ui, cur.days = ui, days
	return cur, true, nil
}

// settingsStore verwaltet ~/.config/lildashboard/settings.json für geteilte
// Bedienvorlieben und Sitzungsdauer. Alle Änderungen lesen unter Sperre neu ein,
// behalten unbekannte Felder und ersetzen die Datei atomar mit 0600.
type settingsStore struct {
	path  string
	audit *auditLog

	mu           sync.Mutex
	storageError bool
	state        parsedSettings
}

func newSettingsStore(home string, audit *auditLog) *settingsStore {
	s := &settingsStore{audit: audit}
	if filepath.IsAbs(home) {
		s.path = filepath.Join(home, ".config/lildashboard/settings.json")
	}
	state, _, err := readSettingsFile(s.path)
	if s.storageError = err != nil; err == nil {
		s.state = state
	}
	return s
}

// update liest die Datei unter Mutex und Ordner-Flock neu ein, damit parallele
// Schreiber (auch getrennte Prozesse) niemals fremde oder unbekannte Felder verlieren.
// Eine defekte Datei wird niemals überschrieben. modify meldet, ob sich etwas geändert hat.
func (s *settingsStore) update(modify func(cur *parsedSettings) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return errNoHome
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	defer dir.Close() // hebt auch die Sperre auf
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	cur, exists, err := readSettingsFile(s.path)
	if err != nil {
		s.storageError = s.storageError || exists
		return err
	}
	s.storageError = false
	if modify(&cur) {
		cur.raw["version"] = json.RawMessage(strconv.Itoa(settingsFileVersion))
		data, err := json.MarshalIndent(cur.raw, "", "  ")
		if err != nil {
			return err
		}
		if err := replaceFile(s.path, append(data, '\n')); err != nil {
			return err
		}
	}
	s.state = cur
	return nil
}

func (s *settingsStore) ui() uiSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state.ui
	out.StorageError = s.storageError
	return out
}

func (s *settingsStore) hasStorageError() bool { return s.ui().StorageError }

func (s *settingsStore) sessionDays() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.days == nil {
		return 0, false
	}
	return *s.state.days, true
}

func (s *settingsStore) setSessionDays(days int) error {
	if days < 0 || days > maxSessionDays {
		return errInvalidSettings
	}
	return s.update(func(cur *parsedSettings) bool {
		_, changed := put(cur, "sessionDays", &cur.days, &days)
		return changed
	})
}

func formatTransition(from, to string) string {
	if from == "" {
		return to
	}
	return from + " -> " + to
}

// applyPatch speichert die neuen Werte und nennt die Änderungen so, wie sie im Protokoll stehen.
func (s *settingsStore) applyPatch(patch uiSettings) (map[string]string, error) {
	changes := map[string]string{}
	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	pick := func(on bool, yes, no string) string {
		if on {
			return yes
		}
		return no
	}
	err := s.update(func(cur *parsedSettings) bool {
		if old, ok := put(cur, "lang", &cur.ui.Lang, patch.Lang); ok {
			changes["lang"] = formatTransition(text(old), *patch.Lang)
		}
		if old, ok := put(cur, "theme", &cur.ui.Theme, patch.Theme); ok {
			changes["theme"] = formatTransition(text(old), *patch.Theme)
		}
		if old, ok := put(cur, "design", &cur.ui.Design, patch.Design); ok {
			changes["design"] = formatTransition(text(old), *patch.Design)
		}
		if old, ok := put(cur, "processes", &cur.ui.Processes, patch.Processes); ok {
			for name, show := range map[string]func(processPrefs) string{
				"processes.by":     func(p processPrefs) string { return p.By },
				"processes.dir":    func(p processPrefs) string { return pick(p.Dir == 1, "asc", "desc") },
				"processes.kernel": func(p processPrefs) string { return pick(p.Kernel, "on", "off") },
			} {
				from, to := "", show(*patch.Processes)
				if old != nil {
					from = show(*old)
				}
				if from != to {
					changes[name] = formatTransition(from, to)
				}
			}
		}
		if old, ok := put(cur, "terminal", &cur.ui.Terminal, patch.Terminal); ok {
			from := ""
			if old != nil {
				from = pick(old.Mono, "on", "off")
			}
			changes["terminal.mono"] = formatTransition(from, pick(patch.Terminal.Mono, "on", "off"))
		}
		return len(changes) > 0
	})
	return changes, err
}

func (s *settingsStore) handleGet(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if gate.checkGet(w, r, "/api/settings") {
			writeJSON(w, http.StatusOK, s.ui())
		}
	}
}

func (s *settingsStore) handlePut(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip, ok := gate.checkMutate(w, r, "/api/settings")
		if !ok {
			return
		}
		body, ok := readStrictJSON(w, r, 512)
		if !ok {
			return
		}
		patch, ok := decodeSettingsPatch(body)
		if !ok {
			http.Error(w, "invalid settings", http.StatusBadRequest)
			return
		}
		changes, err := s.applyPatch(patch)
		if err != nil {
			http.Error(w, "cannot save settings", http.StatusInternalServerError)
			return
		}
		if len(changes) > 0 {
			s.audit.record(auditEvent{Event: "settings.changed", Scope: "settings", Outcome: "ok", Peer: peerString(ip), Changes: changes})
		}
		writeJSON(w, http.StatusOK, s.ui())
	}
}

func peerString(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	return ip.Unmap().WithZone("").String()
}
