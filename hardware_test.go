package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeRoot legt Dateien wie in /proc und /sys an.
func fakeRoot(t *testing.T, files map[string]string) string {
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// addCPU beschreibt einen Thread. siblings sind alle Threads seines Kerns.
func addCPU(files map[string]string, id, pkg, core int, siblings, khz string) {
	dir := fmt.Sprintf("sys/devices/system/cpu/cpu%d/", id)
	files[dir+"topology/physical_package_id"] = fmt.Sprint(pkg)
	files[dir+"topology/core_id"] = fmt.Sprint(core)
	files[dir+"topology/thread_siblings_list"] = siblings
	if khz != "" {
		files[dir+"cpufreq/cpuinfo_max_freq"] = khz
		files[dir+"cpufreq/scaling_cur_freq"] = "1500000"
	}
}

func addCache(files map[string]string, id, index int, level, kind, size, shared string) {
	dir := fmt.Sprintf("sys/devices/system/cpu/cpu%d/cache/index%d/", id, index)
	files[dir+"level"], files[dir+"type"], files[dir+"size"], files[dir+"shared_cpu_list"] = level, kind, size, shared
}

func addCoretemp(files map[string]string, hwmon, pkg int, cores map[int]int) {
	dir := fmt.Sprintf("sys/class/hwmon/hwmon%d/", hwmon)
	files[dir+"name"] = "coretemp"
	files[dir+"temp1_label"], files[dir+"temp1_input"] = fmt.Sprint("Package id ", pkg), "90000"
	for core, celsius := range cores {
		sensor := fmt.Sprintf("%stemp%d", dir, core+2)
		files[sensor+"_label"], files[sensor+"_input"] = fmt.Sprint("Core ", core), fmt.Sprint(celsius*1000)
	}
}

// describe fasst Gruppen, Threads und Temperaturen knapp zusammen.
func describe(info cpuInfo) string {
	var out []string
	for _, g := range info.Groups {
		for _, c := range g.Cores {
			var ids []string
			for _, th := range c.Threads {
				ids = append(ids, fmt.Sprint(th.ID))
			}
			temp := "—"
			if c.Temp.ok() {
				temp = fmt.Sprint(float64(c.Temp))
			}
			out = append(out, g.Kind+strings.Join(ids, "+")+"="+temp)
		}
	}
	return strings.Join(out, " ")
}

func TestTopology(t *testing.T) {
	hybrid := map[string]string{"sys/devices/cpu_core/cpus": "0-3", "sys/devices/cpu_atom/cpus": "4-5",
		"proc/cpuinfo": "processor\t: 0\nmodel name\t: Intel(R) Core(TM) 5 220H"}
	for id, core := range []int{0, 0, 4, 4, 16, 17} { // core_id hat Lücken
		siblings, khz := []string{"0-1", "0-1", "2-3", "2-3", "4", "5"}[id], "4900000"
		if id > 3 {
			khz = "3700000"
		}
		addCPU(hybrid, id, 0, core, siblings, khz)
		addCache(hybrid, id, 0, "1", "Data", "48K", siblings)
		addCache(hybrid, id, 1, "1", "Instruction", "32K", siblings)
		addCache(hybrid, id, 2, "3", "Unified", "18M", "0-5")
	}
	addCoretemp(hybrid, 3, 0, map[int]int{0: 50, 4: 51, 16: 60, 17: 61})

	// Zwei Sockel mit denselben core_id, die zweiten Threads folgen am Ende.
	sockets := map[string]string{"proc/cpuinfo": "model name : Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz"}
	for id := range 8 {
		addCPU(sockets, id, id/2%2, id%2, fmt.Sprintf("%d,%d", id%4, id%4+4), "3300000")
	}
	addCoretemp(sockets, 1, 1, map[int]int{0: 70, 1: 71}) // Reihenfolge der Chips ist beliebig
	addCoretemp(sockets, 2, 0, map[int]int{0: 40, 1: 41})

	amd := map[string]string{"proc/cpuinfo": "model name : AMD Ryzen 5 7600 6-Core Processor",
		"sys/class/hwmon/hwmon0/name": "k10temp", "sys/class/hwmon/hwmon0/temp1_label": "Tctl", "sys/class/hwmon/hwmon0/temp1_input": "55000"}
	dense := map[string]string{"proc/cpuinfo": "model name : AMD Ryzen AI 9 HX 370 w/ Radeon 890M"}
	noHT, vm, arm := map[string]string{}, map[string]string{"proc/cpuinfo": "model name : QEMU Virtual CPU version 2.5+"}, map[string]string{}
	for id := range 2 {
		addCPU(amd, id, 0, id, fmt.Sprint(id), []string{"5170000", "5100000"}[id])
		addCPU(dense, id, 0, id, fmt.Sprint(id), []string{"5150000", "3300000"}[id])
		addCPU(noHT, id, 0, 4*id, fmt.Sprint(id), "3000000")
		addCPU(vm, id, id, 0, fmt.Sprint(id), "")
	}
	addCoretemp(noHT, 0, 0, map[int]int{0: 30, 4: 34})
	// Zwei Cluster zählen ihre Kerne beide ab 0, einen Sockel nennt ARM oft nicht.
	for id := range 4 {
		addCPU(arm, id, -1, id%2, fmt.Sprint(id), []string{"1800000", "2400000"}[id/2])
		arm["proc/cpuinfo"] += fmt.Sprintf("processor : %d\nCPU implementer : 0x41\nCPU part : %s\n\n", id, []string{"0xd05", "0xd0b"}[id/2])
	}
	bare := map[string]string{"proc/stat": "cpu 1 1 1 1 1\ncpu0 1 1 1 1 1\ncpu1 1 1 1 1 1"}

	for _, c := range []struct {
		name           string
		files          map[string]string
		model, cores   string
		count, threads num
		sockets        int
		uniform        bool
		max            float64
	}{
		{"Hybrid", hybrid, "Intel Core 5 220H", "P0+1=50 P2+3=51 E4=60 E5=61", 4, 6, 1, false, 4.9},
		{"zwei Sockel", sockets, "Intel Xeon E5-2680 v4", "0+4=40 1+5=41 2+6=70 3+7=71", 4, 8, 2, true, 3.3},
		{"AMD", amd, "AMD Ryzen 5 7600", "0=— 1=—", 2, 2, 1, true, 5.17},
		{"AMD mit kleinen Kernen", dense, "AMD Ryzen AI 9 HX 370", "0=— 1=—", 2, 2, 1, false, 5.15},
		{"ohne HT", noHT, "", "0=30 1=34", 2, 2, 1, true, 3},
		{"VM", vm, "QEMU Virtual CPU version 2.5+", "0=— 1=—", 2, 2, 2, false, math.NaN()},
		{"ARM", arm, "ARM Cortex-A55 + Cortex-A76", "Cortex-A762=— Cortex-A763=— Cortex-A550=— Cortex-A551=—", 4, 4, 1, false, 2.4},
		{"ohne Aufbau", bare, "", "0=— 1=—", none, 2, 0, false, math.NaN()},
	} {
		top := readTopology(fakeRoot(t, c.files))
		info := top.measure(nil, nil, nil)
		if info.Model != c.model || describe(info) != c.cores {
			t.Errorf("%s: %q %s, erwartet %q %s", c.name, info.Model, describe(info), c.model, c.cores)
		}
		same := func(a, b num) bool { return a == b || !a.ok() && !b.ok() }
		if !same(top.cores, c.count) || top.threads != c.threads || info.Sockets != c.sockets || info.Uniform != c.uniform || !same(info.Max, num(c.max)) {
			t.Errorf("%s: %v Kerne, %v Threads, %d Sockel, einheitlich %v, %v GHz", c.name, top.cores, top.threads, info.Sockets, info.Uniform, info.Max)
		}
		if _, err := json.Marshal(info); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	info := readTopology(fakeRoot(t, hybrid)).info
	if info.L1 != 4*80<<10 || info.L2.ok() || info.L3 != 18<<20 {
		t.Errorf("Caches %v %v %v", info.L1, info.L2, info.L3)
	}
}

// Melden zwei Chips denselben Kern, ist die Zuordnung unklar und die Temperatur entfällt.
func TestCoreSensorsAmbiguous(t *testing.T) {
	files := map[string]string{}
	addCoretemp(files, 0, 0, map[int]int{0: 40, 1: 41})
	addCoretemp(files, 1, 0, map[int]int{0: 50})
	if got := coreSensors(fakeRoot(t, files)); len(got) != 1 || got["0/1"] == "" {
		t.Errorf("%v", got)
	}
}

func TestLoadAndClock(t *testing.T) {
	prev := parseStat("cpu  100 0 100 800 0 0 0 0 50 0\ncpu0 10 0 10 80 0 0 0 0\ncpu1 10 0 10 80 0 0 0 0\nintr 5")
	cur := parseStat("cpu  130 0 120 940 10 0 0 0 50 0\ncpu0 40 0 30 130 0 0 0 0\ncpu1 10 0 10 80 0 0 0 0\ncpu2 1 1 1 1 1 1 1 1")
	for id, want := range map[int]num{allCPUs: 25, 0: 50, 1: none, 2: none, 3: none} {
		if got := load(prev, cur, id); got != want && (got.ok() || want.ok()) {
			t.Errorf("CPU %d: %v, erwartet %v", id, got, want)
		}
	}
	if sameThreads(prev, cur) || !sameThreads(cur, cur) {
		t.Error("sameThreads")
	}
	// Ohne cpufreq steht der Takt in /proc/cpuinfo.
	got := clocks(fakeRoot(t, map[string]string{"proc/cpuinfo": "processor : 0\ncpu MHz : 2400.5\nprocessor : 1\ncpu MHz : 1200"}))
	if len(got) != 2 || got[0] != 2.4005 || got[1] != 1.2 {
		t.Errorf("Takt %v", got)
	}
}

func TestMeminfo(t *testing.T) {
	m := parseMeminfo("MemTotal: 1000 kB\nMemFree: 100 kB\nMemAvailable: 400 kB\nBuffers: 50 kB\nCached: 300 kB\nSReclaimable: 40 kB\nShmem: 60 kB\nSwapTotal: 200 kB\nSwapFree: 150 kB")
	want := memInfo{Used: 600, Total: 1000, Avail: 400, Apps: 510, Shared: 60, Cache: 280, Buffers: 50, Free: 100, SwapUsed: 50, SwapTotal: 200}
	for _, p := range []*num{&want.Used, &want.Total, &want.Avail, &want.Apps, &want.Shared, &want.Cache, &want.Buffers, &want.Free, &want.SwapUsed, &want.SwapTotal} {
		*p *= 1024
	}
	if m != want {
		t.Errorf("%+v, erwartet %+v", m, want)
	}
	if m.Apps+m.Shared+m.Cache+m.Buffers+m.Free != m.Total {
		t.Error("Teile ergeben nicht die Summe")
	}
	if m := parseMeminfo("MemTotal: 1000 kB"); m.Used.ok() || m.Apps.ok() || m.SwapTotal.ok() {
		t.Errorf("erfundene Werte: %+v", m)
	}
}

func TestModules(t *testing.T) {
	module := func(id int, more string) string {
		var out string
		for _, line := range strings.Split("SIZE=17179869184,TYPE=DDR5,SERIAL_NUMBER=SECRET1,ASSET_TAG=SECRET2,PART_NUMBER=SECRET3,MANUFACTURER=Samsung,"+more, ",") {
			out += fmt.Sprintf("E:MEMORY_DEVICE_%d_%s\n", id, line)
		}
		return out
	}
	list, board := parseModules("E:ID_VENDOR=x\nE:MEMORY_DEVICE_0_PRESENT=0\nE:MEMORY_DEVICE_0_FORM_FACTOR=DIMM\n" +
		module(1, "LOCATOR=DIMM_A2,FORM_FACTOR=DIMM,TOTAL_WIDTH=72,DATA_WIDTH=64,SPEED_MTS=5600,CONFIGURED_SPEED_MTS=4800,RANK=2,CONFIGURED_VOLTAGE=1.35") +
		module(10, "LOCATOR=DIMM_B2,FORM_FACTOR=Row Of Chips,MANUFACTURER=80CE000080CE,TYPE=Unknown"))
	if len(list) != 2 {
		t.Fatalf("%+v", list)
	}
	if want := (memModule{"A2", 16 << 30, "DDR5", true, "Samsung", 4800, 5600, "socketed", 2, 1.35}); list[0] != want {
		t.Errorf("%+v", list[0])
	}
	if m := list[1]; m.Slot != "B2" || m.Type != "" || m.Maker != "" || m.ECC || m.Speed.ok() || m.Rated.ok() || m.Form != "soldered" || m.Ranks.ok() || m.Volt.ok() {
		t.Errorf("%+v", m)
	}
	// Die Seite hat keine Anmeldung: Seriennummern dürfen nie im JSON stehen.
	if b, err := json.Marshal(list); err != nil || strings.Contains(string(b), "SECRET") {
		t.Errorf("%s %v", b, err)
	}
	if board.Slots != 2 || board.Filled != 1 || board.Channels.ok() {
		t.Errorf("%+v", board)
	}
	if list, board := parseModules(""); list != nil || board.Slots.ok() || board.Filled.ok() || board.Channels.ok() || board.Timings != nil {
		t.Errorf("ohne Angaben: %+v %+v", list, board)
	}
}

func TestSlotNames(t *testing.T) {
	for _, c := range []struct{ slots, banks, want string }{
		{"Controller0-ChannelA,Controller1-ChannelA", "BANK 0,BANK 0", "A0,A1"},
		{"ChannelA-DIMM0,ChannelB-DIMM1", ",", "A0,B1"},
		{"DIMM 0,DIMM 1,DIMM 0,DIMM 1", "P0 CHANNEL A,P0 CHANNEL A,P0 CHANNEL B,P0 CHANNEL B", "A0,A1,B0,B1"},
		{"P1-DIMMA1,P2-DIMMA1", ",", "1,2"},
		{"A1,b2", ",", "A1,B2"},
		{"Bottom - Slot 1 (left),,Top", ",,", "1,2,3"},
	} {
		if got := slotNames(strings.Split(c.slots, ","), strings.Split(c.banks, ",")); !slices.Equal(got, strings.Split(c.want, ",")) {
			t.Errorf("%s: %v, erwartet %s", c.slots, got, c.want)
		}
	}
}

// Aufbau wie in der udev-Datenbank eines Mini-PCs mit verlötetem LPDDR5.
func TestSolderedMemory(t *testing.T) {
	var text string
	for i := 0; i < 8; i++ {
		text += strings.ReplaceAll(fmt.Sprintf(`E:#TOTAL_WIDTH=16
E:#DATA_WIDTH=16
E:#SIZE=3221225472
E:#FORM_FACTOR=Row Of Chips
E:#LOCATOR=Controller%d-Channel%c
E:#BANK_LOCATOR=BANK %d
E:#TYPE=LPDDR5
E:#SPEED_MTS=6400
E:#MANUFACTURER=Samsung
E:#SERIAL_NUMBER=SECRET
E:#ASSET_TAG=SECRET
E:#PART_NUMBER=SECRET
E:#RANK=2
E:#CONFIGURED_SPEED_MTS=5200
E:#CONFIGURED_VOLTAGE=0.5
E:#MODULE_MANUFACTURER_ID=Bank 1, Hex 0xCE
E:#MODULE_PRODUCT_ID=SECRET
`, i/4, 'A'+i%4, i%4), "#", fmt.Sprintf("MEMORY_DEVICE_%d_", i))
	}
	list, board := parseModules(text + "E:MEMORY_ARRAY_NUM_DEVICES=8\n")
	if len(list) != 8 || list[7] != (memModule{"D1", 3 << 30, "LPDDR5", false, "Samsung", 5200, 6400, "soldered", 2, 0.5}) {
		t.Fatalf("%+v", list)
	}
	if board.Channels != 8 || board.Slots.ok() || board.Filled.ok() {
		t.Errorf("%+v", board)
	}
	b, err := json.Marshal(snapshot{Modules: list, Board: board})
	if err != nil || strings.Contains(string(b), "SECRET") || !strings.Contains(string(b), `"board":{"slots":null,"filled":null,"channels":8,"timings":null,"active":null}`) {
		t.Errorf("%s %v", b, err)
	}
}

func TestMixedMemory(t *testing.T) {
	device := func(id int, lines string) (out string) {
		for _, line := range strings.Split(lines, ",") {
			out += fmt.Sprintf("E:MEMORY_DEVICE_%d_%s\n", id, line)
		}
		return out
	}
	list, board := parseModules(
		device(0, "SIZE=17179869184,TYPE=DDR4,FORM_FACTOR=DIMM,LOCATOR=ChannelA-DIMM0,RANK=2,CONFIGURED_VOLTAGE=1.35") +
			device(1, "PRESENT=0,TYPE=Unknown,FORM_FACTOR=DIMM,LOCATOR=ChannelA-DIMM1") +
			device(2, "SIZE=8589934592,TYPE=DDR4,FORM_FACTOR=DIMM,LOCATOR=ChannelB-DIMM0,RANK=1,CONFIGURED_VOLTAGE=1") +
			device(3, "PRESENT=0,TYPE=Unknown,FORM_FACTOR=DIMM,LOCATOR=ChannelB-DIMM1") +
			device(4, "SIZE=16777216,TYPE=Flash,FORM_FACTOR=Chip,LOCATOR=BIOS"))
	if len(list) != 2 || list[0].Ranks != 2 || list[1].Ranks != 1 || list[0].Volt != 1.35 || list[1].Volt.ok() {
		t.Errorf("%+v", list)
	}
	if board.Slots != 4 || board.Filled != 2 || board.Channels != 2 {
		t.Errorf("%+v", board)
	}
	// Unbekannte Bauform: Die Zahl der Steckplätze wäre geraten.
	if _, board := parseModules(device(0, "SIZE=1073741824,FORM_FACTOR=DIMM") + device(1, "SIZE=1073741824,FORM_FACTOR=Other")); board.Slots.ok() {
		t.Errorf("%+v", board)
	}
}

func TestVoltage(t *testing.T) {
	for text, want := range map[string]num{"1.35": 1.35, "0.5": 0.5, "1.05": 1.05} {
		if got := voltage(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	for _, text := range []string{"", "1", "2", "x", "0.0", "-1.2", "12.5"} {
		if got := voltage(text); got.ok() {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestChannels(t *testing.T) {
	for _, c := range []struct {
		slots, banks string
		want         num
	}{
		{"Controller0-ChannelA-DIMM0,Controller1-ChannelA-DIMM0", "BANK 0,BANK 0", 2},
		{"ChannelA-DIMM0,ChannelA-DIMM1,ChannelB-DIMM0", ",,", 2},
		{"DIMM 0,DIMM 1,DIMM 0,DIMM 1", "P0 CHANNEL A,P0 CHANNEL A,P0 CHANNEL B,P0 CHANNEL B", 2},
		{"DIMM 0,DIMM 0", "P0 CHANNEL A,P1 CHANNEL A", 2},
		{"D0,D1", "P0_Node0_Channel0_Dimm0,P0_Node0_Channel1_Dimm0", 2},
		{"ChannelA-DIMM0,ChannelA-DIMM0", "BANK 0,BANK 1", none},
		{"DIMM_A1,DIMM_B1", ",", none},
		{"ChannelA-DIMM0,DIMM 2", ",", none},
	} {
		got := channels(strings.Split(c.slots, ","), strings.Split(c.banks, ","))
		if got != c.want && (got.ok() || c.want.ok()) {
			t.Errorf("%s: %v, erwartet %v", c.slots, got, c.want)
		}
	}
	if channels(nil, nil).ok() {
		t.Error("Kanäle ohne Module")
	}
}

// report legt eine Datei des optionalen Helfers an.
func reportFile(t *testing.T, name, text string) (root string) {
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Dir(root+name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+name, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestProfiles(t *testing.T) {
	list := []memModule{{Type: "DDR5"}, {Type: "DDR5"}}
	profile := `{"type":"DDR5","speed":5600,"cl":46,"rcd":45,"rp":45,"ras":90,"count":%d}`
	two := fmt.Sprintf(`{"profiles":[`+profile+`]}`, 2)
	read := func(text string, list []memModule) int {
		return len(readProfiles(reportFile(t, "/run/lildashboard-spd/profiles.json", text), list))
	}
	if read(two, list) != 1 || read(fmt.Sprintf(`{"profiles":[`+profile+`,`+strings.Replace(profile, "46", "40", 1)+`]}`, 1, 1), list) != 2 {
		t.Error("gültige Profile fehlen")
	}
	for name, n := range map[string]int{
		"leer":             read("", list),
		"ohne Profile":     read(`{}`, list),
		"ein Modul fehlt":  read(fmt.Sprintf(`{"profiles":[`+profile+`]}`, 1), list),
		"falscher Typ":     read(two, []memModule{{Type: "DDR5"}, {Type: "DDR4"}}),
		"keine Module":     read(two, nil),
		"unmögliche Stufe": read(strings.Replace(two, "5600", "5601", 1), list),
		"unmögliche Takte": read(strings.Replace(two, "46", "-1", 1), list),
		"zu groß":          read(two+strings.Repeat(" ", 1<<16), list),
	} {
		if n != 0 {
			t.Error(name)
		}
	}
	if readProfiles(t.TempDir(), list) != nil {
		t.Error("ohne Datei")
	}
}

func TestActiveTimings(t *testing.T) {
	list := []memModule{{Type: "DDR4", Speed: 2667}, {Type: "DDR4", Speed: 2666}}
	active := `{"type":"DDR4","speed":2666,"cl":18,"rcd":22,"rp":22,"ras":42,"count":2}`
	read := func(text string, list []memModule) int {
		return len(readActive(reportFile(t, "/run/lildashboard-timings/active.json", `{"active":[`+text+`]}`), list))
	}
	if read(active, list) != 1 || read(active+","+strings.Replace(active, "18", "19", 1), list) != 2 {
		t.Error("gültige Timings fehlen")
	}
	for name, n := range map[string]int{
		"leer":             read("", list),
		"anderer Takt":     read(active, []memModule{{Type: "DDR4", Speed: 2666}, {Type: "DDR4", Speed: 2400}}),
		"Takt unbekannt":   read(active, []memModule{{Type: "DDR4", Speed: none}}),
		"falscher Typ":     read(active, []memModule{{Type: "DDR5", Speed: 2666}}),
		"keine Module":     read(active, nil),
		"unmögliche Takte": read(strings.Replace(active, "18", "1", 1), list),
		"ohne Takt":        read(strings.Replace(active, "2666", "0", 1), list),
	} {
		if n != 0 {
			t.Error(name)
		}
	}
	if readActive(t.TempDir(), list) != nil {
		t.Error("ohne Datei")
	}
}
