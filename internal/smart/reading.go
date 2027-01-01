// Package smart enthält nur die Messwerte, die auch der optionale Timer
// weitergeben darf. Keine Freitexte, Gerätekennungen oder Diagnosemeldungen.
package smart

import "math"

// Reading trennt fehlende Messwerte (nil) von gemessenen Nullen.
type Reading struct {
	At         int64   `json:"at"` // Unix-Millisekunden
	Standby    bool    `json:"standby,omitempty"`
	Passed     *bool   `json:"passed,omitempty"`
	Critical   *uint64 `json:"critical,omitempty"`
	Temp       *int    `json:"temp,omitempty"`
	Wear       *uint64 `json:"wear,omitempty"`
	Spare      *uint64 `json:"spare,omitempty"`
	Hours      *uint64 `json:"hours,omitempty"`
	Cycles     *uint64 `json:"cycles,omitempty"`
	Unsafe     *uint64 `json:"unsafe,omitempty"`
	Written    *uint64 `json:"written,omitempty"`
	Media      *uint64 `json:"media,omitempty"`
	LogEntries *uint64 `json:"logEntries,omitempty"`
}

// Sample gehört zur aktuellen Belegung des Gerätenamens, auch nach Hotplug.
type Sample struct {
	DiskSeq uint64 `json:"diskSeq"`
	Reading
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
// Ein ATA-Attributprotokoll allein belegt keinen bestandenen Selbsttest.
func (r Reading) Health() string {
	switch {
	case r.Standby:
		return "standby"
	case r.Passed != nil && !*r.Passed:
		return "failed"
	case r.Critical != nil && *r.Critical != 0, r.Media != nil && *r.Media > 0:
		return "warning"
	case r.Wear != nil && *r.Wear >= 100:
		return "worn"
	case r.Passed != nil || r.Critical != nil:
		return "passed"
	default:
		return ""
	}
}
