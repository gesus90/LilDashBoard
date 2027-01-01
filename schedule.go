package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

type firmwareSchedule struct {
	Mode     string `json:"mode"`
	Time     string `json:"time,omitempty"`
	Weekdays []int  `json:"weekdays,omitempty"` // 1 = Montag, 7 = Sonntag
	Day      int    `json:"day,omitempty"`
}

var minuteOfDay = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (s firmwareSchedule) valid() bool {
	switch s.Mode {
	case "off", "daily":
		return s.Time == "" && s.Day == 0 && len(s.Weekdays) == 0
	case "dailyAt":
		return minuteOfDay.MatchString(s.Time) && s.Day == 0 && len(s.Weekdays) == 0
	case "weekly":
		seen := [8]bool{}
		for _, d := range s.Weekdays {
			if d < 1 || d > 7 || seen[d] {
				return false
			}
			seen[d] = true
		}
		return minuteOfDay.MatchString(s.Time) && s.Day == 0 && len(s.Weekdays) > 0
	case "monthly":
		return minuteOfDay.MatchString(s.Time) && s.Day >= 1 && s.Day <= 28 && len(s.Weekdays) == 0
	}
	return false
}

// Der normale struct-Decoder akzeptiert doppelte Felder, andere Großschreibung
// und null. Auf der Schreibroute gilt genau eine Form pro Modus.
func decodeSchedule(body []byte) (firmwareSchedule, bool) {
	var s firmwareSchedule
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return s, false
	}
	fields := map[string]any{"mode": &s.Mode, "time": &s.Time, "weekdays": &s.Weekdays, "day": &s.Day}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || fields[key] == nil || dec.Decode(fields[key]) != nil {
			return s, false
		}
		delete(fields, key)
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return s, false
	}
	if !s.valid() || (fields["time"] == nil) != (s.Time != "") ||
		(fields["day"] == nil) != (s.Day != 0) || (fields["weekdays"] == nil) != (len(s.Weekdays) > 0) {
		return s, false
	}
	slices.Sort(s.Weekdays)
	return s, true
}

// Lokale Uhrzeit am Kalendertag. Bei einer Lücke die erste gültige
// Minute danach, bei einer doppelten Uhrzeit nur das erste Vorkommen.
func wallTime(date time.Time, hour, minute int, loc *time.Location) time.Time {
	y, m, d := date.Date()
	t := time.Date(y, m, d, hour, minute, 0, 0, loc)
	start, end := t.ZoneBounds()
	if t.Hour() != hour || t.Minute() != minute || t.Day() != d {
		if t.Day() == d && t.Hour()*60+t.Minute() > hour*60+minute {
			return start
		}
		return end
	}
	if !start.IsZero() {
		_, before := start.Add(-time.Second).Zone()
		_, after := t.Zone()
		first := t.Add(time.Duration(after-before) * time.Second)
		if first.Before(t) && first.Day() == d && first.Hour() == hour && first.Minute() == minute {
			return first
		}
	}
	return t
}

func (s firmwareSchedule) next(after time.Time) time.Time {
	if s.Mode == "off" {
		return time.Time{}
	}
	hour, minute := 9, 0
	if s.Time != "" {
		t, _ := time.Parse("15:04", s.Time)
		hour, minute = t.Hour(), t.Minute()
	}
	y, m, d := after.Date()
	// In UTC nur das Datum weiterzählen, keine festen 24 Stunden im Ortskalender.
	date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for i := 0; i <= 31; i++ {
		day := date.AddDate(0, 0, i)
		if s.Mode == "weekly" && !slices.Contains(s.Weekdays, (int(day.Weekday())+6)%7+1) ||
			s.Mode == "monthly" && day.Day() != s.Day {
			continue
		}
		if t := wallTime(day, hour, minute, after.Location()); t.After(after) {
			return t
		}
	}
	return time.Time{}
}

const checkInterval = time.Hour

type firmwareSettings struct {
	Schedule firmwareSchedule  `json:"schedule"`
	Since    time.Time         `json:"since"`
	Last     time.Time         `json:"last"`
	Reason   string            `json:"reason,omitempty"`
	Results  map[string]string `json:"results,omitempty"`
	Catalog  time.Time         `json:"catalog"` // Signaturzeit des neuesten Katalogs
}

// Nur ein Nachholtermin, unabhängig von der Länge der Pause. Eine Änderung
// plant ab jetzt. Ein manueller Lauf zählt ebenfalls für die Stundensperre.
func (s firmwareSettings) next() time.Time {
	base := s.Since
	if s.Last.After(base) {
		base = s.Last
	}
	due := s.Schedule.next(base.Local())
	if !due.IsZero() && due.Before(s.Last.Add(checkInterval)) {
		return s.Last.Add(checkInterval).Local()
	}
	return due
}

func loadSettings(path string) (firmwareSettings, error) {
	var s firmwareSettings
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		s.Schedule.Mode = "off"
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil || len(data) >= 1<<20 || json.Unmarshal(data, &s) != nil || !s.Schedule.valid() ||
		(s.Schedule.Mode != "off" && s.Since.IsZero()) {
		return firmwareSettings{}, errors.New("invalid settings")
	}
	switch s.Reason {
	case "", "nonvme", "network", "signature", "failed":
	case "missing", "unknown", "timeout", "protected":
		s.Reason = "" // bis v1.6.4 mit fwupdmgr
	default:
		return firmwareSettings{}, errors.New("invalid result")
	}
	return s, nil
}

func (s firmwareSettings) save(path string) error { return saveJSON(path, s) }

// saveJSON ersetzt die Datei in einem Schritt, ein Abbruch lässt die alte stehen.
func saveJSON(path string, v any) error {
	if path == "" {
		return errors.New("no home directory")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
