// LilDashBoard ist ein kleines, nur lesendes Server-Dashboard für Linux.
// Alles steckt in dieser Datei: Messung, HTTP-Server und Weboberfläche.
package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"math"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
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
	sampleEvery  = 2 * time.Second  // CPU, RAM, Temperatur, Netzwerk, Disk-I/O
	slowEvery    = 10 * time.Second // Dateisysteme, Prozesse, Container
	checkEvery   = 30 * time.Second // Dienst-Prüfungen
	checkTimeout = 5 * time.Second
	historySpan  = time.Hour
	maxChecks    = int(historySpan / checkEvery)
	maxBuckets   = 240 // Obergrenze der Verlaufspunkte pro Antwort

	usageEvery   = 5 * time.Minute // KI-Kontingente
	usageTimeout = 30 * time.Second
	usageKeep    = time.Hour // so lange gelten letzte Werte bei kurzen Ausfällen
)

// version ist beim Bauen mit -ldflags "-X main.version=…" überschreibbar.
var version = "1.1.0"

// ---------------------------------------------------------------- Werte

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
	Label string `json:"label"`
	Mount string `json:"mount"`
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

type snapshot struct {
	Host string `json:"host"`
	CPU  struct {
		Pct     num `json:"pct"`
		Avg     num `json:"avg"`
		Cores   num `json:"cores"`
		Threads num `json:"threads"`
		GHz     num `json:"ghz"`
	} `json:"cpu"`
	Mem struct {
		Used  num `json:"used"`
		Total num `json:"total"`
	} `json:"mem"`
	Temp struct {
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
	Now    int64 `json:"now"`    // Serverzeit in ms
	Start  int64 `json:"start"`  // Beginn des ersten Abschnitts in ms
	Step   int64 `json:"step"`   // Abschnittsbreite in ms
	Window int64 `json:"window"` // dargestellter Zeitraum in ms
	CPU    []num `json:"cpu"`
	RAM    []num `json:"ram"`
	Rx     []num `json:"rx"`
	Tx     []num `json:"tx"`
	R      []num `json:"r"`
	W      []num `json:"w"`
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

	pick := []func(sample) num{
		func(s sample) num { return s.cpu },
		func(s sample) num { return s.ram },
		func(s sample) num { return s.rx },
		func(s sample) num { return s.tx },
		func(s sample) num { return s.rd },
		func(s sample) num { return s.wr },
	}
	for i, dst := range []*[]num{&h.CPU, &h.RAM, &h.Rx, &h.Tx, &h.R, &h.W} {
		buckets := make([]mean, n)
		for _, s := range samples {
			ms := s.t.UnixMilli()
			if k := (ms - h.Start) / step; ms >= h.Start && k < n {
				buckets[k].add(pick[i](s))
			}
		}
		out := make([]num, n)
		for k, b := range buckets {
			out[k] = b.value()
			if i > 1 && out[k].ok() { // Byte-Raten brauchen keine Nachkommastellen
				out[k] = num(math.Round(float64(out[k])))
			}
		}
		*dst = out
	}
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

// cpuTimes liefert beschäftigte und gesamte CPU-Zeit seit dem Systemstart.
func cpuTimes() (busy, total uint64, ok bool) {
	line, _, _ := strings.Cut(readString("/proc/stat"), "\n")
	f := strings.Fields(line)
	if len(f) < 6 || f[0] != "cpu" {
		return 0, 0, false
	}
	// guest und guest_nice stecken bereits in user und nice.
	for i, s := range f[1:min(len(f), 9)] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i != 3 && i != 4 { // idle, iowait
			busy += v
		}
	}
	return busy, total, true
}

func cpuTopology() (cores, threads num) {
	dirs, _ := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/topology")
	if len(dirs) == 0 {
		return none, none
	}
	seen := map[string]bool{}
	for _, d := range dirs {
		seen[readString(d+"/physical_package_id")+"/"+readString(d+"/core_id")] = true
	}
	return num(len(seen)), num(len(dirs))
}

// cpuGHz ist der aktuelle Takt, gemittelt über alle Threads.
func cpuGHz() num {
	var m mean
	files, _ := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/scaling_cur_freq")
	for _, f := range files {
		m.add(parseNum(readString(f)) / 1e6)
	}
	if m.n == 0 {
		for _, line := range strings.Split(readString("/proc/cpuinfo"), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "cpu MHz" {
				m.add(parseNum(v) / 1e3)
			}
		}
	}
	return m.value()
}

func memory() (used, total num) {
	total, avail := none, none
	for _, line := range strings.Split(readString("/proc/meminfo"), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = parseNum(f[1]) * 1024
		case "MemAvailable:":
			avail = parseNum(f[1]) * 1024
		}
	}
	return total - avail, total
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
		if v.ok() && v > -40 && v < 150 && (!hottest.ok() || v > hottest) {
			hottest = v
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

// filesystems listet eingehängte Dateisysteme auf lokalen Blockgeräten.
// Netzlaufwerke fehlen bewusst: Ein hängender Server würde die Abfrage blockieren.
func filesystems() []filesystem {
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	mounts := map[string]string{} // Gerät -> kürzester Einhängepunkt
	for _, line := range strings.Split(readString("/proc/self/mountinfo"), "\n") {
		left, right, ok := strings.Cut(line, " - ")
		l, r := strings.Fields(left), strings.Fields(right)
		if !ok || len(l) < 5 || len(r) < 2 {
			continue
		}
		fstype, dev, mount := r[0], unescape.Replace(r[1]), unescape.Replace(l[4])
		if !strings.HasPrefix(dev, "/dev/") || strings.HasPrefix(dev, "/dev/loop") ||
			fstype == "squashfs" || fstype == "iso9660" {
			continue
		}
		if old, seen := mounts[dev]; !seen || len(mount) < len(old) {
			mounts[dev] = mount
		}
	}
	var out []filesystem
	for dev, mount := range mounts {
		var st syscall.Statfs_t
		if syscall.Statfs(mount, &st) != nil || st.Blocks == 0 {
			continue
		}
		size := uint64(st.Bsize)
		out = append(out, filesystem{
			Label: fsLabel(dev, mount),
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

// fsLabel ergibt zum Beispiel "SSD (System)" oder "HDD (Data)".
func fsLabel(dev, mount string) string {
	name := mount
	if mount == "/" {
		name = "System"
	} else if strings.HasPrefix(mount, "/mnt/") || strings.HasPrefix(mount, "/media/") {
		name = filepath.Base(mount)
	}
	if real, err := filepath.EvalSymlinks(dev); err == nil {
		dev = real
	}
	sys, err := filepath.EvalSymlinks("/sys/class/block/" + filepath.Base(dev))
	if err != nil {
		return name
	}
	rotational := readString(sys + "/queue/rotational")
	if rotational == "" { // Partition: Angabe steht beim Laufwerk darüber
		rotational = readString(filepath.Dir(sys) + "/queue/rotational")
	}
	switch rotational {
	case "0":
		return "SSD (" + name + ")"
	case "1":
		return "HDD (" + name + ")"
	}
	return name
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

// ---------------------------------------------------------------- Dienste

type service struct {
	name, url, check string

	mu     sync.Mutex
	state  string // "pending", "up" oder "down"
	detail string
	checks []checkResult
}

type checkResult struct {
	T  int64 `json:"t"`  // Zeitpunkt in ms
	Ms num   `json:"ms"` // Antwortzeit, null = Prüfung fehlgeschlagen
}

// serviceView geht an den Browser. Die Prüfadresse bleibt auf dem Server.
type serviceView struct {
	Name   string        `json:"name"`
	URL    string        `json:"url"`
	State  string        `json:"state"`
	Detail string        `json:"detail"`
	Checks []checkResult `json:"checks"`
}

func loadServices(path string) ([]*service, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var entries []struct {
		Name  string `json:"name"`
		URL   string `json:"url"`
		Check string `json:"check"`
	}
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&entries); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	services := make([]*service, 0, len(entries))
	for i, e := range entries {
		if strings.TrimSpace(e.Name) == "" {
			return nil, fmt.Errorf("%s: Eintrag %d: \"name\" fehlt", path, i+1)
		}
		link, err := parseHTTP(e.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: \"url\": %w", path, e.Name, err)
		}
		if link.User != nil {
			return nil, fmt.Errorf("%s: %s: \"url\" darf keine Zugangsdaten enthalten, sie wäre für alle sichtbar", path, e.Name)
		}
		if e.Check == "" {
			e.Check = e.URL
		} else if _, err := parseHTTP(e.Check); err != nil {
			return nil, fmt.Errorf("%s: %s: \"check\": %w", path, e.Name, err)
		}
		services = append(services, &service{name: e.Name, url: link.String(), check: e.Check, state: "pending"})
	}
	return services, nil
}

func parseHTTP(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("ungültige Adresse")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("Adresse muss mit http:// oder https:// beginnen")
	}
	return u, nil
}

// probeClient folgt keinen Weiterleitungen und nutzt keinen Proxy:
// Geprüft wird genau die Adresse aus der Datei.
var probeClient = &http.Client{
	Timeout:       checkTimeout,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s *service) run(ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		s.probe(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *service) probe(ctx context.Context) {
	start := time.Now()
	state, detail, ms := "down", "Offline", none
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.check, nil)
	if err == nil {
		req.Header.Set("User-Agent", "LilDashBoard")
		var resp *http.Response
		if resp, err = probeClient.Do(req); err == nil {
			elapsed := time.Since(start)
			resp.Body.Close()
			// Eine Anmeldeseite (401/403) heißt: Der Dienst läuft.
			if c := resp.StatusCode; c < 400 || c == 401 || c == 403 {
				state, detail, ms = "up", "Running", num(elapsed.Seconds()*1000)
			} else {
				detail = "HTTP " + strconv.Itoa(c)
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		detail = failure(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state, s.detail = state, detail
	s.checks = append(s.checks, checkResult{start.UnixMilli(), ms})
	if n := len(s.checks) - maxChecks; n > 0 {
		s.checks = append([]checkResult(nil), s.checks[n:]...)
	}
}

// failure benennt den Fehler, ohne die Prüfadresse preiszugeben.
func failure(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &cert):
		return "TLS-Fehler"
	case errors.As(err, &dns):
		return "DNS-Fehler"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "Timeout"
	}
	return "Offline"
}

func (s *service) view() serviceView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serviceView{s.name, s.url, s.state, s.detail, append([]checkResult{}, s.checks...)}
}

// ---------------------------------------------------------------- KI-Usage

// usageView geht an den Browser: nur Prozente, Beträge, Zeiten und eigene Texte.
type usageView struct {
	ID    string `json:"id"`
	State string `json:"state"` // "pending", "ok", "old" (letzte Werte) oder "fail"
	Note  string `json:"note"`  // Grund bei "old" und "fail"
	At    int64  `json:"at"`    // Zeitpunkt der Werte in ms, 0 = keine
	usageData
}

type usageData struct {
	Windows []usageWindow `json:"windows,omitempty"`
	Credit  *usageCredit  `json:"credit,omitempty"`
}

// usageWindow ist ein Zeitfenster, nach dem das Kontingent wieder voll ist.
type usageWindow struct {
	Label string `json:"label"`
	Used  num    `json:"used"`  // verbraucht in Prozent
	Reset int64  `json:"reset"` // Zeitpunkt in ms, 0 = unbekannt
	Note  string `json:"note"`  // Grund, falls used fehlt
}

// usageCredit sind Ausgaben in USD.
type usageCredit struct {
	Day    num    `json:"day"`
	Week   num    `json:"week"`
	Month  num    `json:"month"`
	Total  num    `json:"total"`
	Limit  num    `json:"limit"`  // null = kein Limit oder unbekannt
	Left   num    `json:"left"`   // Rest bis zum Limit
	Period string `json:"period"` // "Tag", "Woche", "Monat" oder leer = kein Reset
	Reset  int64  `json:"reset"`
}

// reason ist ein Fehlergrund, der auf der Seite und im Log stehen darf. Andere
// Fehlertexte könnten Tokens, Konten oder Pfade enthalten und erscheinen nie.
type reason struct {
	text  string
	brief bool // geht vermutlich vorbei, letzte Werte bleiben so lange stehen
}

func (r reason) Error() string { return r.text }

var (
	errNoLogin = reason{text: "Nicht angemeldet"}
	errExpired = reason{text: "Anmeldung abgelaufen"}
	errAnswer  = reason{text: "Unerwartete Antwort", brief: true}
)

const notReported = "nicht gemeldet"

func missing(label, note string) usageWindow {
	return usageWindow{Label: label, Used: none, Note: note}
}

// provider fragt einen Anbieter im Hintergrund ab, unabhängig von Seitenaufrufen.
type provider struct {
	fetch func(context.Context) (usageData, error)
	empty usageData // Beschriftungen, solange Werte fehlen

	mu  sync.Mutex
	cur usageView
}

// usageProviders legt die Anbieter in der Reihenfolge der Seite an.
func usageProviders(agy, codex, claude, router string) (list []*provider) {
	add := func(id, source string, fetch func(context.Context, string) (usageData, error), empty usageData) {
		if source == "off" {
			return
		}
		list = append(list, &provider{
			fetch: func(ctx context.Context) (usageData, error) { return fetch(ctx, source) },
			empty: empty,
			cur:   usageView{ID: id, State: "pending", usageData: empty},
		})
	}
	windows := func(labels ...string) (d usageData) {
		for _, l := range labels {
			d.Windows = append(d.Windows, missing(l, ""))
		}
		return d
	}
	add("agy", agy, agyUsage, windows("5 Stunden", "Woche"))
	add("codex", codex, codexUsage, windows("Kontingent")) // welche Fenster es gibt, sagt erst die Antwort
	add("claude", claude, claudeUsage, windows("5 Stunden", "7 Tage"))
	add("openrouter", router, openRouterUsage, usageData{Credit: &usageCredit{
		Day: none, Week: none, Month: none, Total: none, Limit: none, Left: none}})
	return list
}

func (p *provider) run(ctx context.Context) {
	tick := time.NewTicker(usageEvery)
	defer tick.Stop()
	for {
		p.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *provider) poll(ctx context.Context) {
	limited, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	data, err := p.fetch(limited)
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UnixMilli()
	next := usageView{ID: p.cur.ID, State: "ok", At: now, usageData: data}
	if err != nil {
		why := reason{"Nicht verfügbar", true}
		if !errors.As(err, &why) && limited.Err() != nil {
			why.text = "Timeout"
		}
		next = usageView{ID: p.cur.ID, State: "fail", Note: why.text, usageData: p.empty}
		if why.brief && p.cur.At > 0 && now-p.cur.At < usageKeep.Milliseconds() {
			next.State, next.At, next.usageData = "old", p.cur.At, p.cur.usageData
		}
	}
	if next.Note != p.cur.Note {
		log.Printf("KI-Usage %s: %s", next.ID, strings.TrimSpace(next.State+" "+next.Note))
	}
	p.cur = next
}

func (p *provider) view() usageView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

// toolDirs sind der PATH und übliche Orte, die einem systemd-Dienst im PATH
// fehlen. Bei nvm gewinnt die neueste node-Version.
func toolDirs() (dirs []string) {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return dirs
	}
	nvm, _ := filepath.Glob(home + "/.nvm/versions/node/v*/bin")
	age := func(dir string) (n int) {
		var v [3]int
		fmt.Sscanf(filepath.Base(filepath.Dir(dir)), "v%d.%d.%d", &v[0], &v[1], &v[2])
		return v[0]*1e6 + v[1]*1e3 + v[2]
	}
	sort.Slice(nvm, func(i, j int) bool { return age(nvm[i]) > age(nvm[j]) })
	return append(append(dirs, home+"/.local/bin", "/usr/local/bin"), nvm...)
}

// toolCommand bereitet einen Aufruf vor. Der PATH enthält auch den Ordner des
// Programms, weil dort bei codex das nötige node liegt. Nach Ablauf der Zeit
// endet die ganze Prozessgruppe, also auch Unterprozesse.
func toolCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	dirs, path := toolDirs(), ""
	if strings.Contains(name, "/") {
		path, _ = exec.LookPath(name)
	}
	for i := 0; i < len(dirs) && path == "" && !strings.Contains(name, "/"); i++ {
		path, _ = exec.LookPath(filepath.Join(dirs[i], name))
	}
	if path == "" {
		return nil, reason{text: filepath.Base(name) + " nicht gefunden"}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(append([]string{filepath.Dir(path)}, dirs...), ":"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// agyUsage liest "agy usage". Jede Zeile nennt mit Tabulatoren getrennt Gruppe,
// Fenster, Rest in Prozent und Reset; es zählt nur die Gruppe mit Gemini.
func agyUsage(ctx context.Context, tool string) (usageData, error) {
	cmd, err := toolCommand(ctx, tool, "--log-file", os.DevNull, "usage")
	if err != nil {
		return usageData{}, err
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil {
			return usageData{}, ctx.Err()
		} else if errors.As(err, &exit) && bytes.Contains(bytes.ToLower(exit.Stderr), []byte("sign in")) {
			return usageData{}, errNoLogin
		}
		return usageData{}, reason{"agy meldet einen Fehler", true}
	}
	five, week := missing("5 Stunden", notReported), missing("Woche", notReported)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 || !strings.HasPrefix(f[0], "Gemini") || !strings.HasSuffix(f[1], "Remaining") {
			continue
		}
		w := &five
		if strings.HasPrefix(f[1], "Weekly") {
			w = &week
		} else if !strings.HasPrefix(f[1], "Five Hour") {
			continue
		}
		left := parseNum(strings.TrimSuffix(f[2], "%"))
		if !left.ok() {
			continue
		}
		w.Used, w.Note = 100-left, ""
		if len(f) > 3 {
			if t, err := time.Parse(time.RFC3339, f[3]); err == nil {
				w.Reset = t.UnixMilli()
			}
		}
	}
	if !five.Used.ok() && !week.Used.ok() {
		return usageData{}, errAnswer
	}
	return usageData{Windows: []usageWindow{five, week}}, nil
}

// codexUsage fragt "codex app-server" über JSON-Zeilen nach den Rate-Limits. Das
// liest nur den Kontostand, es läuft kein Modell.
func codexUsage(ctx context.Context, tool string) (usageData, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := toolCommand(ctx, tool, "app-server")
	if err != nil {
		return usageData{}, err
	}
	failed := reason{"Codex antwortet nicht", true}
	stdin, err1 := cmd.StdinPipe()
	stdout, err2 := cmd.StdoutPipe()
	if err1 != nil || err2 != nil || cmd.Start() != nil {
		return usageData{}, failed
	}
	defer func() { // Ohne Eingabe beendet sich der Server, sonst wird er beendet.
		stdin.Close()
		defer time.AfterFunc(3*time.Second, cancel).Stop()
		cmd.Wait()
	}()

	fmt.Fprintf(stdin, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"lildashboard","title":"LilDashBoard","version":%q}}}`+"\n", version)
	for lines := bufio.NewReader(stdout); ; {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			if ctx.Err() != nil {
				return usageData{}, ctx.Err()
			}
			return usageData{}, failed
		}
		var msg struct {
			ID     json.RawMessage
			Method string
			Error  *struct{ Message string }
			Result struct {
				RateLimits struct{ Primary, Secondary *codexWindow }
			}
		}
		if json.Unmarshal(line, &msg) != nil || msg.Method != "" {
			continue // Hinweise des Servers
		}
		switch id := string(msg.ID); {
		case msg.Error != nil && strings.Contains(msg.Error.Message, "authentication required"):
			return usageData{}, errNoLogin
		case msg.Error != nil && strings.Contains(msg.Error.Message, "401"):
			return usageData{}, errExpired
		case msg.Error != nil:
			return usageData{}, reason{"Codex meldet einen Fehler", true}
		case id == "1":
			io.WriteString(stdin, `{"method":"initialized"}`+"\n"+
				`{"id":2,"method":"account/rateLimits/read","params":{"excludeResetCreditDetails":true}}`+"\n")
		case id == "2":
			return codexWindows(msg.Result.RateLimits.Primary, msg.Result.RateLimits.Secondary)
		}
	}
}

type codexWindow struct {
	UsedPercent        *num
	WindowDurationMins int64
	ResetsAt           int64 // Sekunden
}

// codexWindows übernimmt die Fenster der Antwort, das kürzere zuerst.
func codexWindows(list ...*codexWindow) (d usageData, err error) {
	sort.SliceStable(list, func(i, j int) bool {
		return list[i] != nil && (list[j] == nil || list[i].WindowDurationMins < list[j].WindowDurationMins)
	})
	for _, w := range list {
		if w == nil {
			continue
		}
		out := missing(spanLabel(w.WindowDurationMins), notReported)
		out.Reset = w.ResetsAt * 1000
		if w.UsedPercent != nil {
			out.Used, out.Note = *w.UsedPercent, ""
		}
		d.Windows = append(d.Windows, out)
	}
	if d.Windows == nil {
		return d, reason{text: "Keine Limits gemeldet"}
	}
	return d, nil
}

// spanLabel benennt eine Fensterlänge in Minuten.
func spanLabel(mins int64) string {
	for _, u := range []struct {
		mins      int64
		one, many string
	}{{7 * 24 * 60, "Woche", "Wochen"}, {24 * 60, "Tag", "Tage"}, {60, "Stunde", "Stunden"}, {1, "Minute", "Minuten"}} {
		if n := mins / u.mins; n > 0 && mins%u.mins == 0 {
			if n == 1 {
				return u.one
			}
			return strconv.FormatInt(n, 10) + " " + u.many
		}
	}
	return "Kontingent"
}

// usageClient folgt keinen Weiterleitungen, damit Tokens nur ans Ziel gehen.
var usageClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// usageGet liest JSON von einer festen Adresse. denied gilt bei Status 401.
func usageGet(ctx context.Context, url, token string, denied reason, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errAnswer
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "LilDashBoard/"+version)
	if req.URL.Host == "api.anthropic.com" {
		req.Header.Set("Anthropic-Beta", "oauth-2025-04-20") // sonst gilt das OAuth-Token nicht
	}
	resp, err := usageClient.Do(req)
	if err != nil {
		return reason{failure(err), true}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return denied
	case http.StatusTooManyRequests:
		return reason{"Zu viele Anfragen", true}
	default:
		return reason{"HTTP " + strconv.Itoa(resp.StatusCode), true}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		return errAnswer
	}
	return nil
}

// claudeUsage fragt dieselbe Adresse wie /usage in Claude Code. Die Anmeldung
// wird nur gelesen: Erneuern darf sie allein Claude Code, sonst würde dessen
// eigenes Token ungültig.
func claudeUsage(ctx context.Context, file string) (usageData, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return usageData{}, errNoLogin
	} else if err != nil {
		return usageData{}, reason{text: "Anmeldung nicht lesbar"}
	}
	var login struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &login) != nil || login.OAuth.AccessToken == "" {
		return usageData{}, errNoLogin
	}
	if login.OAuth.ExpiresAt <= time.Now().UnixMilli() {
		return usageData{}, errExpired
	}
	type window struct {
		Utilization *num       `json:"utilization"`
		ResetsAt    *time.Time `json:"resets_at"`
	}
	var res struct {
		FiveHour *window `json:"five_hour"`
		SevenDay *window `json:"seven_day"`
	}
	if err := usageGet(ctx, "https://api.anthropic.com/api/oauth/usage", login.OAuth.AccessToken, errExpired, &res); err != nil {
		return usageData{}, err
	}
	read := func(label string, w *window) usageWindow {
		out := missing(label, notReported)
		if w != nil && w.Utilization != nil {
			out.Used, out.Note = *w.Utilization, ""
		}
		if w != nil && w.ResetsAt != nil {
			out.Reset = w.ResetsAt.UnixMilli()
		}
		return out
	}
	return usageData{Windows: []usageWindow{read("5 Stunden", res.FiveHour), read("7 Tage", res.SevenDay)}}, nil
}

// openRouterUsage liest Ausgaben und Limit des Keys, alle Beträge in USD.
func openRouterUsage(ctx context.Context, file string) (usageData, error) {
	key := readString(file)
	if key == "" {
		return usageData{}, reason{text: "Kein Key hinterlegt"}
	}
	var res struct {
		Data *struct {
			Usage   *num   `json:"usage"`
			Daily   *num   `json:"usage_daily"`
			Weekly  *num   `json:"usage_weekly"`
			Monthly *num   `json:"usage_monthly"`
			Limit   *num   `json:"limit"`
			Left    *num   `json:"limit_remaining"`
			Reset   string `json:"limit_reset"`
		} `json:"data"`
	}
	if err := usageGet(ctx, "https://openrouter.ai/api/v1/key", key, reason{text: "Key ungültig"}, &res); err != nil {
		return usageData{}, err
	}
	d := res.Data
	if d == nil || d.Usage == nil {
		return usageData{}, errAnswer
	}
	value := func(v *num) num {
		if v == nil {
			return none
		}
		return *v
	}
	c := &usageCredit{Day: value(d.Daily), Week: value(d.Weekly), Month: value(d.Monthly), Total: value(d.Usage),
		Limit: value(d.Limit), Left: value(d.Left)}
	if d.Reset == "" && d.Limit == nil {
		d.Reset = "weekly" // ohne Limit zählt, wann der Wochenbetrag neu beginnt
	}
	// Laut OpenRouter beginnen Tag, Woche (montags) und Monat um 0 Uhr UTC.
	now := time.Now().UTC()
	year, month, day := now.Date()
	var next time.Time
	switch d.Reset {
	case "daily":
		c.Period, next = "Tag", time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	case "weekly":
		c.Period, next = "Woche", time.Date(year, month, day+7-(int(now.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
	case "monthly":
		c.Period, next = "Monat", time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)
	default:
		return usageData{Credit: c}, nil
	}
	c.Reset = next.UnixMilli()
	return usageData{Credit: c}, nil
}

// ---------------------------------------------------------------- Sammler

// collector misst im Hintergrund und legt fertiges JSON bereit. Anfragen
// lösen dadurch nie selbst eine Messung aus.
type collector struct {
	host     string
	services []*service
	usage    []*provider
	cores    num
	threads  num

	json atomic.Pointer[[]byte]

	mu         sync.Mutex // schützt die langsamen Werte
	fs         []filesystem
	procs      num
	containers num
}

func newCollector(services []*service, usage []*provider) *collector {
	c := &collector{services: services, usage: usage, procs: none, containers: none}
	c.host, _ = os.Hostname()
	c.cores, c.threads = cpuTopology()
	return c
}

func (c *collector) runSlow(ctx context.Context) {
	tick := time.NewTicker(slowEvery)
	defer tick.Stop()
	for {
		fs, procs, containers := filesystems(), processCount(), containerCount()
		c.mu.Lock()
		c.fs, c.procs, c.containers = fs, procs, containers
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (c *collector) run(ctx context.Context) {
	var samples []sample
	sensors := tempSensors()
	last := time.Now()
	busy, total, cpuOK := cpuTimes()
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
		memUsed, memTotal := memory()
		if memTotal > 0 {
			s.ram = 100 * memUsed / memTotal
		}
		if !s.temp.ok() {
			sensors = tempSensors()
		}
		b, t, ok := cpuTimes()
		if ok && cpuOK && t > total && b >= busy {
			s.cpu = num(100 * float64(b-busy) / float64(t-total))
		}
		busy, total, cpuOK = b, t, ok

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
		c.publish(samples, now, memUsed, memTotal)
	}
}

func (c *collector) publish(samples []sample, now time.Time, memUsed, memTotal num) {
	var out snapshot
	cur := samples[len(samples)-1]
	out.Host = c.host

	var cpu, temp mean
	lo, hi := none, none
	for _, s := range samples {
		cpu.add(s.cpu)
		temp.add(s.temp)
		if s.temp.ok() {
			if !lo.ok() || s.temp < lo {
				lo = s.temp
			}
			if !hi.ok() || s.temp > hi {
				hi = s.temp
			}
		}
	}
	out.CPU.Pct, out.CPU.Avg = cur.cpu, cpu.value()
	out.CPU.Cores, out.CPU.Threads, out.CPU.GHz = c.cores, c.threads, cpuGHz()
	out.Mem.Used, out.Mem.Total = memUsed, memTotal
	out.Temp.Now, out.Temp.Min, out.Temp.Avg, out.Temp.Max = cur.temp, lo, temp.value(), hi
	out.Net.Rx, out.Net.Tx = cur.rx, cur.tx
	out.IO.R, out.IO.W = cur.rd, cur.wr

	uptime, _, _ := strings.Cut(readString("/proc/uptime"), " ")
	out.Uptime = parseNum(uptime)
	if f := strings.Fields(readString("/proc/loadavg")); len(f) >= 3 {
		out.Load = []num{parseNum(f[0]), parseNum(f[1]), parseNum(f[2])}
	}
	c.mu.Lock()
	out.FS, out.Procs, out.Containers = c.fs, c.procs, c.containers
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
	c.json.Store(&b)
}

// ---------------------------------------------------------------- HTTP

func newHandler(c *collector) http.Handler {
	dataURI := func(mime string, data []byte) string {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	svg := func(s string) string { return dataURI("image/svg+xml", []byte(s)) }
	glyphs, icons := dotGlyphs()
	fill := strings.NewReplacer(append(append(icons, logoSVGs()...), "/*VERSION*/", html.EscapeString(version), "/*FONT*/", dataURI("font/woff", dotFont(glyphs)),
		"/*LOGO-LIGHT*/", svg(logoSVG(logoLight)), "/*LOGO-DARK*/", svg(logoSVG(logoDark)),
		"/*ICON-LIGHT*/", svg(faviconSVG(logoLight)), "/*ICON-DARK*/", svg(faviconSVG(logoDark)))...)
	css, js := fill.Replace(styleCSS), fill.Replace(scriptJS)
	page := []byte(strings.NewReplacer("/*CSS*/", css, "/*JS*/", js).Replace(fill.Replace(pageHTML)))
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	// Nur genau dieses CSS und JavaScript darf laufen, nichts von außen.
	csp := "default-src 'none'; connect-src 'self'; img-src data:; font-src data:; style-src " + hash(css) +
		"; script-src " + hash(js) + "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		w.Write(page)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		b := c.json.Load()
		if b == nil {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Erste Messung läuft", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(*b)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

// logAddresses nennt die Adressen, unter denen das Dashboard erreichbar ist.
func logAddresses(scheme string, addr net.Addr) {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.IsUnspecified() {
		log.Printf("LilDashBoard läuft auf %s://%s", scheme, addr)
		return
	}
	port := strconv.Itoa(tcp.Port)
	log.Printf("LilDashBoard läuft auf %s://localhost:%s", scheme, port)
	// Verbindet nicht, sondern ermittelt nur die eigene Adresse im lokalen Netz.
	if conn, err := net.Dial("udp", "192.0.2.1:9"); err == nil {
		log.Printf("Im Netzwerk: %s://%s", scheme, net.JoinHostPort(conn.LocalAddr().(*net.UDPAddr).IP.String(), port))
		conn.Close()
	}
}

func run() error {
	addr := flag.String("addr", ":6067", "Adresse und Port, z. B. :8080 oder 127.0.0.1:6067")
	cert := flag.String("cert", "", "TLS-Zertifikat (PEM), nur zusammen mit -key")
	key := flag.String("key", "", "TLS-Schlüssel (PEM), nur zusammen mit -cert")
	file := flag.String("services", "", "JSON-Datei mit Diensten (optional)")
	home, _ := os.UserHomeDir()
	env := func(name, fallback string) string {
		if v := os.Getenv("LILDASHBOARD_" + name); v != "" {
			return v
		}
		return fallback
	}
	agy := flag.String("agy", env("AGY", "agy"), "Programm agy für die KI-Usage, Name oder Pfad; \"off\" schaltet ab")
	codex := flag.String("codex", env("CODEX", "codex"), "Programm codex für die KI-Usage, Name oder Pfad; \"off\" schaltet ab")
	claude := flag.String("claude", env("CLAUDE", home+"/.claude/.credentials.json"), "Anmeldedatei von Claude Code, wird nur gelesen; \"off\" schaltet ab")
	router := flag.String("openrouter", env("OPENROUTER", home+"/.config/lildashboard/openrouter.key"), "Datei mit dem OpenRouter-Key; \"off\" schaltet ab")
	showVersion := flag.Bool("version", false, "Version ausgeben und beenden")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unbekanntes Argument %q", flag.Arg(0))
	}
	if *showVersion {
		fmt.Println("LilDashBoard v" + version)
		return nil
	}
	if (*cert == "") != (*key == "") {
		return errors.New("-cert und -key müssen zusammen angegeben werden")
	}
	var services []*service
	if *file != "" {
		var err error
		if services, err = loadServices(*file); err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	usage := usageProviders(*agy, *codex, *claude, *router)
	c := newCollector(services, usage)
	go c.runSlow(ctx)
	go c.run(ctx)
	for _, s := range services {
		go s.run(ctx)
	}
	for _, p := range usage {
		go p.run(ctx)
	}

	server := &http.Server{
		Handler:           newHandler(c),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	failed := make(chan error, 1)
	go func() {
		if *cert != "" {
			failed <- server.ServeTLS(listener, *cert, *key)
		} else {
			failed <- server.Serve(listener)
		}
	}()
	scheme := "http"
	if *cert != "" {
		scheme = "https"
	}
	logAddresses(scheme, listener.Addr())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}

func main() {
	log.SetFlags(log.Ltime)
	if err := run(); err != nil {
		log.Fatal("Fehler: ", err)
	}
}

// ---------------------------------------------------------------- Oberfläche

// logoColors sind die Logofarben eines Farbschemas, abgestimmt auf styleCSS.
type logoColors struct {
	load      [5]string // --g1 bis --g5
	glass     [5]string // Glasring von innen nach außen
	shine     string    // Lichtkante unten
	hand      [2]string // Zeiger, Verlauf von oben nach unten
	edge      string    // Zeigerkontur
	pearl     [3]string // Nabe
	hubRing   string
	smallRing string // leerer Ringteil im Favicon
}

var (
	logoLight = logoColors{
		load:  [5]string{"#0e9149", "#4f8f14", "#b08800", "#d95d00", "#c90c2c"},
		glass: [5]string{"#178260", "#d3f1e4", "#8ad2b4", "#46a983", "#0f5c43"},
		shine: "#c4f2de", hand: [2]string{"#156349", "#07291c"}, edge: "#fff",
		pearl: [3]string{"#a2e6c8", "#178260", "#07291c"}, hubRing: "#fff", smallRing: "#69b597",
	}
	logoDark = logoColors{
		load:  [5]string{"#2ed573", "#86dc4c", "#efd832", "#ff922b", "#ff2e44"},
		glass: [5]string{"#23815f", "#a6eed0", "#2b8e6a", "#1e6a4f", "#66dcae"},
		shine: "#c2f4de", hand: [2]string{"#ffffff", "#ddfaec"}, edge: "#14291f",
		pearl: [3]string{"#b6f3d8", "#3fd6a0", "#0d5a40"}, hubRing: "#fff", smallRing: "#3d9573",
	}
)

// Winkel im Uhrzeigersinn, 0 = rechts. Das Licht reicht bis zum Zeiger.
const logoFrom, logoTo = 135.0, 345.0

func logoPoint(r, deg float64) string {
	sin, cos := math.Sincos(deg * math.Pi / 180)
	return fmt.Sprintf("%.1f %.1f", 256+r*cos, 256+r*sin)
}

func logoArc(r, from, to float64) string {
	large := 0
	if to-from > 180 {
		large = 1
	}
	return fmt.Sprintf("M%sA%g %g 0 %d 1 %s", logoPoint(r, from), r, r, large, logoPoint(r, to))
}

// logoMix liefert die Lastfarbe an der Stelle t von 0 bis 1.
func logoMix(load [5]string, t float64) string {
	at := [5]float64{0, .2, .42, .7, 1}
	i := 0
	for i < 3 && t > at[i+1] {
		i++
	}
	f := (t - at[i]) / (at[i+1] - at[i])
	var a, b [3]int
	fmt.Sscanf(load[i], "#%02x%02x%02x", &a[0], &a[1], &a[2])
	fmt.Sscanf(load[i+1], "#%02x%02x%02x", &b[0], &b[1], &b[2])
	for k := range a {
		a[k] = int(math.Round(float64(a[k]) + f*float64(b[k]-a[k])))
	}
	return fmt.Sprintf("#%02x%02x%02x", a[0], a[1], a[2])
}

// logoLiquid zeichnet den Lastverlauf als kurze, überlappende Bogenstücke.
func logoLiquid(load [5]string, r, width float64) string {
	const n = 42
	step := (logoTo - logoFrom) / n
	var s strings.Builder
	for i := range n {
		from := logoFrom + float64(i)*step
		fmt.Fprintf(&s, `<path d="%s" fill="none" stroke="%s" stroke-width="%g"/>`,
			logoArc(r, from, min(logoTo, from+3*step)), logoMix(load, (float64(i)+.5)/n), width)
	}
	for i, deg := range []float64{logoFrom, logoTo} {
		x, y, _ := strings.Cut(logoPoint(r, deg), " ")
		fmt.Fprintf(&s, `<circle cx="%s" cy="%s" r="%g" fill="%s"/>`, x, y, width/2, load[i*4])
	}
	return s.String()
}

// logoSVG ist der Glasring-Tacho im Kopfbereich, außen herum transparent.
func logoSVG(c logoColors) string {
	grad := func(id string, stops ...string) string {
		return `<linearGradient id="` + id + `" x1="0" y1="0" x2="0" y2="1">` + strings.Join(stops, "") + `</linearGradient>`
	}
	stop := func(at float64, color string, opacity float64) string {
		return fmt.Sprintf(`<stop offset="%g" stop-color="%s" stop-opacity="%g"/>`, at, color, opacity)
	}
	blur := func(id string, dev int) string {
		return fmt.Sprintf(`<filter id="%s" filterUnits="userSpaceOnUse" x="-64" y="-64" width="640" height="640"><feGaussianBlur stdDeviation="%d"/></filter>`, id, dev)
	}
	var s strings.Builder
	s.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><defs>`)
	s.WriteString(grad("gloss", stop(0, "#fff", .85), stop(1, "#fff", 0)))
	s.WriteString(grad("hand", stop(0, c.hand[0], 1), stop(1, c.hand[1], 1)))
	s.WriteString(`<linearGradient id="rim" x1=".3" y1="0" x2=".7" y2="1">` + stop(0, "#fff", .7) + stop(.3, "#fff", 0) +
		stop(.66, c.shine, 0) + stop(1, c.shine, .95) + `</linearGradient>`)
	s.WriteString(`<radialGradient id="glass" cx="256" cy="256" r="248" gradientUnits="userSpaceOnUse">`)
	for i, at := range []float64{.55, .66, .78, .9, 1} {
		s.WriteString(stop(at, c.glass[i], .95))
	}
	s.WriteString(`</radialGradient><radialGradient id="pearl" cx=".35" cy=".28" r=".8">` +
		stop(0, c.pearl[0], 1) + stop(.45, c.pearl[1], 1) + stop(1, c.pearl[2], 1) + `</radialGradient>`)
	s.WriteString(blur("glow", 15) + blur("soft", 4))
	s.WriteString(`<filter id="lift" filterUnits="userSpaceOnUse" x="-64" y="-64" width="640" height="640"><feDropShadow dx="0" dy="16" stdDeviation="12" flood-color="#04261a" flood-opacity=".4"/></filter>`)
	s.WriteString(`<clipPath id="inside"><circle cx="256" cy="256" r="246"/></clipPath><g id="liquid">` +
		logoLiquid(c.load, 188, 74) + `</g></defs>`)

	s.WriteString(`<circle cx="256" cy="256" r="188" fill="none" stroke="url(#glass)" stroke-width="108"/>`)
	s.WriteString(`<g clip-path="url(#inside)"><use href="#liquid" filter="url(#glow)" opacity=".6"/></g><use href="#liquid"/>`)
	line := func(r, from, to float64, color string, opacity float64, width int, extra string) {
		fmt.Fprintf(&s, `<path d="%s" fill="none" stroke="%s" stroke-opacity="%g" stroke-width="%d" stroke-linecap="round"%s/>`,
			logoArc(r, from, to), color, opacity, width, extra)
	}
	line(167, logoFrom+2, logoTo-2, "#000b3a", .22, 20, ` filter="url(#soft)"`)
	line(208, logoFrom+6, logoTo-10, "#fff", .55, 12, ` filter="url(#soft)"`)
	s.WriteString(`<circle cx="256" cy="256" r="241" fill="none" stroke="url(#rim)" stroke-width="12"/>` +
		`<circle cx="256" cy="256" r="136" fill="none" stroke="url(#rim)" stroke-width="7" transform="rotate(180 256 256)"/>`)
	line(222, 200, 252, "#fff", .85, 20, "")
	line(224, 36, 58, "#fff", .55, 13, "")
	fmt.Fprintf(&s, `<g filter="url(#lift)"><path transform="rotate(-15 256 256)" d="M222 228L440 250.4Q452.6 256 440 261.6L222 284Q194 256 222 228Z" fill="url(#hand)" stroke="%s" stroke-width="10" stroke-linejoin="round"/>`, c.edge)
	fmt.Fprintf(&s, `<circle cx="256" cy="256" r="54" fill="url(#pearl)" stroke="%s" stroke-width="12"/></g>`, c.hubRing)
	s.WriteString(`<ellipse cx="238" cy="230" rx="24" ry="13" transform="rotate(-32 238 230)" fill="url(#gloss)"/></svg>`)
	return s.String()
}

// faviconSVG ist dieselbe Form für 16 und 32 px: dickerer Ring und Zeiger, ohne Glanz.
func faviconSVG(c logoColors) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">` +
		`<circle cx="256" cy="256" r="184" fill="none" stroke="` + c.smallRing + `" stroke-width="128"/>` +
		logoLiquid(c.load, 184, 128) +
		`<g fill="` + c.hand[1] + `" stroke="` + c.edge + `" stroke-width="28" stroke-linejoin="round">` +
		`<path transform="rotate(-15 256 256)" d="M250 192L468 236Q496 256 468 276L250 320Z"/>` +
		`<circle cx="256" cy="256" r="72"/></g></svg>`
}

// ---------------------------------------------------------------- Punktschrift

// dotChars ist die Schrift für allen Fließtext: ein Zeichen pro Zeile, dahinter
// die Punktreihen von oben nach unten. Reihe sieben steht auf der Grundlinie,
// zwei weitere sind Unterlängen, "-" ist eine leere Reihe.
const dotChars = `
! # # # # # - #
" #.# #.# #.#
# .#.#. .#.#. ##### .#.#. ##### .#.#. .#.#.
$ ..#.. .#### #.#.. .###. ..#.# ####. ..#..
% ##... ##..# ...#. ..#.. .#... #..## ...##
& .##.. #..#. #.#.. .#... #.#.# #..#. .##.#
' # # #
( ..# .#. #.. #.. #.. .#. ..#
) #.. .#. ..# ..# ..# .#. #..
* - ..#.. #.#.# .###. #.#.# ..#..
+ - ..#.. ..#.. ##### ..#.. ..#..
, - - - - - .# .# #.
- - - - ####
. - - - - - - #
/ ...# ...# ..#. ..#. .#.. .#.. #...
0 .##. #..# #..# #..# #..# #..# .##.
1 ..#. .##. ..#. ..#. ..#. ..#. .###
2 .##. #..# ...# ..#. .#.. #... ####
3 ###. ...# ...# .##. ...# ...# ###.
4 ..#. .##. #.#. #.#. #### ..#. ..#.
5 #### #... ###. ...# ...# #..# .##.
6 .##. #... #... ###. #..# #..# .##.
7 #### ...# ...# ..#. ..#. .#.. .#..
8 .##. #..# #..# .##. #..# #..# .##.
9 .##. #..# #..# .### ...# ...# .##.
: - - # - - - #
; - - .# - - .# .# #.
< - ...# ..#. .#.. ..#. ...#
= - - #### - ####
> - #... .#.. ..#. .#.. #...
? .##. #..# ...# ..#. .#.. - .#..
@ .###. #...# #.### #.#.# #.### #.... .###.
A .###. #...# #...# ##### #...# #...# #...#
B ####. #...# #...# ####. #...# #...# ####.
C .###. #...# #.... #.... #.... #...# .###.
D ####. #...# #...# #...# #...# #...# ####.
E ##### #.... #.... ####. #.... #.... #####
F ##### #.... #.... ####. #.... #.... #....
G .###. #...# #.... #.### #...# #...# .###.
H #...# #...# #...# ##### #...# #...# #...#
I ### .#. .#. .#. .#. .#. ###
J ...# ...# ...# ...# ...# #..# .##.
K #...# #..#. #.#.. ##... #.#.. #..#. #...#
L #... #... #... #... #... #... ####
M #...# ##.## #.#.# #.#.# #...# #...# #...#
N #...# ##..# ##..# #.#.# #..## #..## #...#
O .###. #...# #...# #...# #...# #...# .###.
P ####. #...# #...# ####. #.... #.... #....
Q .###. #...# #...# #...# #.#.# #..#. .##.#
R ####. #...# #...# ####. #.#.. #..#. #...#
S .#### #.... #.... .###. ....# ....# ####.
T ##### ..#.. ..#.. ..#.. ..#.. ..#.. ..#..
U #...# #...# #...# #...# #...# #...# .###.
V #...# #...# #...# #...# #...# .#.#. ..#..
W #...# #...# #...# #.#.# #.#.# ##.## #...#
X #...# #...# .#.#. ..#.. .#.#. #...# #...#
Y #...# #...# .#.#. ..#.. ..#.. ..#.. ..#..
Z ##### ....# ...#. ..#.. .#... #.... #####
[ ### #.. #.. #.. #.. #.. ###
\ #... #... .#.. .#.. ..#. ..#. ...#
] ### ..# ..# ..# ..# ..# ###
^ .#. #.#
_ - - - - - - - ####
U+0060 #. .#
a - - .##. ...# .### #..# .###
b #... #... ###. #..# #..# #..# ###.
c - - .### #... #... #... .###
d ...# ...# .### #..# #..# #..# .###
e - - .##. #..# #### #... .###
f .## #.. ### #.. #.. #.. #..
g - - .### #..# #..# #..# .### ...# .##.
h #... #... ###. #..# #..# #..# #..#
i .#. - ##. .#. .#. .#. ###
j ..# - .## ..# ..# ..# ..# ..# ##.
k #... #... #..# #.#. ##.. #.#. #..#
l ##. .#. .#. .#. .#. .#. ###
m - - ####. #.#.# #.#.# #.#.# #.#.#
n - - ###. #..# #..# #..# #..#
o - - .##. #..# #..# #..# .##.
p - - ###. #..# #..# #..# ###. #... #...
q - - .### #..# #..# #..# .### ...# ...#
r - - #.## ##.. #... #... #...
s - - .### #... .##. ...# ###.
t #.. #.. ### #.. #.. #.. .##
u - - #..# #..# #..# #..# .###
v - - #...# #...# #...# .#.#. ..#..
w - - #...# #.#.# #.#.# #.#.# .#.#.
x - - #...# .#.#. ..#.. .#.#. #...#
y - - #..# #..# #..# #..# .### ...# .##.
z - - #### ...# .##. #... ####
{ ..# .#. .#. #.. .#. .#. ..#
| # # # # # # # # #
} #.. .#. .#. ..# .#. .#. #..
~ - - .#..# #.#.# #..#.
¡ - - # - # # # # #
¢ - ..#. .### #.#. #.#. .### ..#.
£ ..##. .#..# .#... ###.. .#... .#... #####
¤ - #...# .###. .#.#. .###. #...#
¥ #...# .#.#. ..#.. ##### ..#.. ##### ..#..
¦ # # # - - # # #
§ .### #... .##. #..# .##. ...# ###.
© .#####. #.....# #..##.# #.#...# #..##.# #.....# .#####.
ª .## #.# .## - ###
« - - .#.# #.#. .#.#
¬ - - - #### ...#
® .#####. #.##..# #.#.#.# #.##..# #.#.#.# #.....# .#####.
° .#. #.# .#.
± ..#.. ..#.. ##### ..#.. ..#.. - #####
² ##. ..# .#. #.. ###
³ ### ..# .#. ..# ##.
µ - - #..# #..# #..# #..# ###. #... #...
¶ .#### ###.# ###.# .##.# ..#.# ..#.# ..#.#
· - - - #
¹ .# ## .# .# .#
º .#. #.# .#. - ###
» - - #.#. .#.# #.#.
¼ #..#. #..#. #.#.. #.#.# .#.#.# .#.### #....#
½ #..#. #..#. #.#.. #.### .#..# .#.#. #..##
¾ ##.#. .#.#. ###.. .##.# ##.#.# .#.### #....#
¿ - - ..#. - ..#. .#.. #... #..# .##.
× - - #..# .##. .##. #..#
÷ - ..#.. - ##### - ..#..
Æ .#### #.#.. #.#.. ##### #.#.. #.#.. #.###
Ð ###.. #..#. #...# ###.# #...# #..#. ###..
Ø .###. #..## #.#.# #.#.# #.#.# ##..# .###.
Þ #.... ####. #...# #...# ####. #.... #....
ß .##. #..# #..# #.#. #..# #..# #.#.
ẞ .###. #...# #..#. #.##. #...# #...# #.##.
æ - - ##.#. ..#.# .#### #.#.. .#.##
ð .#.# ..#. .#.# .### #..# #..# .##.
ø - - .###. #..## #.#.# ##..# .###.
þ #... #... ###. #..# #..# #..# ###. #... #...
Đ ###.. #..#. #...# ###.# #...# #..#. ###..
đ ..#. .### ..#. .### #.#. #.#. .###
Ħ #...# ##### #...# ##### #...# #...# #...#
ħ #... ###. #... ###. #..# #..# #..#
ı - - ##. .#. .#. .#. ###
ȷ - - .## ..# ..# ..# ..# ..# ##.
Ł .#... .#... .#.#. .##.. ##... .#... .####
ł ##. .#. .## .#. ##. .#. ###
Ŋ #...# ##..# #.#.# #.#.# #..## #...# #...# ....# ..##.
ŋ - - ###. #..# #..# #..# #..# ...# .##.
Œ .#### #.#.. #.#.. #.### #.#.. #.#.. .####
œ - - .#.#. #.#.# #.### #.#.. .#.##
Ŧ ##### ..#.. ..#.. .###. ..#.. ..#.. ..#..
ŧ #.. #.. ### #.. ### #.. .##
– - - - #####
— - - - #######
‘ .# #. ##
’ ## .# #.
‚ - - - - - ## .# #.
“ .#.# #.#. ####
” #### .#.# #.#.
„ - - - - - #### .#.# #.#.
† ..#.. ..#.. ##### ..#.. ..#.. ..#.. ..#..
• - - ### ### ###
… - - - - - - #.#.#
‰ ##....... ##..#.... ...#..... ..#...... .#....... #..##.##. ...##.##.
‹ - - .# #. .#
› - - #. .# #.
€ ..### .#... ####. .#... ####. .#... ..###
™ ###.#.# .#..### .#..#.#
← - ..#.. .#... ##### .#... ..#..
↑ ..#.. .###. #.#.# ..#.. ..#.. ..#.. ..#..
→ - ..#.. ...#. ##### ...#. ..#..
↓ ..#.. ..#.. ..#.. ..#.. #.#.# .###. ..#..
− - - - ####
≈ - .#.# #.#. - .#.# #.#.
≠ - ...# #### .##. #### #...
≤ ...# .##. #... .##. ...# - ####
≥ #... .##. ...# .##. #... - ####
`

// dotAccents enthält je Akzent die Form für gerade und für ungerade
// Buchstabenbreite, danach Paare aus fertigem Zeichen und Grundbuchstabe.
const dotAccents = `
U+0060 #./.# #../.#. ÀA ÈE ÌI ÒO ÙU àa èe ìı òo ùu ẀW ẁw ỲY ỳy ǸN ǹn
´ .#/#. ..#/.#. ÁA ÉE ÍI ÓO ÚU ÝY áa ée íı óo úu ýy ĆC ćc ĹL ĺl ŃN ńn ŔR ŕr ŚS śs ŹZ źz ẂW ẃw ģg
^ .##./#..# .#./#.# ÂA ÊE ÎI ÔO ÛU âa êe îı ôo ûu ĈC ĉc ĜG ĝg ĤH ĥh ĴJ ĵȷ ŜS ŝs ŴW ŵw ŶY ŷy
~ ##.#/#.## .##.#/#.##. ÃA ÑN ÕO ãa ñn õo ĨI ĩı ŨU ũu
¨ #..# #.# ÄA ËE ÏI ÖO ÜU ŸY äa ëe ïı öo üu ÿy ẄW ẅw
˚ ##/## ###/#.# ÅA åa ŮU ůu
ˇ #..#/.##. #.#/.#. ČC čc ĎD ĚE ěe ŇN ňn ŘR řr ŠS šs ŤT ŽZ žz ĂA ăa ĔE ĕe ĞG ğg ĬI ĭı ŎO ŏo ŬU ŭu
¯ #### ### ĀA āa ĒE ēe ĪI īı ŌO ōo ŪU ūu
˙ ## # ĊC ċc ĖE ėe ĠG ġg İI ŻZ żz
˝ .#.#/#.#. .#.#/#.#. ŐO őo ŰU űu
`

// dotTails hängen unter dem Buchstaben, sonst wie dotAccents.
const dotTails = `
¸ .#/#. .#/#. ÇC çc ŞS şs ŢT ţt ȘS șs ȚT țt ĢG ĶK ķk ĻL ļl ŅN ņn ŖR ŗr
˛ .#../..## .#.../..##. ĄA ąa ĘE ęe ĮI įi ŲU ųu
`

// dotIcons sind Zeichen derselben Schrift ab U+E000. Alle sind elf Punkte breit
// und elf Reihen hoch, also so hoch wie eine Textzeile und überall gleich groß.
// In Seite, CSS und JavaScript steht dafür der Name als Platzhalter, etwa /*chip*/.
const dotIcons = `
chip ...#.#.#... ...#.#.#... ..#######.. ###.....### ..#.###.#.. ###.###.### ..#.###.#.. ###.....### ..#######.. ...#.#.#... ...#.#.#...
ram ........... ########### #.........# #.###.###.# #.###.###.# #.###.###.# #.........# #####.##### #.#.#.#.#.# #.#.#.#.#.# ...........
disk ........... ..#######.. .#.......#. .#.......#. #.........# ########### #.........# #.#.#.....# #.........# ########### ...........
temp ...###..... ...#.#.###. ...#.#..... ...#.#.##.. ...#.#..... ...###.###. ...###..... ..#####.... ..#####.... ..#####.... ...###.....
chart #.......... #.......... #........## #........## #.......#.. #..#....#.. #.#.#..#... ##...##.... #.......... #.......... ###########
net ....###.... ....#.#.... ....###.... .....#..... .....#..... .#########. .#...#...#. .#...#...#. ###.###.### #.#.#.#.#.# ###.###.###
diskio ..#.....#.. .###....#.. #.#.#...#.. ..#.....#.. ..#...#.#.# ..#....###. ..#.....#.. ........... ########### #.......#.# ###########
storage ..#######.. ##.......## #.........# ###.....### #..#####..# #.........# ###.....### #..#####..# #.........# ##.......## ..#######..
server ########### #.........# #.#.#..##.# #.........# ########### ........... ########### #.........# #.#.#..##.# #.........# ###########
globe ...#####... .##..#..##. .#..#.#..#. #...#.#...# #...#.#...# ########### #...#.#...# #...#.#...# .#..#.#..#. .##..#..##. ...#####...
gauge ...#####... .##.....##. .#.......#. #.......#.# #......#..# #.....#...# #....#....# #...###...# #...###...# .#.......#. .##.....##.
usage .....#..... ....###.... ...##.##... ..##...##.. .##..#..##. ##..###..## .##..#..##. ..##...##.. ...##.##... ....###.... .....#.....
clock ...#####... .##.....##. .#...#...#. #....#....# #....#....# #....#....# #.....#...# #......#..# .#.......#. .##.....##. ...#####...
`

// dotLogos sind die Anbieterlogos als Raster aus 24 x 24 Punkten, in Seite und
// JavaScript als /*logo-codex*/ und so weiter.
const dotLogos = `
agy ........................ ...........##........... ...........##........... ...........##........... ..........####.......... ..........####.......... .........######......... ........########........ .......##########....... ......############...... ....################.... .######################. .######################. ....################.... ......############...... .......##########....... ........########........ .........######......... ..........####.......... ..........####.......... ...........##........... ...........##........... ...........##........... ........................
codex ........#####........... ......############...... .....##.....########.... .....#.....###....###... ....##...###........##.. ...###..##....###...##.. .#####..#....#####...#.. .##.##..#..###...#####.. ##..##..#######....###.. ##..##..###..###....###. ##..##..#......###...##. ##..##..#......#####..## ##...####......#..##..## .##...####....##..##..## .###....###..###..##..## ..####....######..##..## ..#.###..####..#..##.##. ..#...#####....#..####.. ..##....#....###..###... ...##......####...##.... ...###....###....##..... ....########....###..... ..........########...... ............####........
claude ......##................ .....####....##......... ......###....##......... ......####...##...###... .......###...##..####... ..###..####.###.####.... ..####..###.##.####..... ...#####.#####.####..... .....#############...... ......###########.....#. ........################ ########.#############.. .#################...... .........##############. .......#########..###### .....####.#######.....#. ....###..##.#######..... ...###..##.##.######.... ...#...###.##..##.###... .......##..##..###..#... ......##...##...###..... .....##....##....##..... ..........###........... ...........#............
openrouter ........................ ........................ ........................ .......#############.... ....##################.. ...####################. ..#####################. .#####.....############# .####.......############ ####.........########### ####.........##########. ####.........##########. ####.........#########.. ####.........#######.... ####.........#######.... .####.......#########... .#####.....###########.. ..#####################. ...##################### ....#################### .......################. ........................ ........................ ........................
`

// logoSVGs liefert Paare aus Platzhalter und SVG. Jeder Punkt ist ein Strich der
// Länge null mit runden Enden. Codex übernimmt die Textfarbe, die Verläufe von
// Gemini stammen aus dem Originallogo mit demselben 24er-Raster.
func logoSVGs() (pairs []string) {
	paints := map[string][]string{
		"agy":        {"#3186ff", "url(#gem-g)", "url(#gem-r)", "url(#gem-y)"},
		"codex":      {"currentColor"},
		"claude":     {"#d97757"},
		"openrouter": {"#7624f4"},
	}
	fade := func(id, at, color, end string) string {
		return `<linearGradient id="` + id + `" gradientUnits="userSpaceOnUse" ` + at + `><stop stop-color="` + color +
			`"/><stop offset="` + end + `" stop-color="` + color + `" stop-opacity="0"/></linearGradient>`
	}
	for _, line := range strings.Split(strings.TrimSpace(dotLogos), "\n") {
		f := strings.Fields(line)
		var path, s strings.Builder
		for y, row := range f[1:] {
			for x := range row {
				if row[x] == '#' {
					fmt.Fprintf(&path, "M%d.5 %d.5h0", x, y)
				}
			}
		}
		s.WriteString(`<svg viewBox="0 0 24 24" fill="none" stroke-width=".86" stroke-linecap="round" aria-hidden="true">`)
		if f[0] == "agy" {
			s.WriteString("<defs>" + fade("gem-g", `x1="7" y1="15.5" x2="11" y2="12"`, "#08b962", "1") +
				fade("gem-r", `x1="8" y1="5.5" x2="11.5" y2="11"`, "#f94543", "1") +
				fade("gem-y", `x1="3.5" y1="13.5" x2="17.5" y2="12"`, "#fabc12", ".46") + "</defs>")
		}
		for _, paint := range paints[f[0]] {
			s.WriteString(`<path stroke="` + paint + `" d="` + path.String() + `"/>`)
		}
		s.WriteString("</svg>")
		pairs = append(pairs, "/*logo-"+f[0]+"*/", s.String())
	}
	return pairs
}

type dotGlyph struct {
	width int
	dots  [][2]int // Spalte und Reihe, Reihe 0 ist die Oberkante der Großbuchstaben
}

func (g *dotGlyph) draw(rows []string, x, y int) {
	for r, row := range rows {
		g.width = max(g.width, x+len(row))
		for c := range row {
			if row[c] == '#' {
				g.dots = append(g.dots, [2]int{x + c, y + r})
			}
		}
	}
}

// dotGlyphs liest die Tabellen. icons sind Paare aus Platzhalter und Zeichen.
func dotGlyphs() (glyphs map[rune]*dotGlyph, icons []string) {
	glyphs = map[rune]*dotGlyph{' ': {width: 3}, '\u00a0': {width: 3}, '\u202f': {width: 2}}
	each := func(table string, fn func(name string, fields []string)) {
		for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
			f := strings.Fields(line)
			fn(f[0], f[1:])
		}
	}
	add := func(name string, rows []string) {
		c := []rune(name)[0]
		if name == "U+0060" { // steht nicht direkt da, weil es die Go-Zeichenkette beendet
			c = 0x60
		}
		glyphs[c] = &dotGlyph{}
		glyphs[c].draw(rows, 0, 0)
	}
	each(dotChars, add)
	compose := func(below bool) func(string, []string) {
		return func(name string, f []string) {
			add(name, strings.Split(f[0], "/"))
			for _, pair := range f[2:] {
				p := []rune(pair)
				base := glyphs[p[1]]
				mark := strings.Split(f[base.width%2], "/")
				y := 1 - len(mark) // eine Reihe Abstand über Kleinbuchstaben
				for _, d := range base.dots {
					if d[1] < 2 {
						y = -2
					}
				}
				if below {
					y = 7
				}
				g := &dotGlyph{base.width, append([][2]int(nil), base.dots...)}
				g.draw(mark, (base.width-len(mark[0]))/2, y)
				glyphs[p[0]] = g
			}
		}
	}
	each(dotAccents, compose(false))
	each(dotTails, compose(true))
	each(dotIcons, func(name string, rows []string) {
		c := rune(0xe000 + len(icons)/2)
		glyphs[c] = &dotGlyph{}
		glyphs[c].draw(rows, 0, -2)
		icons = append(icons, "/*"+name+"*/", string(c))
	})
	return glyphs, icons
}

// dotFont baut aus den Punkten eine WOFF-Schrift, jeder Punkt ist ein Quadrat.
// Ein Punktabstand ist ein Zehntel der Schriftgröße: Bei 20px liegen die Punkte
// genau 2px auseinander und damit scharf auf dem Pixelraster.
func dotFont(glyphs map[rune]*dotGlyph) []byte {
	const pitch, size, em, up, down = 100, 75, 1000, 900, 200
	be := binary.BigEndian
	put := func(b []byte, vals ...int) []byte { // 16-Bit-Werte
		for _, v := range vals {
			b = be.AppendUint16(b, uint16(v))
		}
		return b
	}
	put32 := func(b []byte, vals ...int) []byte {
		for _, v := range vals {
			b = be.AppendUint32(b, uint32(v))
		}
		return b
	}
	pad := func(b []byte) []byte { return append(b, make([]byte, -len(b)&3)...) }

	// Umrisse. Zeichen 0 steht für "fehlt" und bleibt leer.
	var glyf, loca, hmtx []byte
	most, widest := 0, 0
	outline := func(g *dotGlyph) {
		loca = put32(loca, len(glyf))
		most, widest = max(most, len(g.dots)), max(widest, (g.width+1)*pitch)
		var ends, xs, ys []byte
		left, bottom, right, top, px, py := em, em, -em, -em, 0, 0
		for i, d := range g.dots {
			x, y := d[0]*pitch, (6-d[1])*pitch
			left, bottom, right, top = min(left, x), min(bottom, y), max(right, x+size), max(top, y+size)
			ends = put(ends, 4*i+3)
			xs = put(xs, x-px, 0, size, 0)
			ys = put(ys, y-py, size, 0, -size)
			px, py = x+size, y
		}
		if len(g.dots) == 0 {
			hmtx = put(hmtx, (g.width+1)*pitch, 0)
			return
		}
		hmtx = put(hmtx, (g.width+1)*pitch, left)
		glyf = put(append(put(glyf, len(g.dots), left, bottom, right, top), ends...), 0)
		glyf = append(glyf, bytes.Repeat([]byte{1}, 4*len(g.dots))...) // lauter Eckpunkte
		glyf = pad(append(append(glyf, xs...), ys...))
	}
	var chars []rune
	for c := range glyphs {
		chars = append(chars, c)
	}
	sort.Slice(chars, func(i, j int) bool { return chars[i] < chars[j] })
	outline(&dotGlyph{width: 4})
	for _, c := range chars {
		outline(glyphs[c])
	}
	loca = put32(loca, len(glyf))

	// Zuordnung von Unicode zu Zeichennummern in zusammenhängenden Abschnitten.
	var from, to, delta []byte
	segs := 1
	for i := 0; i < len(chars); segs++ {
		j := i
		for j+1 < len(chars) && chars[j+1] == chars[j]+1 {
			j++
		}
		from, to, delta = put(from, int(chars[i])), put(to, int(chars[j])), put(delta, i+1-int(chars[i]))
		i = j + 1
	}
	exp := bits.Len(uint(segs)) - 1
	cmap := put(nil, 0, 1, 3, 1, 0, 12, 4, 16+8*segs, 0, 2*segs, 2<<exp, exp, 2*segs-2<<exp)
	cmap = put(append(cmap, to...), 0xffff, 0)
	cmap = put(append(cmap, from...), 0xffff)
	cmap = append(put(append(cmap, delta...), 1), make([]byte, 2*segs)...)

	names := []struct {
		id   int
		text string
	}{{1, "LilDots"}, {2, "Regular"}, {4, "LilDots"}, {6, "LilDots"}}
	name, text := put(nil, 0, len(names), 6+12*len(names)), []byte(nil)
	for _, n := range names {
		name = put(name, 3, 1, 0x409, n.id, 2*len(n.text), len(text))
		for _, c := range n.text {
			text = put(text, int(c))
		}
	}

	// Feste Felder laut OpenType-Spezifikation, in der Reihenfolge der Kennungen.
	tables := []struct {
		tag  string
		data []byte
	}{
		{"OS/2", put(nil, 4, 6*pitch, 400, 5, 0, 650, 600, 0, 75, 650, 600, 0, 350, 50, 300, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 0x40, 0x20, 0xffff, up, -down, 0, up, down, 0, 0, 0, 0, 5*pitch, 7*pitch, 0, 32, 1)},
		{"cmap", cmap},
		{"gasp", put(nil, 1, 1, 0xffff, 0xa)}, // glätten, aber nicht verschieben
		{"glyf", glyf},
		{"head", put(nil, 1, 0, 1, 0, 0, 0, 0x5f0f, 0x3cf5, 3, em, 0, 0, 0, 0, 0, 0, 0, 0, 0, -down, widest, up, 0, 8, 2, 1, 0)},
		{"hhea", put(nil, 1, 0, up, -down, 0, widest, 0, 0, widest, 1, 0, 0, 0, 0, 0, 0, 0, len(chars)+1)},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", put(nil, 1, 0, len(chars)+1, 4*most, most, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0)},
		{"name", append(name, text...)},
		{"post", put(nil, 3, 0, 0, 0, -100, 50, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)},
	}

	// Prüfsummen beziehen sich auf die ausgepackte TrueType-Datei.
	sum := func(b []byte) (n uint32) {
		for b = pad(b); len(b) > 0; b = b[4:] {
			n += be.Uint32(b)
		}
		return n
	}
	n, sums := len(tables), []int(nil)
	exp = bits.Len(uint(n)) - 1
	dir := put(nil, 1, 0, n, 16<<exp, exp, 16*n-16<<exp)
	at, total := 12+16*n, uint32(0)
	for _, t := range tables {
		s := sum(t.data)
		sums = append(sums, int(s))
		dir = put32(append(dir, t.tag...), int(s), at, len(t.data))
		at += len(pad(t.data))
		total += s
	}
	be.PutUint32(tables[4].data[8:], 0xb1b0afba-total-sum(dir))

	var index, body []byte
	for i, t := range tables {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		w.Write(t.data)
		w.Close()
		packed := z.Bytes()
		if len(packed) >= len(t.data) {
			packed = t.data
		}
		index = put32(append(index, t.tag...), 44+20*n+len(body), len(packed), len(t.data), sums[i])
		body = pad(append(body, packed...))
	}
	out := put32([]byte("wOFF"), 0x10000, 44+len(index)+len(body))
	out = put32(put(out, n, 0), at, 0, 0, 0, 0, 0, 0)
	return append(append(out, index...), body...)
}

const pageHTML = `<!doctype html>
<html lang="de">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>LilDashBoard</title>
<link rel="icon" id="favicon" href="/*ICON-LIGHT*/" data-light="/*ICON-LIGHT*/" data-dark="/*ICON-DARK*/">
<style>/*CSS*/</style>
<script>/*JS*/</script>
</head>
<body>
<header>
<img class="logo light" src="/*LOGO-LIGHT*/" alt="">
<img class="logo dark" src="/*LOGO-DARK*/" alt="">
<strong class="brand">LilDashBoard</strong>
<span class="conn" id="conn" role="status"><i class="led wait"></i><span>Verbinde</span></span>
<div class="theme" role="group" aria-label="Farbschema">
<button type="button" data-choice="light">Hell</button><button type="button" data-choice="dark">Dunkel</button><button type="button" data-choice="system">System</button>
</div>
</header>
<nav aria-label="Bereiche">
<a href="#overview" data-tip="Überblick" aria-label="Überblick"><i class="ic" aria-hidden="true">/*gauge*/</i></a>
<a href="#history" data-tip="Verläufe" aria-label="Verläufe"><i class="ic" aria-hidden="true">/*chart*/</i></a>
<a href="#storage" data-tip="Speicher" aria-label="Speicher"><i class="ic" aria-hidden="true">/*storage*/</i></a>
<a href="#system" data-tip="System" aria-label="System"><i class="ic" aria-hidden="true">/*server*/</i></a>
<a href="#services" data-tip="Dienste" aria-label="Dienste"><i class="ic" aria-hidden="true">/*globe*/</i></a>
<a href="#usage" data-tip="KI-Usage" aria-label="KI-Usage"><i class="ic" aria-hidden="true">/*usage*/</i></a>
</nav>
<div class="tabs" role="navigation" aria-label="Ansicht">
<a href="#overview"><i class="ic" aria-hidden="true">/*gauge*/</i><span>Overview</span></a><a href="#usage"><i class="ic" aria-hidden="true">/*usage*/</i><span>KI-Usage</span></a>
</div>
<main id="main">
<div class="head"><h1>Overview</h1><span id="host"></span><span class="ver">v/*VERSION*/</span><div class="scale" role="img" aria-label="Farbskala der Auslastung von 0 bis 100 %: grün, gelb, orange, rot"><span>0 %</span><i></i><span>100 %</span></div></div>
<noscript>Das Dashboard braucht JavaScript.</noscript>
<div class="row usage" id="usage" hidden></div>
<div id="overview">
<div class="row gauges">
<section class="card gauge" id="cpu"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*chip*/</i><span>CPU</span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="ram"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*ram*/</i><span>RAM</span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="disk"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*disk*/</i><span>Disk</span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="temp"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*temp*/</i><span>Temp</span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
</div>
<div class="row charts">
<section class="card" id="history"><div class="bar"><h2><i class="ic" aria-hidden="true">/*chart*/</i><span>CPU &amp; RAM</span></h2><p class="meta">vorn CPU · hinten RAM</p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
<section class="card" id="network"><div class="bar"><h2><i class="ic" aria-hidden="true">/*net*/</i><span>Network</span></h2><p class="meta"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
<section class="card" id="diskio"><div class="bar"><h2><i class="ic" aria-hidden="true">/*diskio*/</i><span>Disk I/O</span></h2><p class="meta"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
</div>
<div class="row bottom" id="bottom">
<section class="card" id="storage"><h2><i class="ic" aria-hidden="true">/*storage*/</i><span>Storage</span></h2><div class="fslist"></div></section>
<section class="card" id="system"><h2><i class="ic" aria-hidden="true">/*server*/</i><span>System</span></h2>
<dl><div><dt>Uptime</dt><dd id="uptime">—</dd></div><div><dt>Load (1/5/15)</dt><dd id="load">—</dd></div><div><dt>Prozesse</dt><dd id="procs">—</dd></div><div><dt>Container</dt><dd id="containers">—</dd></div></dl></section>
<div class="services" id="services"></div>
</div>
</div>
</main>
<div id="cursor" hidden></div>
<div id="tip" hidden></div>
</body>
</html>
`

// Farben, Maße und Schriftgrößen stammen aus dem Penpot-Entwurf "Dotted 3D".
// --g0 bis --g5 sind die Stützpunkte der Auslastungsskala bei 0, 15, 35, 55, 75
// und 95 %. JavaScript liest alle Farben von hier und setzt --p und --big, den
// Punktabstand von Text und Überschrift, auf ganze Gerätepixel.
const styleCSS = `
@font-face{font-family:LilDots;src:url(/*FONT*/) format("woff");font-display:block}
:root{--p:2px;--big:3px;--bg:#eef0f8;--panel:#fff;--line:#dfe2f0;--text:#121738;--muted:#454d70;--free:#c3c8e0;--accent:#0f7a55;--on-accent:#fff;--nav:#d5efe3;--system:#0f766e;--led:#0c8c6c;
--s0:#06503f;--s1:#1a9e96;--s2:#15803d;--s3:#0b7f99;--g0:#078a52;--g1:#0e9149;--g2:#4f8f14;--g3:#b08800;--g4:#d95d00;--g5:#c90c2c;--shadow:0 8px 20px rgba(60,70,130,.16);color-scheme:light}
:root[data-theme=dark]{--bg:#000;--panel:#0e0e0e;--line:#272727;--text:#fff;--muted:#b0b0b0;--free:#3a3a3a;--accent:#3fd6a0;--on-accent:#04180f;--nav:#122c22;--system:#5eead4;--led:#3fe0b8;
--s0:#1fc7b0;--s1:#b5f5d0;--s2:#35b96a;--s3:#8beaf2;--g0:#1fc977;--g1:#2ed573;--g2:#86dc4c;--g3:#efd832;--g4:#ff922b;--g5:#ff2e44;--shadow:0 0 0 transparent;color-scheme:dark}
*{box-sizing:border-box;margin:0;padding:0}
[hidden]{display:none!important}
html{background:var(--bg);-webkit-text-size-adjust:100%;text-size-adjust:100%}
/* Eigene Ebenen schalten die Subpixel-Glättung ab, sie gäbe den Punkten farbige Säume. */
header,nav,.tabs,main,#tip{will-change:transform}
body{background:var(--bg);color:var(--text);font:400 calc(10*var(--p))/1.1 LilDots,system-ui,sans-serif;font-synthesis:none;padding-left:64px}
h1,h2,b,strong{font-size:inherit;font-weight:400}
.ic{flex:none;font-style:normal;color:var(--c,var(--free));transition:color .4s}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap}
.dots{display:block;fill:currentColor;shape-rendering:crispEdges}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px}

header{position:sticky;top:0;z-index:3;display:flex;align-items:center;gap:24px;height:56px;padding-left:54px;margin-left:-64px;background:var(--bg)}
.logo{position:absolute;left:14px;top:12px;width:32px;height:32px}
:root[data-theme=dark] .logo.light,:root:not([data-theme=dark]) .logo.dark{display:none}
.ver{flex:none;color:var(--muted);white-space:nowrap}
.conn{display:flex;align-items:center;gap:6px;white-space:nowrap}
.led{flex:none;width:8px;height:8px;border-radius:50%;background:var(--led)}
.led.wait{background:none;box-shadow:inset 0 0 0 2px var(--muted)}
.led.off{background:var(--g5)}
.theme{position:absolute;right:16px;top:12px;height:32px;display:flex;padding:3px;border-radius:10px;background:var(--panel)}
.theme button{padding:0 calc(5*var(--p));border:0;border-radius:7px;background:none;color:var(--text);font:inherit;cursor:pointer}
.theme button[aria-pressed=true]{background:var(--accent);color:var(--on-accent)}

nav{position:fixed;left:0;top:56px;bottom:0;width:64px;z-index:2;display:flex;flex-direction:column;align-items:center;gap:12px;padding-top:12px;background:var(--panel)}
nav a{flex:none;width:36px;height:36px;display:grid;place-items:center;padding-left:var(--p);border-radius:8px;color:var(--muted);text-decoration:none}
nav a:hover{color:var(--text)}
nav a[aria-current]{background:var(--nav);color:var(--accent)}
nav .ic,.tabs .ic{color:inherit}
.tabs{display:none}

main{display:flex;flex-direction:column;gap:12px;min-height:calc(100vh - 56px);padding:0 16px 16px}
main.stale .row{opacity:.45}
#overview{display:contents}
.head{flex:none;display:flex;align-items:center;gap:22px;min-height:40px;margin-bottom:-12px}
h1{font-size:calc(10*var(--big))}
#host{flex:1;min-width:0;overflow-wrap:anywhere;color:var(--muted)}
.scale{flex:none;display:flex;align-items:center;gap:6px;color:var(--muted);white-space:nowrap}
.scale i{width:217px;height:8px;background:linear-gradient(90deg,var(--g0),var(--g1) 15%,var(--g2) 35%,var(--g3) 55%,var(--g4) 75%,var(--g5) 95%);-webkit-mask:radial-gradient(circle,#000 2.8px,transparent 3.4px) 0 0/7.233px 8px;mask:radial-gradient(circle,#000 2.8px,transparent 3.4px) 0 0/7.233px 8px}
.row{display:grid;gap:12px}
.gauges{flex:none;grid-template-columns:repeat(4,minmax(0,1fr));grid-auto-rows:minmax(146px,auto)}
.charts{flex:360 0 360px;grid-template-columns:minmax(0,888fr) minmax(0,444fr);grid-template-rows:repeat(2,minmax(0,1fr))}
#history{grid-row:span 2}
.bottom{flex:312 0 auto;min-height:312px;grid-template-columns:minmax(0,360fr) minmax(206px,240fr) minmax(0,720fr)}
.services{display:grid;gap:8px 12px;grid-template-columns:repeat(2,minmax(0,1fr));grid-auto-rows:minmax(142px,1fr)}
.bottom.many{grid-template-columns:minmax(0,888fr) minmax(0,444fr);grid-template-rows:minmax(312px,auto)}
.many .services{grid-column:1/-1;grid-template-columns:repeat(4,minmax(0,1fr))}
.bottom.none{grid-template-columns:minmax(0,888fr) minmax(0,444fr);grid-template-rows:1fr auto}
.none #storage{grid-row:span 2}
.none .services{display:block}

.card{position:relative;min-width:0;border-radius:12px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line),var(--shadow)}
.card,.services{scroll-margin-top:96px}
.card:target,.services:target .card{animation:flash 1.6s ease-out}
@keyframes flash{0%,40%{box-shadow:inset 0 0 0 1px var(--accent)}}
h2{position:absolute;left:14px;top:12px;display:flex;gap:calc(3*var(--p))}
.bar{display:flex;flex-wrap:wrap;justify-content:space-between;gap:calc(2*var(--p)) 14px;padding:12px 14px 0}
.bar h2{position:static}
#network{--c:var(--s0)}#diskio{--c:var(--s2)}#system{--c:var(--system)}
.meta{display:flex;gap:calc(8*var(--p));color:var(--muted);white-space:nowrap}
.meta span:empty{display:none}
.a{color:var(--a)}.b{color:var(--b)}
#network{--a:var(--s0);--b:var(--s1)}#diskio{--a:var(--s2);--b:var(--s3)}
/* Ein Bildpunkt je Gerätepixel: Bei krummer Skalierung (125 %) nicht weichzeichnen. */
.plot{position:absolute;left:0;top:0;width:100%;height:100%;border-radius:12px;touch-action:pan-y;image-rendering:pixelated}

.gauge{padding:90px 14px 10px}
.gauge .value{position:absolute;left:14px;top:42px}
.gauge .more{margin-top:var(--p);color:var(--muted)}

.fslist{height:100%;padding:calc(20px + 11*var(--p)) 14px 0;display:grid;column-gap:8px;grid-template-columns:repeat(auto-fit,minmax(94px,1fr));grid-auto-rows:auto minmax(110px,1fr) auto}
/* Zahl, Zylinder und Beschriftung stehen über alle Spalten auf gleicher Höhe. */
.fs{min-width:0;display:grid;grid-row:span 3;grid-template-rows:subgrid;justify-items:center;text-align:center}
.fs .tank{position:relative;justify-self:stretch}
.fs .label{max-width:100%;margin-bottom:12px;overflow-wrap:anywhere}
.fs .size{margin-top:var(--p);color:var(--muted)}
.fslist>p{padding:4px 0}
dl{height:100%;padding:calc(20px + 11*var(--p)) 14px 8px;display:grid;gap:0 14px;grid-auto-rows:1fr}
dl>div{min-width:0}
dt{color:var(--muted)}
dd{margin-top:3px}

.svc{display:flex;flex-direction:column;color:inherit;text-decoration:none}
.svc:hover{box-shadow:inset 0 0 0 1px var(--c),var(--shadow)}
.svc h2{max-width:100%}
.svc h2 span{min-width:0;overflow-wrap:anywhere}
.svc .state{margin-left:auto;display:flex;align-items:center;gap:6px;color:var(--muted)}
.svc .led{width:6px;height:6px;background:var(--muted)}
.svc .led.wait{background:none;box-shadow:inset 0 0 0 1px var(--muted)}
.svc .led.off{width:8px;height:8px;background:var(--g5)}
.svc .led.off+span{color:var(--text)}
.svc .foot{align-self:flex-start;margin-top:auto;padding:46px 14px 8px;color:var(--muted);white-space:nowrap}
.hint{padding:14px;line-height:1.3;color:var(--muted)}
.hint code{font:inherit;color:var(--text)}

/* KI-Usage: --n ist die Zahl der Anbieter mit Zeitfenstern, --pad der Rand in den Karten. */
.usage{--pad:16px;flex:1 0 auto;max-height:1040px;grid-template-columns:repeat(var(--n),minmax(0,1fr));grid-template-rows:1fr auto}
.prov{display:flex;flex-direction:column}
.prov>*{padding:0 var(--pad)}
.wide{grid-column:1/-1}
.phead{display:flex;flex-wrap:wrap;align-items:center;gap:0 12px;min-height:57px;padding:8px var(--pad);border-bottom:1px solid var(--line)}
.phead svg{flex:none;width:40px;height:40px}
.prov h2{position:static;font-size:calc(10*var(--big))}
.phead p{margin-left:auto}
.phead p,.note,.lamp{display:flex;align-items:center;gap:6px;color:var(--muted)}
.lamp{color:var(--text)}
.lamp .led,.phead .led{background:var(--c)}
.note{align-items:flex-start;padding-top:16px}
.note .led{margin-top:calc(5.5*var(--p) - 4px);background:var(--muted)}
.note .led.wait{background:none}
.wins{flex:1;display:grid;grid-auto-rows:1fr;column-gap:32px}
.win{position:relative;min-width:0;display:grid;grid-template-rows:auto 1fr auto;gap:12px;padding:16px 0}
.win+.win::before,.sum+.sum::before{content:"";position:absolute;inset:0 0 auto;height:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) -2px 0/6px 3px}
.wide .wins{grid-auto-flow:column;grid-auto-columns:minmax(0,1fr)}
.wide .win+.win::before,.sum+.sum::before{inset:16px auto 16px -17px;width:3px;height:auto;background-position:0 -2px;background-size:3px 6px}
.cap,.renew{display:flex;flex-wrap:wrap;gap:calc(2*var(--p)) 8px}
.cap .lamp{margin-left:auto}
h3{font-size:inherit;font-weight:400;color:var(--accent)}
.mid{display:flex;align-items:center;justify-content:space-between;color:var(--muted)}
.mid .big{margin:8px 0;color:var(--text)}
.mid canvas{flex:none;width:min(50%,100% - 148px,290px);aspect-ratio:3/2;image-rendering:pixelated}
.solo .mid{flex-direction:column-reverse;align-items:stretch;justify-content:space-evenly}
.solo .mid canvas{align-self:center;width:min(84%,340px)}
.reset{display:flex;align-items:center;gap:calc(3*var(--p));white-space:nowrap}
.reset .ic{color:var(--muted)}
.when{margin-left:auto;color:var(--muted);white-space:nowrap}
.sums{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));column-gap:32px;border-bottom:1px solid var(--line)}
.sum{position:relative;min-width:0;padding:16px 0}
.sum div{display:flex;align-items:flex-end;gap:8px;margin-top:8px}
.sum .unit{margin-bottom:calc(-2*var(--p));color:var(--muted)}
.sum h3 span{display:none}
.usage .renew{column-gap:32px;padding:14px var(--pad)}
.renew .when{margin-left:0}

#cursor{position:absolute;z-index:1;width:3px;margin-left:-1.5px;pointer-events:none;background:radial-gradient(circle,var(--text) 1px,transparent 1.4px) 0 0/3px 6px}
#tip{position:fixed;z-index:4;left:0;top:0;padding:8px 10px;border-radius:8px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line),0 4px 16px rgba(0,0,0,.25);pointer-events:none;max-width:calc(100vw - 16px);overflow-wrap:anywhere}
#tip p{display:flex;align-items:center;gap:6px;margin-top:4px}
#tip p:first-child{margin:0}
#tip p:first-child,#tip span{color:var(--muted)}
#tip i{width:7px;height:7px;border-radius:50%}

@media (min-width:1100px){
.none dl{grid-template-columns:1fr 1fr}
}
@media (max-width:1099px){
body{padding-left:56px}
header{margin-left:-56px}
nav{width:56px}
main{min-height:0;padding:0 12px 12px}
.gauges{grid-template-columns:repeat(2,minmax(0,1fr))}
.charts{flex:none;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:330px 184px}
#history{grid-row:auto;grid-column:1/-1}
.bottom,.bottom.many,.bottom.none{flex:none;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:minmax(312px,auto)}
.bottom .services{grid-column:1/-1;grid-template-columns:repeat(2,minmax(0,1fr))}
.none #storage{grid-row:auto}
.usage{--pad:14px;flex:none;max-height:none;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:none}
.wins,.sums{column-gap:28px}
.wide .win+.win::before,.sum+.sum::before{left:-15px}
.win{padding:14px 0}
.note{padding-top:14px}
.sum .unit{display:none}
.sum h3 span{display:inline}
}
@media (max-width:799px){
.scale i{width:144.66px}
}
@media (max-width:699px){
body{padding-left:0}
header{position:relative;align-items:flex-start;gap:12px;height:94px;padding-left:48px;margin-left:0}
.logo{left:12px;top:14px;width:28px;height:28px}
.brand{margin-top:18px}
.conn{position:absolute;right:18px;top:21px}
.theme{top:54px;left:0;right:0;width:max-content;margin:auto}
nav{display:none}
.tabs{display:grid;grid-template-columns:1fr 1fr;height:42px;margin:4px 12px;padding:3px;border-radius:12px;background:var(--panel)}
.tabs a{display:flex;align-items:center;justify-content:center;gap:calc(3*var(--p));border-radius:9px;color:var(--muted);text-decoration:none}
.tabs a[aria-current]{background:var(--nav);color:var(--accent)}
.tabs:not([hidden])~main h1{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}
main{gap:10px}
.head{min-height:40px;gap:16px;margin-bottom:-10px}
.scale{display:none}
.row{gap:10px}
.gauges{grid-auto-rows:minmax(128px,auto)}
.charts{grid-template-columns:minmax(0,1fr);grid-template-rows:290px 184px 184px}
.bottom,.bottom.many,.bottom.none{grid-template-columns:minmax(0,1fr);grid-template-rows:auto}
.bottom .services{grid-template-columns:minmax(0,1fr);grid-auto-rows:minmax(78px,auto)}
.gauge{padding-top:86px}
.gauge .value{top:39px}
.fslist{grid-auto-rows:auto 140px auto}
dl{grid-template-columns:1fr 1fr;row-gap:8px;padding-bottom:12px}
.svc .foot{padding:12px 14px}
.usage{grid-template-columns:minmax(0,1fr)}
.phead{min-height:53px;padding:6px var(--pad)}
.wide .wins{grid-auto-flow:row}
.wide .win+.win::before{inset:0 0 auto;width:auto;height:3px;background-position:-2px 0;background-size:6px 3px}
.fail .wins{grid-auto-flow:column;grid-auto-columns:minmax(0,1fr)}
.fail .win+.win::before{inset:14px auto 14px -15px;width:3px;height:auto;background-position:0 -2px;background-size:3px 6px}
.fail canvas{display:none}
.sums{grid-template-columns:repeat(2,minmax(0,1fr));row-gap:0;padding-bottom:14px}
.sum{padding:14px 0 0}
.sum+.sum::before{inset:14px auto 0 -15px}
.sum:nth-child(odd)::before{display:none}
.renew .when{margin-left:auto}
}
@media (max-width:359px){
.gauge{padding-left:10px;padding-right:8px}
.gauge h2,.gauge .value{left:10px}
.logo{left:8px}
header{padding-left:40px}
.conn{right:8px}
dl{grid-template-columns:1fr}
.usage{--pad:10px}
.reset .ic{display:none}
}
@media (prefers-reduced-motion:no-preference){html{scroll-behavior:smooth}}
@media (prefers-reduced-motion:reduce){.card:target,.services:target .card{animation:none}}
`

const scriptJS = `
'use strict';
(function () {
  // ---- Farben

  // Farbschema vor dem ersten Zeichnen setzen, damit nichts aufblitzt.
  var KEY = 'lildashboard-theme';
  var root = document.documentElement;
  var prefersDark = matchMedia('(prefers-color-scheme: dark)');
  var choice = 'system';
  var C = {}, RAMP = [];
  function readChoice() {
    var v = null;
    try { v = localStorage.getItem(KEY); } catch (e) { return; }
    choice = v === 'light' || v === 'dark' ? v : 'system';
  }
  function applyTheme() {
    root.dataset.theme = choice === 'system' ? (prefersDark.matches ? 'dark' : 'light') : choice;
    document.querySelectorAll('.theme button').forEach(function (b) {
      b.setAttribute('aria-pressed', String(b.dataset.choice === choice));
    });
    var icon = document.getElementById('favicon');
    icon.href = icon.dataset[root.dataset.theme];
    readColors();
    draw();
  }
  function readColors() {
    var css = getComputedStyle(root);
    ['panel', 'text', 'muted', 'free', 's0', 's1', 's2', 's3', 'g0', 'g1', 'g2', 'g3', 'g4', 'g5'].forEach(function (n) {
      C[n] = css.getPropertyValue('--' + n).trim();
    });
    var stops = [0, 15, 35, 55, 75, 95, 100];
    var rgb = [C.g0, C.g1, C.g2, C.g3, C.g4, C.g5, C.g5].map(function (hex) {
      return [1, 3, 5].map(function (i) { return parseInt(hex.slice(i, i + 2), 16); });
    });
    for (var v = 0, k = 0; v <= 100; v++) {
      while (v > stops[k + 1]) k++;
      var t = (v - stops[k]) / (stops[k + 1] - stops[k]);
      RAMP[v] = 'rgb(' + rgb[k].map(function (c, i) { return Math.round(c + t * (rgb[k + 1][i] - c)); }).join(',') + ')';
    }
  }
  // Stufenlose Auslastungsfarbe für einen Anteil von 0 bis 1.
  function heat(share) { return RAMP[Math.round(clamp(share) * 100)]; }
  function clamp(v) { return v < 0 ? 0 : v > 1 ? 1 : v; }

  // ---- Hilfen

  var SVG = 'http://www.w3.org/2000/svg';
  var data = null;
  function $(id) { return document.getElementById(id); }
  function has(v) { return typeof v === 'number'; }
  function setText(node, s) { if (node.textContent !== s) node.textContent = s; }
  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text !== undefined) n.textContent = text;
    return n;
  }
  function dec(v, digits) {
    return v.toLocaleString('de-DE', { maximumFractionDigits: digits, useGrouping: false });
  }
  function small(v) { return dec(v, v < 10 ? 1 : 0); }
  // Geschützte Leerzeichen halten Zahl und Einheit beim Umbruch zusammen.
  function joined(s) { return s.replace(/ /g, '\u00a0'); }
  function percent(v, gap) { return has(v) ? Math.round(v) + (gap || '') + '%' : '—'; }

  var UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  function bytes(v) {
    var i = 0;
    while (v >= 1024 && i < UNITS.length - 1) { v /= 1024; i++; }
    return [dec(v, i > 3 ? 2 : v < 100 ? 1 : 0), UNITS[i]];
  }
  function usage(used, total) {
    var u = bytes(used), t = bytes(total);
    return joined(u[0] + (u[1] === t[1] ? '' : ' ' + u[1]) + ' /') + ' ' + joined(t.join(' '));
  }
  // Skala als Zweierpotenz ab 4 KiB/s, damit alle Achsenwerte ganzzahlig sind.
  function rateScale(peak) {
    var max = 4096;
    while (max < peak) max *= 2;
    var i = max >= 4 * Math.pow(1024, 3) ? 3 : max >= 4 * 1024 * 1024 ? 2 : 1;
    return { max: max, unit: UNITS[i] + '/s', tick: function (share) { return dec(share * max / Math.pow(1024, i), 0); } };
  }
  // Zwei aktuelle Raten in gemeinsamer Einheit, unabhängig von der Skala.
  function ratePair(a, b) {
    var top = Math.max(a, b), i = top >= Math.pow(1024, 3) ? 3 : top >= 1024 * 1024 ? 2 : 1, div = Math.pow(1024, i);
    return [small(a / div), small(b / div), UNITS[i] + '/s'];
  }
  function rate(v) { var p = ratePair(v, 0); return p[0] + ' ' + p[2]; }
  function peak(cols) {
    return cols.reduce(function (m, v) { return v !== null && v > m ? v : m; }, 0);
  }
  function clock(ms, seconds) {
    var o = { hour: '2-digit', minute: '2-digit' };
    if (seconds) o.second = '2-digit';
    return new Date(ms).toLocaleTimeString('de-DE', o);
  }
  function mode() {
    return matchMedia('(max-width:699px)').matches ? 'm' : matchMedia('(max-width:1099px)').matches ? 't' : 'd';
  }

  // ---- Punktschrift

  // Fließtext nutzt die Schrift LilDots mit einer Punktreihe je Strich. Ihr
  // Punktabstand P muss auf ganzen Gerätepixeln liegen und braucht mindestens
  // zwei davon, sonst verschwimmen die Punkte. Höchstens so groß rechnet das Layout.
  var P = 0;
  function pitch() {
    var d = devicePixelRatio || 1, phone = mode() === 'm';
    function fit(px) { return d < 1 ? px : Math.max(2, Math.floor(px * d + 0.01)) / d; }
    var p = fit(phone ? 1.7 : 2), big = fit(phone ? 2 : 3) + 'px';
    if (p !== P) root.style.setProperty('--p', p + 'px');
    if (big !== root.style.getPropertyValue('--big')) root.style.setProperty('--big', big);
    P = p;
  }

  // Titel und große Zahlen: zwei Punktreihen je Strich, gezeichnet als SVG.
  // 5x7-Raster (schmale Zeichen weniger Spalten), jede Zelle wird 2x2 Punkte.
  var GLYPHS = {
    '0': '01110 10001 10001 10001 10001 10001 01110', '1': '00100 01100 00100 00100 00100 00100 01110',
    '2': '01110 10001 00001 00010 00100 01000 11111', '3': '11110 00001 00001 01110 00001 00001 11110',
    '4': '00010 00110 01010 10010 11111 00010 00010', '5': '11111 10000 11110 00001 00001 10001 01110',
    '6': '00110 01000 10000 11110 10001 10001 01110', '7': '11111 00001 00010 00100 01000 01000 01000',
    '8': '01110 10001 10001 01110 10001 10001 01110', '9': '01110 10001 10001 01111 00001 00010 01100',
    '%': '11000 11001 00010 00100 01000 10011 00011', '°': '111 101 111 000 000 000 000',
    'B': '11110 10001 10001 11110 10001 10001 11110', 'C': '01110 10001 10000 10000 10000 10001 01110',
    'D': '11110 10001 10001 10001 10001 10001 11110', 'L': '10000 10000 10000 10000 10000 10000 11111',
    'a': '00000 00000 01110 00001 01111 10001 01111', 'd': '00001 00001 01101 10011 10001 10001 01111',
    'h': '10000 10000 10110 11001 10001 10001 10001', 'i': '010 000 110 010 010 010 111',
    'l': '110 010 010 010 010 010 111', 'o': '00000 00000 01110 10001 10001 10001 01110',
    'r': '00000 00000 10110 11001 10000 10000 10000', 's': '00000 00000 01111 10000 01110 00001 11110',
    '.': '0 0 0 0 0 0 1', ',': '00 00 00 00 00 01 10', ':': '0 0 1 0 0 1 0',
    '—': '00000 00000 00000 11111 00000 00000 00000', '-': '000 000 000 111 000 000 000',
    '/': '001 001 010 010 010 100 100', '<': '000 001 010 100 010 001 000',
    ' ': ''
  };
  // Zeigt s in node als Punktmatrix, der Text bleibt für Screenreader erhalten.
  // p ist der gewünschte Punktabstand in CSS-Pixeln, max die verfügbare Breite.
  // Punkte liegen auf ganzen Gerätepixeln; neu gezeichnet wird nur bei Änderung.
  // Reicht der Platz nur für winzige Punkte, erscheint s in der einreihigen Schrift.
  // Der Titel darf feiner werden als die Zahlen (least = kleinster Punktabstand).
  var ruler = document.createElement('canvas').getContext('2d');
  function matrix(s) {
    return Array.from(s, function (c) { var g = c in GLYPHS ? GLYPHS[c] : GLYPHS['—']; return g ? g.split(' ') : []; });
  }
  function columnsOf(glyphs) {
    return glyphs.reduce(function (n, g) { return n + (g.length ? g[0].length : 0) + 1; }, -1);
  }
  function dots(node, s, p, max, least) {
    var glyphs = matrix(s), cols = columnsOf(glyphs);
    var dpr = devicePixelRatio || 1;
    var k = Math.min(Math.max(2, Math.round(p * dpr)), Math.floor(max * dpr / (2 * cols)));
    if (k < Math.max(2, (least || 1.3) * dpr)) k = 0;
    var key = [s, k, dpr].join('|');
    if (node.dotKey === key) return;
    node.dotKey = key;
    if (!k) {
      ruler.font = '100px LilDots';
      k = Math.min(2 * p * dpr, 10 * max * dpr / ruler.measureText(s).width);
      node.style.fontSize = 10 * Math.max(P, Math.floor(k) / dpr) + 'px';
      node.textContent = s;
      return;
    }
    node.style.fontSize = '';
    var size = k - Math.max(1, Math.round(k * 0.18)), x = 0, path = '';
    glyphs.forEach(function (g) {
      g.forEach(function (row, r) {
        for (var c = 0; c < row.length; c++) {
          if (row[c] !== '1') continue;
          for (var i = 0; i < 4; i++) {
            path += 'M' + (2 * (x + c) + i % 2) * k + ' ' + (2 * r + (i >> 1)) * k + 'h' + size + 'v' + size + 'h-' + size + 'z';
          }
        }
      });
      x += (g.length ? g[0].length : 0) + 1;
    });
    var w = 2 * cols * k - (k - size), h = 14 * k - (k - size);
    var svg = document.createElementNS(SVG, 'svg'), shape = document.createElementNS(SVG, 'path');
    svg.setAttribute('class', 'dots');
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('width', w / dpr);
    svg.setAttribute('height', h / dpr);
    svg.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
    shape.setAttribute('d', path);
    svg.appendChild(shape);
    node.replaceChildren(el('span', 'sr', s), svg);
  }
  function title() {
    var brand = document.querySelector('.brand'), conn = $('conn'), phone = mode() === 'm';
    // Rechts daneben liegen der Verbindungsstatus und ab Tablet das Farbschema.
    var max = (phone ? conn.offsetLeft - 6 : document.querySelector('.theme').offsetLeft - conn.offsetWidth - 40) - brand.offsetLeft;
    dots(brand, 'LilDashBoard', phone ? 1.5 : 3, max, 1);
  }

  // ---- Zeichenfläche

  // Pen sammelt Punkte gleicher Farbe und füllt sie gemeinsam. flush() beendet
  // eine Tiefenschicht: Was danach kommt, liegt davor.
  function Pen(ctx, dpr) { this.ctx = ctx; this.dpr = dpr; this.sets = new Map(); }
  Pen.prototype.dot = function (x, y, r, color, alpha) {
    var a = alpha === undefined ? 20 : Math.round(alpha * 20), key = color + a, set = this.sets.get(key);
    if (a < 1) return;
    if (!set) this.sets.set(key, set = { color: color, alpha: a / 20, xyr: [] });
    set.xyr.push(x, y, r);
  };
  Pen.prototype.flush = function () {
    var ctx = this.ctx;
    this.sets.forEach(function (set) {
      var p = set.xyr, i, r;
      ctx.globalAlpha = set.alpha;
      ctx.fillStyle = set.color;
      ctx.beginPath();
      for (i = 0; i < p.length; i += 3) {
        r = p[i + 2];
        if (r < 0.8) { r *= 0.89; ctx.rect(p[i] - r, p[i + 1] - r, 2 * r, 2 * r); continue; }
        ctx.moveTo(p[i] + r, p[i + 1]);
        ctx.arc(p[i], p[i + 1], r, 0, 6.2832);
      }
      ctx.fill();
    });
    ctx.globalAlpha = 1;
    this.sets.clear();
  };
  Pen.prototype.width = function (s) {
    this.ctx.font = 10 * P + 'px LilDots, system-ui, sans-serif';
    return this.ctx.measureText(s).width - P; // ohne die Leerspalte am Ende
  };
  // Schreibt s senkrecht mittig auf y, ausgerichtet auf ganze Gerätepixel.
  // halo stellt die Zeichen frei, wenn darunter schon Punkte liegen können.
  Pen.prototype.text = function (x, y, s, align, color, halo) {
    var ctx = this.ctx, w = this.width(s), dpr = this.dpr;
    x = Math.round((x - (align === 'right' ? w : align === 'center' ? w / 2 : 0)) * dpr) / dpr;
    y = Math.round((y + 3.5 * P) * dpr) / dpr;
    if (halo) {
      ctx.strokeStyle = C.panel;
      ctx.lineWidth = 3 * P;
      ctx.lineJoin = 'round';
      ctx.strokeText(s, x, y);
    }
    ctx.fillStyle = color || C.muted;
    ctx.fillText(s, x, y);
  };
  // Werte wie "CPU 24 %" in einer umrandeten Kapsel, rechts am Punkt x ausgerichtet.
  Pen.prototype.pill = function (x, y, s, color, r) {
    var ctx = this.ctx, left = x - this.width(s) - 20;
    ctx.beginPath();
    ctx.arc(left + r, y, r, Math.PI / 2, Math.PI * 1.5);
    ctx.arc(x - r, y, r, -Math.PI / 2, Math.PI / 2);
    ctx.closePath();
    ctx.fillStyle = C.panel;
    ctx.fill();
    ctx.strokeStyle = color;
    ctx.lineWidth = 2;
    ctx.stroke();
    this.text(left + 10, y, s, 'left', C.text);
  };

  var watcher = new IntersectionObserver(function (list) {
    var fresh = false;
    list.forEach(function (e) { e.target.away = !e.isIntersecting; fresh = fresh || e.isIntersecting; });
    if (fresh) queueDraw();
  }, { rootMargin: '120px' });

  // Zeichnet nur, wenn sich etwas Sichtbares geändert hat. Flächen außerhalb
  // des Bildschirms behalten ihr letztes Bild, bis sie wieder in Sicht kommen.
  function paint(cv, state, fn) {
    var box = cv.getBoundingClientRect(), w = box.width, h = box.height;
    var dpr = Math.min(4, devicePixelRatio || 1);
    var key = [w, h, dpr, root.dataset.theme, state].join('|'), look = root.dataset.theme + w;
    if (!w || !h || cv.key === key || (cv.away && cv.look === look)) return;
    cv.key = key;
    cv.look = look;
    // So rundet auch der Browser die Fläche, sonst würde er das Bild nachskalieren.
    var x = box.left + scrollX, y = box.top + scrollY;
    var pw = Math.round((x + w) * dpr) - Math.round(x * dpr), ph = Math.round((y + h) * dpr) - Math.round(y * dpr);
    if (cv.width !== pw || cv.height !== ph) { cv.width = pw; cv.height = ph; }
    var ctx = cv.getContext('2d');
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    var pen = new Pen(ctx, dpr);
    fn(pen, w, h);
    pen.flush();
    if (hover && hover.cv === cv) drawHover();
  }

  // ---- Kennzahlen mit 3D-Ring

  function gauge(id, share, value, sub, more) {
    var card = $(id), color = has(share) ? heat(share) : C.free;
    card.style.setProperty('--c', color);
    var place = ringPlace(card.clientWidth), node = card.querySelector('.value');
    var p = mode() !== 'm' ? 3 : innerWidth < 360 ? 1.5 : 2;
    dots(node, value, p, place.cx - 49 * place.s - node.offsetLeft - 1);
    setText(card.querySelector('.sub'), sub);
    setText(card.querySelector('.more'), more);
    var n = 34, on = lit(share, n);
    paint(card.querySelector('.plot'), [on, color].join(), function (pen, w) {
      var at = ringPlace(w);
      ring(pen, at.cx, w < 260 ? 54 : 55.5, at.s, n, on, color, 1);
    });
  }
  // Zahl der farbigen von n Punkten: mindestens einer, voll erst bei 100 %.
  function lit(share, n) {
    if (!has(share) || share <= 0) return 0;
    return share >= 1 ? n : Math.max(1, Math.min(n - 1, Math.round(share * n)));
  }
  function ringPlace(w) {
    var s = w < 260 ? 0.74 * Math.min(1, w / 176) : Math.min(1, w / 300);
    return { s: s, cx: w - (w < 260 ? 46 : 68) * Math.min(1, s / (w < 260 ? 0.74 : 1)) };
  }
  // Der Ring beginnt links und läuft vorn herum. Vordere Punkte sind groß,
  // hintere klein; zwei blassere Lagen darunter geben ihm Höhe. Der feine Innenring
  // beginnt bei side = 1 rechts, bei -1 links.
  function ring(pen, cx, cy, s, n, on, color, side) {
    var i, a, d, layer, f = Math.max(1, s);
    for (i = 0; i < 80; i++) {
      a = i * Math.PI / 40;
      pen.dot(cx + 57 * s * Math.cos(a), cy + (3.5 + 36 * Math.sin(a)) * s, 0.6 * f, C.free);
    }
    for (i = 0; i < n; i++) {
      a = 2 * Math.PI * i / n;
      pen.dot(cx + side * 28.6 * s * Math.cos(a), cy + (5.5 + 16.7 * Math.sin(a)) * s, (i < on ? 0.95 : 0.8) * f, i < on ? color : C.free, i < on ? 0.8 : 1);
    }
    pen.flush();
    for (layer = 2; layer >= 0; layer--) {
      for (i = 0; i < n; i++) {
        a = 2 * Math.PI * i / n;
        d = (1 + Math.sin(a)) / 2;
        pen.dot(cx - 46 * s * Math.cos(a), cy + (27.5 * Math.sin(a) + layer * 5.6) * s,
          (i < on ? 1 + 3.2 * d : 0.8 + 2.1 * d) * s,
          i < on ? color : C.free, [1, 0.6, 0.35][layer] * Math.min(1, 0.55 + d));
      }
      pen.flush();
    }
  }

  // ---- Verläufe

  // Unterkante der Kopfzeile, die auf schmalen Karten zweizeilig wird.
  function headOf(card) { return card.querySelector('.bar').offsetHeight; }

  // Verteilt die Zeitabschnitte des Servers auf n Punktspalten. Die Spalten
  // liegen auf festen Zeitgrenzen, dadurch flimmert beim Weiterlaufen nichts.
  function columns(h, vals, n) {
    var width = h.window / n, last = Math.floor(h.now / width);
    var sum = new Array(n).fill(0), count = new Array(n).fill(0);
    vals.forEach(function (v, i) {
      if (v === null) return;
      var k = Math.min(n - 1, n - 1 - last + Math.floor((h.start + (i + 0.5) * h.step) / width));
      if (k >= 0) { sum[k] += v; count[k]++; }
    });
    return sum.map(function (s, k) {
      if (count[k]) return s / count[k];
      var i = Math.floor((columnTime(h, n, k) - h.start) / h.step), v = vals[Math.min(i, vals.length - 1)];
      return has(v) ? v : null;
    });
  }
  function columnTime(h, n, k) {
    var width = h.window / n;
    return (Math.floor(h.now / width) - (n - 1 - k) + 0.5) * width;
  }
  function timeAxis(pen, h, x0, x1, y, ticks) {
    for (var i = 0; i < ticks; i++) {
      var share = i / (ticks - 1);
      pen.text(x0 + share * (x1 - x0), y, clock(h.now - h.window * (1 - share)), i === 0 ? 'left' : i === ticks - 1 ? 'right' : 'center');
    }
  }
  function timeOf(h, n) {
    return function (k) { return clock(columnTime(h, n, k), h.window <= 480000); };
  }

  // Ein Punktgelände: Säulen, die vom Boden zum Kamm wachsen, darauf der Kamm.
  // Beide folgen in der Farbe der Höhe, also der Auslastung.
  function terrain(pen, cols, g) {
    var i, y, t, a, b, n, j, v, top, count = 0;
    cols.forEach(function (v, k) {
      if (v === null) return;
      top = g.base - clamp(v / 100) * g.tall;
      for (y = g.base; y > top + g.crest; y -= g.row) {
        t = (g.base - y) / (g.base - top);
        pen.dot(g.x + k * g.pitch, y, g.min + (g.max - g.min) * t, heat((g.base - y) / g.tall), 0.4 + 0.45 * t);
      }
    });
    pen.flush();
    for (i = 0; i < cols.length; i++) {
      if (cols[i] === null) continue;
      a = cols[i];
      b = i + 1 < cols.length && cols[i + 1] !== null ? cols[i + 1] : null;
      n = b === null ? 1 : Math.max(2, Math.ceil(Math.hypot(g.pitch, (b - a) / 100 * g.tall) / (g.crest * 1.7)));
      for (j = 0; j < n; j++) {
        v = clamp((b === null ? a : a + (b - a) * j / n) / 100);
        y = g.base - v * g.tall;
        if (count++ % 5 === 0) g.glow.push([g.x + (i + j / n) * g.pitch, y, v]);
        pen.dot(g.x + (i + j / n) * g.pitch, y, g.crest, heat(v));
      }
    }
  }
  function halo(pen, glow, r) {
    glow.forEach(function (p) { pen.dot(p[0], p[1], r, heat(p[2]), 0.1); });
    pen.flush();
  }

  function drawHistory(d) {
    var h = d.history, card = $('history'), cv = card.querySelector('.plot'), m = mode();
    var minutes = Math.round(h.window / 60000), hour = minutes === 60;
    setText(card.querySelector('h2 span'), 'CPU & RAM · ' +
      (m === 'm' ? (hour ? '1 h' : minutes + ' min') : hour ? 'letzte Stunde' : 'letzte ' + minutes + ' Minuten'));
    card.style.setProperty('--c', has(d.cpu.pct) ? heat(d.cpu.pct / 100) : C.free);
    var ramNow = d.mem.total && has(d.mem.used) ? 100 * d.mem.used / d.mem.total : null;
    cv.setAttribute('aria-label', 'Verlauf von CPU und RAM, aktuell CPU ' + percent(d.cpu.pct, ' ') + ', RAM ' + percent(ramNow, ' '));

    var head = headOf(card);
    paint(cv, [h.now, head], function (pen, w, ht) {
      var phone = m === 'm', k = ht / 352, i, j, x, y;
      var f = phone ? { x: pen.width('100%') + 24, end: 25, base: ht - 47, top: ht * 0.404, shift: 21, rbase: ht * 0.6, rtop: ht * 0.25 }
        : { x: 79, end: 55, base: ht - 59, top: ht * 0.38, shift: 56, rbase: ht * 0.584, rtop: ht * 0.198 };
      var n = Math.round((w - f.x - f.end) / (phone ? 7 : 9.5)) + 1;
      var cpu = columns(h, h.cpu, n), ram = columns(h, h.ram, n);
      var front = { x: f.x, pitch: (w - f.x - f.end) / (n - 1), base: f.base, tall: f.base - f.top, row: phone ? 6.5 : 8, min: 0.6, max: phone ? 2.1 : 2.6, crest: phone ? 2.8 : 3.2, glow: [] };
      var back = { x: f.x + f.shift, pitch: (w - f.x - f.end - 2 * f.shift) / (n - 1), base: f.rbase, tall: f.rbase - f.rtop, row: phone ? 4.2 : 4.9, min: 0.4, max: 1.35, crest: phone ? 1.6 : 1.8, glow: [] };
      var bx1 = back.x + (n - 1) * back.pitch;

      // Ganz hinten ein feines Punktgewebe ohne Messwert, nur für die Tiefe.
      for (i = 0; i < 6; i++) {
        for (x = back.x + 20; x <= bx1 - 24; x += 8.2) {
          y = (52 + i * 11 + 13 * Math.sin((x - back.x) / (w * 0.08) + i * 0.6)) * (phone ? 0.9 : k);
          pen.dot(x, y + (phone ? head - 26 : 0), 0.55, C.free, 0.95);
        }
      }
      pen.flush();

      terrain(pen, ram, back);
      pen.flush();
      halo(pen, back.glow, 3.6);

      // Boden in Fluchtperspektive, vorn große und hinten kleine Punkte.
      var rows = 13, gap = (phone ? 7.7 : 11.2 * k), count = Math.round((w - f.x - f.end + 26) / (phone ? 7.5 : 17));
      for (i = rows - 1; i >= 0; i--) {
        var inset = i * f.shift / 8, left = f.x - 13 + inset, right = w - f.end + 13 - inset;
        for (j = 0; j <= count; j++) {
          pen.dot(left + (right - left) * j / count, f.base + (phone ? 15 : 20.7) - i * gap, (phone ? 2.1 : 2.4) - i * 0.14, C.free, 1 - i * 0.055);
        }
      }
      pen.flush();

      terrain(pen, cpu, front);
      pen.flush();
      halo(pen, front.glow, 6.4);

      // Vorderste Schicht: große durchscheinende Punkte, die der CPU leicht folgen.
      for (x = front.x, i = 0; x <= w - f.end + 1; x += 11, i++) {
        var v = cpu[Math.min(n - 1, Math.round((x - front.x) / front.pitch))];
        if (v === null) continue;
        v = clamp(v / 100);
        if (i % 2) pen.dot(x, f.base + 12 - 20 * v * k, phone ? 4.6 : 5, heat(v * 0.4), 0.22);
        else pen.dot(x, f.base + 9 - 55 * v * k, phone ? 3 : 3.5, heat(v * 0.6), 0.4);
      }
      pen.flush();

      // Achsen: die Punkte zeigen zugleich die Farbskala.
      for (i = 0; i <= 16; i++) {
        pen.dot(front.x - 9, front.base - front.tall * i / 16, phone ? 1 : 1.3, heat(i / 16));
        pen.dot(back.x - 7.5, back.base - back.tall * i / 16, 0.75, heat(i / 16), 0.85);
      }
      [0, 0.5, 1].forEach(function (s) {
        pen.text(front.x - 15, front.base - front.tall * s, s * 100 + '%', 'right');
        if (!phone) pen.text(back.x - 14, back.base - back.tall * s, s * 100 + '%', 'right', C.muted, true);
      });
      timeAxis(pen, h, f.x - 13, w - f.end + 13, ht - (phone ? 13 : 19), phone ? 3 : 5);

      if (!phone) {
        var ends = [], r = 5.5 * P + 2;
        [[ram, back, 'RAM ', ramNow, 30, 2.8], [cpu, front, 'CPU ', d.cpu.pct, 52, 5]].forEach(function (p) {
          if (p[0][n - 1] === null || !has(p[3])) return;
          var x = p[1].x + (n - 1) * p[1].pitch, y = p[1].base - clamp(p[0][n - 1] / 100) * p[1].tall, up = Math.max(head + r + 2, y - p[4]);
          // Liegen beide Kapseln auf einer Höhe, rückt die der CPU nach unten.
          if (ends.length && Math.abs(up - ends[0]) < 2 * r + 3) up = ends[0] + 2 * r + 4;
          ends.push(up);
          for (var q = Math.min(y, up); q < Math.max(y, up); q += 4) pen.dot(x, q, 0.9, heat(p[3] / 100));
          pen.dot(x, y, p[5] + 0.4, heat(p[0][n - 1] / 100));
          pen.dot(x, up, 10, heat(p[3] / 100), 0.35);
          pen.flush();
          pen.dot(x, up, 6, heat(p[3] / 100));
          pen.flush();
          pen.pill(x - 14, up, p[2] + percent(p[3], ' '), heat(p[3] / 100), r);
        });
      }
      cv.plot = {
        x0: front.x, pitch: front.pitch, n: n, top: front.base - front.tall, base: front.base + 12, time: timeOf(h, n),
        rows: function (k) {
          return cpu[k] === null && ram[k] === null ? null : [['CPU', cpu[k]], ['RAM', ram[k]]].map(function (r) {
            return [r[1] === null ? C.free : heat(r[1] / 100), r[1] === null ? '—' : dec(r[1], 1) + ' %', r[0]];
          });
        }
      };
    });
  }

  // Zwei verwobene Wellen. Jede besteht aus Punktlagen: hinten fein und nach
  // oben versetzt, vorn groß auf dem Messwert. An Kreuzungen wechselt, wer vorn liegt.
  var ECHO = [[-11, -26, 0.65, 6, 0.6], [-7, -16, 0.9, 5, 0.6], [-3, -8, 1.4, 2, 0.75]];
  function weave(id, h, va, vb, names, known) {
    var cv = $(id).querySelector('.plot'), head = headOf($(id));
    paint(cv, [h.now, head], function (pen, w, ht) {
      // Links ist Platz für die Einheit, sie steht über dem obersten Achsenwert.
      var x0 = pen.width('MiB/s') + 24, unit = head + 3.5 * P + 8;
      var x1 = w - 22, base = ht - 33, top = unit + 10 * P, tall = base - top, half = 3.25, row = 5.1;
      var n = Math.floor((x1 - x0) / (2 * half)) + 1, pitch = (x1 - x0) / (n - 1);
      var a = columns(h, va, n), b = columns(h, vb, n), scale = rateScale(Math.max(peak(a), peak(b)));
      var ca = id === 'network' ? C.s0 : C.s2, cb = id === 'network' ? C.s1 : C.s3;
      half = pitch / 2;
      [0, 0.5, 1].forEach(function (s) {
        for (var x = x0; x <= x1; x += 8) pen.dot(x, base - s * tall, 0.6, C.free, 0.6);
        if (known) pen.text(x0 - 10, base - s * tall, scale.tick(s), 'right');
      });
      if (known) pen.text(x0 - 10, unit, scale.unit, 'right');
      pen.flush();

      function level(cols, c) { // Höhe an halben Spalten, linear zwischen Nachbarn
        var i = c >> 1, v = cols[i];
        if (v === undefined || v === null) return null;
        if (c % 2) { if (!has(cols[i + 1])) return null; v = (v + cols[i + 1]) / 2; }
        return base - clamp(v / scale.max) * tall;
      }
      function snap(y, c, step) { // Wabenraster: ungerade Spalten liegen eine halbe Reihe höher
        var off = c % 2 ? step : 0;
        return base - off - Math.round((base - off - y) / (2 * step)) * 2 * step;
      }
      ECHO.forEach(function (e) {
        [[b, cb], [a, ca]].forEach(function (s) {
          for (var c = 0; c < 2 * n - 1; c++) {
            var y = level(s[0], c), j;
            if (y === null) continue;
            y = snap(y + e[1], c, row / 2);
            for (j = 0; j < e[3]; j++) {
              if (y + j * row > head + 2 && c * half + e[0] > -3) pen.dot(x0 + c * half + e[0], y + j * row, e[2], s[1], e[4] * (0.5 + 0.5 * (j + 1) / e[3]));
            }
          }
        });
        pen.flush();
      });

      var over = [], sign = 0, first = true;
      for (var c = 0; c < 2 * n - 1; c++) {
        var ya = level(a, c), yb = level(b, c);
        var now = ya === null || yb === null ? sign : Math.sign(yb - ya) || sign;
        if (sign && now !== sign) first = !first;
        sign = now;
        over[c] = first;
      }
      [false, true].forEach(function (front) {
        for (var c = 0; c < 2 * n - 1; c++) {
          var useA = over[c] === front, y = level(useA ? a : b, c), color = useA ? ca : cb, x = x0 + c * half;
          if (y === null) continue;
          y = snap(y, c, row);
          pen.dot(x, y, 2.9, color);
          if (y - 2 * row > head + 2) pen.dot(x, y - 2 * row, 1.9, color, 0.75);
          if (y + 2 * row < base + 3) pen.dot(x, y + 2 * row, 1.6, color, 0.65);
        }
        pen.flush();
      });
      for (c = 0; c < 2 * n - 1; c += 5) {
        ya = level(a, c); yb = level(b, c);
        if (ya !== null) pen.dot(x0 + c * half - 3, Math.min(base + 5, ya + 9), c % 2 ? 3 : 4.3, ca, 0.22);
        if (yb !== null) pen.dot(x0 + c * half + 3, Math.min(base + 5, yb + 9), c % 2 ? 4.3 : 3, cb, 0.22);
      }
      pen.flush();
      timeAxis(pen, h, x0, w - 14, ht - 12, 3);
      cv.plot = {
        x0: x0, pitch: pitch, n: n, top: top, base: base, time: timeOf(h, n),
        rows: function (k) {
          return a[k] === null ? null : [[ca, rate(a[k]), names[0]], [cb, rate(b[k] || 0), names[1]]];
        }
      };
    });
  }
  function rates(id, h, va, vb, now, marks, names) {
    var known = has(now[0]) && has(now[1]), p = known ? ratePair(now[0], now[1]) : null, m = $(id).querySelector('.meta');
    var text = known ? [marks[0] + ' ' + p[0], marks[1] + ' ' + p[1] + ' ' + p[2]] : ['—', ''];
    if (m.children.length !== 2) m.replaceChildren(el('span', 'a'), el('span', 'b'));
    setText(m.children[0], text[0]);
    setText(m.children[1], text[1]);
    $(id).querySelector('.plot').setAttribute('aria-label',
      $(id).querySelector('h2 span').textContent + ', ' + (known ? names[0] + ' ' + rate(now[0]) + ', ' + names[1] + ' ' + rate(now[1]) : 'keine Messwerte'));
    weave(id, h, va, vb, names, known);
  }

  // ---- Speicher als Punktzylinder

  function drawStorage(d) {
    var list = $('storage').querySelector('.fslist'), max = 0;
    if (!d.fs || !d.fs.length) {
      var empty = el('p');
      dots(empty, '—', 2, list.clientWidth - 28);
      list.replaceChildren(empty);
      $('storage').style.setProperty('--c', C.free);
      return;
    }
    while (list.children.length > d.fs.length || (list.firstChild && !list.firstChild.cv)) list.lastChild.remove();
    d.fs.forEach(function (fs, i) {
      var cell = list.children[i], share = clamp(fs.used / fs.total);
      if (!cell) {
        cell = el('div', 'fs');
        var label = el('div', 'label');
        label.append(el('p'), el('p', 'size'));
        cell.append(el('p'), el('div', 'tank'), label);
        cell.cv = cell.children[1].appendChild(el('canvas', 'plot'));
        cell.cv.setAttribute('aria-hidden', 'true');
        list.appendChild(cell);
        watcher.observe(cell.cv);
      }
      max = Math.max(max, share);
      dots(cell.children[0], fs.used > 0 && share < 0.005 ? '< 1 %' : percent(share * 100, ' '), mode() === 'm' ? 1.5 : 2, cell.clientWidth);
      setText(cell.children[2].firstChild, fs.label.normalize());
      setText(cell.children[2].lastChild, usage(fs.used, fs.total));
      cell.dataset.tip = fs.mount.normalize();
      paint(cell.cv, Math.round(share * 200) + (fs.used > 0 ? 'x' : ''), function (pen, w, h) {
        cylinder(pen, w, h, share, fs.used > 0);
      });
    });
    $('storage').style.setProperty('--c', heat(max));
  }
  function cylinder(pen, w, h, share, used) {
    // In schmalen Zellen wird der Zylinder schlanker, aber nicht entsprechend flacher.
    var s = Math.min(w / 166, h / 176, 1.5), tall = Math.min(126 * 1.7 * s, h - 50 * s), cx = w / 2;
    var bottom = h - (h - tall - 50 * s) / 2 - 28 * s;
    var n = 28, rows = 14, step = tall / rows, color = heat(share), level = bottom - share * rows * step, i, j;
    function around(count, rx, ry, y, fn) {
      for (var i = 0; i < count; i++) {
        var a = 2 * Math.PI * i / count, d = (1 + Math.sin(a)) / 2;
        fn(cx + rx * s * Math.cos(a), y + ry * s * Math.sin(a), d);
      }
    }
    function wall(front) {
      for (j = 0; j <= rows; j++) {
        var full = used && j <= share * rows + 0.001;
        around(n, 50, 13, bottom - j * step, function (x, y, d) {
          if ((d >= 0.499) !== front) return;
          if (full) pen.dot(x, y, (0.7 + 2.4 * d) * s, color, front ? 0.55 + 0.5 * d : 0.4);
          else pen.dot(x, y, (0.6 + 1.5 * d) * s, C.free, front ? 0.45 + 0.55 * d : 0.6);
        });
      }
      pen.flush();
    }
    around(30, 78, 21, bottom, function (x, y) { pen.dot(x, y, 1.5 * s, color, 0.15); });
    around(44, 64, 17, bottom, function (x, y) { pen.dot(x, y, 0.6 * s, color, 0.4); });
    pen.flush();
    wall(false);
    if (used) {
      [[34, 43], [28, 36], [22, 24], [16, 13]].forEach(function (r, i) {
        around(r[0], r[1], r[1] * 0.26, level, function (x, y) { pen.dot(x, y, (i ? 1.35 : 0.9) * s, color); });
      });
      pen.dot(cx, level, 1.3 * s, color);
      pen.flush();
    }
    wall(true);
  }

  function drawSystem(d) {
    var up = d.uptime, two = function (v) { return String(v).padStart(2, '0'); };
    function value(id, text) {
      var node = $(id);
      dots(node, text, mode() === 'm' ? 1.5 : 2, node.parentNode.clientWidth);
    }
    value('uptime', !has(up) ? '—' :
      Math.floor(up / 86400) + 'd ' + two(Math.floor(up / 3600) % 24) + ':' + two(Math.floor(up / 60) % 60));
    value('load', d.load ? d.load.map(function (v) { return has(v) ? v.toFixed(2) : '—'; }).join(' / ') : '—');
    value('procs', has(d.procs) ? String(d.procs) : '—');
    value('containers', has(d.containers) ? String(d.containers) : '—');
  }

  // ---- Dienste

  var serviceKey = null;
  function buildServices(list) {
    var box = $('services');
    $('bottom').classList.toggle('none', !list.length);
    $('bottom').classList.toggle('many', list.length > 4);
    if (!list.length) {
      var hint = el('p', 'card hint', 'Keine Dienste eingerichtet. Mit ');
      hint.append(el('code', '', '-services services.json'), ' starten, ein Beispiel steht in der README.');
      box.replaceChildren(hint);
      return;
    }
    box.replaceChildren.apply(box, list.map(function (s, i) {
      var a = el('a', 'card svc'), bar = el('div', 'bar'), title = el('h2'), state = el('p', 'state'), icon = el('i', 'ic', '/*globe*/');
      icon.setAttribute('aria-hidden', 'true');
      title.append(icon, el('span', '', s.name.normalize()));
      bar.append(title, state);
      // Der Server lässt nur http(s) zu, hier zur Sicherheit noch einmal geprüft.
      if (/^https?:\/\//i.test(s.url)) a.href = s.url;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      a.style.setProperty('--c', 'var(--s' + i % 4 + ')');
      a.led = state.appendChild(el('i', 'led'));
      a.state = state.appendChild(el('span'));
      a.foot = el('p', 'foot');
      a.cv = el('canvas', 'plot');
      a.cv.setAttribute('aria-hidden', 'true');
      a.append(a.cv, bar, a.foot);
      bindHover(a.cv);
      watcher.observe(a.cv);
      return a;
    }));
  }
  function drawServices(d) {
    var list = d.services || [], m = mode();
    var key = JSON.stringify(list.map(function (s) { return [s.name, s.url]; }));
    if (key !== serviceKey) { serviceKey = key; buildServices(list); }
    list.forEach(function (s, i) {
      var a = $('services').children[i], last = s.checks[s.checks.length - 1];
      var good = s.checks.filter(function (c) { return c.ms !== null; }).length;
      a.led.className = 'led' + (s.state === 'up' ? '' : s.state === 'down' ? ' off' : ' wait');
      setText(a.state, s.state === 'pending' ? 'wird geprüft' : s.detail);
      setText(a.foot, !last ? 'Erste Prüfung läuft' :
        (last.ms !== null ? small(last.ms) + ' ms' : '—') + ' · ' + good + '/' + s.checks.length + ' ok');
      var head = headOf(a), foot = m === 'm' ? a.foot.offsetWidth : 0;
      paint(a.cv, [last ? last.t : 0, head, foot], function (pen, w, h) { latency(pen, w, h, a.cv, s.checks, C['s' + i % 4], head, foot); });
    });
  }
  // Antwortzeiten als gerasterte Säulen, dahinter zwei blassere Lagen. Auf dem
  // Handy stehen sie neben der Fußzeile (foot = deren Breite), sonst darüber.
  function latency(pen, w, h, cv, checks, color, head, foot) {
    var phone = foot > 0, x0 = phone ? Math.max(foot + 4, w - 216) : 22, x1 = phone ? w - 30 : w - 42, base = h - (phone ? 23 : 40), row = phone ? 4 : 6;
    var n = Math.floor((x1 - x0) / (phone ? 7 : 8)) + 1, pitch = (x1 - x0) / (n - 1);
    var most = Math.max(2, Math.floor((base - head - (phone ? 7 : 16)) / row)), k, j;
    var shown = checks.slice(-n), lead = n - shown.length, max = peak(shown.map(function (c) { return c.ms; })) * 1.1 || 1;
    function each(dx, dy, depth, fn) {
      shown.forEach(function (c, i) {
        if (c.ms === null) return;
        var tall = Math.max(1, Math.round(c.ms / max * most)), x = x0 + (lead + i) * pitch + dx;
        for (j = 0; j < Math.min(depth, tall + 1); j++) fn(x, base - (tall - j) * row + dy, j, tall);
      });
      pen.flush();
    }
    each(11, phone ? -8 : -13, 4, function (x, y) { pen.dot(x, y, 0.85, color, 0.25); });
    each(5, phone ? -4 : -6, 3, function (x, y) { pen.dot(x, y, 1.35, color, 0.4); });
    for (k = 0; k < lead; k++) pen.dot(x0 + k * pitch, base, 0.8, C.free);
    each(0, 0, 99, function (x, y, j, tall) {
      if (!j) pen.dot(x, y, phone ? 2.4 : 2.3, color);
      else pen.dot(x, y, 1.6 - 0.8 * j / tall, color, 0.75 - 0.5 * j / tall);
    });
    shown.forEach(function (c, i) { if (c.ms === null) pen.dot(x0 + (lead + i) * pitch, base, 2.3, C.g5); });
    for (k = 0; k < n; k += 2) pen.dot(x0 + (k + 0.5) * pitch, base + 5, phone ? 2.8 : 3.2, color, 0.13);
    cv.plot = {
      x0: x0, pitch: pitch, n: n, top: base - most * row, base: base,
      time: function (k) { return clock(shown[k - lead].t, true); },
      rows: function (k) {
        var c = shown[k - lead];
        return !c ? null : c.ms === null ? [[C.g5, 'fehlgeschlagen', '']] : [[color, small(c.ms) + ' ms', 'Antwortzeit']];
      }
    };
  }

  // ---- KI-Usage

  var PROVIDERS = {
    agy: ['agy · Gemini', '/*logo-agy*/'], codex: ['Codex', '/*logo-codex*/'],
    claude: ['Claude', '/*logo-claude*/'], openrouter: ['OpenRouter', '/*logo-openrouter*/']
  };
  function usd(v) {
    return !has(v) ? '—' : v.toLocaleString('de-DE', { minimumFractionDigits: 2, maximumFractionDigits: 2, useGrouping: false });
  }
  // Zeitpunkt mit Wochentag, ab sechs Tagen Abstand eindeutig mit Datum.
  function moment(ms) {
    var day = Math.abs(ms - data.history.now) < 518400000 ? { weekday: 'short' } : { day: '2-digit', month: '2-digit' };
    return joined(new Date(ms).toLocaleDateString('de-DE', day) + ' ' + clock(ms));
  }
  // Aufgerundet, damit Uhrzeit plus Restzeit den Reset ergibt.
  function span(ms) {
    var m = Math.ceil(ms / 60000), d = Math.floor(m / 1440), h = Math.floor(m / 60) % 24;
    return joined((d ? d + 'T ' : '') + (d || h ? h + 'h ' : '') + m % 60 + 'm');
  }
  function usageTime() {
    var at = Math.max.apply(null, (data && data.usage || []).map(function (p) { return p.at; }).concat(0));
    return at ? moment(at) : '—';
  }
  function lamp(node, text, color) {
    if (!node.firstChild) node.append(el('i', 'led'), el('span'));
    node.hidden = !text;
    node.style.setProperty('--c', color || C.muted);
    setText(node.lastChild, text);
  }
  function resetLine(cls) {
    var line = el('div', cls), left = el('p', 'reset'), icon = el('i', 'ic', '/*clock*/');
    icon.setAttribute('aria-hidden', 'true');
    left.append(icon, el('span'));
    line.append(left, el('p', 'when'));
    return line;
  }
  function setReset(line, name, at, why) {
    var left = at - data.history.now;
    setText(line.firstChild.lastChild, !at ? name + ' —' : left > 0 ? name + ' in ' + span(left) : name + ' erfolgt');
    setText(line.lastChild, at ? moment(at) : why);
  }

  var usageKey = null;
  function buildUsage(list) {
    $('usage').replaceChildren.apply($('usage'), list.map(function (p) {
      var card = el('section', 'card prov'), head = el('div', 'phead');
      head.innerHTML = PROVIDERS[p.id][1];
      head.append(el('h2', '', PROVIDERS[p.id][0]), el('p'));
      card.append(head, el('p', 'note'));
      if (p.credit) {
        var sums = el('div', 'sums');
        ['Heute', 'Woche', 'Monat', 'Gesamt'].forEach(function (name) {
          var sum = el('div', 'sum'), label = el('h3', '', name), row = el('div');
          label.append(el('span', '', ' · USD'));
          row.append(el('p', 'big'), el('p', 'unit', 'USD'));
          sum.append(label, row);
          sums.append(sum);
        });
        card.append(sums, resetLine('renew'));
        return card;
      }
      card.append(el('div', 'wins'));
      p.windows.forEach(function () {
        var win = el('div', 'win'), cap = el('div', 'cap'), mid = el('div', 'mid'), text = el('div');
        cap.append(el('h3'), el('p', 'lamp'));
        text.append(el('p', '', 'Verbraucht'), el('p', 'big'), el('p'));
        win.cv = el('canvas');
        win.cv.setAttribute('aria-hidden', 'true');
        watcher.observe(win.cv);
        mid.append(text, win.cv);
        win.append(cap, mid, resetLine('cap'));
        card.lastChild.append(win);
      });
      return card;
    }));
  }
  function drawUsage(d) {
    var list = d.usage, m = mode(), cards = $('usage').children;
    var key = JSON.stringify(list.map(function (p) { return [p.id, (p.windows || []).length]; }));
    if (key !== usageKey) { usageKey = key; buildUsage(list); }
    var n = list.filter(function (p) { return p.windows; }).length;
    $('usage').style.setProperty('--n', Math.max(1, n));
    // Erst alle Breiten festlegen, dann zeichnen.
    list.forEach(function (p, i) {
      var wide = !p.windows || (m === 'd' ? n === 1 : n % 2 === 1 && i === 0);
      cards[i].className = 'card prov' + (wide ? ' wide' : '') + (p.state === 'fail' ? ' fail' : '') +
        (p.windows && p.windows.length === 1 && !wide && m !== 'm' ? ' solo' : '');
      var note = cards[i].children[1];
      lamp(note, p.state === 'pending' ? 'Erste Abfrage läuft' : p.state === 'old' ? 'Stand ' + moment(p.at) + ' · ' + p.note : p.note);
      note.firstChild.className = 'led' + (p.state === 'pending' ? ' wait' : '');
    });
    list.forEach(function (p, i) { (p.windows ? drawWindows : drawCredit)(cards[i], p, m); });
  }
  function drawWindows(card, p, m) {
    p.windows.forEach(function (w, i) {
      var win = card.lastChild.children[i], mid = win.children[1], text = mid.firstChild;
      // Nach dem Reset gilt der alte Wert nicht mehr, der neue kommt mit der nächsten Abfrage.
      var over = w.reset > 0 && w.reset <= data.history.now, share = has(w.used) && !over ? w.used / 100 : null;
      var color = has(share) ? heat(share) : C.free, full = share >= 1;
      setText(win.firstChild.firstChild, w.label);
      lamp(win.firstChild.lastChild, full ? 'Aufgebraucht' : share >= 0.85 ? 'Fast aufgebraucht' : '', color);
      dots(text.children[1], !has(share) ? '—' : full ? '100%' : share > 0 && share < 0.005 ? '<1%' : Math.min(99, Math.round(share * 100)) + '%',
        3, card.classList.contains('solo') ? mid.clientWidth : mid.clientWidth - win.cv.offsetWidth - 8);
      setText(text.lastChild, over ? 'Wert folgt' : has(share) ? 'von 100 %' : w.note || ' ');
      setReset(win.lastChild, 'Reset', w.reset, has(w.used) ? 'nicht gemeldet' : '');
      var on = lit(share, 40);
      paint(win.cv, [on, color].join(), function (pen, wd) {
        var s = (wd - 4) / 114;
        ring(pen, wd / 2, 32.5 * s + 2, s, 40, on, color, -1);
      });
    });
  }
  function drawCredit(card, p, m) {
    var c = p.credit, sums = card.children[2].children, used = has(c.limit) && has(c.left) && c.limit > 0 ? 1 - c.left / c.limit : null;
    // Der längste Betrag bestimmt die Schriftgröße für alle vier.
    var texts = [c.day, c.week, c.month, c.total].map(usd), cols = texts.map(function (s) { return columnsOf(matrix(s)); });
    var room = (sums[0].clientWidth - (m === 'd' ? 48 : 0)) / Math.max.apply(null, cols);
    texts.forEach(function (s, i) { dots(sums[i].lastChild.firstChild, s, m === 'd' ? 3 : 2, room * cols[i]); });
    var side = card.firstChild.lastChild;
    lamp(side, p.at === 0 ? '' : !has(c.limit) ? 'kein Limit' : 'noch ' + usd(c.left) + ' von ' + usd(c.limit) + ' USD', has(used) ? heat(used) : '');
    side.firstChild.hidden = !has(used);
    setReset(card.lastChild, { Tag: 'Tagesreset', Woche: 'Wochenreset', Monat: 'Monatsreset' }[c.period] || 'Reset', c.reset, has(c.limit) ? 'Limit ohne Reset' : '');
  }

  // ---- Werte beim Überfahren oder per Pfeiltasten

  // Die Linie wandert in die jeweilige Karte und wird deshalb gemerkt.
  var hover = null, line = null;
  function drawHover() {
    var cv = hover.cv, p = cv.plot, tip = $('tip');
    var k = Math.max(0, Math.min(p.n - 1, hover.k)), rows = p.rows(k);
    if (!rows) { tip.hidden = line.hidden = true; return; }
    var x = p.x0 + k * p.pitch, box = cv.getBoundingClientRect();
    if (line.parentNode !== cv.parentNode) cv.parentNode.appendChild(line);
    line.style.left = x + 'px';
    line.style.top = p.top + 'px';
    line.style.height = p.base - p.top + 'px';
    line.hidden = false;
    tip.replaceChildren(el('p', '', p.time(k)));
    rows.forEach(function (r) {
      var item = el('p'), mark = el('i');
      mark.style.background = r[0];
      item.append(mark, el('b', '', r[1]), el('span', '', r[2]));
      tip.appendChild(item);
    });
    placeTip(box.left + x - 12, box.left + x + 12, box.top + p.top);
  }
  // Stellt den Hinweis rechts neben eine Stelle, notfalls links davon.
  function placeTip(before, after, top) {
    var tip = $('tip'), left = after;
    tip.hidden = false;
    if (left + tip.offsetWidth > innerWidth - 8) left = before - tip.offsetWidth;
    top = Math.max(8, Math.min(innerHeight - tip.offsetHeight - 8, top));
    tip.style.transform = 'translate(' + Math.round(Math.max(8, left)) + 'px,' + Math.round(top) + 'px)';
  }
  // Hinweise zu Navigation und Einhängepunkten. title-Attribute zeigt der
  // Browser in seiner eigenen Schrift, deshalb übernimmt das dieselbe Box.
  function note(e) {
    if (hover) return;
    var t = e.type !== 'focusout' && e.pointerType !== 'touch' && e.target.closest('[data-tip]');
    $('tip').hidden = true;
    if (!t) return;
    $('tip').replaceChildren(el('p', '', t.dataset.tip));
    var box = t.getBoundingClientRect();
    placeTip(box.left - 8, box.right + 8, box.top);
  }
  function endHover() {
    if (!hover) return;
    hover = null;
    $('tip').hidden = line.hidden = true;
  }
  function bindHover(cv) {
    function follow(e) {
      var p = cv.plot;
      if (!p) return;
      var k = Math.round((e.clientX - cv.getBoundingClientRect().left - p.x0) / p.pitch);
      if (k < -1 || k > p.n) { endHover(); return; }
      hover = { cv: cv, k: Math.max(0, Math.min(p.n - 1, k)) };
      drawHover();
    }
    cv.addEventListener('pointermove', follow);
    cv.addEventListener('pointerdown', follow);
    cv.addEventListener('pointerleave', endHover);
    cv.addEventListener('blur', endHover);
    cv.addEventListener('keydown', function (e) {
      var step = e.key === 'ArrowLeft' ? -1 : e.key === 'ArrowRight' ? 1 : 0;
      if (e.key === 'Escape') endHover();
      if (!step || !cv.plot) return;
      e.preventDefault();
      var from = hover && hover.cv === cv ? hover.k + step : cv.plot.n - 1;
      hover = { cv: cv, k: Math.max(0, Math.min(cv.plot.n - 1, from)) };
      drawHover();
    });
  }

  // ---- Ablauf

  var queued = 0;
  function queueDraw() {
    cancelAnimationFrame(queued);
    queued = requestAnimationFrame(draw);
  }
  function draw() {
    pitch();
    if (line) title();
    var d = data;
    if (line) switchView();
    if (!d) return;
    if (view === 'usage') { drawUsage(d); return; }
    var phone = mode() === 'm', used = 0, total = 0, t = d.temp;
    var or = function (v) { return has(v) ? String(v) : '—'; }, round = function (v) { return has(v) ? Math.round(v) : '—'; };
    (d.fs || []).forEach(function (fs) { used += fs.used; total += fs.total; });
    var mem = has(d.mem.used) && d.mem.total ? d.mem.used / d.mem.total : null, disk = total ? used / total : null;
    // Speicher und Dienste bestimmen die Kartenhöhen, deshalb zuerst.
    drawServices(d);
    drawStorage(d);
    gauge('cpu', has(d.cpu.pct) ? d.cpu.pct / 100 : null, percent(d.cpu.pct),
      items(or(d.cpu.cores) + ' Cores', or(d.cpu.threads) + (phone ? ' T.' : ' Threads')),
      items((has(d.cpu.ghz) ? d.cpu.ghz.toFixed(2) : '—') + ' GHz', 'avg ' + percent(d.cpu.avg, ' ')));
    gauge('ram', mem, percent(mem === null ? null : mem * 100),
      mem === null ? '—' : items(bytes(d.mem.used).join(' ')), mem === null ? '' : items('von ' + bytes(d.mem.total).join(' ')));
    gauge('disk', disk, percent(disk === null ? null : disk * 100),
      disk === null ? '—' : items(bytes(used).join(' ')), disk === null ? '' : items('von ' + bytes(total).join(' ')));
    // 0 bis 100 °C liegen wie im Entwurf direkt auf der Skala von 0 bis 100 %.
    gauge('temp', has(t.now) ? clamp(t.now / 100) : null, has(t.now) ? Math.round(t.now) + '°C' : '—',
      items('Min ' + round(t.min), 'Avg ' + round(t.avg)), items('Max ' + round(t.max) + (has(t.max) ? ' °C' : '')));
    drawHistory(d);
    rates('network', d.history, d.history.rx, d.history.tx, [d.net.rx, d.net.tx], ['↓', '↑'], ['Download', 'Upload']);
    rates('diskio', d.history, d.history.r, d.history.w, [d.io.r, d.io.w], ['R', 'W'], ['gelesen', 'geschrieben']);
    drawSystem(d);
  }
  // Angaben einer Zeile, umbrochen wird nur zwischen ihnen.
  function items() { return Array.from(arguments, joined).join('\u00a0· '); }
  function online(yes) {
    var c = $('conn');
    c.firstChild.className = yes ? 'led' : 'led off';
    setText(c.lastChild, yes ? 'Online' : 'Offline');
    $('main').classList.toggle('stale', !yes);
    title();
  }

  var timer = 0, busy = false;
  function poll() {
    clearTimeout(timer);
    if (busy || document.hidden) return;
    busy = true;
    var abort = new AbortController(), limit = setTimeout(function () { abort.abort(); }, 5000);
    fetch('api/status', { signal: abort.signal, cache: 'no-store' }).then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }).then(function (d) {
      data = d;
      online(true);
      draw();
    }).catch(function (e) {
      online(false);
      console.warn(e);
    }).then(function () {
      clearTimeout(limit);
      busy = false;
      timer = setTimeout(poll, 2000);
    });
  }

  // Zwei Ansichten, gewählt über die Adresse: #usage, sonst die Übersicht.
  var view = '';
  function switchView() {
    var on = !data || !!data.usage, next = on && location.hash === '#usage' ? 'usage' : 'overview';
    document.querySelector('.tabs').hidden = document.querySelector('nav a[href="#usage"]').hidden = !on;
    if (next !== view) {
      view = next;
      endHover();
      $('usage').hidden = view !== 'usage';
      $('overview').hidden = view === 'usage';
      setText(document.querySelector('h1'), view === 'usage' ? 'KI-Usage' : 'Overview');
      markNav();
    }
    setText($('host'), view === 'usage' ? 'Stand ' + usageTime() : data && data.host || '—');
  }
  function markNav() {
    var links = Array.from(document.querySelectorAll('nav a')), hash = location.hash;
    if (!links.some(function (a) { return a.hash === hash; }) || (hash === '#usage') !== (view === 'usage')) hash = '#' + view;
    links.concat(Array.from(document.querySelectorAll('.tabs a'))).forEach(function (a) {
      if (a.hash === hash || (a.parentNode.className === 'tabs' && a.hash === '#' + view)) a.setAttribute('aria-current', 'true');
      else a.removeAttribute('aria-current');
    });
  }
  // Beim Ansichtswechsel war das Ziel noch ausgeblendet, deshalb hier scrollen.
  function goTo() {
    var target = location.hash.length > 1 && $(location.hash.slice(1));
    draw();
    markNav();
    if (!target || target === $(view)) scrollTo({ top: 0, behavior: 'instant' });
    else target.scrollIntoView();
  }

  readChoice();
  applyTheme(); // ruft über draw() auch pitch() auf
  prefersDark.addEventListener('change', applyTheme);
  addEventListener('storage', function () { readChoice(); applyTheme(); });

  document.addEventListener('DOMContentLoaded', function () {
    line = $('cursor');
    applyTheme();
    document.querySelectorAll('.theme button').forEach(function (b) {
      b.addEventListener('click', function () {
        choice = b.dataset.choice;
        try { localStorage.setItem(KEY, choice); } catch (e) { /* gilt dann nur bis zum Neuladen */ }
        applyTheme();
      });
    });
    title();
    document.querySelectorAll('.value, dd').forEach(function (n) { dots(n, '—', mode() === 'm' ? 1.5 : 2, 100); });
    document.querySelectorAll('canvas.plot').forEach(function (cv) { watcher.observe(cv); });
    document.querySelectorAll('.plot[tabindex]').forEach(bindHover);
    addEventListener('scroll', function () { endHover(); $('tip').hidden = true; }, { passive: true });
    ['pointerover', 'focusin', 'focusout'].forEach(function (type) { document.addEventListener(type, note); });
    root.addEventListener('pointerleave', note);
    addEventListener('hashchange', goTo);
    document.addEventListener('visibilitychange', poll);
    new ResizeObserver(queueDraw).observe($('main'));
    // Die Zeichenflächen messen ihre Texte, dafür muss die Schrift bereitstehen.
    document.fonts.load('20px LilDots').then(poll, poll);
  });
})();
`
