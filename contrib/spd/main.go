// Optionaler systemd-Dienst. Separat bauen, niemals Teil des Webservers.
//
// Ohne Argument liest er je Speichermodul die ersten 128 Byte des SPD aus Dateien, die der
// Kernel bereitstellt, und schreibt nur das JEDEC-Profil nach /run. Weder /dev/i2c-* noch
// irgendeine Datei unter /sys wird zum Schreiben geöffnet. Mit "active" liest er die
// aktiven Timings aus dem Speichercontroller, siehe active.go.
package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"lildashboard/internal/spd"
)

const output = "/run/lildashboard-spd/profiles.json"

// Die Treiber ee1004 (DDR4) und spd5118 (DDR5) geben das SPD nur lesend heraus.
var sources = []string{
	"/sys/bus/i2c/drivers/ee1004/*/eeprom",
	"/sys/bus/i2c/drivers/spd5118/*/eeprom",
}

// Alles Nötige liegt auf der ersten Seite des Speichers. Weiter zu lesen hieße, dass
// der Treiber über den Bus umblättern muss.
const firstPage = 128

func main() {
	var err error
	switch {
	case len(os.Args) == 1:
		err = run(sources, output)
	case len(os.Args) == 2 && os.Args[1] == "active":
		err = runActive(hostBridge, physicalMemory, activeOutput, watch)
	default:
		err = errors.New("usage: lildashboard-spd [active]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(patterns []string, output string) error {
	var files []string
	for _, p := range patterns {
		found, _ := filepath.Glob(p)
		files = append(files, found...)
	}
	if err := discard(output); err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no SPD found: the kernel offers no ee1004 or spd5118 device")
	}
	var list []spd.Timings
	for _, name := range files {
		p, err := read(name)
		if err != nil { // ohne dieses Modul wäre das Bild unvollständig
			return fmt.Errorf("%s: %w", filepath.Base(filepath.Dir(name)), err)
		}
		list = append(list, p)
	}
	return publish(output, spd.Report{Profiles: merge(list)})
}

// merge zählt gleiche Einträge zusammen, der häufigste steht vorn.
func merge(list []spd.Timings) (out []spd.Timings) {
	for _, t := range list {
		same := slices.IndexFunc(out, func(o spd.Timings) bool { o.Count = t.Count; return o == t })
		if same >= 0 {
			out[same].Count += t.Count
		} else {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// discard entfernt die Datei eines früheren Laufs, sie soll bei einem Fehler nicht stehen bleiben.
func discard(name string) error {
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func read(name string) (spd.Timings, error) {
	f, err := os.Open(name) // nur lesend
	if err != nil {
		return spd.Timings{}, errors.New("not readable")
	}
	defer f.Close()
	b := make([]byte, firstPage)
	if _, err := io.ReadFull(f, b); err != nil {
		return spd.Timings{}, errors.New("read failed")
	}
	return decode(b)
}

var errFormat = errors.New("unknown format or implausible values")

// decode liest das JEDEC-Profil. Byte 2 nennt den Speichertyp, LPDDR und ältere
// Speicher haben dort andere Werte und einen anderen Aufbau.
func decode(b []byte) (spd.Timings, error) {
	if len(b) < firstPage || b[1]>>4 != 1 { // nur Fassung 1.x ist bekannt
		return spd.Timings{}, errFormat
	}
	switch b[2] {
	case 0x0c:
		return decodeDDR4(b)
	case 0x12:
		return decodeDDR5(b)
	}
	return spd.Timings{}, errFormat
}

// decodeDDR4 folgt JEDEC 21-C Anhang L: Zeiten in Schritten von 125 ps, dazu eine
// Korrektur in ps. Die Prüfsumme deckt alle gelesenen Werte ab.
func decodeDDR4(b []byte) (spd.Timings, error) {
	if b[17] != 0 || crc16(b[:126]) != binary.LittleEndian.Uint16(b[126:]) {
		return spd.Timings{}, errFormat
	}
	time := func(coarse, fine int) int { return int(b[coarse])*125 + int(int8(b[fine])) }
	lowest := 7
	if b[23]&0x80 != 0 {
		lowest = 23
	}
	mask := uint64(binary.LittleEndian.Uint32(b[20:]) & (1<<30 - 1))
	return timings{
		kind: "DDR4", tCK: time(18, 125), tAA: time(24, 123), tRCD: time(25, 122), tRP: time(26, 121),
		tRAS: (int(b[27]&0x0f)<<8 | int(b[28])) * 125, tRC: (int(b[27]>>4)<<8|int(b[29]))*125 + int(int8(b[120])),
		slack: 25, mask: mask, lowest: lowest, step: 1,
	}.profile()
}

// decodeDDR5 folgt JESD400-5: Zeiten in ps. Die Prüfsumme gilt dort für den ganzen
// Speicher, auf der ersten Seite bleiben die Plausibilitätsprüfungen von profile.
func decodeDDR5(b []byte) (spd.Timings, error) {
	time := func(at int) int { return int(binary.LittleEndian.Uint16(b[at:])) }
	var mask uint64
	for i, v := range b[24:29] {
		mask |= uint64(v) << (8 * i)
	}
	return timings{
		kind: "DDR5", tCK: time(20), tAA: time(30), tRCD: time(32), tRP: time(34), tRAS: time(36), tRC: time(38),
		slack: 3, mask: mask, lowest: 20, step: 2,
	}.profile()
}

// timings sind Zeiten in ps. slack ist die Rundungstoleranz nach JEDEC in Promille: bei
// DDR4 vom Takt, bei DDR5 von der Zeit selbst. In mask steht Bit i für die CAS-Latenz
// lowest + i*step.
type timings struct {
	kind                           string
	tCK, tAA, tRCD, tRP, tRAS, tRC int
	slack                          int
	mask                           uint64
	lowest, step                   int
}

func (t timings) profile() (spd.Timings, error) {
	in := func(v, low, high int) bool { return v >= low && v <= high }
	if !in(t.tCK, 200, 1300) || !in(t.tAA, 9000, 30000) || !in(t.tRCD, 9000, 30000) || !in(t.tRP, 9000, 30000) ||
		!in(t.tRAS, 20000, 50000) || t.tRC <= t.tRAS || t.tRC > (t.tRAS+t.tRP)*11/10 {
		return spd.Timings{}, errFormat
	}
	p := spd.Timings{Type: t.kind, RCD: t.clocks(t.tRCD), RP: t.clocks(t.tRP), RAS: t.clocks(t.tRAS), Count: 1}
	for _, s := range spd.Speeds[t.kind] { // 0,938 ns sind 2133 und nicht 2132 MT/s
		if exact := 2000000 / t.tCK; in(exact, s-s/200, s+s/200) {
			p.Speed = s
		}
	}
	// Die kleinste unterstützte CAS-Latenz, die lang genug ist.
	for i, need := 0, t.clocks(t.tAA); i < 40 && p.CL == 0; i++ {
		if cl := t.lowest + i*t.step; t.mask>>i&1 == 1 && cl >= need {
			p.CL = cl
		}
	}
	if !p.ValidProfile() {
		return spd.Timings{}, errFormat
	}
	return p, nil
}

// clocks rundet eine Zeit auf ganze Takte auf, abzüglich der Toleranz.
func (t timings) clocks(ps int) int {
	if t.kind == "DDR4" {
		return (1000*ps - t.slack*t.tCK + 1000*t.tCK - 1) / (1000 * t.tCK)
	}
	return ps*(1000-t.slack)/t.tCK/1000 + 1
}

// crc16 ist CRC-16/XMODEM.
func crc16(b []byte) (crc uint16) {
	for _, v := range b {
		crc ^= uint16(v) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func publish(name string, r spd.Report) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".timings-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(r)
	if err := errors.Join(err, f.Close(), os.Chmod(f.Name(), 0o644)); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}
