package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lildashboard/internal/spd"
)

// Nachgebaute SPD-Inhalte mit den Zeiten der JEDEC-Stufen, hinten mit einer erfundenen
// Seriennummer, die nie in der Ausgabe stehen darf.
func ddr4(set map[int]byte) []byte {
	b := make([]byte, 512)
	copy(b, []byte{0x23, 0x11, 0x0c, 0x02, 0x85, 0x21, 0x00, 0x08})
	copy(b[18:], []byte{5, 12, 0xf8, 0xff, 0x03, 0x00, 110, 110, 110, 0x11, 0x00, 0x6e}) // DDR4-3200AA, CL 10 bis 24
	for at, v := range set {
		b[at] = v
	}
	binary.LittleEndian.PutUint16(b[126:], crc16(b[:126]))
	copy(b[325:], "PRIVATE")
	return b
}

func ddr5(tCK, tAA, tRCD, tRP, tRAS, tRC uint16, cas ...byte) []byte {
	b := make([]byte, 1024)
	copy(b, []byte{0x30, 0x10, 0x12, 0x02, 0x04})
	for i, v := range []uint16{tCK, 1010} {
		binary.LittleEndian.PutUint16(b[20+2*i:], v)
	}
	copy(b[24:29], cas)
	for i, v := range []uint16{tAA, tRCD, tRP, tRAS, tRC} {
		binary.LittleEndian.PutUint16(b[30+2*i:], v)
	}
	copy(b[517:], "PRIVATE")
	return b
}

var (
	ddr5At4800 = ddr5(416, 16000, 16000, 16000, 32000, 48000, 0x7a, 0x0d)
	ddr5At5600 = ddr5(357, 16000, 16000, 16000, 32000, 48000, 0x7a, 0xad)
)

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		raw  []byte
		want spd.Timings
	}{
		{ddr4(nil), spd.Timings{Type: "DDR4", Speed: 3200, CL: 22, RCD: 22, RP: 22, RAS: 52, Count: 1}},
		{ddr4(map[int]byte{18: 6}), spd.Timings{Type: "DDR4", Speed: 2666, CL: 19, RCD: 19, RP: 19, RAS: 43, Count: 1}},
		// 0,938 ns und 14,06 ns brauchen die Korrektur in ps, CL 15 hat nur Bit 8.
		{ddr4(map[int]byte{18: 8, 125: 0xc2, 24: 113, 123: 0xbf, 25: 113, 122: 0xbf, 26: 113, 121: 0xbf, 28: 0x08}),
			spd.Timings{Type: "DDR4", Speed: 2133, CL: 15, RCD: 15, RP: 15, RAS: 36, Count: 1}},
		{ddr5At4800, spd.Timings{Type: "DDR5", Speed: 4800, CL: 40, RCD: 39, RP: 39, RAS: 77, Count: 1}},
		{ddr5At5600, spd.Timings{Type: "DDR5", Speed: 5600, CL: 46, RCD: 45, RP: 45, RAS: 90, Count: 1}},
	} {
		if got, err := decode(c.raw); err != nil || got != c.want {
			t.Errorf("%+v %v, erwartet %+v", got, err, c.want)
		}
	}
}

func TestReject(t *testing.T) {
	change := func(b []byte, at int, v byte) []byte {
		b = append([]byte(nil), b...)
		b[at] = v
		return b
	}
	for name, raw := range map[string][]byte{
		"leer":             nil,
		"nur Nullen":       make([]byte, 512),
		"nur 0xff":         []byte(strings.Repeat("\xff", 512)),
		"zu kurz":          ddr4(nil)[:127],
		"DDR3":             change(ddr4(nil), 2, 0x0b),
		"LPDDR4":           change(ddr4(nil), 2, 0x10),
		"LPDDR5":           change(ddr5At5600, 2, 0x13),
		"Fassung 2":        change(ddr5At5600, 1, 0x20),
		"Prüfsumme":        change(ddr4(nil), 24, 111),
		"andere Zeitbasis": ddr4(map[int]byte{17: 1}),
		"krummer Takt":     ddr5(370, 16000, 16000, 16000, 32000, 48000, 0x7a, 0xad),
		"ohne CAS-Latenz":  ddr5(357, 16000, 16000, 16000, 32000, 48000),
		"zu kleine CAS":    ddr5(357, 16000, 16000, 16000, 32000, 48000, 0x7a),
		"tRC unter tRAS":   ddr5(357, 16000, 16000, 16000, 32000, 31000, 0x7a, 0xad),
		"Zeit unplausibel": ddr5(357, 16000, 1600, 16000, 32000, 48000, 0x7a, 0xad),
	} {
		if p, err := decode(raw); err == nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestRun(t *testing.T) {
	sys, out := t.TempDir(), t.TempDir()+"/profiles.json"
	patterns := []string{sys + "/ee1004/*/eeprom", sys + "/spd5118/*/eeprom"}
	add := func(device string, raw []byte) {
		if err := os.MkdirAll(filepath.Join(sys, device), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sys, device, "eeprom"), raw, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if run(patterns, out) == nil {
		t.Error("ohne Module kein Fehler")
	}
	add("spd5118/0-0050", ddr5At5600)
	add("spd5118/0-0051", ddr5At4800)
	add("spd5118/0-0052", ddr5At5600)
	if err := run(patterns, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	want := `{"profiles":[{"type":"DDR5","speed":5600,"cl":46,"rcd":45,"rp":45,"ras":90,"count":2},` +
		`{"type":"DDR5","speed":4800,"cl":40,"rcd":39,"rp":39,"ras":77,"count":1}]}`
	if err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("%s %v", b, err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o644 {
		t.Error("Dateirechte")
	}
	// Ein unlesbares Modul macht das Bild unvollständig, auch die alte Datei ist dann weg.
	add("ee1004/0-0053", make([]byte, 512))
	if run(patterns, out) == nil {
		t.Error("unbekanntes Modul ohne Fehler")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("alte Datei steht noch da")
	}
}
