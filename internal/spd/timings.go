// Package spd enthält nur die Werte, die der optionale Helfer über den Speicher
// weitergeben darf: keine Seriennummern, Teilenummern, Hersteller oder Adressen.
package spd

import "slices"

// Timings sind vier Zeiten in Takten, dazu der Typ und die Datenrate, für die sie gelten.
// Der Takt ist die halbe Datenrate, bei LPDDR5 also der von WCK.
type Timings struct {
	Type  string `json:"type"`  // etwa "DDR4"
	Speed int    `json:"speed"` // MT/s
	CL    int    `json:"cl"`
	RCD   int    `json:"rcd"`
	RP    int    `json:"rp"`
	RAS   int    `json:"ras"`
	Count int    `json:"count"` // so viele Module (Profil) oder Kanäle (aktiv) sind gleich
}

// Report ist die Datei des Helfers.
type Report struct {
	Profiles []Timings `json:"profiles,omitempty"` // schnellstes JEDEC-Profil, das ein Modul über sich angibt
	Active   []Timings `json:"active,omitempty"`   // womit der Speichercontroller arbeitet
}

// Speeds sind die Stufen, die JEDEC für den jeweiligen Typ festlegt.
var Speeds = map[string][]int{
	"DDR4": {1600, 1866, 2133, 2400, 2666, 2933, 3200},
	"DDR5": {3200, 3600, 4000, 4400, 4800, 5200, 5600, 6000, 6400, 6800, 7200, 7600, 8000, 8400, 8800},
}

func between(v, low, high int) bool { return v >= low && v <= high }

// ValidProfile prüft ein JEDEC-Profil.
func (t Timings) ValidProfile() bool {
	return slices.Contains(Speeds[t.Type], t.Speed) && between(t.CL, 7, 98) && between(t.RCD, 7, 98) && between(t.RP, 7, 98) &&
		between(t.RAS, 15, 255) && between(t.Count, 1, 1024)
}

// ValidActive prüft aktive Timings. Sie dürfen übertaktet sein, deshalb zählt nicht die
// JEDEC-Stufe, sondern ob die Zeiten in ns für DRAM überhaupt möglich sind.
func (t Timings) ValidActive() bool {
	if !slices.Contains([]string{"DDR4", "DDR5", "LPDDR4", "LPDDR5"}, t.Type) || !between(t.Speed, 800, 12000) {
		return false
	}
	ps := func(clocks int) int { return clocks * 2000000 / t.Speed }
	return between(ps(t.CL), 5000, 30000) && between(ps(t.RCD), 5000, 30000) && between(ps(t.RP), 5000, 30000) &&
		between(ps(t.RAS), 15000, 80000) && t.RAS > t.RCD && between(t.Count, 1, 1024)
}
