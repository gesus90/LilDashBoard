// Package spd enthält nur die Werte, die der optionale Helfer aus dem SPD der
// Speichermodule weitergeben darf: keine Seriennummern, Teilenummern oder Hersteller.
package spd

import "slices"

// Profile ist das schnellste JEDEC-Profil, das ein Modul über sich angibt, in Takten.
// Das sind nicht die aktiven Timings, die legt das BIOS fest.
type Profile struct {
	Type  string `json:"type"`  // "DDR4" oder "DDR5"
	Speed int    `json:"speed"` // MT/s, für die das Profil gilt
	CL    int    `json:"cl"`
	RCD   int    `json:"rcd"`
	RP    int    `json:"rp"`
	RAS   int    `json:"ras"`
	Count int    `json:"count"` // so viele Module haben dieses Profil
}

// Report ist die Datei des Helfers.
type Report struct {
	Profiles []Profile `json:"profiles"`
}

// Speeds sind die Stufen, die JEDEC für den jeweiligen Typ festlegt.
var Speeds = map[string][]int{
	"DDR4": {1600, 1866, 2133, 2400, 2666, 2933, 3200},
	"DDR5": {3200, 3600, 4000, 4400, 4800, 5200, 5600, 6000, 6400, 6800, 7200, 7600, 8000, 8400, 8800},
}

func (p Profile) Valid() bool {
	in := func(v, low, high int) bool { return v >= low && v <= high }
	return slices.Contains(Speeds[p.Type], p.Speed) && in(p.CL, 7, 98) && in(p.RCD, 7, 98) && in(p.RP, 7, 98) &&
		in(p.RAS, 15, 255) && in(p.Count, 1, 1024)
}
