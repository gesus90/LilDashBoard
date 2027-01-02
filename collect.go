package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	sampleEvery = 2 * time.Second  // CPU, RAM, Temperatur, Netzwerk, Disk-I/O
	slowEvery   = 10 * time.Second // Dateisysteme, Prozesse, Container
	moduleWait  = 5 * time.Minute  // so lange nach dem Start wird nach Angaben zu den RAM-Modulen gesucht
	historySpan = time.Hour
	maxBuckets  = 240 // Obergrenze der Verlaufspunkte pro Antwort
)

// num ist ein Messwert. NaN bedeutet "nicht verfügbar" und wird zu null.
type num float64

var none = num(math.NaN())

func (n num) ok() bool { return !math.IsNaN(float64(n)) && !math.IsInf(float64(n), 0) }

func (n num) MarshalJSON() ([]byte, error) {
	if !n.ok() {
		return []byte("null"), nil
	}
	return strconv.AppendFloat(nil, math.Round(float64(n)*100)/100, 'f', -1, 64), nil
}

type sample struct {
	t                              time.Time
	cpu, ram, temp, rx, tx, rd, wr num // cpu und ram in Prozent
}

type filesystem struct {
	dev, device string // Gerätenummer und Kernelname für die RAID-Zuordnung
	Label       string `json:"label"` // leer beim Wurzelverzeichnis
	Kind        string `json:"kind"`  // "SSD", "HDD" oder leer = unbekannt
	Mount       string `json:"mount"`
	Used        uint64 `json:"used"`
	Total       uint64 `json:"total"`
}

type snapshot struct {
	Host string `json:"host"`
	CPU  struct {
		Pct     num   `json:"pct"`
		Avg     num   `json:"avg"`
		Peak    num   `json:"peak"`
		Since   int64 `json:"since"` // Beginn von avg und peak in ms
		Cores   num   `json:"cores"`
		Threads num   `json:"threads"`
		GHz     num   `json:"ghz"`
	} `json:"cpu"`
	HW      cpuInfo     `json:"hw"`
	Mem     memInfo     `json:"mem"`
	Modules []memModule `json:"modules"` // null = keine Angaben vom System
	Board   memBoard    `json:"board"`
	Temp    struct {
		Now num `json:"now"`
		Min num `json:"min"`
		Avg num `json:"avg"`
		Max num `json:"max"`
	} `json:"temp"`
	Net struct {
		Rx num `json:"rx"`
		Tx num `json:"tx"`
	} `json:"net"`
	IO struct {
		R num `json:"r"`
		W num `json:"w"`
	} `json:"io"`
	FS         []filesystem  `json:"fs"`
	Uptime     num           `json:"uptime"`
	Load       []num         `json:"load"`
	Procs      num           `json:"procs"`
	Containers num           `json:"containers"`
	History    history       `json:"history"`
	Services   []serviceView `json:"services"` // null = keine Datei angegeben
	Usage      []usageView   `json:"usage"`    // null = alle Anbieter abgeschaltet
}

// history enthält gleich breite Zeitabschnitte (Mittelwerte), älteste zuerst.
type history struct {
	Now    int64       `json:"now"`    // Serverzeit in ms
	Start  int64       `json:"start"`  // Beginn des ersten Abschnitts in ms
	Step   int64       `json:"step"`   // Abschnittsbreite in ms
	Window int64       `json:"window"` // dargestellter Zeitraum in ms
	CPU    []num       `json:"cpu"`
	RAM    []num       `json:"ram"`
	Temp   []num       `json:"temp"`
	Rx     []num       `json:"rx"`
	Tx     []num       `json:"tx"`
	R      []num       `json:"r"`
	W      []num       `json:"w"`
	Recent fineHistory `json:"recent"`
}

// fineHistory sind CPU und RAM der letzten fünf Minuten in feineren Abschnitten,
// weil die Abschnitte oben mit dem Fenster gröber werden.
type fineHistory struct {
	Start int64 `json:"start"`
	Step  int64 `json:"step"`
	CPU   []num `json:"cpu"`
	RAM   []num `json:"ram"`
}

const recentSpan, recentStep = 5 * time.Minute, 2 * sampleEvery

func buildRecent(samples []sample, now time.Time) fineHistory {
	step := recentStep.Milliseconds()
	n := recentSpan.Milliseconds()/step + 1
	r := fineHistory{Start: (now.UnixMilli()/step - n + 1) * step, Step: step, CPU: make([]num, n), RAM: make([]num, n)}
	buckets := make([][2]mean, n)
	for _, s := range samples {
		ms := s.t.UnixMilli()
		if k := (ms - r.Start) / step; ms >= r.Start && k < n {
			buckets[k][0].add(s.cpu)
			buckets[k][1].add(s.ram)
		}
	}
	for k, b := range buckets {
		r.CPU[k], r.RAM[k] = b[0].value(), b[1].value()
	}
	return r
}

// highest und lowest übergehen fehlende Werte.
func highest(a, b num) num {
	if !a.ok() || b > a {
		return b
	}
	return a
}

func lowest(a, b num) num {
	if !a.ok() || b < a {
		return b
	}
	return a
}

// mean sammelt einen Mittelwert und überspringt fehlende Messwerte.
type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v num) {
	if v.ok() {
		m.sum += float64(v)
		m.n++
	}
}

func (m mean) value() num {
	if m.n == 0 {
		return none
	}
	return num(m.sum / float64(m.n))
}

func buildHistory(samples []sample, now time.Time) history {
	// Das Fenster wächst mit den vorhandenen Daten bis auf eine Stunde.
	// Alle Stufen lassen sich in vier volle Minutenschritte teilen.
	window := historySpan
	if len(samples) > 0 {
		span := now.Sub(samples[0].t)
		for _, w := range []time.Duration{4, 8, 20, 40} {
			if span <= w*time.Minute {
				window = w * time.Minute
				break
			}
		}
	}
	step := max(window/maxBuckets, sampleEvery).Milliseconds()
	h := history{Now: now.UnixMilli(), Step: step, Window: window.Milliseconds()}
	n := h.Window/step + 1
	h.Start = (h.Now/step - n + 1) * step

	buckets := make([][7]mean, n)
	for _, s := range samples {
		ms := s.t.UnixMilli()
		if k := (ms - h.Start) / step; ms >= h.Start && k < n {
			for i, v := range []num{s.cpu, s.ram, s.temp, s.rx, s.tx, s.rd, s.wr} {
				buckets[k][i].add(v)
			}
		}
	}
	for i, dst := range []*[]num{&h.CPU, &h.RAM, &h.Temp, &h.Rx, &h.Tx, &h.R, &h.W} {
		*dst = make([]num, n)
		for k, b := range buckets {
			v := b[i].value()
			if i > 2 { // Byte-Raten brauchen keine Nachkommastellen
				v = num(math.Round(float64(v)))
			}
			(*dst)[k] = v
		}
	}
	h.Recent = buildRecent(samples, now)
	return h
}

// ---------------------------------------------------------------- Messung (Linux: /proc und /sys)

func readString(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func parseNum(s string) num {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return none
	}
	return num(f)
}

// tempSensors sucht den CPU-Sensor, ersatzweise einen Sensor des Mainboards.
func tempSensors() []string {
	chips := map[string][]string{}
	dirs, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, d := range dirs {
		name := readString(d + "/name")
		inputs, _ := filepath.Glob(d + "/temp*_input")
		chips[name] = append(chips[name], inputs...)
	}
	for _, chip := range []string{"coretemp", "k10temp", "zenpower", "cpu_thermal", "soc_thermal"} {
		inputs := chips[chip]
		for _, want := range []string{"Package", "Tdie", "Tctl"} {
			var hit []string
			for _, in := range inputs {
				if strings.HasPrefix(readString(strings.TrimSuffix(in, "_input")+"_label"), want) {
					hit = append(hit, in)
				}
			}
			if len(hit) > 0 {
				return hit
			}
		}
		if len(inputs) > 0 {
			return inputs
		}
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*")
	for _, z := range zones {
		t := strings.ToLower(readString(z + "/type"))
		if strings.Contains(t, "cpu") || strings.Contains(t, "pkg") || strings.Contains(t, "soc") {
			return []string{z + "/temp"}
		}
	}
	if len(zones) > 0 {
		return []string{zones[0] + "/temp"}
	}
	return nil
}

func temperature(sensors []string) num {
	hottest := none
	for _, s := range sensors {
		v := parseNum(readString(s)) / 1000
		if v > -40 && v < 150 {
			hottest = highest(hottest, v)
		}
	}
	return hottest
}

// counters ordnet einem Gerät zwei fortlaufende Bytezähler zu.
type counters map[string][2]uint64

// netCounters zählt nur physische Schnittstellen, damit Bridges, Container
// und VPNs nicht doppelt eingehen. Ohne solche (VM, Container) gilt die
// Schnittstelle der Standardroute.
func netCounters() counters {
	all, physical := counters{}, counters{}
	for _, line := range strings.Split(readString("/proc/net/dev"), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 9 {
			continue
		}
		name = strings.TrimSpace(name)
		rx, err1 := strconv.ParseUint(f[0], 10, 64)
		tx, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		all[name] = [2]uint64{rx, tx}
		if _, err := os.Stat("/sys/class/net/" + name + "/device"); err == nil {
			physical[name] = all[name]
		}
	}
	if len(physical) > 0 {
		return physical
	}
	for _, line := range strings.Split(readString("/proc/net/route"), "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[1] == "00000000" {
			if c, ok := all[f[0]]; ok {
				return counters{f[0]: c}
			}
		}
	}
	return nil
}

// diskCounters zählt nur echte Laufwerke (ohne loop, dm, md).
func diskCounters() counters {
	out := counters{}
	devs, _ := filepath.Glob("/sys/block/*/device")
	for _, d := range devs {
		dir := filepath.Dir(d)
		f := strings.Fields(readString(dir + "/stat"))
		if len(f) < 7 {
			continue
		}
		rd, err1 := strconv.ParseUint(f[2], 10, 64)
		wr, err2 := strconv.ParseUint(f[6], 10, 64)
		if err1 == nil && err2 == nil {
			out[filepath.Base(dir)] = [2]uint64{rd * 512, wr * 512}
		}
	}
	return out
}

// rates bildet Bytes pro Sekunde je Gerät und summiert sie. Neu
// hinzugekommene Geräte und zurückgesetzte Zähler zählen nicht mit.
func rates(prev, cur counters, seconds float64) (a, b num) {
	if len(prev) == 0 || len(cur) == 0 || seconds <= 0 {
		return none, none
	}
	for name, c := range cur {
		p, ok := prev[name]
		if ok && c[0] >= p[0] && c[1] >= p[1] {
			a += num(float64(c[0]-p[0]) / seconds)
			b += num(float64(c[1]-p[1]) / seconds)
		}
	}
	return a, b
}

// mount ist eine Zeile aus /proc/self/mountinfo. root ist der gezeigte Ordner innerhalb
// des Dateisystems, meist "/", bei einem Bind-Mount auch ein Unterordner.
type mount struct{ id, parent, dev, root, path, fstype, source string }

func parseMounts(info string) (list []mount) {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(info, "\n") {
		// Nur das einfache Leerzeichen trennt, andere darf ein Pfad enthalten.
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Split(left, " "), strings.Split(right, " ")
		if ok && len(l) >= 5 && len(r) >= 2 {
			list = append(list, mount{l[0], l[1], l[2], unescape.Replace(l[3]), unescape.Replace(l[4]), r[0], unescape.Replace(r[1])})
		}
	}
	return list
}

// filesystems listet eingehängte Dateisysteme auf lokalen Blockgeräten.
// Netzlaufwerke fehlen bewusst: Ein hängender Server würde die Abfrage blockieren.
func filesystems() []filesystem {
	return filesystemsFromMountInfo(readString("/proc/self/mountinfo"))
}

func filesystemsFromMountInfo(info string) []filesystem {
	mounts := map[string]mount{} // Gerät -> kürzester Einhängepunkt
	for _, m := range parseMounts(info) {
		if !strings.HasPrefix(m.source, "/dev/") || strings.HasPrefix(m.source, "/dev/loop") ||
			m.fstype == "squashfs" || m.fstype == "iso9660" {
			continue
		}
		if old, seen := mounts[m.source]; !seen || len(m.path) < len(old.path) {
			// Docker bindet auch einzelne Dateien wie /etc/hosts ein.
			if st, err := os.Stat(m.path); err != nil || !st.IsDir() {
				continue
			}
			mounts[m.source] = m
		}
	}
	var out []filesystem
	for dev, m := range mounts {
		mount := m.path
		var st syscall.Statfs_t
		if syscall.Statfs(mount, &st) != nil || st.Blocks == 0 {
			continue
		}
		size := uint64(st.Bsize)
		label, kind, device := fsLabel(dev, mount)
		out = append(out, filesystem{
			dev: m.dev, device: device,
			Label: label,
			Kind:  kind,
			Mount: mount,
			Used:  (st.Blocks - st.Bfree) * size,
			Total: st.Blocks * size,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Mount == "/") != (out[j].Mount == "/") {
			return out[i].Mount == "/"
		}
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Mount < out[j].Mount
	})
	return out
}

// fsLabel ergibt zum Beispiel "Data" und "HDD".
func fsLabel(dev, mount string) (name, kind, device string) {
	name = mount
	if mount == "/" {
		name = ""
	} else if strings.HasPrefix(mount, "/mnt/") || strings.HasPrefix(mount, "/media/") {
		name = filepath.Base(mount)
	}
	if real, err := filepath.EvalSymlinks(dev); err == nil {
		dev = real
	}
	device = filepath.Base(dev)
	sys, err := filepath.EvalSymlinks("/sys/class/block/" + device)
	if err != nil {
		return name, "", device
	}
	rotational := readString(sys + "/queue/rotational")
	if rotational == "" { // Partition: Angabe steht beim Laufwerk darüber
		rotational = readString(filepath.Dir(sys) + "/queue/rotational")
	}
	switch rotational {
	case "0":
		return name, "SSD", device
	case "1":
		return name, "HDD", device
	}
	return name, "", device
}

func processCount() num {
	dir, err := os.Open("/proc")
	if err != nil {
		return none
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return none
	}
	n := 0
	for _, name := range names {
		if name[0] >= '1' && name[0] <= '9' {
			n++
		}
	}
	return num(n)
}

func unixClient(socket string) *http.Client {
	return &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		},
	}
}

// containerCount fragt Docker und Podman nach laufenden Containern (nur lesend).
func containerCount() num {
	total := none
	for _, socket := range []string{"/run/docker.sock", "/run/podman/podman.sock"} {
		if _, err := os.Stat(socket); err != nil {
			continue
		}
		resp, err := unixClient(socket).Get("http://localhost/containers/json")
		if err != nil {
			continue
		}
		var list []struct{}
		err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&list)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		if !total.ok() {
			total = 0
		}
		total += num(len(list))
	}
	return total
}

// ---------------------------------------------------------------- Sammler

// collector misst im Hintergrund und legt fertiges JSON bereit. Anfragen
// lösen dadurch nie selbst eine Messung aus. Nur die Prozessliste entsteht auf Anfrage,
// siehe processReader.
type collector struct {
	host     string
	services []*service
	usage    []*provider

	status atomic.Pointer[packed]

	mu         sync.Mutex // schützt die langsamen Werte
	fs         []filesystem
	procs      num
	containers num
	modules    []memModule
	board      memBoard
}

func newCollector(services []*service, usage []*provider) *collector {
	c := &collector{services: services, usage: usage, procs: none, containers: none}
	_, c.board = parseModules("")
	c.host, _ = os.Hostname()
	return c
}

func (c *collector) runSlow(ctx context.Context) {
	var modules []memModule
	_, board := parseModules("")
	started := time.Now()
	every(ctx, slowEvery, func() {
		fs, procs, containers := filesystems(), processCount(), containerCount()
		// Einmal gelesen genügt. Nur beim Systemstart sind udev und der Helfer für die
		// Timings vielleicht noch nicht fertig.
		if time.Since(started) < moduleWait {
			if modules == nil {
				modules, board = parseModules(readString(udevDMI))
			}
			if board.Timings == nil {
				board.Timings = readProfiles("", modules)
			}
			if board.Active == nil {
				board.Active = readActive("", modules)
			}
		}
		c.mu.Lock()
		c.modules, c.board = modules, board
		c.fs, c.procs, c.containers = fs, procs, containers
		c.mu.Unlock()
	})
}

func (c *collector) run(ctx context.Context) {
	var samples []sample
	sensors := tempSensors()
	last := time.Now()
	stat := parseStat(readString("/proc/stat"))
	cpu := readTopology("")
	netPrev, diskPrev := netCounters(), diskCounters()

	// Raten brauchen zwei Messungen, die erste folgt deshalb sofort.
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			timer.Reset(sampleEvery)
		}
		now := time.Now()
		s := sample{t: now, cpu: none, ram: none, temp: temperature(sensors)}
		mem := parseMeminfo(readString("/proc/meminfo"))
		if mem.Total > 0 {
			s.ram = 100 * mem.Used / mem.Total
		}
		if !s.temp.ok() {
			sensors = tempSensors()
		}
		statNow := parseStat(readString("/proc/stat"))
		if !sameThreads(stat, statNow) { // Threads zu- oder abgeschaltet
			cpu = readTopology("")
		}
		s.cpu = load(stat, statNow, allCPUs)
		out := snapshot{Mem: mem}
		ghz := clocks("")
		out.HW = cpu.measure(stat, statNow, ghz)
		var clock mean
		for _, v := range ghz {
			clock.add(v)
		}
		out.CPU.Cores, out.CPU.Threads, out.CPU.GHz = cpu.cores, cpu.threads, clock.value()
		stat = statNow

		seconds := now.Sub(last).Seconds()
		netNow, diskNow := netCounters(), diskCounters()
		s.rx, s.tx = rates(netPrev, netNow, seconds)
		s.rd, s.wr = rates(diskPrev, diskNow, seconds)
		netPrev, diskPrev, last = netNow, diskNow, now

		// Alte Werte verwerfen, nach einer Uhrkorrektur auch solche aus der Zukunft.
		kept := samples[:0]
		for _, old := range samples {
			if age := now.UnixMilli() - old.t.UnixMilli(); age >= 0 && age <= historySpan.Milliseconds() {
				kept = append(kept, old)
			}
		}
		samples = append(kept, s)
		c.publish(out, samples, now)
	}
}

// publish ergänzt out um alles Übrige und legt es als JSON bereit.
func (c *collector) publish(out snapshot, samples []sample, now time.Time) {
	cur := samples[len(samples)-1]
	out.Host = c.host

	var cpu, temp mean
	lo, hi, peak := none, none, none
	for _, s := range samples {
		cpu.add(s.cpu)
		temp.add(s.temp)
		peak, lo, hi = highest(peak, s.cpu), lowest(lo, s.temp), highest(hi, s.temp)
	}
	out.CPU.Pct, out.CPU.Avg, out.CPU.Peak, out.CPU.Since = cur.cpu, cpu.value(), peak, samples[0].t.UnixMilli()
	out.Temp.Now, out.Temp.Min, out.Temp.Avg, out.Temp.Max = cur.temp, lo, temp.value(), hi
	out.Net.Rx, out.Net.Tx = cur.rx, cur.tx
	out.IO.R, out.IO.W = cur.rd, cur.wr

	uptime, _, _ := strings.Cut(readString("/proc/uptime"), " ")
	out.Uptime = parseNum(uptime)
	if f := strings.Fields(readString("/proc/loadavg")); len(f) >= 3 {
		out.Load = []num{parseNum(f[0]), parseNum(f[1]), parseNum(f[2])}
	}
	c.mu.Lock()
	out.FS, out.Procs, out.Containers, out.Modules, out.Board = c.fs, c.procs, c.containers, c.modules, c.board
	c.mu.Unlock()

	out.History = buildHistory(samples, now)
	if c.services != nil {
		out.Services = make([]serviceView, 0, len(c.services))
		for _, s := range c.services {
			out.Services = append(out.Services, s.view())
		}
	}
	for _, p := range c.usage {
		out.Usage = append(out.Usage, p.view())
	}
	b, err := json.Marshal(out)
	if err != nil {
		log.Printf("JSON: %v", err)
		return
	}
	c.status.Store(newPacked("application/json", b))
}
