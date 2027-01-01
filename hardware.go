package main

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"lildashboard/internal/spd"
)

// Hier stehen die Werte der Ansicht "System": Aufbau und Temperatur der CPU, Last und
// Takt je Thread, Aufteilung des RAM und die Module. Alles kommt ohne root aus /proc,
// /sys und der udev-Datenbank. Was das System nicht meldet, bleibt leer. root ist das
// Verzeichnis, unter dem /proc, /sys und /run liegen, nur die Tests setzen es.

// ---------------------------------------------------------------- CPU

// cpuInfo geht an den Browser.
type cpuInfo struct {
	Model   string      `json:"model"`   // leer = unbekannt
	Sockets int         `json:"sockets"` // 0 = unbekannt
	Uniform bool        `json:"uniform"` // alle Kerne sind gleich, false = nein oder unbekannt
	Max     num         `json:"max"`     // höchster Takt in GHz
	L1      num         `json:"l1"`      // Summe aller Caches einer Ebene in Byte
	L2      num         `json:"l2"`
	L3      num         `json:"l3"`
	Groups  []coreGroup `json:"groups"`
}

// coreGroup sind Kerne derselben Bauart, bei den meisten CPUs gibt es nur eine.
type coreGroup struct {
	Kind  string     `json:"kind"` // "P", "E", "LP", ein Name wie "Cortex-A76" oder leer
	Max   num        `json:"max"`  // höchster Takt in GHz
	Cores []coreView `json:"cores"`
}

type coreView struct {
	Temp    num          `json:"temp"` // Temperatur des physischen Kerns
	Threads []threadView `json:"threads"`
	sensor  string
}

type threadView struct {
	ID   int `json:"id"`   // Nummer wie in /proc/stat
	Load num `json:"load"` // Prozent
	GHz  num `json:"ghz"`
}

// topology ist der feste Teil von cpuInfo, gelesen beim Start und wenn sich die Zahl
// der aktiven Threads ändert.
type topology struct {
	info           cpuInfo
	cores, threads num
}

const cpuDir = "/sys/devices/system/cpu/cpu"

// cpuList liest Angaben wie "0-3,8".
func cpuList(s string) (ids []int) {
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		from, to, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(from)
		b := a
		if isRange && err == nil {
			b, err = strconv.Atoi(to)
		}
		if err != nil || b-a > 1<<16 {
			return nil
		}
		for ; a <= b; a++ {
			ids = append(ids, a)
		}
	}
	return ids
}

func readTopology(root string) topology {
	model, parts := parseCPUInfo(readString(root + "/proc/cpuinfo"))
	t := topology{info: cpuInfo{Model: model, Max: none, L1: none, L2: none, L3: none}, cores: none, threads: none}

	var ids []int
	dirs, _ := filepath.Glob(root + cpuDir + "[0-9]*/topology")
	for _, d := range dirs {
		if id, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(filepath.Dir(d)), "cpu")); err == nil {
			ids = append(ids, id)
		}
	}
	known := len(ids) > 0
	if !known { // ohne Angaben zum Aufbau steht jeder Thread für sich
		for id := range parseStat(readString(root + "/proc/stat")) {
			if id >= 0 {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return t
	}
	sort.Ints(ids)
	t.threads = num(len(ids))

	// Threads eines Kerns nennt der Kernel selbst. core_id allein reicht nicht: Auf ARM
	// wiederholt sie sich je Cluster und bei mehreren Sockeln je Sockel.
	type core struct {
		threads []int
		sensor  string
		max     num
		caches  string
	}
	var cores []*core
	byKey, sockets := map[string]*core{}, map[string]bool{}
	sensors := coreSensors(root)
	for _, id := range ids {
		dir := root + cpuDir + strconv.Itoa(id)
		pkg, number := readString(dir+"/topology/physical_package_id"), readString(dir+"/topology/core_id")
		key := readString(dir + "/topology/core_cpus_list")
		if key == "" {
			key = readString(dir + "/topology/thread_siblings_list")
		}
		if key == "" {
			key = pkg + "/" + number
		}
		if !known {
			key = strconv.Itoa(id)
		}
		c := byKey[key]
		if c == nil {
			c = &core{max: parseNum(readString(dir+"/cpufreq/cpuinfo_max_freq")) / 1e6, caches: cacheSizes(dir)}
			c.sensor = sensors[pkg+"/"+number]
			byKey[key] = c
			cores = append(cores, c)
		}
		c.threads = append(c.threads, id)
		if pkg != "" {
			sockets[pkg] = true
		}
	}
	if known {
		t.cores = num(len(cores))
		t.info.Sockets = len(sockets)
	}
	t.info.L1, t.info.L2, t.info.L3 = cacheTotals(root, ids)

	// Bauart je Kern: Hybride Intel-CPUs haben je Art eine Liste, ARM nennt den Kerntyp.
	kinds, order := map[int]string{}, []string{"P", "E", "LP"}
	for i, pmu := range []string{"cpu_core", "cpu_atom", "cpu_lowpower"} {
		for _, id := range cpuList(readString(root + "/sys/devices/" + pmu + "/cpus")) {
			kinds[id] = order[i]
		}
	}
	if len(kinds) == 0 {
		kinds, order = parts, nil
	}
	names := map[string]bool{}
	for _, c := range cores {
		names[kinds[c.threads[0]]] = true
	}
	split := !names[""] && (len(names) > 1 || order != nil)

	groups := map[string]*coreGroup{}
	fastest, slowest, same := none, none, true
	for _, c := range cores {
		kind := ""
		if split {
			kind = kinds[c.threads[0]]
		}
		g := groups[kind]
		if g == nil {
			g = &coreGroup{Kind: kind, Max: none}
			groups[kind] = g
			if !slices.Contains(order, kind) {
				order = append(order, kind)
			}
		}
		view := coreView{Temp: none, sensor: c.sensor}
		for _, id := range c.threads {
			view.Threads = append(view.Threads, threadView{ID: id, Load: none, GHz: none})
		}
		g.Cores = append(g.Cores, view)
		if !g.Max.ok() || c.max > g.Max {
			g.Max = c.max
		}
		if !fastest.ok() || c.max > fastest {
			fastest = c.max
		}
		if !slowest.ok() || c.max < slowest {
			slowest = c.max
		}
		same = same && c.max.ok() && c.caches == cores[0].caches
	}
	for _, kind := range order {
		if g := groups[kind]; g != nil {
			t.info.Groups = append(t.info.Groups, *g)
		}
	}
	// ARM-Kerntypen von schnell nach langsam.
	if split && order[0] != "P" {
		sort.SliceStable(t.info.Groups, func(i, j int) bool { return t.info.Groups[i].Max > t.info.Groups[j].Max })
	}
	t.info.Max = fastest
	// Einzelne Kerne dürfen etwas höher takten (Turbo Max, bevorzugte Kerne). Bei größerem
	// Abstand, etwa Zen 5 mit Zen 5c, ist die CPU nicht einheitlich.
	t.info.Uniform = known && len(groups) == 1 && !split && same && slowest >= 0.85*fastest
	return t
}

// parseCPUInfo liest aus /proc/cpuinfo den Namen der CPU und bei ARM den Typ je Kern.
func parseCPUInfo(text string) (model string, parts map[int]string) {
	parts = map[int]string{}
	id, arm, fallback := -1, false, ""
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "processor":
			if n, err := strconv.Atoi(v); err == nil {
				id = n
			}
		case "model name":
			if model == "" {
				model = cleanModel(v)
			}
		case "cpu model", "cpu", "hardware":
			if fallback == "" {
				fallback = cleanModel(v)
			}
		case "cpu implementer":
			arm = v == "0x41"
		case "cpu part":
			if name := armParts[v]; arm && name != "" && id >= 0 {
				parts[id] = name
			}
		}
	}
	if len(parts) > 0 { // genauer als "ARMv7 Processor rev 4 (v7l)"
		var names []string
		for i := 0; i <= id; i++ {
			if name := parts[i]; name != "" && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		return "ARM " + strings.Join(names, " + "), parts
	}
	if model == "" || model == "unknown" {
		model = fallback
	}
	return model, parts
}

// armParts sind die Kerntypen von ARM selbst (Hersteller 0x41).
var armParts = map[string]string{
	"0xc07": "Cortex-A7", "0xc08": "Cortex-A8", "0xc09": "Cortex-A9", "0xc0f": "Cortex-A15",
	"0xd03": "Cortex-A53", "0xd04": "Cortex-A35", "0xd05": "Cortex-A55", "0xd07": "Cortex-A57",
	"0xd08": "Cortex-A72", "0xd09": "Cortex-A73", "0xd0a": "Cortex-A75", "0xd0b": "Cortex-A76",
	"0xd0c": "Neoverse-N1", "0xd0d": "Cortex-A77", "0xd40": "Neoverse-V1", "0xd41": "Cortex-A78",
	"0xd44": "Cortex-X1", "0xd46": "Cortex-A510", "0xd47": "Cortex-A710", "0xd48": "Cortex-X2",
	"0xd49": "Neoverse-N2", "0xd4d": "Cortex-A715", "0xd4e": "Cortex-X3", "0xd4f": "Neoverse-V2",
	"0xd80": "Cortex-A520", "0xd81": "Cortex-A720", "0xd82": "Cortex-X4",
}

var modelNoise = regexp.MustCompile(`(?i)\((r|tm|c)\)| @ .*$| \d+-core processor| processor$| w(ith|/) radeon.*$`)

// cleanModel kürzt "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz" auf "Intel Xeon E5-2680 v4".
func cleanModel(s string) string {
	s = modelNoise.ReplaceAllString(s, "")
	if strings.HasPrefix(s, "Intel") {
		s = strings.Replace(s+" ", " CPU ", " ", 1)
	}
	return strings.Join(strings.Fields(s), " ")
}

type cache struct{ level, kind, size, shared string }

func caches(dir string) (list []cache) {
	found, _ := filepath.Glob(dir + "/cache/index[0-9]*")
	for _, d := range found {
		list = append(list, cache{readString(d + "/level"), readString(d + "/type"), readString(d + "/size"), readString(d + "/shared_cpu_list")})
	}
	return list
}

// cacheSizes ist für gleich gebaute Kerne gleich.
func cacheSizes(dir string) string {
	var out strings.Builder
	for _, c := range caches(dir) {
		out.WriteString(c.level + c.kind + c.size + " ")
	}
	return out.String()
}

// cacheTotals zählt jeden Cache einmal, auch wenn sich mehrere Threads einen teilen.
// L1 sind Daten und Befehle zusammen. Fehlt eine Größe, ist die Ebene unbekannt.
func cacheTotals(root string, ids []int) (l1, l2, l3 num) {
	total, seen := map[string]num{}, map[cache]bool{}
	for _, id := range ids {
		for _, c := range caches(root + cpuDir + strconv.Itoa(id)) {
			if seen[c] {
				continue
			}
			seen[c] = true
			size := cacheBytes(c.size)
			if c.shared == "" {
				size = none
			}
			total[c.level] += size // NaN bleibt NaN
		}
	}
	level := func(name string) num {
		if v, ok := total[name]; ok {
			return v
		}
		return none
	}
	return level("1"), level("2"), level("3")
}

// cacheBytes liest Größen wie "1280K".
func cacheBytes(s string) num {
	unit := num(1)
	switch {
	case strings.HasSuffix(s, "K"):
		unit = 1 << 10
	case strings.HasSuffix(s, "M"):
		unit = 1 << 20
	case strings.HasSuffix(s, "G"):
		unit = 1 << 30
	}
	if v := parseNum(strings.TrimRight(s, "KMG")) * unit; v > 0 {
		return v
	}
	return none
}

// coreSensors ordnet "Sockel/core_id" den Sensor des Kerns zu. Nur coretemp (Intel) misst
// je Kern, AMD und ARM nicht. Mehrdeutige Angaben entfallen, statt geraten zu werden.
func coreSensors(root string) map[string]string {
	sensors, twice := map[string]string{}, map[string]bool{}
	chips, _ := filepath.Glob(root + "/sys/class/hwmon/hwmon*")
	for _, chip := range chips {
		if readString(chip+"/name") != "coretemp" {
			continue
		}
		pkg, cores := "", map[string]string{}
		labels, _ := filepath.Glob(chip + "/temp*_label")
		for _, l := range labels {
			text, input := readString(l), strings.TrimSuffix(l, "_label")+"_input"
			if id, ok := strings.CutPrefix(text, "Package id "); ok {
				pkg = id
			} else if id, ok := strings.CutPrefix(text, "Core "); ok {
				cores[id] = input
			}
		}
		if pkg == "" { // sehr alte CPUs: eindeutig nur bei einem einzigen Sockel
			pkg = "0"
			if other, _ := filepath.Glob(root + "/sys/devices/platform/coretemp.*"); len(other) > 1 {
				continue
			}
		}
		for id, input := range cores {
			key := pkg + "/" + id
			twice[key] = twice[key] || sensors[key] != ""
			sensors[key] = input
		}
	}
	for key, double := range twice {
		if double {
			delete(sensors, key)
		}
	}
	return sensors
}

// cpuTime ist die beschäftigte und gesamte Zeit seit dem Systemstart.
type cpuTime struct{ busy, total uint64 }

const allCPUs = -1

// parseStat liest /proc/stat: je Thread seine Nummer, dazu allCPUs für die Summe.
func parseStat(text string) map[int]cpuTime {
	times := map[int]cpuTime{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		id := allCPUs
		if f[0] != "cpu" {
			n, err := strconv.Atoi(f[0][3:])
			if err != nil {
				continue
			}
			id = n
		}
		var t cpuTime
		ok := true
		// guest und guest_nice stecken bereits in user und nice.
		for i, s := range f[1:min(len(f), 9)] {
			v, err := strconv.ParseUint(s, 10, 64)
			ok = ok && err == nil
			t.total += v
			if i != 3 && i != 4 { // idle, iowait
				t.busy += v
			}
		}
		if ok {
			times[id] = t
		}
	}
	return times
}

// load ist die Auslastung in Prozent zwischen zwei Messungen.
func load(prev, cur map[int]cpuTime, id int) num {
	a, ok1 := prev[id]
	b, ok2 := cur[id]
	if !ok1 || !ok2 || b.total <= a.total || b.busy < a.busy {
		return none
	}
	return num(min(100, 100*float64(b.busy-a.busy)/float64(b.total-a.total)))
}

// clocks liefert den aktuellen Takt je Thread in GHz.
func clocks(root string) map[int]num {
	out := map[int]num{}
	files, _ := filepath.Glob(root + cpuDir + "[0-9]*/cpufreq/scaling_cur_freq")
	for _, f := range files {
		id, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(filepath.Dir(filepath.Dir(f))), "cpu"))
		if v := parseNum(readString(f)) / 1e6; err == nil && v > 0 {
			out[id] = v
		}
	}
	if len(out) > 0 {
		return out
	}
	id := -1
	for _, line := range strings.Split(readString(root+"/proc/cpuinfo"), "\n") {
		k, v, _ := strings.Cut(line, ":")
		switch strings.TrimSpace(k) {
		case "processor":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				id = n
			}
		case "cpu MHz":
			if ghz := parseNum(v) / 1e3; id >= 0 && ghz > 0 {
				out[id] = ghz
			}
		}
	}
	return out
}

// measure ergänzt den festen Aufbau um die aktuellen Werte.
func (t topology) measure(prev, cur map[int]cpuTime, ghz map[int]num) cpuInfo {
	info := t.info
	info.Groups = slices.Clone(info.Groups)
	for i := range info.Groups {
		g := &info.Groups[i]
		g.Cores = slices.Clone(g.Cores)
		for j := range g.Cores {
			c := &g.Cores[j]
			if c.sensor != "" {
				c.Temp = temperature([]string{c.sensor})
			}
			c.Threads = slices.Clone(c.Threads)
			for k := range c.Threads {
				th := &c.Threads[k]
				th.Load = load(prev, cur, th.ID)
				if v, ok := ghz[th.ID]; ok {
					th.GHz = v
				}
			}
		}
	}
	return info
}

// sameThreads meldet, ob in beiden Messungen dieselben Threads aktiv sind.
func sameThreads(a, b map[int]cpuTime) bool {
	for id := range a {
		if _, ok := b[id]; !ok {
			return false
		}
	}
	return len(a) == len(b)
}

// ---------------------------------------------------------------- RAM

// memInfo geht an den Browser, alle Angaben in Byte. Used ist gesamt minus verfügbar.
// Apps, Shared, Cache, Buffers und Free ergeben zusammen Total.
type memInfo struct {
	Used      num `json:"used"`
	Total     num `json:"total"`
	Avail     num `json:"avail"`
	Apps      num `json:"apps"`
	Shared    num `json:"shared"`
	Cache     num `json:"cache"`
	Buffers   num `json:"buffers"`
	Free      num `json:"free"`
	SwapUsed  num `json:"swapUsed"`
	SwapTotal num `json:"swapTotal"` // 0 = keiner eingerichtet
}

func parseMeminfo(text string) memInfo {
	vals := map[string]num{}
	for _, line := range strings.Split(text, "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			vals[strings.TrimSuffix(f[0], ":")] = parseNum(f[1]) * 1024
		}
	}
	get := func(name string) num {
		if v, ok := vals[name]; ok {
			return v
		}
		return none
	}
	positive := func(v num) num {
		if v >= 0 {
			return v
		}
		return none
	}
	m := memInfo{Total: get("MemTotal"), Avail: get("MemAvailable"), Shared: get("Shmem"),
		Buffers: get("Buffers"), Free: get("MemFree"), SwapTotal: get("SwapTotal")}
	files := get("Cached") + get("SReclaimable") // enthält Shmem
	m.Used = positive(m.Total - m.Avail)
	m.Apps = positive(m.Total - m.Free - m.Buffers - files)
	m.Cache = positive(files - m.Shared)
	m.SwapUsed = positive(m.SwapTotal - get("SwapFree"))
	return m
}

// memModule ist ein Speichermodul. Seriennummer, Inventarnummer und Teilenummer stehen in
// derselben Quelle und bleiben bewusst weg, denn die Seite hat keine Anmeldung.
type memModule struct {
	Slot  string `json:"slot"` // kurzer Name des Steckplatzes
	Size  num    `json:"size"`
	Type  string `json:"type"` // etwa "DDR5"
	ECC   bool   `json:"ecc"`
	Maker string `json:"maker"`
	Speed num    `json:"speed"` // eingestellt, in MT/s
	Rated num    `json:"rated"` // höchstens möglich
	Form  string `json:"form"`  // "socketed", "soldered" oder leer
	Ranks num    `json:"ranks"`
	Volt  num    `json:"volt"` // eingestellt
}

// memBoard sind Angaben zu allen Modulen zusammen.
type memBoard struct {
	Slots    num           `json:"slots"`    // Steckplätze, auch leere
	Filled   num           `json:"filled"`   // davon belegt
	Channels num           `json:"channels"` // Kanäle, an denen Module hängen
	Timings  []spd.Timings `json:"timings"`  // Profile der Module, null = nicht lesbar
	Active   []spd.Timings `json:"active"`   // aktive Timings des Speichercontrollers, null = nicht lesbar
}

// udevDMI schreibt udev beim Systemstart aus den DMI-Tabellen, die selbst nur root lesen darf.
const udevDMI = "/run/udev/data/+dmi:id"

var (
	slotController = regexp.MustCompile(`(?i)^controller(\d+)-channel([a-z])(?:-dimm0)?$`)
	slotChannel    = regexp.MustCompile(`(?i)channel[-_ ]?([a-z])[-_ ]?dimm[-_ ]?(\d+)$`)
	slotDIMM       = regexp.MustCompile(`(?i)dimm[-_ ]?([a-z]?\d+)$`)
	slotPlain      = regexp.MustCompile(`^[A-Za-z]?\d{0,2}$`)
	bankChannel    = regexp.MustCompile(`(?i)channel[-_ ]?([a-z])$`)
	channelName    = regexp.MustCompile(`(?i)^(.*channel[-_ ]?(?:[a-z]|\d+))(?:[^a-z0-9]|$)`)
	hexOnly        = regexp.MustCompile(`^(0[xX])?[0-9A-Fa-f]{4,}$`)
)

func parseModules(text string) ([]memModule, memBoard) {
	board := memBoard{Slots: none, Filled: none, Channels: none}
	devices := map[int]map[string]string{}
	last := -1
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "E:MEMORY_DEVICE_")
		number, rest, ok2 := strings.Cut(rest, "_")
		key, value, ok3 := strings.Cut(rest, "=")
		id, err := strconv.Atoi(number)
		if !ok || !ok2 || !ok3 || err != nil || id < 0 || id > 1<<10 {
			continue
		}
		if devices[id] == nil {
			devices[id] = map[string]string{}
		}
		devices[id][key] = strings.TrimSpace(value)
		last = max(last, id)
	}
	word := func(s string) string {
		switch strings.ToLower(s) {
		case "", "unknown", "other", "not specified", "undefined", "none", "n/a", "no dimm", "<out of spec>", "default string", "to be filled by o.e.m.":
			return ""
		}
		if len(s) > 40 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) {
			return ""
		}
		return s
	}
	positive := func(s string) num {
		if v := parseNum(s); v > 0 {
			return v
		}
		return none
	}
	var list []memModule
	var slots, banks []string
	sockets, filled, unclear := 0, 0, false
	for id := 0; id <= last; id++ {
		d := devices[id]
		if d == nil {
			continue
		}
		switch d["TYPE"] {
		case "Flash", "ROM", "EEPROM", "FEPROM", "EPROM": // der Chip des BIOS, kein RAM
			continue
		}
		size, form := positive(d["SIZE"]), formFactor(d["FORM_FACTOR"])
		switch form {
		case "socketed":
			sockets++
			if size.ok() {
				filled++
			}
		case "":
			unclear = true
		}
		if !size.ok() { // leerer Steckplatz
			continue
		}
		m := memModule{Form: form, Ranks: positive(d["RANK"]), Volt: voltage(d["CONFIGURED_VOLTAGE"]), Size: size, Type: word(d["TYPE"]), Maker: word(d["MANUFACTURER"]),
			Speed: positive(d["CONFIGURED_SPEED_MTS"]), Rated: positive(d["SPEED_MTS"])}
		if hexOnly.MatchString(m.Maker) { // Kennnummer statt Name
			m.Maker = ""
		}
		// 72 statt 64 Leitungen: Die zusätzlichen tragen die Prüfsumme.
		m.ECC = positive(d["DATA_WIDTH"]).ok() && parseNum(d["TOTAL_WIDTH"]) > parseNum(d["DATA_WIDTH"])
		list = append(list, m)
		slots, banks = append(slots, word(d["LOCATOR"])), append(banks, word(d["BANK_LOCATOR"]))
	}
	for i, name := range slotNames(slots, banks) {
		list[i].Slot = name
	}
	if len(list) > 0 && sockets > 0 && !unclear {
		board.Slots, board.Filled = num(sockets), num(filled)
	}
	board.Channels = channels(slots, banks)
	return list, board
}

func formFactor(s string) string {
	switch s = strings.ToLower(s); {
	case strings.Contains(s, "dimm") || strings.Contains(s, "camm"):
		return "socketed"
	case s == "row of chips" || s == "chip" || s == "die":
		return "soldered"
	}
	return ""
}

// voltage liest eine Spannung in Volt. udev rundet glatte Zehntel auf eine Ziffer: Aus
// 1,1 und 1,2 V wird beides "1". Ganze Zahlen sagen deshalb nichts aus.
func voltage(s string) num {
	if v := parseNum(s); strings.Contains(s, ".") && v > 0 && v < 5 {
		return v
	}
	return none
}

// channels zählt die Kanäle, an denen Module hängen. Das geht nur, wenn das BIOS sie beim
// Namen nennt: "A1" oder "DIMM_A1" meint je nach Hersteller den Kanal oder die CPU.
func channels(slots, banks []string) num {
	found, places := map[string]bool{}, map[string]bool{}
	for i, slot := range slots {
		name, place := channelName.FindStringSubmatch(slot), slot
		if name == nil {
			name, place = channelName.FindStringSubmatch(banks[i]), slot+"\n"+banks[i]
		}
		// Derselbe Platz zweimal, etwa bei zwei CPUs: Dann ist auch der Kanal nicht eindeutig.
		if name == nil || places[place] {
			return none
		}
		places[place], found[strings.ToUpper(name[1])] = true, true
	}
	if len(found) == 0 {
		return none
	}
	return num(len(found))
}

// readReport liest, was der optionale Helfer aus contrib/spd hinterlegt hat. Der Server
// selbst greift nie auf Module oder Speichercontroller zu.
func readReport(name string) (r spd.Report) {
	f, err := os.Open(name)
	if err != nil {
		return r
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<16+1))
	if err != nil || len(b) > 1<<16 || json.Unmarshal(b, &r) != nil {
		return spd.Report{}
	}
	return r
}

// readProfiles liefert die Profile der Module. Nur wenn sie zu Zahl und Typ der Module
// passen, gelten sie für den ganzen Speicher.
func readProfiles(root string, list []memModule) []spd.Timings {
	profiles, count := readReport(root+"/run/lildashboard-spd/profiles.json").Profiles, 0
	for _, p := range profiles {
		if !p.ValidProfile() || slices.ContainsFunc(list, func(m memModule) bool { return m.Type != p.Type }) {
			return nil
		}
		count += p.Count
	}
	if count == 0 || count != len(list) {
		return nil
	}
	return profiles
}

// readActive liefert die aktiven Timings. Typ und Takt müssen zu dem passen, was das BIOS
// für jedes Modul meldet, bis auf die Rundung (2666 oder 2667).
func readActive(root string, list []memModule) []spd.Timings {
	active := readReport(root + "/run/lildashboard-timings/active.json").Active
	if len(active) == 0 || len(list) == 0 {
		return nil
	}
	for _, a := range active {
		fits := func(m memModule) bool { return m.Type == a.Type && math.Abs(float64(m.Speed)-float64(a.Speed)) < 10 }
		if !a.ValidActive() || slices.ContainsFunc(list, func(m memModule) bool { return !fits(m) }) {
			return nil
		}
	}
	return active
}

// slotNames kürzt Steckplätze auf zwei bis drei Zeichen, etwa "Controller0-ChannelA" auf
// "A0" und "DIMM_B2" auf "B2". Gelingt das nicht für alle eindeutig, wird durchgezählt.
func slotNames(slots, banks []string) []string {
	unique := func(name func(i int) string) []string {
		seen, out := map[string]bool{"": true}, make([]string, len(slots))
		for i := range slots {
			out[i] = strings.ToUpper(name(i))
			if seen[out[i]] {
				return nil
			}
			seen[out[i]] = true
		}
		return out
	}
	short := func(i int) string {
		if m := slotController.FindStringSubmatch(slots[i]); m != nil {
			return m[2] + m[1]
		}
		if m := slotChannel.FindStringSubmatch(slots[i]); m != nil {
			return m[1] + m[2]
		}
		if m := slotDIMM.FindStringSubmatch(slots[i]); m != nil {
			return m[1]
		}
		if slotPlain.MatchString(slots[i]) {
			return slots[i]
		}
		return ""
	}
	if out := unique(short); out != nil {
		return out
	}
	// Viele AMD-Boards nennen jeden Platz "DIMM 0" und den Kanal nur in der Bank.
	if out := unique(func(i int) string {
		if m := bankChannel.FindStringSubmatch(banks[i]); m != nil && short(i) != "" {
			return m[1] + short(i)
		}
		return ""
	}); out != nil {
		return out
	}
	return unique(func(i int) string { return strconv.Itoa(i + 1) })
}
