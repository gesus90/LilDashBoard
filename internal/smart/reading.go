// Package smart enthält nur die Messwerte, die auch der optionale Timer
// weitergeben darf. Keine Freitexte, Gerätekennungen oder Diagnosemeldungen.
package smart

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"time"
)

// Reading trennt fehlende Messwerte (nil) von gemessenen Nullen.
type Reading struct {
	At            int64   `json:"at"` // letzte Messung, Unix-Millisekunden
	Standby       bool    `json:"standby,omitempty"`
	StandbyAt     int64   `json:"standbyAt,omitempty"`
	Passed        *bool   `json:"passed,omitempty"`
	Critical      *uint64 `json:"critical,omitempty"`
	Temp          *int    `json:"temp,omitempty"`
	Wear          *uint64 `json:"wear,omitempty"`
	Spare         *uint64 `json:"spare,omitempty"`
	Hours         *uint64 `json:"hours,omitempty"`
	Cycles        *uint64 `json:"cycles,omitempty"`
	Unsafe        *uint64 `json:"unsafe,omitempty"`
	Written       *uint64 `json:"written,omitempty"`
	Media         *uint64 `json:"media,omitempty"`
	LogEntries    *uint64 `json:"logEntries,omitempty"`
	Reallocated   *uint64 `json:"reallocated,omitempty"`
	Pending       *uint64 `json:"pending,omitempty"`
	Uncorrectable *uint64 `json:"uncorrectable,omitempty"`
}

// Sample gehört zur aktuellen Belegung des Gerätenamens, auch nach Hotplug.
type Sample struct {
	DiskSeq uint64 `json:"diskSeq"`
	Reading
}

// Load liest ausschließlich bekannte Felder aus einer kleinen Timer-Datei.
// Im Standby kann es seit dem Booten noch keine einzige Messung geben.
func Load(path string, seq uint64) Reading {
	var s Sample
	if seq == 0 {
		return Reading{}
	}
	f, err := os.Open(path)
	if err != nil {
		return Reading{}
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	now := time.Now().UnixMilli()
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &s) != nil || s.DiskSeq != seq ||
		s.At < 0 || s.At > now || s.StandbyAt < 0 || s.StandbyAt > now {
		return Reading{}
	}
	if s.Standby && s.StandbyAt == 0 {
		// Ältere Timer meldeten nur den Standby-Zeitpunkt in "at".
		s.StandbyAt, s.At = s.At, 0
	}
	if s.At == 0 {
		if s.Standby && s.StandbyAt > 0 {
			return Reading{Standby: true, StandbyAt: s.StandbyAt}
		}
		return Reading{}
	}
	return s.Reading
}

// ATA-Rohwerte aus smartd und smartctl. Bei 9, 190 und 194 stehen in den
// oberen Bytes je nach Hersteller noch Bruchteile, Minimum und Maximum.
func (r *Reading) ATA(id int, n uint64) {
	switch id {
	case 5:
		r.Reallocated = &n
	case 9:
		hours := n & 0xffffffff
		r.Hours = &hours
	case 12:
		r.Cycles = &n
	case 190, 194:
		if c := int(n & 255); c <= 150 && (id == 194 || r.Temp == nil) {
			r.Temp = &c
		}
	case 197:
		r.Pending = &n
	case 198:
		r.Uncorrectable = &n
	}
}

// NVMe zählt in Tausenderblöcken zu je 512 Bytes.
func WrittenBytes(units *uint64) *uint64 {
	if units == nil || *units > math.MaxUint64/512000 {
		return nil
	}
	n := *units * 512000
	return &n
}

// Health bewertet keine Log-Einträge: Auch abgelehnte Befehle zählen mit.
// Ein ATA-Attributprotokoll allein liefert kein SMART-Gesamturteil.
func (r Reading) Health() string {
	switch {
	case r.Passed != nil && !*r.Passed:
		return "failed"
	case r.Critical != nil && *r.Critical != 0, r.Media != nil && *r.Media > 0:
		return "warning"
	case r.Wear != nil && *r.Wear >= 100:
		return "worn"
	case r.Passed != nil || r.Critical != nil:
		return "passed"
	case r.Standby:
		return "standby"
	default:
		return ""
	}
}

// Alert ist unabhängig vom SMART-Gesamturteil. Auch bei "passed" können
// Sektoren ausstehen oder die zuletzt gemessene Temperatur zu hoch sein.
func (r Reading) Alert() string {
	if r.Passed != nil && !*r.Passed {
		return "failed"
	}
	for _, n := range []*uint64{r.Reallocated, r.Pending, r.Uncorrectable} {
		if n != nil && *n > 0 {
			return "sectors"
		}
	}
	if r.Temp != nil && *r.Temp >= 55 {
		return "hot"
	}
	if h := r.Health(); h == "warning" || h == "worn" {
		return h
	}
	return ""
}
