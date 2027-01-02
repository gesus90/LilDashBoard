package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"lildashboard/internal/report"
	"lildashboard/internal/spd"
)

// Die aktiven Timings stehen in Registern des Speichercontrollers in der CPU. Ihre Adresse
// (MCHBAR) nennt die PCI-Konfiguration der Host Bridge, gelesen werden sie über /dev/mem.
// Beides wird nur lesend geöffnet und abgebildet. Außer den Registern in platforms liest
// der Helfer nichts, und unbekannte CPUs fasst er nicht an.
const (
	hostBridge     = "/sys/bus/pci/devices/0000:00:00.0/config"
	physicalMemory = "/dev/mem"
	activeOutput   = "/run/lildashboard-timings/active.json"

	// Manche CPUs senken den Speichertakt bei wenig Last und laden dafür andere Timings.
	// So lange wird gemessen, danach zählt der höchste gesehene Takt.
	watch = 3 * time.Second

	pageSize = 4096
)

type registers map[uint32]uint32

type platform struct {
	devices []uint16  // Kennungen der Host Bridge
	address uint64    // Bits von MCHBAR, die zur Adresse gehören
	fields  registers // alle gelesenen Register mit den ausgewerteten Bits
	decode  func(registers) ([]spd.Timings, error)
}

// Die Register stammen aus den Datenblättern von Intel, gegengelesen mit Memtest86+
// (system/imc/x86). Dessen Code steht unter der GPL und ist nicht übernommen.
var platforms = []platform{
	// 8. und 9. Generation (Coffee Lake), Intel 337345-002: Kennungen in Tabelle 2-3, MCHBAR
	// in 3.12, Register in 7.1, 7.2, 7.5, 7.13, 7.14, 7.17, 7.40, 7.41 und 7.81.
	{
		devices: []uint16{0x3e0f, 0x3e10, 0x3e18, 0x3e1f, 0x3e30, 0x3e31, 0x3e32, 0x3e33, 0x3ec2, 0x3ec4, 0x3ec6, 0x3eca, 0x3ecc, 0x3ed0},
		address: 1<<39 - 1<<15,
		fields: registers{
			0x4000: 0x7f3f, 0x401c: 0x3, 0x4070: 0x1f0000, // Kanal 0: TC_PRE, SC_GS_CFG, TC_ODT
			0x4400: 0x7f3f, 0x441c: 0x3, 0x4470: 0x1f0000, // Kanal 1
			0x500c: 0x3f003f, 0x5010: 0x3f003f, // Größe der Module je Kanal
			0x5918: 0xff, // laufender Takt
		},
		decode: decodeCoffeeLake,
	},
	// Raptor Lake: Core der 13. und 14. Generation, Core 200H und verwandte. Kennungen in
	// Intel 743844-015, Tabelle 103. MCHBAR, TC_PRE, TC_ODT, MAD_INTER_CHANNEL, MAD_DIMM und
	// SA_PERF_STATUS in Intel 764981 (H, P, U) und 743846-001 (S), SC_GS_CFG nur in 743846.
	// Einige Kennungen mit 0x46 tragen auch CPUs der 12. Generation, deren Register laut
	// Intel 655259-003 an denselben Stellen liegen.
	{
		devices: []uint16{0x4610, 0x4630, 0x4637, 0x463b, 0x4640, 0x4647, 0x4648, 0xa700, 0xa702, 0xa703, 0xa704, 0xa705, 0xa706, 0xa707,
			0xa708, 0xa709, 0xa70a, 0xa711, 0xa712, 0xa715, 0xa716, 0xa719, 0xa71b, 0xa71c, 0xa728, 0xa729, 0xa72a, 0xa740},
		address: 1<<42 - 1<<17,
		fields:  raptorLakeFields(),
		decode:  decodeRaptorLake,
	},
}

var errUnit = errors.New("the memory controller reports an unknown memory type or unit")

// decodeCoffeeLake: tRCD und tRP teilen sich ein Feld, der Controller kennt nur einen Wert.
func decodeCoffeeLake(r registers) (list []spd.Timings, err error) {
	clock := r[0x5918]
	speed := dataRate(clock&0x7f, clock&0x80 != 0)
	for ch := range uint32(2) {
		if r[0x500c+4*ch] == 0 { // kein Modul
			continue
		}
		if r[0x401c+0x400*ch] != 0 { // nur DDR4
			return nil, errUnit
		}
		pre := r[0x4000+0x400*ch]
		list = append(list, spd.Timings{Type: "DDR4", Speed: speed, CL: int(r[0x4070+0x400*ch] >> 16),
			RCD: int(pre & 0x3f), RP: int(pre & 0x3f), RAS: int(pre >> 8), Count: 1})
	}
	return list, nil
}

// Zwei Controller mit je zwei Kanälen.
var raptorLakeControllers = []uint32{0, 0x10000}

func raptorLakeFields() registers {
	f := registers{0x5918: 0x7fc} // laufender Takt
	for _, mc := range raptorLakeControllers {
		f[mc+0xd800] = 0x7 // Speichertyp
		for ch := range uint32(2) {
			f[mc+0xd80c+4*ch] = 0x7f007f       // Größe der Module
			f[mc+0xe000+0x800*ch] = 0xff       // TC_PRE, untere Hälfte: tRP
			f[mc+0xe004+0x800*ch] = 0x7fffc00  // TC_PRE, obere Hälfte: tRAS, tRCD
			f[mc+0xe070+0x800*ch] = 0x7f0000   // TC_ODT: tCL
			f[mc+0xe088+0x800*ch] = 0xc0018000 // SC_GS_CFG: Übersetzung des Takts
		}
	}
	return f
}

func decodeRaptorLake(r registers) (list []spd.Timings, err error) {
	for _, mc := range raptorLakeControllers {
		for ch := range uint32(2) {
			// Ein abgeschalteter Controller liefert nur Einsen.
			if size := r[mc+0xd80c+4*ch]; size == 0 || size == 0x7f007f {
				continue
			}
			kind, mode := r[mc+0xd800], r[mc+0xe088+0x800*ch]
			// Bit 30 und 16: Die Timings zählen in anderen Takten, gedacht zum Übertakten.
			if kind > 3 || mode&(1<<30|1<<16) != 0 {
				return nil, errUnit
			}
			gear := uint32(1)
			switch {
			case mode&(1<<15) != 0:
				gear = 4
			case mode&(1<<31) != 0:
				gear = 2
			}
			pre := r[mc+0xe004+0x800*ch]
			list = append(list, spd.Timings{Type: []string{"DDR4", "DDR5", "LPDDR5", "LPDDR4"}[kind],
				Speed: dataRate(gear*(r[0x5918]>>2&0xff), r[0x5918]&(1<<10) != 0), CL: int(r[mc+0xe070+0x800*ch] >> 16),
				RCD: int(pre >> 19 & 0xff), RP: int(r[mc+0xe000+0x800*ch]), RAS: int(pre >> 10 & 0x1ff), Count: 1})
		}
	}
	return list, nil
}

// dataRate rechnet den Multiplikator in MT/s um, der Grundtakt ist 100 oder 133,33 MHz.
func dataRate(ratio uint32, hundred bool) int {
	if hundred {
		return int(ratio) * 100
	}
	return int(ratio) * 400 / 3
}

func runActive(config, memory, output string, watch time.Duration) error {
	if err := discard(output); err != nil {
		return err
	}
	list, err := readActive(config, memory, watch)
	if err != nil {
		return err
	}
	return report.Write(output, spd.Report{Active: list})
}

func readActive(config, memory string, watch time.Duration) ([]spd.Timings, error) {
	p, base, err := findController(config)
	if err != nil {
		return nil, err
	}
	// O_SYNC verlangt Zugriffe am Cache vorbei, wie es sich für Register gehört.
	f, err := os.OpenFile(memory, os.O_RDONLY|syscall.O_SYNC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w (blocked by kernel lockdown or missing rights)", err)
	}
	defer f.Close()
	pages := map[uint32][]byte{}
	for at := range p.fields {
		page := at &^ (pageSize - 1)
		if pages[page] != nil {
			continue
		}
		b, err := syscall.Mmap(int(f.Fd()), int64(base)+int64(page), pageSize, syscall.PROT_READ, syscall.MAP_SHARED)
		if err != nil {
			return nil, fmt.Errorf("cannot map the memory controller: %w", err)
		}
		defer syscall.Munmap(b)
		pages[page] = b
	}
	read := func() registers {
		r := make(registers, len(p.fields))
		for at, bits := range p.fields {
			word := &pages[at&^(pageSize-1)][at&(pageSize-1)]
			r[at] = atomic.LoadUint32((*uint32)(unsafe.Pointer(word))) & bits
		}
		return r
	}
	return fastest(read, p.decode, watch)
}

// findController sucht die CPU in platforms und liefert die Adresse der Register.
func findController(config string) (platform, uint64, error) {
	f, err := os.Open(config)
	if err != nil {
		return platform{}, 0, errors.New("no PCI host bridge found")
	}
	defer f.Close()
	id, bar := make([]byte, 4), make([]byte, 8)
	if _, err := f.ReadAt(id, 0); err != nil {
		return platform{}, 0, errors.New("PCI host bridge not readable")
	}
	vendor, device := binary.LittleEndian.Uint16(id), binary.LittleEndian.Uint16(id[2:])
	i := slices.IndexFunc(platforms, func(p platform) bool { return vendor == 0x8086 && slices.Contains(p.devices, device) })
	if i < 0 {
		return platform{}, 0, fmt.Errorf("this CPU is not supported (host bridge %04x:%04x)", vendor, device)
	}
	if _, err := f.ReadAt(bar, 0x48); err != nil { // ohne root endet die Datei vorher
		return platform{}, 0, errors.New("address of the memory controller not readable, root is required")
	}
	value := binary.LittleEndian.Uint64(bar)
	base := value & platforms[i].address
	if value&1 == 0 || base == 0 {
		return platform{}, 0, errors.New("the registers of the memory controller are switched off")
	}
	return platforms[i], base, nil
}

// fastest liefert die Timings beim höchsten Takt, der in der Zeit vorkommt. Gewertet wird
// nur, was zweimal hintereinander gleich ist: Sonst könnte mitten im Lesen der Takt wechseln.
func fastest(read func() registers, decode func(registers) ([]spd.Timings, error), watch time.Duration) (best []spd.Timings, err error) {
	err = errors.New("the memory clock did not settle")
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		if r := read(); maps.Equal(r, read()) {
			list, problem := decode(r)
			if problem == nil && len(list) == 0 || slices.ContainsFunc(list, func(t spd.Timings) bool { return !t.ValidActive() }) {
				problem = errors.New("implausible values")
			}
			if problem != nil {
				err = problem
			} else if best == nil || list[0].Speed > best[0].Speed {
				best = list
			}
		}
		if time.Since(start) >= watch {
			break
		}
	}
	if best == nil {
		return nil, err
	}
	return merge(best), nil
}
