package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	validThemes        = []string{"system", "light", "dark"}
	validProcessCols   = []string{"pid", "name", "user", "cpu", "ram", "state", "threads", "age"}
)

type processPrefs struct {
	By     string `json:"by"`
	Dir    int    `json:"dir"`
	Kernel bool   `json:"kernel"`
}

func (p processPrefs) valid() bool {
	return slices.Contains(validProcessCols, p.By) && (p.Dir == 1 || p.Dir == -1)
}

type terminalPrefs struct {
	Mono bool `json:"mono"`
}

// uiSettings hält nur die auf allen Geräten geteilten Bedienvorlieben.
// Sitzungsdauer, Firmware-Ergebnisse und unbekannte Felder bleiben hier außen vor.
type uiSettings struct {
	Lang         *string        `json:"lang,omitempty"`
	Theme        *string        `json:"theme,omitempty"`
	Processes    *processPrefs  `json:"processes,omitempty"`
	Terminal     *terminalPrefs `json:"terminal,omitempty"`
	StorageError bool           `json:"storageError,omitempty"`
}

type settingsPatch struct {
	Lang      *string
	Theme     *string
	Processes *processPrefs
	Terminal  *terminalPrefs
}

func isValidLang(code string) bool {
	return code == "system" || slices.Contains(languages, code)
}

func isValidTheme(choice string) bool {
	return slices.Contains(validThemes, choice)
}

// parseRawObject liest ein JSON-Objekt streng: keine doppelten Schlüssel auf
// oberster Ebene, keine nachlaufenden Zeichen und alle unbekannten Felder roh erhalten.
func parseRawObject(data []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errCorruptSettings
	}
	out := make(map[string]json.RawMessage)
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok {
			return nil, errCorruptSettings
		}
		if _, dup := out[key]; dup {
			return nil, errCorruptSettings
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errCorruptSettings
		}
		out[key] = slices.Clone(raw)
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil, errCorruptSettings
	}
	return out, nil
}

func decodeStrictString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func decodeStrictBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

func decodeStrictInt(raw json.RawMessage, allowNegativeOne bool) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	text := string(trimmed)
	if allowNegativeOne && (text == "1" || text == "-1") {
		if text == "1" {
			return 1, true
		}
		return -1, true
	}
	if !sessionDaysPattern.MatchString(text) {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return 0, false
	}
	return n, true
}

func decodeProcessPrefs(raw json.RawMessage) (processPrefs, bool) {
	obj, err := parseRawObject(raw)
	if err != nil || len(obj) != 3 {
		return processPrefs{}, false
	}
	rawBy, okBy := obj["by"]
	rawDir, okDir := obj["dir"]
	rawKernel, okKernel := obj["kernel"]
	if !okBy || !okDir || !okKernel {
		return processPrefs{}, false
	}
	by, ok := decodeStrictString(rawBy)
	if !ok {
		return processPrefs{}, false
	}
	dir, ok := decodeStrictInt(rawDir, true)
	if !ok {
		return processPrefs{}, false
	}
	kernel, ok := decodeStrictBool(rawKernel)
	if !ok {
		return processPrefs{}, false
	}
	p := processPrefs{By: by, Dir: dir, Kernel: kernel}
	if !p.valid() {
		return processPrefs{}, false
	}
	return p, true
}

func decodeTerminalPrefs(raw json.RawMessage) (terminalPrefs, bool) {
	obj, err := parseRawObject(raw)
	if err != nil || len(obj) != 1 {
		return terminalPrefs{}, false
	}
	rawMono, ok := obj["mono"]
	if !ok {
		return terminalPrefs{}, false
	}
	mono, ok := decodeStrictBool(rawMono)
	if !ok {
		return terminalPrefs{}, false
	}
	return terminalPrefs{Mono: mono}, true
}

func decodeSettingsPatch(body []byte) (settingsPatch, bool) {
	obj, err := parseRawObject(body)
	if err != nil || len(obj) == 0 {
		return settingsPatch{}, false
	}
	var p settingsPatch
	for key, raw := range obj {
		switch key {
		case "lang":
			v, ok := decodeStrictString(raw)
			if !ok || !isValidLang(v) {
				return settingsPatch{}, false
			}
			p.Lang = &v
		case "theme":
			v, ok := decodeStrictString(raw)
			if !ok || !isValidTheme(v) {
				return settingsPatch{}, false
			}
			p.Theme = &v
		case "processes":
			v, ok := decodeProcessPrefs(raw)
			if !ok {
				return settingsPatch{}, false
			}
			p.Processes = &v
		case "terminal":
			v, ok := decodeTerminalPrefs(raw)
			if !ok {
				return settingsPatch{}, false
			}
			p.Terminal = &v
		default:
			// sessionDays, Firmware-Felder und unbekannte Felder sind hier gesperrt.
			return settingsPatch{}, false
		}
	}
	return p, true
}

type parsedSettings struct {
	raw         map[string]json.RawMessage
	fw          firmwareSettings
	ui          uiSettings
	sessionDays *int
}

func parseSettingsMap(raw map[string]json.RawMessage) (parsedSettings, error) {
	out := parsedSettings{
		raw: raw,
		fw:  firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}},
	}
	if len(raw) == 0 {
		return out, nil
	}
	if vRaw, ok := raw["version"]; ok {
		var ver int
		if err := json.Unmarshal(vRaw, &ver); err != nil || ver != settingsFileVersion {
			return parsedSettings{}, errInvalidSettings
		}
	}
	// Firmware-Felder (optional in neuen Dateien, Pflichtkombination wie bisher).
	if sRaw, ok := raw["schedule"]; ok {
		if err := json.Unmarshal(sRaw, &out.fw.Schedule); err != nil || !out.fw.Schedule.valid() {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if sRaw, ok := raw["since"]; ok {
		if err := json.Unmarshal(sRaw, &out.fw.Since); err != nil {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if sRaw, ok := raw["last"]; ok {
		if err := json.Unmarshal(sRaw, &out.fw.Last); err != nil {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if sRaw, ok := raw["catalog"]; ok {
		if err := json.Unmarshal(sRaw, &out.fw.Catalog); err != nil {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if sRaw, ok := raw["results"]; ok && !bytes.Equal(bytes.TrimSpace(sRaw), []byte("null")) {
		if err := json.Unmarshal(sRaw, &out.fw.Results); err != nil {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if sRaw, ok := raw["reason"]; ok {
		if err := json.Unmarshal(sRaw, &out.fw.Reason); err != nil {
			return parsedSettings{}, errInvalidSettings
		}
	}
	if out.fw.Schedule.Mode != "off" && out.fw.Since.IsZero() {
		return parsedSettings{}, errInvalidSettings
	}
	switch out.fw.Reason {
	case "", "nonvme", "network", "signature", "failed":
	case "missing", "unknown", "timeout", "protected":
		out.fw.Reason = "" // bis v1.6.4 mit fwupdmgr
	default:
		return parsedSettings{}, errInvalidSettings
	}

	if vRaw, ok := raw["lang"]; ok {
		v, ok := decodeStrictString(vRaw)
		if !ok || !isValidLang(v) {
			return parsedSettings{}, errInvalidSettings
		}
		out.ui.Lang = &v
	}
	if vRaw, ok := raw["theme"]; ok {
		v, ok := decodeStrictString(vRaw)
		if !ok || !isValidTheme(v) {
			return parsedSettings{}, errInvalidSettings
		}
		out.ui.Theme = &v
	}
	if vRaw, ok := raw["processes"]; ok {
		v, ok := decodeProcessPrefs(vRaw)
		if !ok {
			return parsedSettings{}, errInvalidSettings
		}
		out.ui.Processes = &v
	}
	if vRaw, ok := raw["terminal"]; ok {
		v, ok := decodeTerminalPrefs(vRaw)
		if !ok {
			return parsedSettings{}, errInvalidSettings
		}
		out.ui.Terminal = &v
	}
	if vRaw, ok := raw["sessionDays"]; ok {
		d, ok := decodeStrictInt(vRaw, false)
		if !ok || d < 0 || d > maxSessionDays {
			return parsedSettings{}, errInvalidSettings
		}
		out.sessionDays = &d
	}
	return out, nil
}

func readSettingsFile(path string) (parsedSettings, bool, error) {
	if path == "" {
		return parsedSettings{raw: map[string]json.RawMessage{}, fw: firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}}}, false, errors.New("no home directory")
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return parsedSettings{raw: map[string]json.RawMessage{}, fw: firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}}}, false, nil
	}
	if err != nil {
		return parsedSettings{}, false, err
	}
	if !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return parsedSettings{}, true, errCorruptSettings
	}
	f, err := os.Open(path)
	if err != nil {
		return parsedSettings{}, true, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, settingsMaxBytes))
	if err != nil || len(data) >= settingsMaxBytes {
		return parsedSettings{}, true, errCorruptSettings
	}
	raw, err := parseRawObject(data)
	if err != nil {
		return parsedSettings{}, true, err
	}
	parsed, err := parseSettingsMap(raw)
	if err != nil {
		return parsedSettings{}, true, err
	}
	return parsed, true, nil
}

func writeRawSettingsAtomic(path string, raw map[string]json.RawMessage) error {
	if path == "" {
		return errors.New("no home directory")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func marshalRaw(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// settingsStore verwaltet ~/.config/lildashboard/settings.json für Firmware-Plan,
// geteilte Bedienvorlieben und Sitzungsdauer. Alle Änderungen lesen unter Sperre
// neu ein, behalten unbekannte Felder und ersetzen die Datei atomar mit 0600.
type settingsStore struct {
	path  string
	audit *auditLog

	mu           sync.Mutex
	storageError bool
	state        parsedSettings
}

func newSettingsStore(home string, audit *auditLog) *settingsStore {
	s := &settingsStore{
		audit: audit,
		state: parsedSettings{
			raw: map[string]json.RawMessage{},
			fw:  firmwareSettings{Schedule: firmwareSchedule{Mode: "off"}},
		},
	}
	if filepath.IsAbs(home) {
		s.path = filepath.Join(home, ".config/lildashboard/settings.json")
	}
	parsed, _, err := readSettingsFile(s.path)
	if err != nil {
		s.storageError = true
		return s
	}
	s.state = parsed
	return s
}

func (s *settingsStore) withFileLock(fn func() error) error {
	if s.path == "" {
		return errors.New("no home directory")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer df.Close()
	if err := syscall.Flock(int(df.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(df.Fd()), syscall.LOCK_UN)
	return fn()
}

// update liest die Datei unter Mutex und Ordner-Flock neu ein, damit parallele
// Schreiber (auch getrennte Prozesse) niemals fremde oder unbekannte Felder verlieren.
// Eine defekte Datei wird niemals überschrieben.
func (s *settingsStore) update(modify func(cur *parsedSettings) (changed bool, err error)) (parsedSettings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var after parsedSettings
	var changed bool
	err := s.withFileLock(func() error {
		cur, exists, err := readSettingsFile(s.path)
		if err != nil {
			if exists {
				s.storageError = true
			}
			return err
		}
		if cur.raw == nil {
			cur.raw = map[string]json.RawMessage{}
		}
		if exists && s.storageError {
			s.storageError = false
		}
		dirty, err := modify(&cur)
		if err != nil {
			return err
		}
		after = cur
		if !dirty {
			s.state = cur
			s.storageError = false
			return nil
		}
		vRaw, err := marshalRaw(settingsFileVersion)
		if err != nil {
			return err
		}
		cur.raw["version"] = vRaw
		if err := writeRawSettingsAtomic(s.path, cur.raw); err != nil {
			return err
		}
		s.state = cur
		s.storageError = false
		changed = true
		return nil
	})
	return after, changed, err
}

func (s *settingsStore) firmware() (firmwareSettings, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.fw, s.storageError
}

func (s *settingsStore) setFirmware(fw firmwareSettings) error {
	_, _, err := s.update(func(cur *parsedSettings) (bool, error) {
		rawSched, err := marshalRaw(fw.Schedule)
		if err != nil {
			return false, err
		}
		rawSince, err := marshalRaw(fw.Since)
		if err != nil {
			return false, err
		}
		rawLast, err := marshalRaw(fw.Last)
		if err != nil {
			return false, err
		}
		rawCat, err := marshalRaw(fw.Catalog)
		if err != nil {
			return false, err
		}
		cur.raw["schedule"] = rawSched
		cur.raw["since"] = rawSince
		cur.raw["last"] = rawLast
		cur.raw["catalog"] = rawCat
		if fw.Reason == "" {
			delete(cur.raw, "reason")
		} else {
			r, err := marshalRaw(fw.Reason)
			if err != nil {
				return false, err
			}
			cur.raw["reason"] = r
		}
		if len(fw.Results) == 0 {
			delete(cur.raw, "results")
		} else {
			r, err := marshalRaw(fw.Results)
			if err != nil {
				return false, err
			}
			cur.raw["results"] = r
		}
		cur.fw = fw
		return true, nil
	})
	return err
}

func (s *settingsStore) ui() uiSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state.ui
	out.StorageError = s.storageError
	return out
}

func (s *settingsStore) hasStorageError() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.storageError
}

func (s *settingsStore) sessionDays() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.sessionDays == nil {
		return 0, false
	}
	return *s.state.sessionDays, true
}

func (s *settingsStore) setSessionDays(days int) (old int, hadOld bool, err error) {
	if days < 0 || days > maxSessionDays {
		return 0, false, errInvalidSettings
	}
	_, _, err = s.update(func(cur *parsedSettings) (bool, error) {
		if cur.sessionDays != nil {
			old, hadOld = *cur.sessionDays, true
			if old == days {
				return false, nil
			}
		}
		rawDays, err := marshalRaw(days)
		if err != nil {
			return false, err
		}
		cur.raw["sessionDays"] = rawDays
		d := days
		cur.sessionDays = &d
		return true, nil
	})
	return old, hadOld, err
}

func formatTransition(oldVal, newVal string, hadOld bool) string {
	if hadOld && oldVal != "" {
		return oldVal + " -> " + newVal
	}
	return newVal
}

func formatDir(dir int) string {
	if dir == 1 {
		return "asc"
	}
	return "desc"
}

func formatBool(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func formatScheduleSummary(s firmwareSchedule) string {
	switch s.Mode {
	case "dailyAt":
		return "dailyAt " + s.Time
	case "weekly":
		parts := make([]string, len(s.Weekdays))
		for i, d := range s.Weekdays {
			parts[i] = strconv.Itoa(d)
		}
		return "weekly " + strings.Join(parts, ",") + " " + s.Time
	case "monthly":
		return "monthly " + strconv.Itoa(s.Day) + " " + s.Time
	default:
		return s.Mode
	}
}

func (s *settingsStore) applyPatch(patch settingsPatch) (uiSettings, map[string]string, error) {
	changes := make(map[string]string)
	after, changed, err := s.update(func(cur *parsedSettings) (bool, error) {
		clear(changes)
		dirty := false
		if patch.Lang != nil && (cur.ui.Lang == nil || *cur.ui.Lang != *patch.Lang) {
			oldVal, hadOld := "", cur.ui.Lang != nil
			if hadOld {
				oldVal = *cur.ui.Lang
			}
			raw, err := marshalRaw(*patch.Lang)
			if err != nil {
				return false, err
			}
			cur.raw["lang"] = raw
			v := *patch.Lang
			cur.ui.Lang = &v
			changes["lang"] = formatTransition(oldVal, v, hadOld)
			dirty = true
		}
		if patch.Theme != nil && (cur.ui.Theme == nil || *cur.ui.Theme != *patch.Theme) {
			oldVal, hadOld := "", cur.ui.Theme != nil
			if hadOld {
				oldVal = *cur.ui.Theme
			}
			raw, err := marshalRaw(*patch.Theme)
			if err != nil {
				return false, err
			}
			cur.raw["theme"] = raw
			v := *patch.Theme
			cur.ui.Theme = &v
			changes["theme"] = formatTransition(oldVal, v, hadOld)
			dirty = true
		}
		if patch.Processes != nil {
			np := *patch.Processes
			old := cur.ui.Processes
			if old == nil || *old != np {
				raw, err := marshalRaw(np)
				if err != nil {
					return false, err
				}
				cur.raw["processes"] = raw
				v := np
				cur.ui.Processes = &v
				if old == nil || old.By != np.By {
					ov := ""
					if old != nil {
						ov = old.By
					}
					changes["processes.by"] = formatTransition(ov, np.By, old != nil)
				}
				if old == nil || old.Dir != np.Dir {
					ov := ""
					if old != nil {
						ov = formatDir(old.Dir)
					}
					changes["processes.dir"] = formatTransition(ov, formatDir(np.Dir), old != nil)
				}
				if old == nil || old.Kernel != np.Kernel {
					ov := ""
					if old != nil {
						ov = formatBool(old.Kernel)
					}
					changes["processes.kernel"] = formatTransition(ov, formatBool(np.Kernel), old != nil)
				}
				dirty = true
			}
		}
		if patch.Terminal != nil {
			nt := *patch.Terminal
			if cur.ui.Terminal == nil || *cur.ui.Terminal != nt {
				hadOld, ov := cur.ui.Terminal != nil, ""
				if hadOld {
					ov = formatBool(cur.ui.Terminal.Mono)
				}
				raw, err := marshalRaw(nt)
				if err != nil {
					return false, err
				}
				cur.raw["terminal"] = raw
				v := nt
				cur.ui.Terminal = &v
				changes["terminal.mono"] = formatTransition(ov, formatBool(nt.Mono), hadOld)
				dirty = true
			}
		}
		return dirty, nil
	})
	if err != nil {
		return s.ui(), nil, err
	}
	if !changed {
		return after.ui, nil, nil
	}
	return after.ui, changes, nil
}

func (s *settingsStore) handleGet(gate *terminalServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.checkGet(w, r, "/api/settings"); !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.ui())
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
		updated, changes, err := s.applyPatch(patch)
		if err != nil {
			http.Error(w, "cannot save settings", http.StatusInternalServerError)
			return
		}
		if len(changes) > 0 && s.audit != nil {
			s.audit.record(auditEvent{
				Event:   "settings.changed",
				Scope:   "settings",
				Outcome: "ok",
				Peer:    peerString(ip),
				Changes: changes,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(updated)
	}
}

func peerString(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	return ip.Unmap().WithZone("").String()
}
