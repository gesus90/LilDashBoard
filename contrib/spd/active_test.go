package main

import (
	"encoding/binary"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lildashboard/internal/spd"
)

// Gemessene Register zweier Rechner: Core i7-9700T mit zwei Modulen DDR4 und Core 5 220H
// mit LPDDR5, dieser beim vollen Takt und im Leerlauf.
var (
	coffeeLakeDDR4 = registers{
		0x4000: 0x2a0a2a16, 0x401c: 0x0c004534, 0x4070: 0x2a320100,
		0x4400: 0x2a0a2a16, 0x441c: 0x0c004534, 0x4470: 0x2a320100,
		0x500c: 0x00000410, 0x5010: 0x00000410, 0x5918: 0x1b000a14,
	}
	raptorLakeFull = raptorLake(0x12000c68, 0x30848830, 0x1181c0b4, 0x383c0000, 0x8ec00022)
	raptorLakeIdle = raptorLake(0x12000c18, 0x18828418, 0x08c0d060, 0x1c200000, 0x0e008022)
)

func raptorLake(clock, pre, preHigh, odt, mode uint32) registers {
	r := registers{0x5918: clock}
	for _, mc := range raptorLakeControllers {
		maps.Copy(r, registers{mc + 0xd800: 0x0000c002, mc + 0xd80c: 0xd5081a88, mc + 0xd810: 0xd5081a88})
		for _, ch := range []uint32{mc, mc + 0x800} {
			maps.Copy(r, registers{ch + 0xe000: pre, ch + 0xe004: preHigh, ch + 0xe070: odt, ch + 0xe088: mode})
		}
	}
	return r
}

func with(r registers, change registers) registers {
	r = maps.Clone(r)
	maps.Copy(r, change)
	return r
}

// machine baut PCI-Konfiguration und Speicher nach. Beide Dateien sind nur lesbar.
func machine(t *testing.T, device uint32, bar uint64, r registers) (config, memory string) {
	dir := t.TempDir()
	config, memory = filepath.Join(dir, "config"), filepath.Join(dir, "mem")
	b := make([]byte, 256)
	binary.LittleEndian.PutUint32(b, device)
	binary.LittleEndian.PutUint64(b[0x48:], bar)
	if err := os.WriteFile(config, b, 0o400); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(memory, os.O_CREATE|os.O_RDWR, 0o400)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	base := int64(bar &^ 1)
	if err := f.Truncate(base + 1<<17); err != nil { // belegt keinen Platz
		t.Fatal(err)
	}
	for at, v := range r {
		if _, err := f.WriteAt(binary.LittleEndian.AppendUint32(nil, v), base+int64(at)); err != nil {
			t.Fatal(err)
		}
	}
	return config, memory
}

const (
	coffeeLakeID, coffeeLakeBar = 0x3e308086, 0xfed10001
	raptorLakeID, raptorLakeBar = 0xa7078086, 0xfedc0001
)

func TestActive(t *testing.T) {
	ddr4 := spd.Timings{Type: "DDR4", Speed: 2666, CL: 18, RCD: 22, RP: 22, RAS: 42, Count: 2}
	one, other := ddr4, ddr4
	one.Count, other.Count, other.RCD, other.RP = 1, 1, 21, 21
	lpddr5 := spd.Timings{Type: "LPDDR5", Speed: 5200, CL: 60, RCD: 48, RP: 48, RAS: 112, Count: 4}
	half := lpddr5
	half.Count = 2
	for name, c := range map[string]struct {
		device uint32
		bar    uint64
		regs   registers
		want   []spd.Timings
	}{
		"Coffee Lake":             {coffeeLakeID, coffeeLakeBar, coffeeLakeDDR4, []spd.Timings{ddr4}},
		"Kanäle verschieden":      {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x4400: 0x2a0a2a15}), []spd.Timings{one, other}},
		"ein Kanal leer":          {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x5010: 0, 0x4400: 0, 0x4470: 0}), []spd.Timings{one}},
		"Raptor Lake, Gear 2":     {raptorLakeID, raptorLakeBar, raptorLakeFull, []spd.Timings{lpddr5}},
		"Raptor Lake, Gear 4":     {raptorLakeID, raptorLakeBar, raptorLake(0x12000c34, 0x30848830, 0x1181c0b4, 0x383c0000, 0x0e408022), []spd.Timings{lpddr5}},
		"Raptor Lake im Leerlauf": {raptorLakeID, raptorLakeBar, raptorLakeIdle, []spd.Timings{{Type: "LPDDR5", Speed: 2400, CL: 32, RCD: 24, RP: 24, RAS: 52, Count: 4}}},
		"ein Controller aus":      {raptorLakeID, raptorLakeBar, with(raptorLakeFull, registers{0x1d80c: 1<<32 - 1, 0x1d810: 1<<32 - 1}), []spd.Timings{half}},
	} {
		config, memory := machine(t, c.device, c.bar, c.regs)
		if got, err := readActive(config, memory, 0); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v %v, erwartet %+v", name, got, err, c.want)
		}
	}
}

func TestActiveReject(t *testing.T) {
	all := func(v uint32) registers {
		r := maps.Clone(raptorLakeFull)
		for at := range r {
			r[at] = v
		}
		return r
	}
	for name, c := range map[string]struct {
		device uint32
		bar    uint64
		regs   registers
		want   string
	}{
		"unbekannte CPU":     {0x12378086, coffeeLakeBar, coffeeLakeDDR4, "not supported"},
		"anderer Hersteller": {0x3e301022, coffeeLakeBar, coffeeLakeDDR4, "not supported"},
		"MCHBAR aus":         {coffeeLakeID, coffeeLakeBar &^ 1, coffeeLakeDDR4, "switched off"},
		"DDR3":               {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x401c: 1}), "unknown memory type"},
		"andere Zählweise":   {raptorLakeID, raptorLakeBar, with(raptorLakeFull, registers{0xe088: 0xcec00022}), "unknown memory type"},
		"CL unmöglich":       {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x4070: 0x2a210100}), "implausible"},
		"tRAS unmöglich":     {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x4400: 0x2a0a0a16}), "implausible"},
		"ohne Takt":          {coffeeLakeID, coffeeLakeBar, with(coffeeLakeDDR4, registers{0x5918: 0}), "implausible"},
		"nur Nullen":         {raptorLakeID, raptorLakeBar, all(0), "implausible"},
		"nur Einsen":         {raptorLakeID, raptorLakeBar, all(1<<32 - 1), "implausible"},
	} {
		config, memory := machine(t, c.device, c.bar, c.regs)
		if got, err := readActive(config, memory, 0); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	// Ohne root gibt der Kernel nur die ersten 64 Byte heraus.
	config, memory := machine(t, coffeeLakeID, coffeeLakeBar, coffeeLakeDDR4)
	if err := os.Chmod(config, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(config, 64); err != nil {
		t.Fatal(err)
	}
	if _, err := readActive(config, memory, 0); err == nil || !strings.Contains(err.Error(), "root is required") {
		t.Error(err)
	}
}

func TestFastest(t *testing.T) {
	// Der Takt wechselt mitten im Lesen: Takt schon hoch, Timings noch vom Leerlauf.
	torn := with(raptorLakeIdle, registers{0x5918: 0x12000c68})
	sequence := func(list ...registers) func() registers {
		return func() registers {
			r := list[0]
			if len(list) > 1 {
				list = list[1:]
			}
			out := registers{}
			for at, bits := range raptorLakeFields() {
				out[at] = r[at] & bits
			}
			return out
		}
	}
	idle, full := raptorLakeIdle, raptorLakeFull
	got, err := fastest(sequence(idle, idle, torn, full, full, full, full, idle), decodeRaptorLake, 50_000_000)
	if err != nil || len(got) != 1 || got[0].Speed != 5200 || got[0].CL != 60 {
		t.Errorf("%+v %v", got, err)
	}
	if got, err := fastest(sequence(torn, full), decodeRaptorLake, 0); err == nil {
		t.Errorf("halb gelesen: %+v", got)
	}
}

func TestRunActive(t *testing.T) {
	config, memory := machine(t, coffeeLakeID, coffeeLakeBar, coffeeLakeDDR4)
	out := t.TempDir() + "/active.json"
	if err := runActive(config, memory, out, 0); err != nil {
		t.Fatal(err)
	}
	want := `{"active":[{"type":"DDR4","speed":2666,"cl":18,"rcd":22,"rp":22,"ras":42,"count":2}]}`
	if b, err := os.ReadFile(out); err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("%s %v", b, err)
	}
	if runActive(config+"x", memory, out, 0) == nil {
		t.Error("ohne Host Bridge kein Fehler")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("alte Datei steht noch da")
	}
}
