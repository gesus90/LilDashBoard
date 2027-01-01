// LilDashBoard ist ein kleines Server-Dashboard für Linux.
// Hier stehen Messung, HTTP-Server und Weboberfläche, in hardware.go die Werte der
// Ansicht "System", in processes.go die der Ansicht "Prozesse", in drives.go und
// raid.go die der Ansicht "Laufwerke", in filetypes.go deren Dateitypen, in
// firmware.go und lvfs.go der Firmware-Check, in lang.go die Sprachen und in
// demo.go der Export der statischen Demo.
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
	"slices"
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
	moduleWait   = 5 * time.Minute  // so lange nach dem Start wird nach Angaben zu den RAM-Modulen gesucht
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
var version = "1.8.5"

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
	Now    int64 `json:"now"`    // Serverzeit in ms
	Start  int64 `json:"start"`  // Beginn des ersten Abschnitts in ms
	Step   int64 `json:"step"`   // Abschnittsbreite in ms
	Window int64 `json:"window"` // dargestellter Zeitraum in ms
	CPU    []num `json:"cpu"`
	RAM    []num `json:"ram"`
	Temp   []num `json:"temp"`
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
		func(s sample) num { return s.temp },
		func(s sample) num { return s.rx },
		func(s sample) num { return s.tx },
		func(s sample) num { return s.rd },
		func(s sample) num { return s.wr },
	}
	for i, dst := range []*[]num{&h.CPU, &h.RAM, &h.Temp, &h.Rx, &h.Tx, &h.R, &h.W} {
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
			if i > 2 && out[k].ok() { // Byte-Raten brauchen keine Nachkommastellen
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
	Detail string        `json:"detail"` // Code wie "running" oder "http:503"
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
			return nil, fmt.Errorf("%s: entry %d: \"name\" is missing", path, i+1)
		}
		link, err := parseHTTP(e.URL)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: \"url\": %w", path, e.Name, err)
		}
		if link.User != nil {
			return nil, fmt.Errorf("%s: %s: \"url\" must not contain credentials, everyone could see them", path, e.Name)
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
		return nil, errors.New("invalid address")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("address must start with http:// or https://")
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
	state, detail, ms := "down", "offline", none
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.check, nil)
	if err == nil {
		req.Header.Set("User-Agent", "LilDashBoard")
		var resp *http.Response
		if resp, err = probeClient.Do(req); err == nil {
			elapsed := time.Since(start)
			resp.Body.Close()
			// Eine Anmeldeseite (401/403) heißt: Der Dienst läuft.
			if c := resp.StatusCode; c < 400 || c == 401 || c == 403 {
				state, detail, ms = "up", "running", num(elapsed.Seconds()*1000)
			} else {
				detail = "http:" + strconv.Itoa(c)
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

// failure liefert einen Code für den Fehler, ohne die Prüfadresse preiszugeben.
func failure(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &cert):
		return "tls"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return "offline"
}

func (s *service) view() serviceView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return serviceView{s.name, s.url, s.state, s.detail, append([]checkResult{}, s.checks...)}
}

// ---------------------------------------------------------------- AI Usage

// usageView geht an den Browser: nur Prozente, Beträge, Zeiten und eigene Codes.
// Den Satz zu einem Code wie "expired" oder "http:500" bildet die Seite aus den
// Sprachdateien, dort heißt er "code.expired" und hinter dem Doppelpunkt steht {x}.
type usageView struct {
	ID    string `json:"id"`
	State string `json:"state"` // "pending", "ok", "old" (letzte Werte) oder "fail"
	Note  string `json:"note"`  // Code für den Grund bei "old" und "fail"
	At    int64  `json:"at"`    // Zeitpunkt der Werte in ms, 0 = keine
	usageData
}

type usageData struct {
	Plan    string        `json:"plan"`             // Abo, leer = unbekannt
	Extra   string        `json:"extra"`            // Code für das Guthaben neben dem Abo oder leer
	Resets  *usageResets  `json:"resets,omitempty"` // fehlt, wenn es beim Anbieter keine gibt
	Windows []usageWindow `json:"windows,omitempty"`
	Credit  *usageCredit  `json:"credit,omitempty"`
}

// usageResets sind Resets, die man selbst auslösen kann. LilDashBoard zählt sie
// nur und löst nie einen ein.
type usageResets struct {
	Count num    `json:"count"`
	Until int64  `json:"until"` // frühester Ablauf in ms, 0 = keiner bekannt
	Note  string `json:"note"`  // Code für den Grund, falls count fehlt
}

// expire merkt sich den frühesten Ablauf, ms = 0 heißt nie.
func (r *usageResets) expire(ms int64) {
	if ms > 0 && (r.Until == 0 || ms < r.Until) {
		r.Until = ms
	}
}

// usageWindow ist ein Zeitfenster, nach dem das Kontingent wieder voll ist.
type usageWindow struct {
	Label string `json:"label"` // Länge mit m, h, d oder w wie "5h", leer = unbekannt
	Used  num    `json:"used"`  // verbraucht in Prozent
	Reset int64  `json:"reset"` // Zeitpunkt in ms, 0 = unbekannt
	Note  string `json:"note"`  // Code für den Grund, falls used fehlt
}

// usageCredit sind Ausgaben in USD.
type usageCredit struct {
	Day    num    `json:"day"`
	Week   num    `json:"week"`
	Month  num    `json:"month"`
	Total  num    `json:"total"`
	Limit  num    `json:"limit"`  // null = kein Limit oder unbekannt
	Left   num    `json:"left"`   // Rest bis zum Limit
	Period string `json:"period"` // "day", "week", "month" oder leer = kein Reset
	Reset  int64  `json:"reset"`
}

// reason ist der Code eines Fehlers, der auf der Seite und im Log stehen darf. Andere
// Fehlertexte könnten Tokens, Konten oder Pfade enthalten und erscheinen nie.
type reason struct {
	code  string
	brief bool // geht vermutlich vorbei, letzte Werte bleiben so lange stehen
}

func (r reason) Error() string { return r.code }

var (
	errNoLogin = reason{code: "login"}
	errExpired = reason{code: "expired"}
	errAnswer  = reason{code: "answer", brief: true}
)

const notReported = "unreported"

func missing(label, note string) usageWindow {
	return usageWindow{Label: label, Used: none, Note: note}
}

// planName macht aus der Kennung eines Abos wie "prolite" oder "edu_plus" den
// Namen für die Seite. Unerwartete Zeichen gelten als unbekannt.
func planName(id string) string {
	switch id {
	case "prolite":
		return "Pro Lite"
	case "promax":
		return "Pro Max"
	case "", "unknown":
		return ""
	}
	words := strings.Split(id, "_")
	for i, w := range words {
		if w == "" || len(id) > 40 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return ""
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// provider fragt einen Anbieter im Hintergrund ab, unabhängig von Seitenaufrufen.
type provider struct {
	fetch func(context.Context) (usageData, error)
	empty usageData // Beschriftungen, solange Werte fehlen

	mu  sync.Mutex
	cur usageView
}

// usageProviders legt die Anbieter in der Reihenfolge der Seite an.
func usageProviders(agy, codex, claude, zai, router string) (list []*provider) {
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
		d.Resets = &usageResets{Count: none}
		for _, l := range labels {
			d.Windows = append(d.Windows, missing(l, ""))
		}
		return d
	}
	add("codex", codex, codexUsage, windows("")) // welche Fenster es gibt, sagt erst die Antwort
	add("claude", claude, claudeUsage, windows("5h", "7d"))
	add("agy", agy, agyUsage, windows("5h", "1w"))
	add("zai", zai, zaiUsage, zaiWindows(""))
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
		why := reason{"unavailable", true}
		if !errors.As(err, &why) && limited.Err() != nil {
			why.code = "timeout"
		}
		next = usageView{ID: p.cur.ID, State: "fail", Note: why.code, usageData: p.empty}
		if data.Plan != "" {
			next.Plan = data.Plan // steht bei Claude schon in der Anmeldung
		}
		if why.brief && p.cur.At > 0 && now-p.cur.At < usageKeep.Milliseconds() {
			next.State, next.At, next.usageData = "old", p.cur.At, p.cur.usageData
		}
	}
	if next.Note != p.cur.Note {
		log.Printf("AI usage %s: %s", next.ID, strings.TrimSpace(next.State+" "+next.Note))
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
		return nil, reason{code: "missing:" + filepath.Base(name)}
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
// Fenster, Rest in Prozent und Reset; es zählt nur die Gruppe mit Gemini. Das
// Abo nennt agy nur in seiner interaktiven Oberfläche.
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
		return usageData{}, reason{"error:agy", true}
	}
	five, week := missing("5h", notReported), missing("1w", notReported)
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
	return usageData{Resets: &usageResets{Count: none, Note: "bothunreported"}, Windows: []usageWindow{five, week}}, nil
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
	failed := reason{"silent:Codex", true}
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
			Result codexLimits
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
			return usageData{}, reason{"error:Codex", true}
		case id == "1":
			io.WriteString(stdin, `{"method":"initialized"}`+"\n"+
				`{"id":2,"method":"account/rateLimits/read","params":{}}`+"\n")
		case id == "2":
			return msg.Result.data()
		}
	}
}

type codexWindow struct {
	UsedPercent        *num
	WindowDurationMins int64
	ResetsAt           int64 // Sekunden
}

// codexLimits ist der genutzte Teil der Antwort auf account/rateLimits/read.
type codexLimits struct {
	RateLimits struct {
		Primary, Secondary *codexWindow
		PlanType           string
		Credits            *struct {
			Unlimited bool
			Balance   string
		}
	}
	RateLimitResetCredits *struct {
		AvailableCount *num
		Credits        []struct {
			Status    string
			ExpiresAt int64 // Sekunden, 0 = nie
		}
	}
}

// data übernimmt die Fenster der Antwort, das kürzere zuerst.
func (l codexLimits) data() (usageData, error) {
	d := usageData{Plan: planName(l.RateLimits.PlanType), Resets: &usageResets{Count: none, Note: notReported}}
	if c := l.RateLimits.Credits; c != nil && c.Unlimited {
		d.Extra = "unlimited"
	} else if c != nil {
		if n := parseNum(c.Balance); n.ok() {
			d.Extra = "credits:" + strconv.FormatFloat(math.Floor(float64(n)), 'f', 0, 64)
		}
	}
	if r := l.RateLimitResetCredits; r != nil && r.AvailableCount != nil {
		*d.Resets = usageResets{Count: *r.AvailableCount}
		for _, c := range r.Credits {
			if c.Status == "available" {
				d.Resets.expire(c.ExpiresAt * 1000)
			}
		}
	}
	list := []*codexWindow{l.RateLimits.Primary, l.RateLimits.Secondary}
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
		return d, reason{code: "nolimits"}
	}
	return d, nil
}

// spanLabel fasst eine Fensterlänge in Minuten zusammen, etwa zu "5h" oder "1w".
func spanLabel(mins int64) string {
	for _, u := range []struct {
		mins int64
		unit string
	}{{7 * 24 * 60, "w"}, {24 * 60, "d"}, {60, "h"}, {1, "m"}} {
		if n := mins / u.mins; n > 0 && mins%u.mins == 0 {
			return strconv.FormatInt(n, 10) + u.unit
		}
	}
	return ""
}

// usageClient folgt keinen Weiterleitungen, damit Tokens nur ans Ziel gehen.
var usageClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// usageGet liest JSON von einer festen Adresse. denied gilt bei Status 401.
func usageGet(ctx context.Context, url, authorization string, denied reason, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errAnswer
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("User-Agent", "LilDashBoard/"+version)
	switch req.URL.Host {
	case "api.anthropic.com":
		req.Header.Set("Anthropic-Beta", "oauth-2025-04-20") // sonst gilt das OAuth-Token nicht
	case "api.z.ai":
		req.Header.Set("Accept-Language", "en-US,en")
		req.Header.Set("Content-Type", "application/json")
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
		return reason{"busy", true}
	default:
		return reason{"http:" + strconv.Itoa(resp.StatusCode), true}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		return errAnswer
	}
	return nil
}

// claudeUsage fragt dieselbe Adresse wie /usage in Claude Code, mit cedar_ember
// liefert sie auch den Stand der manuellen Resets (/limit-reset). Das ist ein
// reiner Lesezugriff, eingelöst wird über eine andere Adresse. Die Anmeldung
// wird nur gelesen: Erneuern darf sie allein Claude Code, sonst würde dessen
// eigenes Token ungültig.
func claudeUsage(ctx context.Context, file string) (usageData, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return usageData{}, errNoLogin
	} else if err != nil {
		return usageData{}, reason{code: "unreadable"}
	}
	var login struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
			Plan        string `json:"subscriptionType"`
			Tier        string `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &login) != nil || login.OAuth.AccessToken == "" {
		return usageData{}, errNoLogin
	}
	d := usageData{Plan: planName(login.OAuth.Plan)}
	if times, ok := strings.CutPrefix(login.OAuth.Tier, "default_claude_max_"); ok && d.Plan == "Max" {
		d.Plan = strings.TrimSpace("Max " + planName(times)) // "20x"
	}
	if login.OAuth.ExpiresAt <= time.Now().UnixMilli() {
		return d, errExpired
	}
	type window struct {
		Utilization *num       `json:"utilization"`
		ResetsAt    *time.Time `json:"resets_at"`
	}
	var res struct {
		FiveHour *window         `json:"five_hour"`
		SevenDay *window         `json:"seven_day"`
		Resets   json.RawMessage `json:"cedar_ember"`
	}
	if err := usageGet(ctx, "https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1", "Bearer "+login.OAuth.AccessToken, errExpired, &res); err != nil {
		return d, err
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
	d.Windows = []usageWindow{read("5h", res.FiveHour), read("7d", res.SevenDay)}
	var resets *claudeResets
	if json.Unmarshal(res.Resets, &resets) != nil {
		resets = nil // ändert sich dieser Teil, gelten die Fenster trotzdem
	}
	d.Resets = resets.count(time.Now())
	return d, nil
}

// claudeResets ist der Stand der manuellen Resets. Anthropic gibt ihn nicht
// jedem Programm, dann steht der Grund in Reason und die Zahl bleibt unbekannt.
type claudeResets struct {
	Eligible bool   `json:"eligible"`
	Reason   string `json:"ineligible_reason"`
	Grants   []struct {
		Left   num        `json:"resets_left"`
		Ends   *time.Time `json:"ends_at"`
		Paused bool       `json:"paused"`
	} `json:"grants"`
}

// count zählt wie Claude Code nur Resets, die weder pausiert noch abgelaufen sind.
func (c *claudeResets) count(now time.Time) *usageResets {
	switch {
	case c == nil:
		return &usageResets{Count: none, Note: notReported}
	case c.Eligible || c.Reason == "no_grant":
	case c.Reason == "surface" || c.Reason == "cli_version":
		return &usageResets{Count: none, Note: "claudeonly"}
	case c.Reason == "tier" || c.Reason == "seat":
		return &usageResets{Count: none, Note: "notinplan"}
	default:
		return &usageResets{Count: none, Note: notReported}
	}
	out := &usageResets{}
	for _, g := range c.Grants {
		if g.Left <= 0 || g.Paused || g.Ends != nil && !g.Ends.After(now) {
			continue
		}
		out.Count += g.Left
		if g.Ends != nil {
			out.expire(g.Ends.UnixMilli())
		}
	}
	return out
}

// zaiUsage liest das Kontingent wie das GLM-Coding-Plan-Plugin. Der inoffizielle
// Endpunkt erwartet den Key direkt im Authorization-Header, ohne "Bearer ".
func zaiUsage(ctx context.Context, file string) (usageData, error) {
	key := readString(file)
	if key == "" {
		return usageData{}, reason{code: "nokey"}
	}
	var res zaiLimits
	if err := usageGet(ctx, "https://api.z.ai/api/monitor/usage/quota/limit", key, reason{code: "badkey"}, &res); err != nil {
		return usageData{}, err
	}
	return res.data()
}

type zaiLimits struct {
	Code    int  `json:"code"`
	Success bool `json:"success"`
	Data    struct {
		Level  string `json:"level"`
		Limits []struct {
			Type       string          `json:"type"`
			Unit       int             `json:"unit"`
			Number     int             `json:"number"`
			Percentage *num            `json:"percentage"`
			NextReset  json.RawMessage `json:"nextResetTime"`
		} `json:"limits"`
	} `json:"data"`
}

func zaiWindows(note string) usageData {
	return usageData{Windows: []usageWindow{missing("5h", note), missing("1w", note)}}
}

func (res zaiLimits) data() (usageData, error) {
	// Auch HTTP 200 kann einen Fehler enthalten. Freitext bleibt beim Anbieter.
	switch res.Code {
	case 401, 403:
		return usageData{}, reason{code: "badkey"}
	case 429:
		return usageData{}, reason{"busy", true}
	case 0:
		return usageData{}, errAnswer
	}
	if !res.Success || res.Code != 200 {
		return usageData{}, reason{"error:Z.AI", true}
	}
	if res.Data.Limits == nil {
		return usageData{}, errAnswer
	}
	d := zaiWindows(notReported)
	switch level := strings.ToLower(res.Data.Level); level {
	case "lite", "pro", "max":
		d.Plan = planName(level)
	}
	for _, l := range res.Data.Limits {
		if l.Type != "CREDIT_LIMIT" && l.Type != "TOKENS_LIMIT" {
			continue // insbesondere kein monatliches MCP-Kontingent
		}
		var w *usageWindow
		switch {
		case l.Unit == 3 && l.Number == 5:
			w = &d.Windows[0]
		case l.Unit == 6 && (l.Number == 1 || l.Number == 7):
			w = &d.Windows[1]
		default:
			continue
		}
		if l.Percentage == nil || *l.Percentage < 0 || *l.Percentage > 100 {
			continue
		}
		w.Used, w.Note = *l.Percentage, ""
		// Millisekunden seit 1970, vor dem ersten Verbrauch teils leer.
		var ms int64
		if json.Unmarshal(l.NextReset, &ms) == nil && ms > 0 {
			w.Reset = ms
		}
	}
	if !d.Windows[0].Used.ok() && !d.Windows[1].Used.ok() {
		return d, reason{code: "nolimits"} // u. a. bei leerer Liste im Team-Plan
	}
	return d, nil
}

// openRouterUsage liest Ausgaben und Limit des Keys, alle Beträge in USD.
func openRouterUsage(ctx context.Context, file string) (usageData, error) {
	key := readString(file)
	if key == "" {
		return usageData{}, reason{code: "nokey"}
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
	if err := usageGet(ctx, "https://openrouter.ai/api/v1/key", "Bearer "+key, reason{code: "badkey"}, &res); err != nil {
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
		c.Period, next = "day", time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	case "weekly":
		c.Period, next = "week", time.Date(year, month, day+7-(int(now.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
	case "monthly":
		c.Period, next = "month", time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)
	default:
		return usageData{Credit: c}, nil
	}
	c.Reset = next.UnixMilli()
	return usageData{Credit: c}, nil
}

// ---------------------------------------------------------------- Sammler

// collector misst im Hintergrund und legt fertiges JSON bereit. Anfragen
// lösen dadurch nie selbst eine Messung aus. Nur die Prozessliste entsteht auf Anfrage,
// siehe processReader.
type collector struct {
	host     string
	services []*service
	usage    []*provider

	json atomic.Pointer[[]byte]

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
	tick := time.NewTicker(slowEvery)
	defer tick.Stop()
	var modules []memModule
	_, board := parseModules("")
	started := time.Now()
	for {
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
		if s.cpu.ok() && (!peak.ok() || s.cpu > peak) {
			peak = s.cpu
		}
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
	c.json.Store(&b)
}

// ---------------------------------------------------------------- HTTP

func cspHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// buildPage setzt die Seite zusammen, dazu die Richtlinie, was sie laden darf: nur
// genau dieses CSS und JavaScript, nichts von außen. In der Demo steht beides in
// der Datei, und statt des Servers liefert demoJS die Werte.
func buildPage(demo, withTerminal bool, mode chatMode) (page []byte, csp string) {
	return buildPageOpts(demo, withTerminal, mode, false, "disabled")
}

func buildPageOpts(demo, withTerminal bool, mode chatMode, settingsLive bool, logState string) (page []byte, csp string) {
	dataURI := func(mime string, data []byte) string {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	svg := func(s string) string { return dataURI("image/svg+xml", []byte(s)) }
	font := func(name, note string, glyphs map[rune]*dotGlyph) string {
		return dataURI("font/woff", dotFont(name, note, glyphs))
	}
	glyphs, icons := dotGlyphs()
	settingsAPI, logAPI, sessionAPI := `''`, `''`, `''`
	if !demo && settingsLive {
		settingsAPI = `'api/settings'`
	}
	if !demo && logState == "live" {
		logAPI = `'api/log'`
		sessionAPI = `'api/session'`
	}
	if demo {
		logState = "demo"
	}
	fill := strings.NewReplacer(append(append(icons, logoSVGs()...), "/*VERSION*/", html.EscapeString(version),
		"/*FONT*/", font("LilDots", "", glyphs), "/*FONT-ZH*/", font("LilDotsZH", hanNote, hanGlyphs(hanZH)), "/*FONT-JA*/", font("LilDotsJA", hanNote, hanGlyphs(hanJA)),
		"/*LANGS*/", langJS(), "/*NOSCRIPT*/", noscriptHTML(),
		"/*SETTINGS-API*/", settingsAPI, "/*LOG-API*/", logAPI, "/*SESSION-API*/", sessionAPI, "/*LOG-STATE*/", `'`+logState+`'`,
		"/*LOGO-LIGHT*/", svg(logoSVG(logoLight, 1)), "/*LOGO-DARK*/", svg(logoSVG(logoDark, 1)),
		"/*ICON-LIGHT*/", svg(logoSVG(logoLight, faviconGrow)), "/*ICON-DARK*/", svg(logoSVG(logoDark, faviconGrow)))...)
	base, css, js := pageHTML, styleCSS, scriptJS
	chatHTML, chatJS := chatPage(mode, demo)
	base = strings.Replace(base, "<!--CHAT-->", chatHTML, 1)
	js = strings.Replace(js, "/*CHAT-CODE*/", chatJS, 1)
	css += chatCSS
	frame := ""
	if withTerminal || demo {
		base = strings.Replace(base, "<!--TERMINAL-NAV-->", terminalNav, 1)
		base = strings.Replace(base, "<!--TERMINAL-->", terminalHTML(demo), 1)
		css += terminalCSS
		js = strings.Replace(js, "/*TERMINAL-CODE*/", terminalScript(demo), 1)
		if !demo {
			frame = "; frame-src 'self'"
		}
	}
	css, js = fill.Replace(css), fill.Replace(js)
	head, connect, scripts, styles := "", "'self'", cspHash(js), cspHash(css)
	if demo {
		// Die netzlose Demo bleibt auch direkt vom Dateisystem aus benutzbar.
		// xterm.js erzeugt beim Zeichnen dynamische Styles für Farbe und Größe.
		ttyCSS, ttyJS := terminalAssets()
		css += ttyCSS
		styles = "'unsafe-inline'"
		js = ttyJS + "\n" + js
		connect, scripts = "'none'", cspHash(demoJS)+" "+cspHash(js)
	}
	csp = "default-src 'none'; connect-src " + connect + "; img-src data:; font-src data:; style-src " + styles +
		"; script-src " + scripts + "; base-uri 'none'; form-action 'none'" + frame
	if demo {
		head = `<meta http-equiv="Content-Security-Policy" content="` + csp + "\">\n<script>" + demoJS + "</script>\n"
	} else {
		csp += "; frame-ancestors 'none'" // gilt nur als HTTP-Header
	}
	page = []byte(strings.NewReplacer("/*HEAD*/", head, "/*CSS*/", css, "/*JS*/", js).Replace(fill.Replace(base)))
	return page, csp
}

func newHandler(c *collector, fw *firmwareService, types *typeCounter, terminal *terminalServer, chat *chatServer) http.Handler {
	return makeHandler(c, fw, types, terminal, chat, "")
}

func makeHandler(c *collector, fw *firmwareService, types *typeCounter, terminal *terminalServer, chat *chatServer, settingsHost string) http.Handler {
	mode := chatDisabled
	if chat != nil {
		mode = chatBlocked
	}
	mux := http.NewServeMux()
	var gate *terminalServer
	if chat != nil {
		mode = chatLive
		gate = &chat.gate
		mux.HandleFunc("POST /api/chat/login", chat.handleLogin)
		mux.Handle("GET /api/chat", chat)
	}
	if terminal != nil {
		gate = terminal
		mux.HandleFunc("GET /api/terminal/sessions", terminal.handleList)
		mux.HandleFunc("POST /api/terminal/sessions", terminal.handleStart)
		mux.HandleFunc("DELETE /api/terminal/sessions/", terminal.handleDelete)
		mux.Handle("GET /api/terminal", terminal)
		mux.Handle("GET /terminal.html", terminal.renderer())
	}
	var auth *authStore
	if chat != nil && chat.auth != nil {
		auth = chat.auth
	} else if terminal != nil && terminal.auth != nil {
		auth = terminal.auth
	}
	if gate != nil && auth != nil {
		mux.HandleFunc("GET /api/session", auth.handleStatus(gate))
		mux.HandleFunc("PUT /api/session/duration", auth.handleDuration(gate))
		mux.HandleFunc("POST /api/logout", auth.handleLogout(gate))
	}
	var audit *auditLog
	if auth != nil && auth.audit != nil {
		audit = auth.audit
	}
	if gate != nil && auth != nil && audit != nil {
		mux.HandleFunc("GET /api/log", audit.handleGet(gate, auth))
	}
	settingsGate := gate
	if settingsGate == nil {
		settingsGate = &terminalServer{host: settingsHost}
	}
	var settings *settingsStore
	if fw != nil && fw.settings != nil {
		settings = fw.settings
		mux.HandleFunc("GET /api/settings", settings.handleGet(settingsGate))
		mux.HandleFunc("PUT /api/settings", settings.handlePut(settingsGate))
	}
	defaultLogState := "disabled"
	if gate != nil && auth != nil && audit != nil {
		defaultLogState = "blocked"
	}
	defaultMode := chatDisabled
	if chat != nil {
		defaultMode = chatBlocked
	}
	defaultPage, defaultCSP := buildPageOpts(false, false, defaultMode, false, defaultLogState)
	directLogState := "disabled"
	if gate != nil && auth != nil && audit != nil {
		directLogState = "live"
	}
	directPage, directCSP := buildPageOpts(false, terminal != nil, mode, settings != nil, directLogState)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, csp := defaultPage, defaultCSP
		if _, allowed := settingsGate.peer(r); allowed {
			page, csp = directPage, directCSP
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		w.Write(page)
	})
	mux.HandleFunc("GET /"+licenseFile, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, hanLicense)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		b := c.json.Load()
		if b == nil {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "first measurement is running", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(*b)
	})
	mux.Handle("GET /api/processes", &processReader{})
	drives := &driveReader{results: fw.results, types: types, read: func() ([]drive, []raidArray) {
		list := readDrives("")
		c.mu.Lock()
		fs := c.fs
		c.mu.Unlock()
		return list, readArrays("", fs)
	}}
	mux.Handle("GET /api/drives", drives)
	mux.HandleFunc("GET /api/drives/alerts", drives.alerts)
	mux.HandleFunc("GET /api/firmware", fw.status)
	mux.HandleFunc("PUT /api/firmware/schedule", fw.write)
	mux.HandleFunc("POST /api/firmware/check", fw.write)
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
		log.Printf("LilDashBoard is running on %s://%s", scheme, addr)
		return
	}
	port := strconv.Itoa(tcp.Port)
	log.Printf("LilDashBoard is running on %s://localhost:%s", scheme, port)
	// Verbindet nicht, sondern ermittelt nur die eigene Adresse im lokalen Netz.
	if conn, err := net.Dial("udp", "192.0.2.1:9"); err == nil {
		log.Printf("On your network: %s://%s", scheme, net.JoinHostPort(conn.LocalAddr().(*net.UDPAddr).IP.String(), port))
		conn.Close()
	}
}

func run() error {
	addr := flag.String("addr", ":6067", "address and port, for example :8080 or 127.0.0.1:6067")
	cert := flag.String("cert", "", "TLS certificate (PEM), only together with -key")
	key := flag.String("key", "", "TLS key (PEM), only together with -cert")
	file := flag.String("services", "", "JSON `file` with your services (optional)")
	home, _ := os.UserHomeDir()
	env := func(name, fallback string) string {
		if v := os.Getenv("LILDASHBOARD_" + name); v != "" {
			return v
		}
		return fallback
	}
	agy := flag.String("agy", env("AGY", "agy"), "agy `program` for AI usage and LilChat, name or path; \"off\" disables it")
	codex := flag.String("codex", env("CODEX", "codex"), "codex `program` for the AI usage, name or path; \"off\" disables it")
	claude := flag.String("claude", env("CLAUDE", home+"/.claude/.credentials.json"), "login `file` of Claude Code, read only; \"off\" disables it")
	zai := flag.String("zai", env("ZAI", home+"/.config/lildashboard/zai.key"), "`file` with the Z.AI Coding Plan key; \"off\" disables it")
	router := flag.String("openrouter", env("OPENROUTER", home+"/.config/lildashboard/openrouter.key"), "`file` with the OpenRouter key; \"off\" disables it")
	count := flag.String("filetypes", "ssd", "count space per file type on \"ssd\" drives, on \"all\" local drives (wakes sleeping HDDs) or \"off\"")
	firmware := flag.String("firmware", "lvfs", "firmware check against the \"lvfs\" catalog, which it downloads when you run or schedule a check, or \"off\"")
	enableChat := flag.Bool("chat", false, "enable private LilChat with OpenCode, Codex, Claude Code and agy (use HTTPS or Tailscale)")
	enableTerminal := flag.Bool("terminal", false, "enable the private web terminal (use HTTPS or Tailscale)")
	sshPort := flag.Int("terminal-port", 22, "local SSH port for -terminal")
	hostKey := flag.String("terminal-host-key", "/etc/ssh/ssh_host_ed25519_key.pub", "trusted public SSH host key file for -terminal")
	terminalHost := flag.String("terminal-host", "", "also allow this exact DNS name for direct terminal and chat access")
	demo := flag.String("demo", "", "write a static demo with made-up values to this `directory` and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unknown argument %q", flag.Arg(0))
	}
	if *showVersion {
		fmt.Println("LilDashBoard v" + version)
		return nil
	}
	if *demo != "" {
		return writeDemo(*demo)
	}
	if (*cert == "") != (*key == "") {
		return errors.New("-cert and -key must be used together")
	}
	if !slices.Contains([]string{"ssd", "all", "off"}, *count) {
		return errors.New("-filetypes must be ssd, all or off")
	}
	if *firmware != "lvfs" && *firmware != "off" {
		return errors.New("-firmware must be lvfs or off")
	}
	var audit *auditLog
	if filepath.IsAbs(home) {
		var err error
		audit, err = openAudit(home)
		if err != nil {
			return fmt.Errorf("log: %w", err)
		}
		defer audit.close()
	}
	settings := newSettingsStore(home, audit)
	var auth *authStore
	if *enableChat || *enableTerminal {
		var err error
		auth, err = openAuthWithStores(home, *enableChat, *enableTerminal, settings, audit)
		if err != nil {
			return fmt.Errorf("session: %w", err)
		}
		defer auth.close()
	}
	var chat *chatServer
	if *enableChat {
		var err error
		chat, err = newChat(*terminalHost, home, *router, *zai, *agy, *codex, *claude, auth)
		if err != nil {
			return fmt.Errorf("chat: %w", err)
		}
		defer chat.close()
		if *cert == "" {
			log.Print("Warning: HTTP sends chat login and messages in clear text. Use HTTPS or Tailscale.")
		}
	}
	var terminal *terminalServer
	if *enableTerminal {
		var err error
		terminal, err = newTerminal(*sshPort, *hostKey, *terminalHost, auth)
		if err != nil {
			return fmt.Errorf("terminal: %w", err)
		}
		defer terminal.close()
		if *cert == "" {
			log.Print("Warning: HTTP sends terminal input, including passwords, in clear text. Use HTTPS or Tailscale.")
		}
	}
	if chat != nil && terminal != nil {
		chat.migrateSSH = terminal.migrateOwner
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
	usage := usageProviders(*agy, *codex, *claude, *zai, *router)
	c := newCollector(services, usage)
	go c.runSlow(ctx)
	go c.run(ctx)
	for _, s := range services {
		go s.run(ctx)
	}
	for _, p := range usage {
		go p.run(ctx)
	}

	var check func(context.Context, time.Time) firmwareResult
	if *firmware == "lvfs" {
		cache := ""
		if dir, err := os.UserCacheDir(); err == nil {
			cache = filepath.Join(dir, "lildashboard", "lvfs.json")
		}
		check = newCatalog(cache).check
	}
	fw := newFirmwareWithStore(ctx, settings, audit, check)
	if check != nil {
		go fw.run()
	}
	var types *typeCounter
	if *count != "off" {
		types = newTypeCounter(ctx, *count == "all")
	}
	server := &http.Server{
		Handler:           makeHandler(c, fw, types, terminal, chat, *terminalHost),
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
		log.Fatal("Error: ", err)
	}
}

// ---------------------------------------------------------------- Oberfläche

// logoColors sind die Logofarben eines Farbschemas, abgestimmt auf styleCSS.
type logoColors struct {
	load [5]string // --g1 bis --g5
	rest string    // Ringteil ohne Last
	hand string    // Zeiger und Nabe
	core string    // Nabenkern
}

var (
	logoLight = logoColors{[5]string{"#0e9149", "#4f8f14", "#b08800", "#d95d00", "#c90c2c"}, "#46a983", "#07291c", "#178260"}
	logoDark  = logoColors{[5]string{"#2ed573", "#86dc4c", "#efd832", "#ff922b", "#ff2e44"}, "#2b8e6a", "#ffffff", "#3fd6a0"}
)

// In Originalgröße sind die Punkte als Favicon bei 16 und 32 px zu dünn.
const faviconGrow = 1.4

// logoMix liefert die Lastfarbe an der Stelle t von 0 bis 1.
func logoMix(load [5]string, t float64) string {
	i := min(3, int(t*4))
	f := t*4 - float64(i)
	var a, b [3]int
	fmt.Sscanf(load[i], "#%02x%02x%02x", &a[0], &a[1], &a[2])
	fmt.Sscanf(load[i+1], "#%02x%02x%02x", &b[0], &b[1], &b[2])
	for k := range a {
		a[k] = int(math.Round(float64(a[k]) + f*float64(b[k]-a[k])))
	}
	return fmt.Sprintf("#%02x%02x%02x", a[0], a[1], a[2])
}

// logoSVG ist der Punkt-Tacho, außen herum transparent. Winkel laufen im
// Uhrzeigersinn ab rechts, die Last von 135° über 210° bis zum Zeiger.
// grow vergrößert nur die Punkte, nicht die Form.
func logoSVG(c logoColors, grow float64) string {
	var s strings.Builder
	s.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">`)
	dot := func(r, deg, size float64, color string) {
		sin, cos := math.Sincos(deg * math.Pi / 180)
		fmt.Fprintf(&s, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, 256+r*cos, 256+r*sin, size*grow, color)
	}
	const size = 11.5
	for _, ring := range []struct {
		r    float64
		dots int
	}{{232, 56}, {196, 48}, {160, 40}} {
		for i := range ring.dots {
			deg := 360 * float64(i) / float64(ring.dots)
			color := c.rest
			if past := math.Mod(deg-135+360, 360); past <= 210 {
				color = logoMix(c.load, past/210)
			}
			dot(ring.r, deg, size, color)
		}
	}
	for i, r := range []float64{58, 90, 120, 148} {
		dot(r, -15, float64(13-i), c.hand)
	}
	dot(0, 0, 2.1*size, c.hand)
	dot(0, 0, size, c.core)
	s.WriteString(`</svg>`)
	return s.String()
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
∞ - - - .##.##. #..#..# #..#..# .##.##.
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
bubble ..#######.. .#.......#. #.........# #..#.#.#..# #.........# .#.......#. ..#######.. ....#...... ...#....... ..#........ ...........
zen ########### #.........# #.#######.# #.#.....#.# #.#.....#.# #.#.....#.# #.#.....#.# #.#.....#.# #.#######.# #.........# ###########
expand #####.##### #.........# #.........# #.........# #.........# ........... #.........# #.........# #.........# #.........# #####.#####
shrink ....#.#.... ....#.#.... ....#.#.... ....#.#.... #####.##### ........... #####.##### ....#.#.... ....#.#.... ....#.#.... ....#.#....
prompt ........... ########### #.........# #.#.......# #..#......# #...#.....# #..#......# #.#..####.# #.........# ########### ...........
warning .....#..... ....#.#.... ....#.#.... ...#...#... ...#.#.#... ..#..#..#.. ..#..#..#.. .#.......#. .#...#...#. #.........# ###########
chip ...#.#.#... ...#.#.#... ..#######.. ###.....### ..#.###.#.. ###.###.### ..#.###.#.. ###.....### ..#######.. ...#.#.#... ...#.#.#...
cores ..#..#..#.. .#########. .#.......#. ##.....#.## .#...#.#.#. .#...#.#.#. ##.#.#.#.## .#.#.#.#.#. .#.......#. .#########. ..#..#..#..
drives .#########. #.........# #...###...# #..#...#..# #.#.....#.# #.#..#..#.# #.#.....#.# #..#...#..# #...###...# #.........# .###..####.
list ###........ #.#.####### ###........ ........... ###........ #.#.#####.. ###........ ........... ###........ #.#.###.... ###........
search ..#####.... .##...##... ##.....##.. #.......#.. #.......#.. #.......#.. ##.....##.. .##...##... ..#######.. ........##. .........##
stack .....#..... ...##.##... .##.....##. #.........# .##.....##. #..##.##..# .##..#..##. #..##.##..# .##..#..##. ...##.##... .....#.....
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
gear ....###.... .##.###.##. .#########. ..##...##.. ###.....### ###.....### ###.....### ..##...##.. .#########. .##.###.##. ....###....
sun .....#..... .#...#...#. ..#.....#.. ....###.... ...#...#... ##.#...#.## ...#...#... ....###.... ..#.....#.. .#...#...#. .....#.....
moon ....##..... ..###...... .###....... .##........ ###........ ###.......# ####.....## .#####.###. .#########. ..#######.. ....###....
screen ........... ########### #.........# #.........# #.........# #.........# #.........# ########### .....#..... ..#######.. ...........
clock ...#####... .##.....##. .#...#...#. #....#....# #....#....# #....#....# #.....#...# #......#..# .#.......#. .##.....##. ...#####...
`

// dotLogos sind die Anbieterlogos als Raster aus 24 x 24 Punkten, in Seite und
// JavaScript als /*logo-codex*/ und so weiter.
const dotLogos = `
agy ........................ ...........##........... ...........##........... ...........##........... ..........####.......... ..........####.......... .........######......... ........########........ .......##########....... ......############...... ....################.... .######################. .######################. ....################.... ......############...... .......##########....... ........########........ .........######......... ..........####.......... ..........####.......... ...........##........... ...........##........... ...........##........... ........................
codex ........#####........... ......############...... .....##.....########.... .....#.....###....###... ....##...###........##.. ...###..##....###...##.. .#####..#....#####...#.. .##.##..#..###...#####.. ##..##..#######....###.. ##..##..###..###....###. ##..##..#......###...##. ##..##..#......#####..## ##...####......#..##..## .##...####....##..##..## .###....###..###..##..## ..####....######..##..## ..#.###..####..#..##.##. ..#...#####....#..####.. ..##....#....###..###... ...##......####...##.... ...###....###....##..... ....########....###..... ..........########...... ............####........
claude ......##................ .....####....##......... ......###....##......... ......####...##...###... .......###...##..####... ..###..####.###.####.... ..####..###.##.####..... ...#####.#####.####..... .....#############...... ......###########.....#. ........################ ########.#############.. .#################...... .........##############. .......#########..###### .....####.#######.....#. ....###..##.#######..... ...###..##.##.######.... ...#...###.##..##.###... .......##..##..###..#... ......##...##...###..... .....##....##....##..... ..........###........... ...........#............
zai ........................ ........................ .....############..####. ....############..#####. ...############..#####.. ..############..#####... ...............#####.... ..............#####..... .............#####...... ............#####....... ...........#####........ ..........#####......... .........#####.......... ........#####........... .......#####............ ......#####............. .....#####.............. ....#####............... ...#####..############.. ..#####..############... .#####..############.... .####..############..... ........................ ........................
openrouter ........................ ........................ ........................ .......#############.... ....##################.. ...####################. ..#####################. .#####.....############# .####.......############ ####.........########### ####.........##########. ####.........##########. ####.........#########.. ####.........#######.... ####.........#######.... .####.......#########... .#####.....###########.. ..#####################. ...##################### ....#################### .......################. ........................ ........................ ........................
`

// logoSVGs liefert Paare aus Platzhalter und SVG. Jeder Punkt ist ein Strich der
// Länge null mit runden Enden. Codex und Z.AI nutzen die Textfarbe, die Verläufe von
// Gemini stammen aus dem Originallogo mit demselben 24er-Raster.
func logoSVGs() (pairs []string) {
	paints := map[string][]string{
		"agy":        {"#3186ff", "url(#gem-g)", "url(#gem-r)", "url(#gem-y)"},
		"codex":      {"currentColor"},
		"claude":     {"#d97757"},
		"zai":        {"currentColor"},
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
// genau 2px auseinander und damit scharf auf dem Pixelraster. note ist der
// Urheber- und Lizenzhinweis in der Schrift oder leer.
func dotFont(family, note string, glyphs map[rune]*dotGlyph) []byte {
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
	}{{1, family}, {2, "Regular"}, {4, family}, {6, family}}
	if note != "" {
		names = append(names, names[3])
		copy(names[1:], names) // die Kennungen müssen aufsteigen
		names[0].id, names[0].text = 0, note
	}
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

// Texte stehen in den Sprachdateien: data-t nennt den Schlüssel für den Inhalt,
// data-t-label den für aria-label und data-t-tip den für den Hinweis.
const pageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
/*HEAD*/<meta name="viewport" content="width=device-width, initial-scale=1">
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
<span class="conn" id="conn"><span role="status"><i class="led wait"></i><span></span></span> <span id="age"></span></span>
</header>
<nav data-t-label="views">
<a href="#dashboard" data-t-tip="dashboard"><i class="ic" aria-hidden="true">/*gauge*/</i><span data-t="dashboard"></span></a>
<a href="#system" data-t-tip="system"><i class="ic" aria-hidden="true">/*cores*/</i><span data-t="system"></span></a>
<a href="#processes" data-t-tip="processes"><i class="ic" aria-hidden="true">/*list*/</i><span data-t="processes"></span></a>
<a href="#drives" data-t-tip="drives"><i class="ic" aria-hidden="true">/*drives*/</i><span data-t="drives"></span></a>
<a href="#usage" data-t-tip="usage"><i class="ic" aria-hidden="true">/*usage*/</i><span data-t="usage"></span></a>
<a href="#chat" data-t-tip="chat"><i class="ic" aria-hidden="true">/*bubble*/</i><span data-t="chat"></span></a>
<!--TERMINAL-NAV--><a href="#settings" data-t-tip="settings"><i class="ic" aria-hidden="true">/*gear*/</i><span data-t="settings"></span></a>
</nav>
<main id="main">
<div class="head"><h1></h1><span id="host"><span></span><span></span><span id="version">&nbsp;· v/*VERSION*/</span></span><div class="scale" role="img" data-t-label="scale"><span></span><i></i><span></span></div></div>
<noscript>/*NOSCRIPT*/</noscript>
<div class="row machine" id="system" hidden>
<div class="col">
<section class="card duo"><div class="gauge hero" id="sys-cpu"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*chip*/</i><span data-t="cpu"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p><p class="more last"></p></div><div class="spec" id="sys-spec"><p class="model own"></p><dl></dl></div></section>
<section class="card" id="sys-cores"><div class="bar"><h2><i class="ic" aria-hidden="true">/*cores*/</i><span data-t="cores.title"></span></h2><p class="meta"></p></div><div class="groups"></div></section>
<section class="card trend" id="sys-cputrend"><div class="bar"><h2><i class="ic" aria-hidden="true">/*chart*/</i><span data-t="trend.cpu"></span></h2><p class="meta"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
</div>
<div class="col">
<section class="card gauge hero" id="sys-ram"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*ram*/</i><span data-t="ram"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p><p class="more last"></p></section>
<section class="card" id="sys-split"><div class="bar"><h2><i class="ic" aria-hidden="true">/*stack*/</i><span data-t="split"></span></h2><p class="meta"></p></div><div class="tube"><canvas class="plot" aria-hidden="true"></canvas></div><dl></dl><p class="swap"><span data-t="swap"></span><i class="pips"></i><span></span></p></section>
<section class="card" id="sys-modules"><div class="bar"><h2><i class="ic" aria-hidden="true">/*ram*/</i><span data-t="modules"></span></h2></div><p class="kit"></p><p class="more"></p><p class="more"></p><div class="mods"></div><dl></dl></section>
<section class="card trend" id="sys-ramtrend"><div class="bar"><h2><i class="ic" aria-hidden="true">/*chart*/</i><span data-t="trend.ram"></span></h2></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
</div>
</div>
<div class="row tasks" id="processes" hidden>
<section class="card sums" id="task-sums"><div class="sum"><h3 data-t="processes"></h3><p class="big"></p><p></p></div><div class="sum"><h3 data-t="task.threads"></h3><p class="big"></p><p></p></div><div class="sum"><h3 data-t="cpu"></h3><p class="big"></p><p></p></div><div class="sum"><h3 data-t="ram"></h3><p class="big"></p><p></p></div></section>
<section class="card">
<div class="tools"><div class="find"><i class="ic" aria-hidden="true">/*search*/</i><input id="task-find" type="search" maxlength="64" autocomplete="off" autocapitalize="off" spellcheck="false" enterkeyhint="search" data-t-label="search"><span id="task-hits" role="status"></span><button type="button" id="task-clear" data-t-label="search.clear" hidden>×</button></div>
<button type="button" id="task-kernel" data-t-tip="task.kernel"><i class="led"></i><span></span></button><p class="hint"></p></div>
<div id="task-table" role="table" data-t-label="processes"><div class="cols" role="row"></div><div class="pool" role="rowgroup"></div></div>
<p id="task-note" hidden></p>
</section>
</div>
<div class="row" id="drives" hidden>
<p id="drive-note" class="card" role="status"><i aria-hidden="true"></i><span></span></p>
<div id="drive-list"></div>
<section class="card firmware" id="fw-drives">
<div class="fw-head"><h2 data-t="fw.title"></h2><a href="#settings" data-t="fw.schedule"></a><button type="button" class="fw-action" id="fw-check" data-t="fw.check" disabled></button></div>
<dl class="fw-times"></dl>
<p class="fw-note" role="status"></p>
<p class="fw-message" role="status"></p>
</section>
<p id="drive-hint" data-t="drive.hint" hidden></p>
<p id="types-hint" hidden><span data-t="types.hint"></span> <span data-t="types.option"></span></p>
</div>
<div class="row usage" id="usage" hidden></div>
<!--CHAT--><!--TERMINAL--><div id="settings" hidden>
<section id="fw-settings" class="card firmware">
<div class="fw-head"><h2 data-t="fw.title"></h2><a href="#drives" data-t="drives"></a></div>
<dl class="fw-times"></dl>
<fieldset id="fw-fields" disabled data-t-label="fw.schedule">
<label><span data-t="fw.schedule"></span><select id="fw-mode">
<option value="off" data-t="fw.off"></option>
<option value="daily" data-t="fw.daily"></option>
<option value="dailyAt" data-t="fw.dailyAt"></option>
<option value="weekly" data-t="fw.weekly"></option>
<option value="monthly" data-t="fw.monthly"></option>
</select></label>
<label hidden><span data-t="fw.time"></span><input id="fw-time" type="time" value="09:00" required></label>
<label hidden><span data-t="fw.day"></span><select id="fw-day"></select></label>
<div id="fw-week" role="group" data-t-label="fw.weekdays" hidden></div>
<button type="button" class="fw-action" id="fw-save" data-t="fw.save" disabled></button>
</fieldset>
<p class="fw-note" role="status"></p>
<p class="fw-message" role="status"></p>
</section>
<section class="card looks"><h2 data-t="look"></h2><p class="hint" data-t="look.hint"></p>
<div role="group" data-t-label="look">
<button type="button" data-choice="light"><canvas aria-hidden="true"></canvas><span><i class="ic" aria-hidden="true">/*sun*/</i><b data-t="light"></b></span></button>
<button type="button" data-choice="dark"><canvas aria-hidden="true"></canvas><span><i class="ic" aria-hidden="true">/*moon*/</i><b data-t="dark"></b></span></button>
<button type="button" data-choice="system"><canvas aria-hidden="true"></canvas><span><i class="ic" aria-hidden="true">/*screen*/</i><b data-t="auto"></b></span></button>
</div></section>
<section class="card langs"><h2 data-t="lang"></h2><p class="hint" data-t="lang.hint"></p>
<div class="pair" role="group" data-t-label="lang"><button type="button" data-lang="system" data-t="auto"></button></div></section>
<p id="settings-note" class="settings-note" role="status"></p>
<section id="activity-log" class="card audit">
<div class="log-head"><h2 data-t="log.title"></h2><div class="log-tools"><div id="log-filters" role="group" data-t-label="log.title" hidden></div><button type="button" class="fw-action" id="log-refresh" data-t="log.refresh" hidden></button></div></div>
<p class="log-hint" data-t="log.hint"></p>
<p class="log-note" role="status"></p>
<div id="log-list" class="log-list" hidden></div>
</section>
<footer><span>LilDashBoard</span><a href="OFL.txt" data-t="font"></a><span>v/*VERSION*/</span></footer>
</div>
<div id="dashboard">
<a class="card" id="drive-alerts" href="#drives" hidden><i class="ic" aria-hidden="true">/*warning*/</i><div><b data-t="drives"></b><span></span></div><i class="ic" aria-hidden="true">→</i></a>
<div class="row gauges">
<section class="card gauge" id="cpu"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*chip*/</i><span data-t="cpu"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="ram"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*ram*/</i><span data-t="ram"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="disk"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*disk*/</i><span data-t="disk"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
<section class="card gauge" id="temp"><canvas class="plot" aria-hidden="true"></canvas><h2><i class="ic" aria-hidden="true">/*temp*/</i><span data-t="temp"></span></h2><p class="value">—</p><p class="sub"></p><p class="more"></p></section>
</div>
<div class="row charts">
<section class="card" id="history"><div class="bar"><h2><i class="ic" aria-hidden="true">/*chart*/</i><span data-t="cpuram"></span></h2><p class="meta" data-t="layers"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
<section class="card rate" id="network"><div class="bar"><h2><i class="ic" aria-hidden="true">/*net*/</i><span></span></h2><p class="meta"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
<section class="card rate" id="diskio"><div class="bar"><h2><i class="ic" aria-hidden="true">/*diskio*/</i><span></span></h2><p class="meta"></p></div><canvas class="plot" role="img" tabindex="0"></canvas></section>
</div>
<div class="row bottom" id="bottom">
<section class="card" id="storage"><h2><i class="ic" aria-hidden="true">/*storage*/</i><span data-t="storage"></span></h2><div class="fslist"></div></section>
<section class="card" id="server"><h2><i class="ic" aria-hidden="true">/*server*/</i><span data-t="server"></span></h2>
<dl><div><dt data-t="uptime"></dt><dd id="uptime">—</dd></div><div><dt data-t="load"></dt><dd id="load">—</dd></div><div><dt data-t="processes"></dt><dd id="procs">—</dd></div><div><dt data-t="containers"></dt><dd id="containers">—</dd></div></dl></section>
<div class="services" id="services"></div>
</div>
<a class="card brief" id="brief" href="#usage" hidden><div class="bar"><h2><i class="ic" aria-hidden="true">/*usage*/</i><span data-t="usage"></span></h2><p class="meta"><span><span data-t="details"></span> <i class="ic" aria-hidden="true">→</i></span></p></div><div class="cells"></div></a>
</div>
</main>
<div id="cursor" hidden></div>
<div id="tip" hidden></div>
</body>
</html>
`

// Farben, Maße und Schriftgrößen stammen aus dem Penpot-Entwurf "Dotted 3D".
// --g0 bis --g5 sind die Stützpunkte der Auslastungsskala bei 0, 15, 35, 55, 75
// und 95 %. --t0 bis --t6 sind die Dateitypen, auch bei Rot-Grün-Schwäche zu
// unterscheiden. JavaScript liest alle Farben von hier und setzt --p und --big, den
// Punktabstand von Text und Überschrift, auf ganze Gerätepixel.
const styleCSS = `
@font-face{font-family:LilDots;src:url(/*FONT*/) format("woff");font-display:block}
@font-face{font-family:LilDotsZH;src:url(/*FONT-ZH*/) format("woff");font-display:block}
@font-face{font-family:LilDotsJA;src:url(/*FONT-JA*/) format("woff");font-display:block}
:root,[data-theme=light]{--p:2px;--big:3px;--bg:#eef0f8;--panel:#fff;--line:#dfe2f0;--text:#121738;--muted:#454d70;--free:#c3c8e0;--accent:#0f7a55;--on-accent:#fff;--nav:#d5efe3;--system:#0f766e;--led:#0c8c6c;
--s0:#06503f;--s1:#1a9e96;--s2:#15803d;--s3:#0b7f99;--g0:#078a52;--g1:#0e9149;--g2:#4f8f14;--g3:#b08800;--g4:#d95d00;--g5:#c90c2c;
--t0:#a3106f;--t1:#3b7eff;--t2:#8a3f00;--t3:#0b8a78;--t4:#a89507;--t5:#6d22cf;--t6:#949ab4;--shadow:0 8px 20px rgba(60,70,130,.16);color-scheme:light}
[data-theme=dark]{--bg:#000;--panel:#0e0e0e;--line:#272727;--text:#fff;--muted:#b0b0b0;--free:#3a3a3a;--accent:#3fd6a0;--on-accent:#04180f;--nav:#122c22;--system:#5eead4;--led:#3fe0b8;
--s0:#1fc7b0;--s1:#b5f5d0;--s2:#35b96a;--s3:#8beaf2;--g0:#1fc977;--g1:#2ed573;--g2:#86dc4c;--g3:#efd832;--g4:#ff922b;--g5:#ff2e44;
--t0:#ff5fc0;--t1:#4f7cff;--t2:#ff8a2b;--t3:#51e6cc;--t4:#f0d43a;--t5:#b98cff;--t6:#8c8c8c;--shadow:0 0 0 transparent;color-scheme:dark}
*{box-sizing:border-box;margin:0;padding:0}
[hidden]{display:none!important}
html{background:var(--bg);-webkit-text-size-adjust:100%;text-size-adjust:100%}
/* Eigene Ebenen schalten die Subpixel-Glättung ab, sie gäbe den Punkten farbige Säume. */
header,nav,main,#tip{will-change:transform}
body{background:var(--bg);color:var(--text);font:400 calc(10*var(--p))/1.1 LilDots,var(--han,LilDots),system-ui,sans-serif;font-synthesis:none;padding-left:64px}
/* Chinesische und japanische Zeichen sind elf Punktreihen hoch und brauchen mehr
   Zeilenabstand. Umbrochen wird möglichst nur an Leer- und Satzzeichen. */
:lang(zh){--han:LilDotsZH}
:lang(ja){--han:LilDotsJA}
:lang(zh) body,:lang(ja) body{line-height:1.3;word-break:keep-all;overflow-wrap:anywhere}
:lang(zh) h2,:lang(ja) h2{line-height:1.1}
:lang(zh) .hint,:lang(ja) .hint,:lang(zh) #host,:lang(ja) #host{word-break:normal}
.han{font-size:calc(10*var(--p))}
/* Eigene Namen der Nutzer: Zeichen, die die Punktschrift nicht hat, stehen ganz in
   der Systemschrift statt Zeichen für Zeichen gemischt. */
.own{font-family:LilDots,system-ui,sans-serif}
h1,h2,b,strong{font-size:inherit;font-weight:400}
.ic{flex:none;font-style:normal;color:var(--c,var(--free));transition:color .4s}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap}
.dots{display:block;fill:currentColor;shape-rendering:crispEdges}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px}

header{position:sticky;top:0;z-index:3;display:flex;align-items:center;gap:24px;height:56px;padding-left:54px;margin-left:-64px;background:var(--bg)}
.logo{position:absolute;left:14px;top:12px;width:32px;height:32px}
:root[data-theme=dark] .logo.light,:root:not([data-theme=dark]) .logo.dark{display:none}
.conn,.conn [role=status]{display:flex;align-items:center;gap:6px;white-space:nowrap}
#age{color:var(--muted)}
#age:empty{display:none}
@media (min-width:700px){#age::before{content:"· "}}
.led{flex:none;width:8px;height:8px;border-radius:50%;background:var(--led)}
.led.wait{background:none;box-shadow:inset 0 0 0 2px var(--muted)}
.led.delayed{background:var(--g3)}
.led.off{background:var(--g5)}
.demo .conn{padding:calc(3*var(--p)) calc(6*var(--p));border-radius:9px;background:var(--accent);color:var(--on-accent)}
.demo .conn .led{display:none}

nav{position:fixed;left:0;top:56px;bottom:0;width:64px;z-index:2;display:flex;flex-direction:column;align-items:center;gap:12px;padding-top:12px;overflow-y:auto;background:var(--panel)}
nav a{flex:none;width:36px;height:36px;display:grid;place-items:center;padding-left:var(--p);border-radius:8px;color:var(--muted);text-decoration:none}
nav a:hover{color:var(--text)}
nav a[aria-current]{background:var(--nav);color:var(--accent)}
nav .ic{color:inherit}
nav span{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}

main{display:flex;flex-direction:column;gap:12px;min-height:calc(100vh - 56px);padding:0 16px 16px}
main.stale .row{opacity:.45}
#dashboard,#settings{display:contents}
.head{flex:none;display:flex;align-items:center;gap:22px;min-height:40px;margin-bottom:-12px}
h1{font-size:calc(10*var(--big))}
#host{flex:1;min-width:0;overflow-wrap:anywhere;color:var(--muted)}
.scale{flex:none;display:flex;align-items:center;gap:6px;color:var(--muted);white-space:nowrap}
.scale i{width:217px;height:8px;background:linear-gradient(90deg,var(--g0),var(--g1) 15%,var(--g2) 35%,var(--g3) 55%,var(--g4) 75%,var(--g5) 95%);-webkit-mask:radial-gradient(circle,#000 2.8px,transparent 3.4px) 0 0/7.233px 8px;mask:radial-gradient(circle,#000 2.8px,transparent 3.4px) 0 0/7.233px 8px}
.row{display:grid;gap:12px}
.gauges{flex:none;grid-template-columns:repeat(4,minmax(0,1fr));grid-auto-rows:minmax(140px,auto)}
.charts{flex:260 0 auto;grid-template-columns:minmax(0,888fr) minmax(444px,444fr);grid-template-rows:repeat(2,minmax(min-content,1fr))}
#history{grid-row:span 2}
.bottom{flex:312 0 auto;min-height:312px;grid-template-columns:minmax(0,360fr) minmax(206px,240fr) minmax(0,720fr)}
.services{display:grid;gap:8px 12px;grid-template-columns:repeat(2,minmax(0,1fr));grid-auto-rows:minmax(142px,1fr)}
.bottom.many{grid-template-columns:minmax(0,888fr) minmax(444px,444fr);grid-template-rows:minmax(312px,auto)}
.many .services,.broad .services{grid-column:1/-1;grid-template-columns:repeat(auto-fit,minmax(max(206px,22%),1fr))}
.bottom.none{flex:225 0 auto;min-height:225px;grid-template-columns:minmax(0,888fr) minmax(444px,444fr)}
/* Mehr Laufwerke, als in die Karte passen: Sie wird breiter, die Dienste rücken darunter. */
.bottom.broad{grid-template-columns:minmax(0,1fr) minmax(206px,240px);grid-template-rows:minmax(312px,auto)}
.broad dl{max-height:420px}
.broad .services{grid-auto-rows:minmax(150px,1fr)}
.none .services{display:none}

.card{position:relative;min-width:0;border-radius:12px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line),var(--shadow)}
h2{position:absolute;left:14px;top:12px;display:flex;gap:calc(3*var(--p))}
.bar{display:flex;flex-wrap:wrap;justify-content:space-between;gap:calc(2*var(--p)) 14px;padding:12px 14px 0}
.bar h2{position:static}
:lang(zh) .gauge h2,:lang(ja) .gauge h2{top:9px}
#network{--c:var(--s0)}#diskio{--c:var(--s2)}#server{--c:var(--system)}
.meta{display:flex;gap:calc(8*var(--p));color:var(--muted);white-space:nowrap}
.meta>span:empty{display:none}
/* Netzwerk und Disk-I/O: Der Abstand unter der Kopfzeile ist die Höhe der Kurven. Sie
   bleibt gleich, wenn die Werte auf schmalen Handys unter dem Titel stehen. */
.rate .bar{flex-wrap:nowrap;margin-bottom:90px}
.rate.stacked .bar{flex-direction:column}
.a{color:var(--a)}.b{color:var(--b)}
#network{--a:var(--s0);--b:var(--s1)}#diskio{--a:var(--s2);--b:var(--s3)}
/* Ein Bildpunkt je Gerätepixel: Bei krummer Skalierung (125 %) nicht weichzeichnen. */
.plot{position:absolute;left:0;top:0;width:100%;height:100%;border-radius:12px;touch-action:pan-y;image-rendering:pixelated}

.gauge{padding:88px 14px 6px}
.gauge .value{position:absolute;left:14px;white-space:nowrap}
.gauge .more{margin-top:var(--p);color:var(--muted)}

.fslist{height:100%;padding:calc(20px + 11*var(--p)) 14px 0;display:grid;column-gap:8px;grid-auto-flow:column;grid-auto-columns:minmax(0,1fr);grid-template-rows:auto minmax(94px,1fr) auto}
/* Zahl, Zylinder und Beschriftung stehen über alle Spalten auf gleicher Höhe. */
.fs{min-width:0;display:grid;grid-row:span 3;grid-template-rows:subgrid;justify-items:center;text-align:center}
.fs .tank{position:relative;justify-self:stretch}
.fs .label{max-width:100%;margin-bottom:12px;overflow-wrap:anywhere}
.fs .size{margin-top:var(--p);color:var(--muted)}
.fslist>p{padding:4px 0}
/* Passen auch in die breite Karte nicht alle Zylinder nebeneinander, werden es Zeilen. */
.fslist.lines{height:auto;padding-top:calc(24px + 11*var(--p));padding-bottom:14px;gap:12px 32px;grid-auto-flow:row;grid-template-columns:repeat(auto-fill,minmax(min(100%,300px),1fr));grid-template-rows:none}
.lines .fs{grid-row:auto;grid-template:"label tank share"/minmax(0,calc(80*var(--p))) minmax(60px,1fr) 70px;align-items:center;gap:0 10px;text-align:left}
.lines .fs>p{grid-area:share;justify-self:stretch;text-align:right}
.lines .fs>p .dots{margin-left:auto}
.lines .tank{grid-area:tank;height:26px}
.lines .label{grid-area:label;justify-self:start;margin:0}
dl{height:100%;padding:calc(20px + 11*var(--p)) 14px 8px;display:grid;gap:0 14px;grid-auto-rows:1fr}
dl>div{min-width:0}
dt{color:var(--muted)}
dd{margin-top:3px;white-space:nowrap}
:lang(zh) dd,:lang(ja) dd{margin-top:6px}

.svc{display:flex;flex-direction:column;color:inherit;text-decoration:none}
.svc:hover{box-shadow:inset 0 0 0 1px var(--c),var(--shadow)}
.svc h2{max-width:100%}
.svc h2 span{min-width:0;overflow-wrap:anywhere}
.svc .state{margin-left:auto;display:flex;align-items:center;gap:6px;color:var(--muted)}
.svc .led{width:6px;height:6px;background:var(--muted)}
.svc .led.wait{background:none;box-shadow:inset 0 0 0 1px var(--muted)}
.svc .led.off{width:8px;height:8px;background:var(--g5)}
.svc .led.off+span{color:var(--text)}
.svc .foot{align-self:flex-start;margin-top:auto;padding:46px 14px 8px;color:var(--muted)}

/* Kurzform der AI Usage im Dashboard */
.brief{flex:none;color:inherit;text-decoration:none}
.brief:hover{box-shadow:inset 0 0 0 1px var(--accent),var(--shadow)}
.brief .ic{color:var(--accent)}
.cells{--gap:32px;display:grid;grid-template-columns:repeat(var(--n),minmax(0,1fr));padding:10px 16px 14px;gap:24px var(--gap)}
.cell{position:relative;min-width:0}
.cell h3{display:flex;align-items:center;gap:10px;color:var(--text)}
.cell svg{flex:none;width:34px;height:34px}
.cell p{display:flex;flex-wrap:wrap;align-items:center;gap:0 12px;min-height:calc(11*var(--big));margin-top:2px;color:var(--muted);overflow-wrap:anywhere}
.cell b{margin-left:auto;color:var(--c,var(--text));font-size:calc(10*var(--big));line-height:1.1;white-space:nowrap}
.cell.old b{opacity:.5}
.pips{flex:1 1 56px;max-width:154px;height:8px;background:linear-gradient(90deg,var(--c) var(--on),var(--free) 0);-webkit-mask:radial-gradient(circle,#000 2.5px,transparent 3.1px) 0 0/7px 8px round;mask:radial-gradient(circle,#000 2.5px,transparent 3.1px) 0 0/7px 8px round}

/* Laufwerke */
#drives{grid-template-columns:minmax(0,1fr);scroll-margin-top:100vh}
#drive-alerts{display:flex;align-items:center;gap:12px;padding:12px 16px;text-decoration:none;color:var(--text);overflow-wrap:anywhere}
#drive-alerts:hover{box-shadow:inset 0 0 0 1px var(--g5),var(--shadow)}
#drive-alerts .ic:first-child,.danger{color:var(--g5)}
#drive-alerts .ic:last-child{color:var(--accent);margin-left:auto}
#drive-alerts b{color:var(--g5)}
#drive-alerts div,#drive-alerts div>span{display:flex;align-items:center;gap:4px 16px;flex-wrap:wrap;min-width:0}
#drive-alerts div>span{column-gap:12px}
#drive-list{display:grid;grid-template-columns:minmax(0,1fr);gap:12px}
#drive-list:empty{display:none}
.drive-group{--pad:16px;overflow-wrap:anywhere}
.drive-group summary{list-style:none;cursor:pointer;min-height:48px;display:grid;align-items:center;gap:12px;grid-template-columns:calc(12*var(--p)) minmax(0,1fr) 12px;padding:12px var(--pad)}
.drive-group summary::-webkit-details-marker{display:none}
.drive-group summary:hover,.disk-row[open]>summary{background:color-mix(in srgb,var(--accent) 6%,transparent)}
.drive-group>summary{border-radius:12px;padding-block:16px}
.drive-group>summary>.ic{--c:var(--system)}
.drive-group>summary>:first-child{align-self:start;margin-top:calc(5.5*var(--big) - 11px)}
.drive-group>summary>.led{margin-top:calc(5.5*var(--big) - 4px)}
.drive-group[open]>summary{border-radius:12px 12px 0 0}
.drive-group .led{justify-self:center}
.drive-group .led.unknown{background:var(--free)}
.drive-group summary::after{content:"";justify-self:center;width:8px;height:8px;border:solid var(--muted);border-width:0 2px 2px 0;transform:rotate(-45deg)}
.drive-group details[open]>summary::after,.drive-group[open]>summary::after{transform:rotate(45deg) translate(-2px,-2px)}
.group-title,.group-sub,.disk-id,.disk-data,.disk-health,.disk-values{display:flex;align-items:center;flex-wrap:wrap;gap:5px 16px;min-width:0}
.group-title b{font-size:calc(10*var(--big));line-height:1.15}
.group-title .own,.group-sub,.disk-id span,.disk-model{color:var(--muted)}
.group-sub{margin-top:7px;word-break:normal}
.group-sub .pips{display:block;--c:var(--system);min-width:70px}
.drive-group[open] .collapsed-alert{display:none}
.disk-row,.missing{border-top:1px solid var(--line)}
.disk-row:last-child:not([open]) summary{border-radius:0 0 12px 12px}
.disk-line{display:grid;align-items:center;grid-template-columns:minmax(0,1.3fr) minmax(0,1fr) minmax(0,2fr);gap:14px}
.disk-id b{min-width:calc(52*var(--p))}
.disk-data{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.1fr);gap:12px}
.disk-values{justify-content:space-between}
.disk-health,.disk-values{gap:4px 10px}
.disk-health .ok,.group-title .ok{color:var(--accent)}
.disk-health .sleep{color:var(--muted)}
.disk-values span{white-space:nowrap}
.missing{display:flex;align-items:center;gap:12px;min-height:48px;padding:10px var(--pad)}
.missing b{text-align:center;width:calc(12*var(--p));font-size:calc(10*var(--big))}
.drive{min-width:0;padding:16px var(--pad);border-top:1px solid var(--line)}
@media(max-width:1099px){
.disk-line{grid-template-columns:minmax(0,1fr) minmax(0,1.6fr)}
.disk-model{display:none}
}
@media(max-width:799px){
.disk-line{grid-template-columns:minmax(0,1fr);gap:6px}
.disk-data{display:flex;gap:4px 14px}
.disk-id,.disk-values,.group-title,.group-sub{gap:4px 10px}
.disk-id b{min-width:0}
.drive-group{--pad:12px}
.drive-group summary,.missing{gap:8px}
.drive-group>summary{padding-block:13px}
}
@media(max-width:480px){
#drive-alerts{gap:8px;padding:11px 12px}
.drive-group{--pad:10px}
.drive-group summary{gap:6px;grid-template-columns:calc(10*var(--p)) minmax(0,1fr) 10px}
.drive-group .ic{font-size:calc(8*var(--p))}
.disk-data,.disk-values{gap:4px 8px}
.drive-group summary::after{width:7px;height:7px}
}
.drive-label,.drive-state,.drive-wear,.drive-age,.drive dl>div{display:flex;align-items:center;gap:10px}
.drive-label{gap:14px;padding-bottom:16px}
.drive-label>div,.drive-body>div{min-width:0}
.collapsed-alert.danger{color:var(--g5)}
.drive-label .ic{font-size:calc(20*var(--p));color:var(--system)}
.drive-label h2{position:static;display:block;font-size:calc(10*var(--big));line-height:1.15}
.drive-label p{color:var(--muted);margin-top:4px}
.drive-state,.drive-wear{color:var(--muted)}
.drive-state{padding-top:12px;border-top:1px solid var(--line);--health:var(--muted)}
.drive-state .led{margin-left:auto;background:var(--health)}
.drive-state.passed{--health:var(--accent)}
.drive-state.worn{--health:var(--g4)}
.drive-state.warning,.drive-state.failed{--health:var(--g5)}
.drive-state b{color:var(--health);text-align:right}
.drive-wear{margin:10px 0 16px}
.drive-wear b{color:var(--text);white-space:nowrap}
.drive-wear .pips{display:block;max-width:none;flex:1}
.drive dl{grid-template-columns:minmax(0,1fr);height:auto;padding:0;gap:8px;grid-auto-rows:auto}
.drive dl>div{justify-content:space-between}
.drive dl dd{margin:0;text-align:right;white-space:normal}
.drive dl dt{min-width:0}
.drive dl>div:last-child{margin-top:6px;border-top:1px solid var(--line);padding-top:12px}
.drive-age,#drive-hint,#types-hint,#drive-note{color:var(--muted)}
.drive-age{margin-top:8px;gap:6px}
.disk-health .drive-age{margin:0}
.drive-age .ic{color:inherit}
#drive-hint,#types-hint{padding:0 4px;word-break:normal}
/* In einer breiten Karte stehen die Dateitypen neben den Betriebswerten, sonst darunter. */
.drive-body{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,300px),1fr));gap:16px;align-content:start}
.types{min-width:0;container-type:inline-size;padding-top:12px;border-top:1px solid var(--line);color:var(--muted)}
.types>p{margin-top:8px;word-break:normal}
.types table{width:100%;border-collapse:collapse}
.types tr>*{position:relative;padding:0 0 7px 8px;font-weight:400;text-align:right;vertical-align:top;white-space:nowrap}
.types tr>:first-child{width:100%;padding-left:14px;text-align:left;white-space:normal}
.types thead th:first-child{padding-left:0;color:var(--accent)}
.types .part th{padding-left:28px}
.types td:last-child{color:var(--text)}
.types tbody tr:last-child>*{padding-bottom:0;color:var(--text)}
.types .led{position:absolute;left:0;top:calc(5.5*var(--p) - 4px);background:var(--c)}
.types .tube{margin:0 0 5px -14px}
/* Zu schmal für drei Spalten: Die Anzahl steht unter dem Namen. */
@container (max-width:15em){
.types :is(table,thead,tbody){display:block}
.types tr{display:grid;grid-template-columns:minmax(0,1fr) auto}
.types td[colspan]{grid-column:1/-1}
.types tr>:is(:first-child,:last-child):not(:only-child){padding-bottom:0}
.types tr>:nth-child(2){grid-area:2/1;padding-left:14px;text-align:left}
.types thead th:nth-child(2){padding-left:0}
.types .part>:nth-child(2){padding-left:28px}
}
#drive-note{display:flex;gap:14px;justify-content:center;align-items:center;padding:24px 12px}
#drive-note i{display:none}
#drive-note.loading i,.drive-age.loading i,.fw-note.loading::before{content:"";flex:none;display:block;width:8px;height:8px;border-radius:50%;margin:0 12px;background:var(--accent);box-shadow:-12px 0 var(--free),12px 0 var(--free)}
@media (prefers-reduced-motion:no-preference){
#drive-note.loading i,.drive-age.loading i,.fw-note.loading::before{animation:waiting .72s steps(1) 3}
@keyframes waiting{
0%{background:var(--free);box-shadow:-12px 0 var(--accent),12px 0 var(--free)}
33%{background:var(--accent);box-shadow:-12px 0 var(--free),12px 0 var(--free)}
66%{background:var(--free);box-shadow:-12px 0 var(--free),12px 0 var(--accent)}
}}
@media (max-width:699px){
.drive{padding:12px}
#drive-list{gap:10px}
.drive-label{gap:10px}
}

/* AI Usage: --n ist die Zahl der Anbieter mit Zeitfenstern, --pad der Rand in den Karten. */
.usage{--pad:16px;flex:1 0 auto;max-height:1040px;grid-template-columns:repeat(var(--n),minmax(0,1fr));grid-template-rows:1fr auto}
.prov{display:flex;flex-direction:column}
.prov>*{padding:0 var(--pad)}
.wide{grid-column:1/-1}
.phead{display:flex;flex-wrap:wrap;align-items:center;gap:0 12px;min-height:57px;padding:8px var(--pad);border-bottom:1px solid var(--line)}
.phead svg{flex:none;width:40px;height:40px}
.prov h2{position:static;font-size:calc(10*var(--big))}
.phead p{margin-left:auto}
.note,.lamp{display:flex;align-items:center;gap:6px;color:var(--muted)}
.lamp{color:var(--text)}
.lamp .led{background:var(--c)}
.facts{display:flex;flex-wrap:wrap;align-content:flex-start;gap:calc(2*var(--p)) 14px;padding:12px var(--pad);border-bottom:1px solid var(--line);color:var(--muted)}
.facts b{color:var(--text)}
.facts .some b,.facts .extra{color:var(--accent)}
.facts p+p{margin-left:auto}
.note{align-items:flex-start;padding-top:16px}
.note .led{margin-top:calc(5.5*var(--p) - 4px);background:var(--muted)}
.note .led.wait{background:none}
.wins{flex:1;display:grid;grid-auto-rows:1fr;column-gap:32px}
.win{position:relative;min-width:0;display:grid;grid-template-rows:auto 1fr auto;gap:12px;padding:16px 0}
.win+.win::before,.sum+.sum::before,.cell+.cell::before{content:"";position:absolute;inset:0 0 auto;height:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) -2px 0/6px 3px}
.wide .wins{grid-auto-flow:column;grid-auto-columns:minmax(0,1fr)}
.wide .win+.win::before,.sum+.sum::before,.cell+.cell::before{inset:16px auto 16px -17px;width:3px;height:auto;background-position:0 -2px;background-size:3px 6px}
.cap,.renew{display:flex;flex-wrap:wrap;gap:calc(2*var(--p)) 8px}
.cap .lamp{margin-left:auto}
h3{font-size:inherit;font-weight:400;color:var(--accent)}
.mid{display:flex;align-items:center;justify-content:space-between;color:var(--muted)}
.mid .big{margin:8px 0;color:var(--text)}
.mid canvas{flex:none;width:min(50%,100% - 154px,290px);aspect-ratio:3/2;image-rendering:pixelated}
.solo .mid{flex-direction:column-reverse;align-items:stretch;justify-content:space-evenly}
.solo .mid canvas{align-self:center;width:min(84%,340px)}
.reset{display:flex;align-items:center;gap:calc(3*var(--p))}
.reset .ic{color:var(--muted)}
.when{margin-left:auto;color:var(--muted);white-space:nowrap}
.sums{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));column-gap:32px;border-bottom:1px solid var(--line)}
.sum{position:relative;min-width:0;padding:14px 0 11px}
.sum div{display:flex;align-items:flex-end;gap:8px;margin-top:8px}
.sum .unit{margin-bottom:calc(-2*var(--p));color:var(--muted)}
.sum h3 span{display:none}
.usage .renew{padding:12px var(--pad)}
.renew .limit{display:flex;align-items:center;gap:6px;margin-left:auto;color:var(--muted)}
.renew .when{margin-left:0}
.renew .led{background:var(--c)}

/* System: links die CPU, rechts das RAM. Bei sehr vielen Kernen (.lots) und unter
   1280 px stehen beide untereinander. */
.machine{flex:1 0 auto;max-height:max(1000px,min-content);grid-template-columns:minmax(0,888fr) minmax(444px,444fr)}
.col{display:flex;flex-direction:column;gap:12px;min-width:0}
.col>.card{flex:none}
.col>.trend{flex:1 0 199px}
.col>#sys-split,.col>#sys-modules{flex:.3 0 auto}
.col>#sys-ramtrend{flex-basis:161px}
.lots{max-height:none;grid-template-columns:minmax(0,1fr)}
.lots .col+.col{display:grid;grid-template-columns:repeat(2,minmax(0,1fr))}
.machine .card{--c:var(--accent)}
.gauge.hero{position:relative;padding-top:102px;padding-bottom:4px}
.gauge.hero .more{margin-top:0}
.duo{display:grid;grid-template-columns:minmax(0,328fr) minmax(0,560fr)}
.spec{position:relative;min-width:0;padding:12px 14px 8px 18px}
.spec::before{content:"";position:absolute;left:0;top:16px;bottom:14px;width:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) 0 -2px/3px 6px}
.spec .model{font-size:calc(10*var(--big));white-space:nowrap}
.spec .model.long{font-size:inherit;line-height:1.1;white-space:normal;overflow-wrap:anywhere}
.machine dl{height:auto;padding:0}
/* Spalten nach Inhalt, damit "24 · 48 Threads" in eine Zeile passt. */
.spec dl{margin-top:14px;grid-template-columns:repeat(4,auto);gap:10px 8px}
.spec dd{margin-top:0;white-space:normal}
#sys-cores .meta{display:block;white-space:normal}
.groups{padding:6px 6px 8px}
.group+.group{margin-top:8px}
.group>p{padding:0 8px calc(2*var(--p));color:var(--muted)}
.group b{margin-right:calc(5*var(--p));color:var(--accent)}
.grid{display:grid;row-gap:6px}
.core{position:relative;min-width:0;color:var(--muted);text-align:center;white-space:nowrap}
.core:not(.first)::before{content:"";position:absolute;left:-1.5px;top:0;bottom:4px;width:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) 0 0/3px 6px}
.core{--in:8px}
.core .top{display:flex;justify-content:space-between;padding:0 var(--in)}
.core .top :first-child,.core .loads{color:var(--text)}
.pit{position:relative}
.loads{display:flex;justify-content:center}
#sys-split{display:flex;flex-direction:column;justify-content:space-between}
.tube{flex:none;position:relative;height:32px;margin:12px 14px 0}
#sys-split dl{padding:calc(6*var(--p)) 14px calc(5*var(--p));grid-template-columns:repeat(2,minmax(0,1fr));gap:calc(1*var(--p)) 24px}
#sys-split.single dl{grid-template-columns:minmax(0,1fr)}
#sys-split dl>div{display:flex;align-items:center;gap:6px;white-space:nowrap}
#sys-split dd{margin:0 0 0 auto}
#sys-split .led{background:var(--c)}
.swap{position:relative;display:flex;align-items:center;gap:14px;margin:0 14px;padding:12px 0;white-space:nowrap}
.swap::before{content:"";position:absolute;inset:0 0 auto;height:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) -2px 0/6px 3px}
.swap .pips{display:block}
.swap :first-child{color:var(--muted)}
.swap :last-child{margin-left:auto}
#sys-modules{display:flex;flex-direction:column;padding-bottom:calc(5*var(--p))}
#sys-modules>p{padding:0 14px}
#sys-modules .kit{margin-top:calc(4*var(--p))}
#sys-modules .more{color:var(--muted);white-space:pre-line}
/* Zwei Spalten, lange Werte gemischter Module (.wide) bekommen eine ganze Zeile. */
#sys-modules dl{padding:0 14px;grid-template-columns:repeat(2,minmax(0,1fr));grid-auto-rows:auto;grid-auto-flow:dense;gap:calc(1*var(--p)) 24px}
#sys-modules dl>div{display:flex;gap:8px}
#sys-modules .wide{grid-column:1/-1}
#sys-modules dt{white-space:nowrap}
#sys-modules dd{margin:0 0 0 auto;text-align:right;white-space:normal}
.mods{flex:1;align-content:center;display:grid;gap:8px 0;padding:12px 8px 8px 14px;color:var(--muted);text-align:center}
.mod{min-width:0}
.mod p{white-space:nowrap}

/* Prozesse: Anordnung (.full bis .four), Spaltenbreiten (--cols) und Zeilenhöhe (--line-h)
   setzt JavaScript passend zu Schrift, Sprache und Breite. */
.tasks{--head:56px;--stick:var(--tools);flex:1 0 auto;grid-template-columns:minmax(0,1fr);grid-template-rows:auto 1fr}
.tasks .sums{padding-left:16px;padding-right:16px;border:0}
.tasks .big{margin-top:8px;color:var(--c,var(--text))}
.tasks .sum p:last-child{margin-top:calc(4*var(--p));color:var(--muted)}
.tasks.deep .sum p:last-child{min-height:2lh}
.tasks button{border:0;background:none;color:var(--muted);font:inherit;cursor:pointer;white-space:nowrap}
.tasks button:hover{color:var(--text)}
/* Klebt unter der Kopfzeile, --stick ist die Höhe des Teils, der dabei sichtbar bleibt. */
.tools{position:sticky;top:calc(var(--head) + var(--stick) - var(--tools));z-index:1;display:flex;align-items:center;gap:10px;margin:0 1px;padding:12px 13px 11px;border-radius:12px 12px 0 0;background:var(--panel)}
.find{flex:0 1 340px;min-width:0;display:flex;align-items:center;gap:calc(4*var(--p));height:38px;padding-left:11px;border:1px solid var(--line);border-radius:9px}
.find:focus-within{border-color:var(--accent)}
.find .ic,#task-hits{color:var(--muted)}
.find input{flex:1;min-width:0;height:100%;border:0;outline:0;background:none;color:var(--text);font:inherit;font-family:LilDots,var(--han,LilDots),system-ui,sans-serif;text-overflow:ellipsis;-webkit-appearance:none;appearance:none}
.find input::placeholder{color:var(--muted);font-size:calc(10*var(--p));opacity:1}
.find input::-webkit-search-cancel-button{display:none}
#task-hits{white-space:nowrap}
#task-clear{flex:none;width:32px;height:100%}
#task-kernel{flex:none;display:flex;align-items:center;gap:calc(4*var(--p));height:38px;padding:0 12px;border:1px solid var(--line);border-radius:9px}
#task-kernel:hover{border-color:var(--accent)}
#task-kernel[aria-pressed=true]{border-color:var(--nav);background:var(--nav);color:var(--accent)}
#task-kernel[aria-pressed=true] .led{background:var(--accent)}
.tools .hint{margin-left:auto;line-height:inherit}
#task-note{padding:6px 14px 12px;color:var(--muted)}
#task-table+#task-note{padding-top:14px}
#task-table{margin:0 1px}
.cols{background:var(--panel)}
.cols button{display:block;height:100%}
.cols [aria-sort] button{color:var(--accent)}
.cols [aria-sort=ascending] button::after{content:" ↑"}
.cols [aria-sort=descending] button::after{content:" ↓"}
.pool{overflow-anchor:none;overflow:hidden}
.task{display:grid;grid-template-columns:var(--cols);column-gap:calc(6*var(--p));height:var(--line-h);padding:calc(2*var(--p)) 13px;align-items:center;border-top:1px solid var(--line);color:var(--muted);white-space:nowrap}
.task:hover{background:var(--bg)}
.task>div{min-width:0;overflow:hidden;text-overflow:ellipsis}
.task .t-name{color:var(--text)}
.t-cpu,.t-ram,.t-age{text-align:right}
.t-cpu b{color:var(--c)}
.t-ram{display:flex;justify-content:flex-end;gap:calc(5*var(--p))}
.t-ram b{width:var(--share);color:var(--c)}
.t-ram :first-child{color:var(--text)}
.t-state{color:var(--c)}
#task-table .pips{display:none}
.full .cols,.full .task{column-gap:calc(8*var(--p))}
.full .cols{position:sticky;top:calc(var(--head) + var(--stick) - 1px);z-index:1;display:grid;grid-template-columns:var(--cols);height:calc(17*var(--p));padding:0 13px}
.full .cols button{width:100%;text-align:left}
.full .t-pid,.full .t-threads,.full .cols .r button{text-align:right}
.full .cols .r[aria-sort] button::after{content:none}
.full .cols .r[aria-sort=ascending] button::before{content:"↑ "}
.full .cols .r[aria-sort=descending] button::before{content:"↓ "}
.full .t-cpu span{display:none}
.bars .t-cpu{display:flex;align-items:center}
.bars .t-cpu b{margin-left:auto}
.bars .t-ram{align-items:center;justify-content:space-between}
.bars .t-ram :first-child{width:var(--size)}
#task-table.bars .pips{display:block;flex:none;width:var(--bar)}
/* Ohne Platz für die Tabelle stehen die Angaben eines Prozesses in zwei bis vier Zeilen
   und die Spaltentitel als Knöpfe zum Sortieren darüber. */
#task-table:not(.full) .cols{display:flex;flex-wrap:wrap;gap:8px;padding:2px 13px 12px}
#task-table:not(.full) .cols button{height:36px;padding:0 10px;border:1px solid var(--line);border-radius:9px}
#task-table:not(.full) .cols [aria-sort] button{border-color:var(--nav);background:var(--nav)}
#task-table:not(.full) .task{align-content:space-evenly}
.two .t-pid{order:1}.two .t-name{order:2}.two .t-cpu{order:3}.two .t-ram{order:4}
.two .t-state{order:5}.two .t-user{order:6}.two .t-threads{order:7;text-align:right}.two .t-age{order:8}
.three .t-name{grid-area:1/1/auto/3}
.three .t-cpu{grid-area:1/3}
.three .t-pid,.four .t-pid{grid-area:2/1}
.three .t-user,.four .t-user{grid-area:2/2}
.three .t-ram{grid-area:2/3}
.three .t-state{grid-area:3/1}
.three .t-threads{grid-area:3/2/auto/4}
.three .t-age{grid-area:3/3}
/* Hier darf links stehen, was rechts Platz lässt: --load und --old sind die Breiten dort. */
.four .t-name{grid-area:1/1/auto/4;margin-right:calc(var(--load) + 6*var(--p))}
.four .t-cpu{grid-area:1/2/auto/4}
.four .t-ram{grid-area:2/3/4;flex-direction:column;gap:calc(2*var(--p));align-items:flex-end}
.four .t-state{grid-area:3/1/auto/3}
.four .t-threads{grid-area:4/1/auto/4;margin-right:calc(var(--old) + 4*var(--p))}
.four .t-age{grid-area:4/2/auto/4}

/* Firmware */
.firmware{overflow-wrap:anywhere;word-break:normal}
#fw-drives{padding:14px 16px}
.fw-head,.fw-note,#fw-fields,#fw-week{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.fw-head{justify-content:space-between}
.fw-head h2{position:static;font-size:calc(10*var(--big))}
.fw-head a{color:var(--accent);text-underline-offset:calc(2*var(--p))}
#fw-drives .fw-head a{margin-left:auto}
.fw-times{height:auto;grid-template-columns:repeat(3,minmax(0,1fr));padding:14px 0 0;gap:10px 16px}
.fw-times dd{white-space:normal}
.fw-note,.fw-message{margin-top:12px;color:var(--muted);line-height:1.3}
.fw-note:empty,.fw-message:empty{display:none}
.fw-note.loading{flex-wrap:nowrap}
.fw-message{color:var(--accent)}
.fw-message.error{color:var(--g5)}
#fw-fields{min-width:0;margin-top:16px;padding-top:14px;border:0;border-top:1px solid var(--line);align-items:end}
#fw-fields label{min-width:0;display:grid;gap:6px;color:var(--muted)}
.firmware button,.firmware input,.firmware select{min-width:0;font:inherit;color:var(--text);background:var(--panel);border-radius:9px;border:1px solid var(--free);min-height:44px;padding:6px 12px;cursor:pointer}
.firmware :is(button,input,select):hover{border-color:var(--accent)}
#fw-week{gap:6px}
#fw-week button{min-width:44px;padding:4px 8px}
#fw-week [aria-pressed=true]{border-color:var(--accent);background:var(--nav);color:var(--accent)}
.firmware .fw-action{background:var(--accent);color:var(--on-accent);border-color:var(--accent)}
#fw-save{margin-left:auto}
.firmware button:disabled{color:var(--muted);border-color:var(--line);background:var(--bg);cursor:default}
.fw-result{margin-top:8px;color:var(--muted)}
.fw-result.update{color:var(--accent)}
@media (max-width:999px){
.fw-times{grid-template-columns:minmax(0,1fr);grid-auto-rows:auto;gap:6px}
.fw-times>div{display:flex;flex-wrap:wrap;justify-content:space-between;gap:4px 12px}
.fw-times dd{margin:0}
}
@media (max-width:699px){
#settings #fw-settings,#fw-drives,#settings #activity-log{padding:14px 12px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line),var(--shadow)}
#settings #fw-settings{margin-bottom:14px}
#settings #activity-log{margin-top:14px}
.log-tools{margin-left:0;width:100%}
.log-peer{margin-left:0}
.log-row{gap:4px 8px;padding:8px 10px}
.fw-head{gap:10px}
#fw-drives .fw-head a{margin-left:0}
.fw-head h2,#fw-fields label:first-child,#fw-save{width:100%}
#fw-fields label{flex-grow:1}
#fw-week{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));width:100%}
#fw-week button{min-width:0;padding:4px}
.fw-times{gap:10px}
.fw-times>div{display:block}
.fw-times dd{margin-top:3px}
}

/* Settings */
#settings .card{flex:none;padding:19px 20px}
#settings h2{position:static;float:left;font-size:calc(10*var(--big))}
.hint{color:var(--muted);text-align:right;line-height:calc(11*var(--big))}
#settings :is(.looks,.langs)>div{clear:both;display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:16px;padding-top:17px}
.looks button,.langs button{border:1px solid var(--line);border-radius:12px;background:none;color:var(--muted);font:inherit;cursor:pointer}
.looks button{display:grid;gap:14px;padding:16px}
.looks canvas{width:100%;aspect-ratio:392/228;border-radius:8px;image-rendering:pixelated}
.looks span{display:flex;align-items:center;justify-content:center;gap:calc(4*var(--p));height:48px;border:1px solid var(--line);border-radius:9px}
.looks .ic{color:inherit}
.looks button:hover,.langs button:hover,.looks [aria-pressed=true]{border-color:var(--accent)}
.looks [aria-pressed=true]{background:var(--nav)}
.looks [aria-pressed=true] span,.langs [aria-pressed=true]{border-color:var(--accent);background:var(--accent);color:var(--on-accent)}
.langs button{min-height:48px;border-radius:9px}
.langs button,noscript p{font-family:LilDots,var(--han,LilDots),system-ui,sans-serif}
noscript{line-height:1.4}
.settings-note{color:var(--muted);padding:0 4px}
.settings-note.error{color:var(--g5)}
.settings-note:empty{display:none}
#settings #activity-log{display:flex;flex-direction:column;gap:12px}
#settings #activity-log h2{float:none}
.log-head,.log-tools,#log-filters{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.log-tools{margin-left:auto}
#log-filters button,#log-refresh{border:1px solid var(--line);border-radius:8px;background:none;color:var(--muted);font:inherit;padding:5px 10px;cursor:pointer}
#log-refresh{border-color:var(--free);color:var(--text)}
#log-filters button:hover,#log-filters [aria-pressed=true],#log-refresh:hover{border-color:var(--accent);color:var(--text)}
#log-filters [aria-pressed=true]{background:var(--nav);color:var(--accent)}
.log-hint,.log-note{color:var(--muted);line-height:1.35}
.log-note:empty{display:none}
.log-note a{color:var(--accent);text-underline-offset:calc(3*var(--p));margin-left:8px}
.log-note.error{color:var(--g5)}
.log-list{display:flex;flex-direction:column;max-height:360px;overflow:auto;border:1px solid var(--line);border-radius:10px;background:var(--bg)}
.log-row{display:flex;align-items:baseline;gap:6px 12px;flex-wrap:wrap;padding:9px 12px;border-bottom:1px solid var(--line);line-height:1.3}
.log-row:last-child{border-bottom:0}
.log-dot{flex:none;width:8px;height:8px;border-radius:50%;background:var(--g0);align-self:center}
.log-row.warn .log-dot{background:var(--g3)}
.log-row.fail .log-dot{background:var(--g5)}
.log-time{color:var(--muted);white-space:nowrap}
.log-scope{padding:2px 7px;border-radius:6px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line);color:var(--muted);white-space:nowrap}
.log-ev{color:var(--text)}
.log-detail{color:var(--muted);overflow-wrap:anywhere}
.log-peer{color:var(--muted);margin-left:auto;white-space:nowrap}
footer{display:flex;flex-wrap:wrap;justify-content:space-between;gap:calc(4*var(--p)) 24px;margin-top:22px;padding-top:16px;border-top:1px solid var(--line);color:var(--muted)}
footer a{color:inherit;text-underline-offset:calc(3*var(--p))}

#cursor{position:absolute;z-index:1;width:3px;margin-left:-1.5px;pointer-events:none;background:radial-gradient(circle,var(--text) 1px,transparent 1.4px) 0 0/3px 6px}
#tip{position:fixed;z-index:4;left:0;top:0;padding:8px 10px;border-radius:8px;background:var(--panel);box-shadow:inset 0 0 0 1px var(--line),0 4px 16px rgba(0,0,0,.25);pointer-events:none;max-width:calc(100vw - 16px);overflow-wrap:anywhere}
#tip p{display:flex;align-items:center;gap:6px;margin-top:4px}
#tip p:first-child{margin:0}
#tip p:first-child,#tip span{color:var(--muted)}
#tip i{width:7px;height:7px;border-radius:50%}

@media (min-width:1100px){
.none:not(.broad) dl{grid-template-columns:1fr 1fr;padding-top:calc(30px + 11*var(--p))}
.brief .cell::before{inset:0 auto 0 -17px}
}
@media (min-width:1100px) and (max-width:1279px){
.usage{--pad:14px}
.prov:not(.wide) h2{font-size:inherit}
.cell:nth-child(5) b{font-size:inherit}
}
@media (max-width:1279px){
.machine{max-height:none;grid-template-columns:minmax(0,1fr)}
.col+.col{display:grid;grid-template-columns:repeat(2,minmax(0,1fr))}
}
@media (max-width:1099px){
body{padding-left:56px}
header{margin-left:-56px}
nav{width:56px}
main{min-height:0;padding:0 12px 12px}
.gauges{grid-template-columns:repeat(2,minmax(0,1fr))}
.charts{flex:none;grid-template-columns:repeat(auto-fit,minmax(min(100%,444px),1fr));grid-template-rows:240px}
.rate .bar{margin-bottom:116px}
#history{grid-row:auto;grid-column:1/-1}
.bottom,.bottom.many{flex:none;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:minmax(312px,auto)}
.bottom.none{flex:none;min-height:0;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:minmax(204px,auto)}
.bottom.broad{grid-template-columns:minmax(0,1fr);grid-template-rows:auto}
.none dl,.broad dl{grid-template-columns:1fr 1fr}
.broad dl{row-gap:8px;padding-bottom:12px}
.bottom .services{grid-column:1/-1;grid-template-columns:repeat(2,minmax(0,1fr))}
.cells{--gap:28px;padding:10px 14px 14px}
.cell+.cell::before{inset:0 auto 0 calc(-1px - var(--gap)/2)}
.cell svg{width:28px;height:28px}
.cell h3{gap:8px}
.cell b{font-size:inherit}
.pips{display:none}
.usage{--pad:14px;flex:none;max-height:none;grid-template-columns:repeat(2,minmax(0,1fr));grid-template-rows:none}
.wins,.sums{column-gap:28px}
.tasks{--stick:58px}
.tools{flex-wrap:wrap;gap:12px 10px;padding-bottom:10px}
.tools .hint{order:-1;flex:1 1 100%;margin:0;text-align:left}
.find{flex-grow:1}
.machine{flex:none}
.col>.trend{flex-basis:230px;min-height:230px}
.col>#sys-ramtrend{min-height:180px}
.wide .win+.win::before,.sum+.sum::before{left:-15px}
.win{padding:14px 0}
.note{padding-top:14px}
.sum .unit{display:none}
.sum h3 span{display:inline}
}
@media (max-width:999px){
/* Auf schmalen Tablets steht OpenRouter unter den vier Anbietern mit Zeitfenstern. */
.cells{grid-template-columns:repeat(min(4,var(--n)),minmax(0,1fr))}
.cell:nth-child(5){grid-column:1/-1;display:flex;align-items:center;justify-content:space-between;gap:12px}
.cell:nth-child(5) p{justify-content:flex-end}
.cell:nth-child(5)::before{display:none}
.cell::after{position:absolute;inset:-14px 0 auto;height:3px;background:radial-gradient(circle,var(--free) 1px,transparent 1.4px) -2px 0/6px 3px}
.cell:nth-child(5)::after{content:""}
}
@media (max-width:859px){
.spec dl{grid-template-columns:repeat(3,auto)}
}
@media (max-width:799px){
.scale i{width:144.66px}
}
@media (max-width:699px){
body{padding-left:0}
header{position:relative;padding-left:48px;margin-left:0}
.logo{left:12px;top:14px;width:28px;height:28px}
.conn{position:absolute;right:12px;top:0;height:56px;flex-direction:column;justify-content:center;align-items:flex-end;gap:0}
.demo .conn{top:14px;height:28px}
nav{position:static;width:auto;min-height:62px;margin:0 12px;padding:3px;display:grid;grid-auto-flow:column;align-items:stretch;gap:0;border-radius:12px;box-shadow:var(--shadow)}
nav a{width:auto;height:auto;min-height:56px;padding:0 4px;text-align:center;align-content:center;gap:calc(2*var(--p));border-radius:9px}
nav.tight{grid-auto-columns:minmax(0,1fr)}
nav.tight a{padding:0 2px}
nav.tight+main h1{position:static;width:auto;height:auto;clip-path:none;font-size:inherit;overflow-wrap:anywhere}
nav.tight+main .head{gap:0 10px;flex-wrap:wrap}
nav.tight+main #host.full{flex-basis:130px}
.demo nav.tight+main #host.full{flex-basis:180px}
nav:not(.tight) span{position:static;width:auto;height:auto;clip-path:none;font-size:calc(10*var(--name,var(--p)));overflow-wrap:normal}
h1{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}
main{gap:10px}
.head{min-height:34px;margin-bottom:-10px}
#host.full{padding:6px 0}
[data-view=settings] .head{min-height:12px}
.demo [data-view=settings] .head{margin-bottom:0}
.scale{display:none}
.row{gap:10px}
.gauges{grid-auto-rows:minmax(150px,auto)}
.charts{grid-template-rows:250px}
.rate .bar{margin-bottom:126px}
.bottom,.bottom.many,.bottom.none,.bottom.broad{grid-template-columns:minmax(0,1fr);grid-template-rows:auto}
.bottom .services{grid-template-columns:minmax(0,1fr);grid-auto-rows:minmax(78px,auto)}
.gauge{padding-top:100px;padding-right:8px}
.col,.col+.col{display:flex;gap:10px}
.duo{grid-template-columns:minmax(0,1fr)}
.gauge.hero{padding-top:101px;padding-bottom:10px}
.spec{padding:14px 14px 12px}
.spec::before{inset:0 14px auto;width:auto;height:3px;background-position:-2px 0;background-size:6px 3px}
.spec dl{margin-top:10px;grid-template-columns:repeat(2,minmax(0,1fr));gap:calc(5*var(--p)) 14px}
.groups{padding:8px 6px}
.grid{row-gap:10px}
.core{--in:6px}
#sys-split dl,#sys-modules dl{column-gap:14px}
.fslist{grid-template-rows:auto 96px auto}
.lines .fs{grid-template-columns:minmax(0,calc(80*var(--p))) minmax(56px,1fr) 58px}
dl{grid-template-columns:1fr 1fr;row-gap:8px;padding-bottom:12px}
.svc .foot{padding:12px 14px}
.cells{grid-template-columns:repeat(2,minmax(0,1fr))}
.cell svg{width:24px;height:24px}
.cell b{font-size:calc(10*var(--big))}
.cell:nth-child(odd)::before{display:none}
.cell:nth-child(n+3)::after{content:""}
.cell:nth-child(odd):not(:last-child)::after{right:calc(-1*var(--gap))}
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
.tasks{--head:0px;--stick:56px}
.tools{gap:10px 8px;padding:10px 9px 8px}
.find{flex-basis:0}
.find input{font-size:calc(10*var(--big))}
#task-table:not(.full) .cols{padding:2px 9px 12px}
.task{padding-left:9px;padding-right:9px}
#task-note{padding-left:10px;padding-right:10px}
#settings .card{display:flex;flex-direction:column;padding:0;background:none;box-shadow:none}
.hint{order:1;margin-top:20px;text-align:left;line-height:1.4}
#settings :is(.looks,.langs)>div{grid-template-columns:minmax(0,1fr);gap:12px;padding-top:14px}
#settings .card>.pair{grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}
.pair :first-child{grid-column:1/-1}
#settings .langs{margin-top:18px}
.langs [aria-pressed=false]{background:var(--panel)}
.looks button{grid-template-columns:minmax(0,150fr) minmax(0,168fr);gap:16px;align-items:center;padding:19px 15px;background:var(--panel);box-shadow:var(--shadow)}
.looks canvas{aspect-ratio:3/2}
footer{margin-top:30px}
}
@media (min-width:700px) and (max-width:779px),(max-width:359px){
.cells{--gap:20px;padding-left:10px;padding-right:10px}
.cell svg{width:20px;height:20px}
.cell h3{gap:5px}
}
@media (max-width:359px){
.gauge{padding-left:10px}
.gauge h2,.gauge .value{left:10px}
.machine .bar{padding:12px 10px 0}
.spec{padding-left:10px;padding-right:10px}
.core{--in:4px}
.groups{padding:8px 3px}
.tube,.swap{margin-left:10px;margin-right:10px}
#sys-split dl,#sys-modules dl{padding-left:10px;padding-right:10px}
#sys-modules>p{padding:0 10px}
.mods{padding-left:10px;padding-right:4px}
.logo{left:8px}
header{padding-left:40px}
.conn{right:8px}
.usage{--pad:10px}
.reset .ic{display:none}
}
`

const scriptJS = `
'use strict';
(function () {
  var root = document.documentElement;

  // ---- Sprache

  var LANGS = /*LANGS*/;
  var SETTINGS_ENDPOINT = /*SETTINGS-API*/;
  var LOG_ENDPOINT = /*LOG-API*/;
  var SESSION_ENDPOINT = /*SESSION-API*/;
  var LOG_STATE = /*LOG-STATE*/;
  var LANG_KEY = 'lildashboard-lang';
  var MONO_KEY = 'lildashboard-terminal-mono';
  var monoChoice = false;
  var settingsLoaded = false, settingsSeq = 0, settingsWriting = false, settingsQueued = null, settingsStorageErr = false, settingsLegacy = null;
  var langChoice = 'system', lang = 'en', WORDS = LANGS.en, LOCALE = 'en-GB', FONT = '', fontsReady = 0;
  function stored(key) {
    if (demo) return null;
    try { return localStorage.getItem(key); } catch (e) { return null; }
  }
  function store(key, v) {
    if (demo) return;
    try { localStorage.setItem(key, v); } catch (e) { /* gilt dann nur bis zum Neuladen */ }
  }
  // Die erste bekannte Sprache des Browsers in jeder Region (zh-TW ist zh), sonst Englisch.
  function chooseLang() {
    var v = stored(LANG_KEY), tags = [].concat(navigator.languages || [], navigator.language || []);
    var bases = tags.map(function (t) { return t.toLowerCase().split('-')[0]; });
    function known(code) { return LANGS.hasOwnProperty(code); }
    if (v !== null) langChoice = known(v) ? v : 'system';
    lang = langChoice !== 'system' ? langChoice : bases.filter(known)[0] || 'en';
    WORDS = LANGS[lang];
    // Zahlen und Zeiten folgen der Region des Browsers, falls sie zur Sprache passt.
    LOCALE = { zh: 'zh-CN', ja: 'ja-JP' }[lang] || tags[bases.indexOf(lang)] || (lang === 'en' ? 'en-GB' : lang);
    FONT = 'LilDots, ' + ({ zh: 'LilDotsZH, ', ja: 'LilDotsJA, ' }[lang] || '') + 'system-ui, sans-serif';
    root.lang = lang === 'zh' ? 'zh-Hans' : lang;
  }
  // Text zu einem Schlüssel. v füllt die Platzhalter, bei v.n = 1 gilt die Einzahl.
  function t(key, v) {
    var forms = (WORDS.hasOwnProperty(key) ? WORDS[key] : key).split('|');
    return forms[v && v.n === 1 ? 0 : forms.length - 1].replace(/\{(\w+)\}/g, function (all, k) { return v && k in v ? v[k] : all; });
  }
  // Text zu einem Code des Servers wie "expired" oder "http:500".
  function say(code) {
    var at = code.indexOf(':'), x = at < 0 ? '' : code.slice(at + 1);
    return code && t('code.' + (at < 0 ? code : code.slice(0, at)), { x: x, n: +x });
  }
  function applyLang() {
    chooseLang();
    document.querySelectorAll('[data-t]').forEach(function (n) { n.textContent = t(n.dataset.t); });
    document.querySelectorAll('[data-t-label]').forEach(function (n) { n.setAttribute('aria-label', t(n.dataset.tLabel)); });
    document.querySelectorAll('[data-t-tip]').forEach(function (n) { n.dataset.tip = t(n.dataset.tTip); });
    document.querySelectorAll('.scale span').forEach(function (n, i) { n.textContent = pct(i * 100); });
    document.querySelectorAll('.langs button').forEach(function (b) {
      b.setAttribute('aria-pressed', String(b.dataset.lang === langChoice));
    });
    usageKey = null; // die Karten enthalten feste Texte
    if (line) { endHover(); $('tip').hidden = true; connection(); }
    draw();
    drawSettingsNote();
    drawLog();
    // Die Zeichenflächen messen und zeichnen Texte, sobald die Schrift bereitsteht.
    return document.fonts.load('20px ' + FONT).then(function () { fontsReady++; queueDraw(); });
  }

  // ---- Farben

  // Farbschema vor dem ersten Zeichnen setzen, damit nichts aufblitzt.
  var KEY = 'lildashboard-theme';
  var prefersDark = matchMedia('(prefers-color-scheme: dark)');
  var choice = 'system';
  var C = {}, RAMP = [];
  function readChoice() {
    var v = stored(KEY);
    if (v !== null) choice = v === 'light' || v === 'dark' ? v : 'system';
  }
  function applyTheme() {
    root.dataset.theme = choice === 'system' ? (prefersDark.matches ? 'dark' : 'light') : choice;
    document.querySelectorAll('.looks button').forEach(function (b) {
      b.setAttribute('aria-pressed', String(b.dataset.choice === choice));
    });
    var icon = document.getElementById('favicon');
    icon.href = icon.dataset[root.dataset.theme];
    readColors(root);
    draw();
  }
  function readColors(node) {
    var css = getComputedStyle(node);
    C = {};
    RAMP = [];
    ['bg', 'panel', 'accent', 'text', 'muted', 'free', 's0', 's1', 's2', 's3', 'g0', 'g1', 'g2', 'g3', 'g4', 'g5',
      't0', 't1', 't2', 't3', 't4', 't5', 't6'].forEach(function (n) {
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
    return v.toLocaleString(LOCALE, { maximumFractionDigits: digits, useGrouping: false });
  }
  function fixed(v, digits) {
    return !has(v) ? '—' : v.toLocaleString(LOCALE, { minimumFractionDigits: digits, maximumFractionDigits: digits, useGrouping: false });
  }
  function dec2(v) { return fixed(v, 2); }
  function small(v) { return dec(v, v < 10 ? 1 : 0); }
  // Geschützte Leerzeichen halten Zahl und Einheit beim Umbruch zusammen.
  function joined(s) { return s.replace(/ /g, '\u00a0'); }
  // Knapp für große Zahlen und Achsen, sonst in der Schreibweise der Sprache.
  function percent(v) { return has(v) ? Math.round(v) + '%' : '—'; }
  function pct(v, digits) {
    return has(v) ? (v / 100).toLocaleString(LOCALE, { style: 'percent', maximumFractionDigits: digits || 0 }) : '—';
  }

  function unit(i) { return WORDS.units.split(' ')[i]; }
  function bytes(v) {
    var i = 0;
    while (v >= 1024 && i < 5) { v /= 1024; i++; }
    return [dec(v, (i > 3 ? 1 : 0) + (v < 100 ? 1 : 0)), unit(i)];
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
    return { max: max, unit: unit(i) + '/s', tick: function (share) { return dec(share * max / Math.pow(1024, i), 0); } };
  }
  // Zwei aktuelle Raten in gemeinsamer Einheit, unabhängig von der Skala.
  function ratePair(a, b) {
    var top = Math.max(a, b), i = top >= Math.pow(1024, 3) ? 3 : top >= 1024 * 1024 ? 2 : 1, div = Math.pow(1024, i);
    return [small(a / div), small(b / div), unit(i) + '/s'];
  }
  function rate(v) { var p = ratePair(v, 0); return p[0] + ' ' + p[2]; }
  function peak(cols) {
    return cols.reduce(function (m, v) { return v !== null && v > m ? v : m; }, 0);
  }
  function clock(ms, seconds) {
    var o = { hour: '2-digit', minute: '2-digit' };
    if (seconds) o.second = '2-digit';
    if (lang === 'zh' || lang === 'ja') o.hourCycle = 'h23'; // Zeichen für Vormittag und Nachmittag fehlen der Schrift
    return new Date(ms).toLocaleTimeString(LOCALE, o);
  }
  function dayMonth(ms) { return new Date(ms).toLocaleDateString(LOCALE, { day: '2-digit', month: '2-digit' }); }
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
    'T': '11111 00100 00100 00100 00100 00100 00100', 'g': '00000 00000 01111 10001 01111 00001 01110',
    'j': '0001 0000 0011 0001 0001 1001 0110',
    'a': '00000 00000 01110 00001 01111 10001 01111', 'd': '00001 00001 01101 10011 10001 10001 01111',
    'h': '10000 10000 10110 11001 10001 10001 10001', 'i': '010 000 110 010 010 010 111',
    'l': '110 010 010 010 010 010 111', 'o': '00000 00000 01110 10001 10001 10001 01110',
    'r': '00000 00000 10110 11001 10000 10000 10000', 's': '00000 00000 01111 10000 01110 00001 11110',
    '.': '0 0 0 0 0 0 1', ',': '00 00 00 00 00 01 10', ':': '0 0 1 0 0 1 0',
    '—': '00000 00000 00000 11111 00000 00000 00000', '-': '000 000 000 111 000 000 000',
    '/': '001 001 010 010 010 100 100', '<': '000 001 010 100 010 001 000',
    ' ': '000 000 000 000 000 000 000'
  };
  // Zeigt s in node als Punktmatrix, der Text bleibt für Screenreader erhalten.
  // p ist der gewünschte Punktabstand in CSS-Pixeln, max die verfügbare Breite.
  // Punkte liegen auf ganzen Gerätepixeln; neu gezeichnet wird nur bei Änderung.
  // Reicht der Platz nur für winzige Punkte, erscheint s in der einreihigen Schrift.
  // Der Titel darf feiner werden als die Zahlen (least = kleinster Punktabstand).
  // Mit like richtet sich die Größe nach diesem Text, falls er breiter ist als s.
  var ruler = document.createElement('canvas').getContext('2d'), HAN = /([\u2e80-\uffff]+)/;
  function matrix(s) {
    return Array.from(s, function (c) { var g = c in GLYPHS ? GLYPHS[c] : GLYPHS['—']; return g.split(' '); });
  }
  function columnsOf(glyphs) {
    return glyphs.reduce(function (n, g) { return n + g[0].length + 1; }, -1);
  }
  function dots(node, s, p, max, least, like) {
    var glyphs = matrix(s), cols = columnsOf(glyphs), dpr = devicePixelRatio || 1;
    var most = like ? Math.max(cols, columnsOf(matrix(like))) : cols;
    var k = Math.min(Math.max(2, Math.round(p * dpr)), Math.floor(max * dpr / (2 * most)));
    // Bei zwei Gerätepixeln Abstand bliebe von jedem Punkt nur einer übrig, das ist zu blass.
    // Mit chinesischen oder japanischen Einheiten gilt das immer: 日 sähe aus wie eine 8.
    var em = 0;
    if (k < Math.max(3, (least || 1.3) * dpr) || HAN.test(s)) {
      ruler.font = '100px ' + FONT;
      most = Math.max(ruler.measureText(s).width, like ? ruler.measureText(like).width : 0) / 10 - 1.25; // ohne Rand rechts
      em = 10 * Math.max(P, Math.floor(Math.min(2 * p * dpr, max * dpr / most)) / dpr);
    }
    var key = [s, em || k, dpr].join('|');
    if (node.dotKey === key) return;
    node.dotKey = key;
    if (em) {
      node.style.fontSize = em + 'px';
      node.style.lineHeight = 0.7; // sieben Punktreihen, so hoch wie das SVG
      // Die Einheiten selbst bleiben so groß wie im Fließtext, sie sind höher als Ziffern.
      node.replaceChildren.apply(node, s.split(HAN).map(function (part, i) { return i % 2 ? el('span', 'han', part) : part; }));
      return;
    }
    node.style.fontSize = node.style.lineHeight = '';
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
      x += g[0].length + 1;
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
    var max = (phone ? conn.offsetLeft - 6 : innerWidth - conn.offsetWidth - 40) - brand.offsetLeft;
    dots(brand, 'LilDashBoard', phone ? 1.5 : 3, max, 1);
    // Passen auf dem Handy nicht alle Namen in höchstens zwei Zeilen in die Leiste, wird
    // ihre Schrift feiner, bis hinab zu einem Punktabstand von 1px. Reicht auch das nicht,
    // stehen nur die Symbole in der Leiste und der aktuelle Name darunter.
    var nav = document.querySelector('nav'), key = [phone, innerWidth, P, lang, fontsReady, nav.querySelectorAll('[hidden]').length].join();
    if (nav.fitKey === key) return;
    nav.fitKey = key;
    var dpr = devicePixelRatio || 1, step = Math.round(P * dpr);
    function name(p) { if (p) nav.style.setProperty('--name', p + 'px'); else nav.style.removeProperty('--name'); }
    function tight() {
      return nav.scrollWidth > nav.clientWidth || Array.from(nav.children).some(function (a) {
        var name = a.lastChild;
        return !a.hidden && (name.offsetWidth > a.clientWidth - 2 * P || name.offsetHeight > 2.7 * parseFloat(getComputedStyle(name).fontSize));
      });
    }
    nav.classList.remove('tight');
    name();
    if (!phone) return;
    while (tight() && step - 1 >= Math.max(2, dpr)) name(--step / dpr);
    if (tight()) { name(); nav.classList.add('tight'); }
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
    this.ctx.font = 10 * P + 'px ' + FONT;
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
    var key = [w, h, dpr, root.dataset.theme, lang, fontsReady, state].join('|'), look = root.dataset.theme + w;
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

  // Die Zahl bekommt den Platz links vom Ring abzüglich GAP. Alle vier richten
  // sich nach "48°C", nur eine breitere wie "100%" wird für sich allein kleiner.
  var GAP = 14, MIDDLE = 61; // MIDDLE ist die gemeinsame Mittelachse von Zahl und Ring
  // Mit last ist es die große Fassung der Ansicht "System" mit drei Zeilen darunter.
  function gauge(id, share, value, sub, more, last) {
    var card = $(id), color = has(share) ? heat(share) : C.free, tiny = innerWidth < 360, dpr = devicePixelRatio || 1;
    card.style.setProperty('--c', color);
    var hero = last !== undefined, middle = !hero ? MIDDLE : mode() === 'm' ? 68 : 66, drop = hero && mode() !== 'm' ? 20 : 0;
    var place = ringPlace(card.clientWidth, hero), node = card.querySelector('.value');
    dots(node, value, mode() !== 'm' ? 3 : tiny ? 1.5 : 2, place.left - GAP - node.offsetLeft, tiny ? 2 : 0, hero ? '100%' : '48°C');
    node.style.top = Math.round((middle - node.offsetHeight / 2) * dpr) / dpr + 'px';
    setText(card.querySelector('.sub'), sub);
    setText(card.querySelector('.more'), more);
    if (hero) setText(card.querySelector('.last'), last);
    var n = 34, on = lit(share, n);
    paint(card.querySelector('.plot'), [on, color].join(), function (pen, w) {
      var at = ringPlace(w, hero);
      ring(pen, at.cx, middle + drop - 5.5 * at.s, at.s, n, on, color, 1);
    });
  }
  // Zahl der farbigen von n Punkten: mindestens einer, voll erst bei 100 %.
  function lit(share, n) {
    if (!has(share) || share <= 0) return 0;
    return share >= 1 ? n : Math.max(1, Math.min(n - 1, Math.round(share * n)));
  }
  // Größe und Lage des Rings in einer Karte der Breite w, left ist seine linke Kante.
  function ringPlace(w, hero) {
    var big = Math.min(mode() === 'm' ? 1 : 1.2, w / 270);
    if (hero) return { s: big, cx: w - 14 - 57 * big, left: w - 15 - 114 * big };
    var s = Math.min(1, w / (w < 260 ? 345 : 300)), cx = w - 9 - 57 * s;
    return { s: s, cx: cx, left: cx - 57 * s - 1 };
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
    while (ticks > 2 && ticks * (pen.width(clock(h.now)) + 4 * P) > x1 - x0) ticks = (ticks + 1) / 2;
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

  // Kapseln mit dem aktuellen Wert über dem Ende der Kurven. Jede ist [Spalten, Lage,
  // Name, Wert, Abstand, Punktgröße, Text], die hintere zuerst.
  function flags(pen, head, list) {
    var ends = [], r = 5.5 * P + 2;
    list.forEach(function (p) {
      var end = p[0][p[0].length - 1];
      if (end === null || !has(p[3])) return;
      var x = p[1].x + (p[0].length - 1) * p[1].pitch, y = p[1].base - clamp(end / 100) * p[1].tall, up = Math.max(head + r + 2, y - p[4]);
      // Liegen beide Kapseln auf einer Höhe, rückt die vordere nach unten.
      if (ends.length && Math.abs(up - ends[0]) < 2 * r + 3) up = ends[0] + 2 * r + 4;
      ends.push(up);
      for (var q = Math.min(y, up); q < Math.max(y, up); q += 4) pen.dot(x, q, 0.9, heat(p[3] / 100));
      pen.dot(x, y, p[5] + 0.4, heat(end / 100));
      pen.dot(x, up, 10, heat(p[3] / 100), 0.35);
      pen.flush();
      pen.dot(x, up, 6, heat(p[3] / 100));
      pen.flush();
      pen.pill(x - 14, up, p[2] + ' ' + p[6], heat(p[3] / 100), r);
    });
  }

  function drawHistory(d) {
    var h = d.history, card = $('history'), cv = card.querySelector('.plot'), m = mode();
    card.style.setProperty('--c', has(d.cpu.pct) ? heat(d.cpu.pct / 100) : C.free);
    var ramNow = d.mem.total && has(d.mem.used) ? 100 * d.mem.used / d.mem.total : null;
    cv.setAttribute('aria-label', t('history', { cpu: pct(d.cpu.pct), ram: pct(ramNow) }));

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
        flags(pen, head, [[ram, back, t('ram'), ramNow, 30, 2.8, pct(ramNow)], [cpu, front, t('cpu'), d.cpu.pct, 52, 5, pct(d.cpu.pct)]]);
      }
      cv.plot = {
        x0: front.x, pitch: front.pitch, n: n, top: front.base - front.tall, base: front.base + 12, time: timeOf(h, n),
        rows: function (k) {
          return cpu[k] === null && ram[k] === null ? null : [[t('cpu'), cpu[k]], [t('ram'), ram[k]]].map(function (r) {
            return [r[1] === null ? C.free : heat(r[1] / 100), pct(r[1], 1), r[0]];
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
      var x0 = pen.width('0000') + 24, x1 = w - 22, base = ht - 33, top = head + 12, tall = base - top, half = 3.25, row = 5.1;
      var n = Math.floor((x1 - x0) / (2 * half)) + 1, pitch = (x1 - x0) / (n - 1);
      var a = columns(h, va, n), b = columns(h, vb, n), scale = rateScale(Math.max(peak(a), peak(b)));
      var ca = id === 'network' ? C.s0 : C.s2, cb = id === 'network' ? C.s1 : C.s3;
      half = pitch / 2;
      [0, 0.5, 1].forEach(function (s) {
        for (var x = x0; x <= x1; x += 8) pen.dot(x, base - s * tall, 0.6, C.free, 0.6);
        if (known && (s !== 0.5 || tall > 20 * P)) pen.text(x0 - 10, base - s * tall, scale.tick(s), 'right');
      });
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
      if (known) pen.text(x0 - 10 + 5 * P, top, scale.unit, 'left', C.muted, true);
      cv.plot = {
        x0: x0, pitch: pitch, n: n, top: top, base: base, time: timeOf(h, n),
        rows: function (k) {
          return a[k] === null ? null : [[ca, rate(a[k]), names[0]], [cb, rate(b[k] || 0), names[1]]];
        }
      };
    });
  }
  // Die Werte stehen rechts vom Titel, wenn dort auch vierstellige Platz haben, sonst
  // in beiden Karten darunter. Nach den aktuellen Werten darf sich das nicht richten,
  // sonst spränge die Seite beim Aktualisieren.
  function stackRates(cards) {
    ruler.font = 10 * P + 'px ' + FONT;
    var need = cards.map(function (c) {
      var s = c[2] + c[0] + ' 1023' + c[1] + ' 1023 ' + unit(2) + '/s';
      return ruler.measureText(s).width + 23 * P + 14; // dazu Icon und Abstände
    });
    document.querySelectorAll('.rate').forEach(function (card) {
      card.classList.toggle('stacked', Math.max.apply(null, need) > card.clientWidth - 28);
    });
  }
  function rates(id, h, va, vb, now, marks, names) {
    var known = has(now[0]) && has(now[1]), p = known ? ratePair(now[0], now[1]) : null, m = $(id).querySelector('.meta');
    var text = known ? [marks[0] + ' ' + p[0], marks[1] + ' ' + p[1] + ' ' + p[2]] : ['—', ''];
    if (m.children.length !== 2) m.replaceChildren(el('span', 'a'), el('span', 'b'));
    setText(m.children[0], text[0]);
    setText(m.children[1], text[1]);
    setText($(id).querySelector('h2 span'), names[2]);
    $(id).querySelector('.plot').setAttribute('aria-label',
      names[2] + ', ' + (known ? names[0] + ' ' + rate(now[0]) + ', ' + names[1] + ' ' + rate(now[1]) : t('nodata')));
    weave(id, h, va, vb, names, known);
  }

  // ---- Speicher als Punktzylinder

  // Ein Zylinder braucht samt Beschriftung 90 px und 8 px Abstand. Passen nicht alle
  // nebeneinander, wird die Karte breiter, reicht auch das nicht, werden es Zeilen.
  var fsKey = '';
  function placeStorage(list, count) {
    var box = $('bottom'), key = [count, $('main').clientWidth, box.classList.contains('none'), box.classList.contains('many')].join();
    if (key === fsKey) return;
    fsKey = key;
    function fits() { return list.clientWidth - 28 >= 98 * count - 8; }
    list.classList.remove('lines');
    box.classList.remove('broad');
    if (!fits()) box.classList.add('broad');
    list.classList.toggle('lines', !fits());
    queueDraw(); // die Dienste sind schon gezeichnet, aber jetzt anders breit
  }
  function drawStorage(d) {
    var list = $('storage').querySelector('.fslist'), max = 0;
    placeStorage(list, (d.fs || []).length);
    if (!d.fs || !d.fs.length) {
      var empty = el('p');
      dots(empty, '—', 2, list.clientWidth - 28);
      list.replaceChildren(empty);
      $('storage').style.setProperty('--c', C.free);
      return;
    }
    var lines = list.classList.contains('lines');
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
      var name = cell.children[2].firstChild;
      dots(cell.children[0], fs.used > 0 && share < 0.005 ? '<1%' : percent(share * 100), mode() === 'm' ? 1.5 : 2, lines ? cell.children[0].clientWidth : cell.clientWidth);
      setText(name, (fs.kind ? fs.kind + ' (' : '') + (fs.label.normalize() || t('root')) + (fs.kind ? ')' : ''));
      name.classList.toggle('own', !!fs.label);
      setText(cell.children[2].lastChild, usage(fs.used, fs.total));
      cell.dataset.tip = fs.mount.normalize();
      paint(cell.cv, Math.round(share * 200) + (fs.used > 0 ? 'x' : '') + lines, function (pen, w, h) {
        (lines ? tube : cylinder)(pen, w, h, share, fs.used > 0);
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

  // Derselbe Zylinder liegend für die Zeilen, gefüllt von links.
  function tube(pen, w, h, share, used) {
    var r = h / 2 - 3, flat = 0.3 * r, n = Math.max(4, Math.round((w - 2 * flat - 6) / 6)), pitch = (w - 2 * flat - 6) / n;
    var x0 = flat + 3, cy = h / 2, on = used ? lit(share, n) : -1, color = heat(share), i, j, a, d;
    for (i = 0; i <= n; i++) {
      for (j = 0; j <= 4; j++) {
        a = (j / 4 - 0.5) * Math.PI;
        d = Math.cos(a);
        pen.dot(x0 + i * pitch + flat * d, cy + r * Math.sin(a), i <= on ? 0.9 + 1.1 * d : 0.7 + 0.6 * d, i <= on ? color : C.free, 0.55 + 0.45 * d);
      }
    }
    pen.flush();
  }

  function drawServer(d) {
    var up = d.uptime, two = function (v) { return String(v).padStart(2, '0'); };
    function value(id, text) {
      var node = $(id);
      dots(node, text, mode() === 'm' ? 1.5 : 2, node.parentNode.clientWidth);
    }
    value('uptime', !has(up) ? '—' :
      t('uptime.value', { d: Math.floor(up / 86400), time: two(Math.floor(up / 3600) % 24) + ':' + two(Math.floor(up / 60) % 60) }));
    // Zwei Nachkommastellen nur unter 10. Reicht die Breite nicht, fallen sie weg.
    for (var digits = d.load && Math.max.apply(null, d.load) >= 9.95 ? 1 : 2; digits >= 0; digits--) {
      value('load', d.load ? d.load.map(function (v) { return fixed(v, digits); }).join('/') : '—');
      if ($('load').scrollWidth <= $('load').clientWidth) break;
    }
    value('procs', has(d.procs) ? String(d.procs) : '—');
    value('containers', has(d.containers) ? String(d.containers) : '—');
  }

  // ---- System: CPU, Kerne und RAM genauer

  function sum(list) { return list.reduce(function (a, b) { return a + b; }, 0); }
  function known(list) { return list.filter(has); }
  // Werte ohne Wiederholung und ohne leere, verbunden zu einem Text.
  function distinct(list, glue) {
    return list.filter(function (v, i) { return v && list.indexOf(v) === i; }).join(glue);
  }
  // Höchstens drei Ziffern, aus 1014 MiB wird 0,99 GiB. Darauf ist die Legende ausgelegt.
  function size(v) {
    for (var i = 0, n = v; n >= 1000 && i < 5; i++) n /= 1024;
    return !has(v) ? '—' : joined(i && n < 1 ? dec(n, 2) + ' ' + unit(i) : bytes(v).join(' '));
  }
  function ghz(v, digits) { return has(v) ? joined(fixed(v, digits) + ' GHz') : '—'; }
  function degrees(v, short) { return has(v) ? Math.round(v) + (short ? '°' : '°C') : '—'; }
  function warmth(v) { return has(v) ? heat(v / 100) : C.free; }
  // Beschriftung und Wert je Zeile, angelegt nur einmal. rows sind [Name, Wert, Farbe].
  function facts(dl, rows) {
    while (dl.children.length < rows.length) {
      var row = el('div');
      row.append(el('dt'), el('dd'));
      dl.append(row);
    }
    rows.forEach(function (r, i) {
      var row = dl.children[i];
      setText(row.children[0], r[0]);
      setText(row.children[1], r[1]);
      row.children[1].style.color = r[2] || '';
    });
  }

  function drawMachine(d) {
    var hw = d.hw, m = d.mem, share = has(m.used) && m.total ? m.used / m.total : null;
    var groups = hw.groups || [], many = sum(groups.map(function (g) { return g.cores.length; }));
    $('system').classList.toggle('lots', many > 32 && mode() === 'd');

    gauge('sys-cpu', has(d.cpu.pct) ? d.cpu.pct / 100 : null, percent(d.cpu.pct), t('load.total'),
      items(t('avg') + ' ' + percent(d.cpu.avg), t('max') + ' ' + percent(d.cpu.peak)), t('since', { time: clock(d.cpu.since) }));
    var model = $('sys-spec').firstChild;
    setText(model, (hw.sockets > 1 ? hw.sockets + ' × ' : '') + (hw.model || '—'));
    model.classList.remove('long');
    model.classList.toggle('long', model.scrollWidth > model.clientWidth);
    facts($('sys-spec').lastChild, [
      [t('cores.title'), items(has(d.cpu.cores) ? String(d.cpu.cores) : '—', t('threads', { n: has(d.cpu.threads) ? d.cpu.threads : '—' }))],
      [t('layout'), groups.length && groups[0].kind ? groups.map(function (g) {
        return joined(g.cores.length + ' ' + g.kind.replace(/^(Cortex|Neoverse)-/, ''));
      }).join(' + ') : hw.uniform ? t('layout.same') : '—'],
      [t('clock'), ghz(d.cpu.ghz, 2)], [t('clock.max'), ghz(hw.max, 1)],
      [t('temp'), degrees(d.temp.now), has(d.temp.now) ? warmth(d.temp.now) : ''],
      ['L1', size(hw.l1)], ['L2', size(hw.l2)], ['L3', size(hw.l3)]
    ]);
    drawCores(d, groups, many);

    gauge('sys-ram', share, percent(share === null ? null : share * 100), t('mem.used', { size: size(m.used) }),
      t('of', { total: size(m.total) }), t('mem.avail', { size: size(m.avail) }));
    drawSplit(m);
    drawModules(d.modules || [], d.board || {});

    var h = d.history, warm = has(d.temp.now) || known(h.temp).length > 0;
    setText($('sys-cputrend').querySelector('.meta'), warm ? t('trend.layers') : items(t('load.now'), t('temp') + ' —'));
    trend('sys-cputrend', h, { name: t('load.now'), vals: h.cpu, now: d.cpu.pct, text: percent(d.cpu.pct), say: function (v) { return pct(v, 1); } },
      warm ? { name: t('temp'), vals: h.temp, now: d.temp.now, text: degrees(d.temp.now), say: function (v) { return has(v) ? dec(v, 1) + ' °C' : '—'; } } : null);
    trend('sys-ramtrend', h, { name: t('ram'), vals: h.ram, now: share === null ? null : share * 100, text: percent(share === null ? null : share * 100), say: function (v) { return pct(v, 1); } }, null);
  }

  // Jeder Kern ist ein Feld: Säulen sind seine Threads, der Sockel ist seine Temperatur.
  // Wie viele Felder in einer Zeile stehen, richtet sich nach Kernen und Breite.
  var coreKey = '';
  function drawCores(d, groups, many) {
    var card = $('sys-cores'), box = card.querySelector('.groups'), m = mode(), S = m === 'm' ? 4 : m === 'd' && many > 32 ? 12 : 8;
    card.style.setProperty('--c', has(d.cpu.pct) ? heat(d.cpu.pct / 100) : C.free);
    setText(card.querySelector('.meta'), items(t('hint.thread'), t('hint.temp')));
    var key = JSON.stringify(groups.map(function (g) { return [g.kind].concat(g.cores.map(function (c) { return c.threads.length; })); }));
    if (key !== coreKey) {
      coreKey = key;
      endHover();
      box.replaceChildren.apply(box, groups.map(function (g) {
        var group = el('div', 'group'), head = el('p'), grid = el('div', 'grid');
        head.append(el('b'), el('span'));
        g.cores.forEach(function (c) {
          var cell = el('div', 'core'), top = el('p', 'top'), pit = el('div', 'pit'), loads = el('p', 'loads');
          top.append(el('span'), el('span'));
          c.threads.forEach(function () { loads.append(el('span')); });
          cell.cv = el('canvas', 'plot');
          cell.cv.setAttribute('aria-hidden', 'true');
          bindHover(cell.cv);
          watcher.observe(cell.cv);
          pit.append(cell.cv);
          cell.append(top, pit, loads, el('p'));
          grid.append(cell);
        });
        group.append(head, grid);
        return group;
      }));
    }
    var plans = groups.map(function (g) {
      var n = g.cores.length, most = Math.max.apply(null, g.cores.map(function (c) { return c.threads.length; }));
      // Bei Hybrid-CPUs und wenigen Kernen bekommt jeder Thread ein Feld, sonst jeder Kern.
      var span = n <= 4 && !g.kind ? S / 4 : (n <= 8 && m !== 'm') || g.kind ? Math.min(most, S / 2) : 1;
      var rows = Math.ceil(n / Math.floor(S / span));
      return { most: most, rows: rows, per: Math.ceil(n / rows) };
    });
    var single = sum(plans.map(function (p) { return p.rows; })) === 1, tall = m === 'm' ? (single ? 66 : 46) : single ? 118 : 50, count = 0;
    groups.forEach(function (g, i) {
      var p = plans[i], group = box.children[i], grid = group.lastChild, letters = /^(P|E|LP)$/.test(g.kind);
      var threads = sum(g.cores.map(function (c) { return c.threads.length; }));
      group.firstChild.firstChild.hidden = !g.kind;
      setText(group.firstChild.firstChild, letters ? t('kind', { kind: g.kind }) : g.kind);
      setText(group.firstChild.lastChild, items(has(d.cpu.cores) ? t('cores', { n: g.cores.length }) : t('cores', { n: '—' }),
        t('threads', { n: threads }), has(g.max) ? t('clock.upto', { ghz: ghz(g.max, 1) }) : t('clock') + ' —'));
      grid.style.gridTemplateColumns = 'repeat(' + p.per + ',minmax(0,1fr))';
      var w = grid.clientWidth / p.per, names = g.cores.map(function (c, k) {
        count++;
        return has(d.cpu.cores) ? (letters ? g.kind + (k + 1) : 'C' + count) : 'T' + c.threads[0].id;
      });
      var short = w < 24 + (5 * names[names.length - 1].length + 27) * P;
      g.cores.forEach(function (c, k) { drawCore(grid.children[k], c, names[k], w, tall, short, k % p.per === 0); });
    });
  }
  function drawCore(cell, c, name, w, tall, short, first) {
    var T = c.threads.length, single = tall > 100, slot = Math.min(single ? 124 : 92, 0.94 * w / T), rx = T > 1 ? Math.min(single ? 34 : 20, slot * 0.31) : Math.min(single ? 34 : 20, w * 0.2);
    var loads = c.threads.map(function (th) { return th.load; }), top = cell.children[0], pit = cell.children[1], row = cell.children[2];
    cell.classList.toggle('first', first);
    cell.now = c;
    setText(top.children[0], name);
    setText(top.children[1], degrees(c.temp, short));
    top.children[1].style.color = has(c.temp) ? warmth(c.temp) : '';
    // Haben nicht alle Threads Platz für "100%", steht dort das Mittel des Kerns.
    var each = T === 1 || slot >= 21 * P, mean = known(loads).length ? sum(known(loads)) / known(loads).length : null;
    loads.forEach(function (v, i) {
      row.children[i].hidden = !each && i > 0;
      row.children[i].style.width = each && T > 1 ? slot + 'px' : '';
      setText(row.children[i], percent(each ? v : mean));
    });
    setText(cell.lastChild, ghz(known(c.threads.map(function (th) { return th.ghz; })).reduce(function (a, b) { return a === null || b > a ? b : a; }, null), 1));
    pit.style.height = tall + 26 + 'px';
    paint(cell.cv, [loads.map(function (v) { return has(v) ? Math.round(v) : '-'; }), has(c.temp) ? Math.round(c.temp) : '-', tall].join(), function (pen, w) {
      var mid = w / 2, base = tall + 7, x0 = mid - (T - 1) / 2 * slot;
      plate(pen, mid, base, Math.min(w / 2 - (w < 84 ? 5 : 8), T > 1 ? (T - 1) / 2 * slot + rx + 10 : rx + 15), c.temp);
      loads.forEach(function (v, i) { pillar(pen, x0 + i * slot, base, rx, tall, v); });
      cell.cv.plot = {
        x0: x0, pitch: slot, n: T, top: 2, base: base,
        time: function () { return items(name, t('temp') + ' ' + degrees(cell.now.temp)); },
        rows: function (k) {
          var th = cell.now.threads[k];
          return [[has(th.load) ? heat(th.load / 100) : C.free, pct(th.load, 1), t('thread', { n: th.id })], ['transparent', ghz(th.ghz, 2), t('clock')]];
        }
      };
    });
  }
  function around(n, cx, cy, rx, ry, fn) {
    for (var i = 0; i < n; i++) {
      var a = 2 * Math.PI * i / n;
      fn(cx + rx * Math.cos(a), cy + ry * Math.sin(a), (1 + Math.sin(a)) / 2);
    }
  }
  function plate(pen, cx, cy, rx, temp) {
    var color = warmth(temp), ry = Math.max(8, Math.min(14, rx * 0.2)), n = Math.round(rx * 0.62);
    [2, 1, 0].forEach(function (layer) {
      around(n, cx, cy, rx, ry, function (x, y, d) { pen.dot(x, y + layer * 3.6, 0.7 + 1.5 * d, color, [1, 0.6, 0.3][layer] * (0.45 + 0.55 * d)); });
      pen.flush();
    });
    around(Math.round(n * 0.8), cx, cy, rx * 0.8, ry * 0.72, function (x, y) { pen.dot(x, y, 0.65, color, 0.7); });
    pen.flush();
  }
  function pillar(pen, cx, bottom, rx, tall, load) {
    var ry = Math.max(3, rx * 0.27), n = rx < 13 ? 14 : rx > 24 ? 28 : 18, z = rx > 24 ? 1.3 : 1, rows = Math.round(tall / 5.2), step = tall / rows;
    var share = has(load) ? clamp(load / 100) : 0, color = heat(share), level = bottom - share * tall;
    function wall(front) {
      for (var j = 0; j <= rows; j++) {
        var full = share > 0 && j <= share * rows + 0.001;
        around(n, cx, bottom - j * step, rx, ry, function (x, y, d) {
          if ((d >= 0.499) !== front) return;
          if (full) pen.dot(x, y, z * (0.7 + 1.1 * d), color, front ? Math.min(1, 0.55 + 0.5 * d) : 0.4);
          else pen.dot(x, y, 0.55 + 0.5 * d, C.free, front ? 0.5 + 0.5 * d : 0.6);
        });
      }
      pen.flush();
    }
    wall(false);
    if (share > 0) {
      [[n + 4, 0.84], [Math.round(n * 0.7), 0.5]].forEach(function (r) {
        around(r[0], cx, level, rx * r[1], ry * r[1], function (x, y) { pen.dot(x, y, 1.05, color); });
      });
      pen.dot(cx, level, 1.1, color);
      pen.flush();
    }
    wall(true);
  }

  // Verlauf einer Größe als Punktgelände, dahinter wahlweise eine zweite. Deren Achse
  // steht rechts außerhalb beider Kurven, damit keine Kurve sie überdecken kann.
  // front und back sind {name, vals, now, text, say}.
  function trend(id, h, front, back) {
    var card = $(id), cv = card.querySelector('.plot'), head = headOf(card), phone = mode() === 'm';
    card.style.setProperty('--c', has(front.now) ? heat(front.now / 100) : C.free);
    cv.setAttribute('aria-label', [card.querySelector('h2 span').textContent, front.name + ' ' + front.text].concat(back ? back.name + ' ' + back.text : []).join(', '));
    paint(cv, [h.now, head, !!back], function (pen, w, ht) {
      var slim = phone || w < 500, shift = back ? (slim ? 21 : 56) : slim ? 14 : 40, i, j, x;
      var x0 = slim ? pen.width('100%') + 26 : 79, end = slim ? 25 : back ? 70 : 55, base = ht - (slim ? 45 : 52), top = head + (slim ? 22 : 26);
      var n = Math.round((w - x0 - end) / (slim ? 7 : 9.5)) + 1, gap = back ? Math.min(74, (base - top) * 0.36) : 0;
      var a = columns(h, front.vals, n), b = back && columns(h, back.vals, n);
      var f = { x: x0, pitch: (w - x0 - end) / (n - 1), base: base, tall: base - top - gap, row: slim ? 6 : 7, min: 0.6, max: slim ? 2 : 2.5, crest: slim ? 2.6 : 3.1, glow: [] };
      if (back) {
        var g = { x: x0 + shift, pitch: (w - x0 - end - 2 * shift) / (n - 1), base: base - Math.min(gap, 60), row: slim ? 4.2 : 4.9, min: 0.4, max: 1.35, crest: slim ? 1.6 : 1.8, glow: [] };
        g.tall = g.base - top;
        if (!slim) {
          for (i = 0; i <= 16; i++) pen.dot(w - end + 16, g.base - g.tall * i / 16, 0.75, heat(i / 16), 0.9);
          [0, 0.5, 1].forEach(function (s) {
            for (x = g.x; x < w - end + 10; x += 8) pen.dot(x, g.base - g.tall * s, 0.6, C.free, 0.7);
            if (s !== 0.5 || g.tall > 22 * P) pen.text(w - end + 23, g.base - g.tall * s, s * 100 + '°', 'left');
          });
          pen.flush();
        }
        terrain(pen, b, g);
        pen.flush();
        halo(pen, g.glow, 3.6);
      }
      var rows = slim ? 7 : 9, count = Math.round((w - x0 - end + 26) / (slim ? 7.5 : 17));
      for (i = rows - 1; i >= 0; i--) {
        var inset = i * shift / 8, left = x0 - 13 + inset, right = w - end + 13 - inset;
        for (j = 0; j <= count; j++) pen.dot(left + (right - left) * j / count, base + (slim ? 13 : 17) - i * (slim ? 7 : 8.5), (slim ? 2 : 2.4) - i * 0.17, C.free, 1 - i * 0.07);
      }
      pen.flush();
      terrain(pen, a, f);
      pen.flush();
      halo(pen, f.glow, 2 * f.crest);
      for (x = x0, i = 0; x <= w - end + 1; x += 11, i++) {
        var v = a[Math.min(n - 1, Math.round((x - x0) / f.pitch))];
        if (v === null) continue;
        v = clamp(v / 100);
        if (i % 2) pen.dot(x, base + 10 - 20 * v, slim ? 4.4 : 5, heat(v * 0.4), 0.2);
        else pen.dot(x, base + 7 - 0.4 * f.tall * v, slim ? 2.8 : 3.5, heat(v * 0.6), 0.4);
      }
      pen.flush();
      for (i = 0; i <= 16; i++) pen.dot(x0 - 9, base - f.tall * i / 16, slim ? 1 : 1.3, heat(i / 16));
      [0, 0.5, 1].forEach(function (s) {
        if (s !== 0.5 || f.tall > 22 * P) pen.text(x0 - 15, base - f.tall * s, s * 100 + '%', 'right');
      });
      timeAxis(pen, h, x0 - 13, w - end + 13, ht - (slim ? 12 : 16), slim ? 3 : 5);
      var ends = [[a, f, front.name, front.now, 26, 4.6, front.text]];
      if (back) ends.unshift([b, g, back.name, back.now, 24, 2.4, back.text]);
      if (!phone) flags(pen, head, ends);
      else {
        ends.forEach(function (e) {
          var v = e[0][n - 1], at = e[1];
          if (v === null) return;
          pen.dot(at.x + (n - 1) * at.pitch, at.base - clamp(v / 100) * at.tall, 7, heat(v / 100), 0.35);
          pen.flush();
          pen.dot(at.x + (n - 1) * at.pitch, at.base - clamp(v / 100) * at.tall, 4, heat(v / 100));
          pen.flush();
        });
      }
      cv.plot = {
        x0: x0, pitch: f.pitch, n: n, top: base - f.tall, base: base + 12, time: timeOf(h, n),
        rows: function (k) {
          var list = [[a, front]].concat(back ? [[b, back]] : []);
          return list.every(function (r) { return r[0][k] === null; }) ? null : list.map(function (r) {
            return [warmth(r[0][k]), r[1].say(r[0][k]), r[1].name];
          });
        }
      };
    });
  }

  // Aufteilung des RAM als liegende Röhre mit Legende. "Used" ist gesamt minus
  // verfügbar und deshalb nicht die Summe der Teile.
  function drawSplit(m) {
    var card = $('sys-split'), cv = card.querySelector('.plot'), dl = card.querySelector('dl');
    var parts = [['apps', m.apps, 's0'], ['shared', m.shared, 's3'], ['cache', m.cache, 's2'], ['buffers', m.buffers, 's1'], ['free', m.free, 'free']];
    setText(card.querySelector('.meta'), t('of', { total: size(m.total) }));
    if (!dl.firstChild) {
      parts.concat([['inuse']]).forEach(function (p) {
        var row = el('div'), name = el('dt'), led = el('i', 'led');
        if (p[2]) { led.style.setProperty('--c', 'var(--' + p[2] + ')'); row.append(led); }
        row.append(name, el('dd'));
        dl.append(row);
      });
    }
    var widest = 0;
    ruler.font = 10 * P + 'px ' + FONT;
    parts.concat([['inuse', m.used]]).forEach(function (p, i) {
      var name = t('mem.' + p[0]), row = dl.children[i];
      widest = Math.max(widest, ruler.measureText(name + ' 99,9 ' + unit(2)).width + 14);
      setText(row.querySelector('dt'), name);
      setText(row.lastChild, size(p[1]));
    });
    card.classList.toggle('single', 2 * widest + (mode() === 'm' ? 14 : 24) > card.clientWidth - 28);

    // Ohne vollständige Angaben bleibt die Röhre leer.
    var whole = m.total > 0 && parts.every(function (p) { return has(p[1]); }), upto = 0;
    var ends = parts.map(function (p) { return whole ? (upto += p[1]) / m.total : 0; });
    paint(cv, ends.map(function (v) { return Math.round(v * 400); }).join(), function (pen, w, h) {
      pipe(pen, w, h, function (n) {
        return Array.from({ length: n }, function (_, i) {
          for (var k = 0; k < 4 && (i + 0.5) / n > ends[k]; k++);
          return C[parts[k][2]];
        });
      });
    });

    var swap = card.querySelector('.swap'), pips = swap.children[1], used = m.swapTotal > 0 && has(m.swapUsed) ? m.swapUsed / m.swapTotal : null;
    setText(swap.lastChild, used !== null ? usage(m.swapUsed, m.swapTotal) : m.swapTotal === 0 ? t('swap.none') : '—');
    swap.style.setProperty('--c', used === null ? C.free : heat(used));
    var n = Math.max(1, Math.round(pips.clientWidth / 7));
    pips.style.setProperty('--on', 100 * lit(used, n) / n + '%');
  }

  // Liegende Röhre aus Punktspalten, colors(n) liefert deren n Farben. C.free steht für
  // leer und bekommt kleinere Punkte.
  function pipe(pen, w, h, colors) {
    var flat = 5, r = 14, n = Math.round((w - 2 * flat - 4) / 6), pitch = (w - 2 * flat - 4) / n;
    colors(n + 1).forEach(function (color, i) {
      for (var j = 0; j <= 5; j++) {
        var a = (j / 5 - 0.5) * Math.PI, d = Math.cos(a);
        pen.dot(2 + i * pitch + flat * d, h / 2 + r * Math.sin(a), color === C.free ? 0.7 + 0.8 * d : 0.9 + 1.5 * d, color, 0.55 + 0.45 * d);
      }
    });
  }

  // Oben Größe, Typ und laufender Takt, darunter die Timings. Dann ein Bild je Modul und
  // die Einzelheiten. Ohne Angaben vom System stehen dort zwei leere Umrisse.
  function drawModules(list, board) {
    var card = $('sys-modules'), box = card.querySelector('.mods'), lines = card.querySelectorAll(':scope>p'), dl = card.querySelector('dl'), n = list.length;
    // Sind die Module verschieden, stehen alle Werte da, auch ein fehlender.
    function mix(key, say, after) {
      var seen = list.map(function (m) { return m[key] ? joined(say ? say(m[key]) : String(m[key])) : '—'; });
      var text = distinct(seen, '\u00a0/ ') || '—';
      return text === '—' ? text : text + (after || '');
    }
    var sizes = list.map(function (m) { return m.size; }).filter(function (v, i, all) { return all.indexOf(v) === i; });
    var ecc = n && list.every(function (m) { return m.ecc; }) ? ' ECC' : '', clockNow = mix('speed', null, '\u00a0MT/s');
    setText(lines[0], n ? items(size(sum(list.map(function (m) { return m.size; }))), mix('type') + ecc, clockNow === '—' ? t('clock') + ' —' : clockNow)
      : items(t('mods.size') + ' —', t('mods.type') + ' —', t('clock') + ' —'));
    // Aktive Timings aus dem Speichercontroller haben Vorrang. Ohne sie bleibt das Profil,
    // das nur sagt, was ein Modul über sich angibt.
    var active = board.active || [], timings = active.length ? active : board.timings || [], notes = [];
    setText(lines[1], !timings.length ? t('mods.timings') + ' —' : timings.map(function (p) {
      return items((timings.length > 1 ? p.count + ' × ' : '') + [p.cl, p.rcd, p.rp, p.ras].join('-'),
        active.length ? t('mods.active') : t('mods.profile', { rate: p.speed + ' MT/s' }));
    }).join('\n'));
    if (!n) notes.push(t('mods.none'));
    else if (active.length) {
      if (active.length > 1) notes.push(t('mods.split'));
      if (active[0].type === 'LPDDR5') notes.push(t('mods.wck'));
    } else if (timings.length) notes.push(t('mods.passive'));
    lines[2].hidden = !notes.length;
    setText(lines[2], notes.join('\n'));

    facts(dl, [
      [t('modules'), sizes.map(function (s) { return joined(list.filter(function (m) { return m.size === s; }).length + ' × ' + size(s)); }).join(' + ') || '—'],
      [t('mods.form'), mix('form', t)],
      [t('clock'), clockNow], [t('clock.max'), mix('rated', null, '\u00a0MT/s')],
      [t('mods.maker'), mix('maker')], [t('mods.volt'), mix('volt', function (v) { return dec(v, 3); }, '\u00a0V')],
      [t('mods.ranks'), mix('ranks')], [t('mods.channels'), has(board.channels) ? String(board.channels) : '—'],
      [t('mods.slots'), has(board.slots) ? t('mods.filled', { n: board.filled, all: board.slots }) : '—']
    ]);
    ruler.font = 10 * P + 'px ' + FONT;
    var half = (card.clientWidth - 28 - (mode() === 'm' ? 14 : 24)) / 2;
    Array.from(dl.children).forEach(function (row) {
      row.className = ruler.measureText(row.textContent).width + 10 > half ? 'wide' : '';
    });

    var count = n || 2, per = Math.max(2, Math.ceil(count / Math.ceil(count / 8)));
    if (box.children.length !== count) {
      box.replaceChildren.apply(box, Array.from({ length: count }, function () {
        var cell = el('div', 'mod'), pit = el('div', 'pit');
        cell.cv = el('canvas', 'plot');
        cell.cv.setAttribute('aria-hidden', 'true');
        watcher.observe(cell.cv);
        pit.append(cell.cv);
        pit.style.height = '56px';
        cell.append(pit, el('p'));
        return cell;
      }));
    }
    box.style.gridTemplateColumns = 'repeat(' + per + ',minmax(0,1fr))';
    Array.from(box.children).forEach(function (cell, i) {
      var m = list[i], wide = Math.min(box.clientWidth / per - 12, 190), cols = Math.floor((wide - 5) / 5);
      setText(cell.lastChild, m ? m.slot : '—');
      cell.lastChild.style.width = 5 * cols + 4 + 'px';
      paint(cell.cv, [!!m, cols].join(), function (pen) { chip(pen, cols, !!m); });
    });
  }
  function chip(pen, cols, real) {
    var rows = 8, color = real ? C.accent : C.free, c, q;
    [[5, -5, 0.6, 0.35], [2.5, -2.5, 0.9, 0.55]].forEach(function (s) {
      for (c = 0; c <= cols; c++) {
        for (q = 0; q <= rows; q++) if (c === cols || !q || !c) pen.dot(2 + 5 * c + s[0], 8 + 5 * q + s[1], s[2], color, s[3]);
      }
      pen.flush();
    });
    for (c = 0; c <= cols; c++) {
      for (q = 0; q <= rows; q++) {
        var x = 2 + 5 * c, y = 8 + 5 * q;
        if (q === rows) { if (c % 2 === 0 || !real) pen.dot(x, y, 1.9, real ? C.g3 : C.free); }
        else if (!c || c === cols || !q) pen.dot(x, y, 1.5, color);
        else if (real && c > 1 && c < cols - 1 && q > 1 && q < rows - 1 && (cols < 12 || c % 5 !== 1)) pen.dot(x, y, 1.9, color, 0.75);
      }
    }
  }

  // ---- Prozesse

  // Eigene Abfrage, nur solange die Ansicht offen ist. Im Dokument stehen immer nur die
  // Zeilen in der Nähe des Bildschirms, so bleibt die Liste auch mit tausenden flüssig.
  var tasks = null; // Antwort von /api/processes
  var TASK_KEY = 'lildashboard-processes';
  var STATES = { R: 'running', D: 'blocked', Z: 'zombie', T: 'stopped', t: 'stopped', S: 'sleeping', I: 'idle', P: 'idle' };
  var RANKS = ['running', 'blocked', 'zombie', 'stopped', 'sleeping', 'idle'];
  // Spalten mit der Richtung beim ersten Klick: 1 = aufsteigend, -1 = absteigend.
  var COLUMNS = { pid: 1, name: 1, user: 1, cpu: -1, ram: -1, state: 1, threads: -1, age: -1 };
  var sorting = { by: 'cpu', dir: -1 }, kernel = true, query = '';
  var shown = [], firstLine = -1, lineHeight = 0, barDots = 1, tableKey = '';
  function readSorting() {
    var v = (stored(TASK_KEY) || '').split(' ');
    if (COLUMNS.hasOwnProperty(v[0])) sorting = { by: v[0], dir: v[1] === '1' ? 1 : -1 };
    kernel = v[2] !== '0';
  }
  function keepSorting() {
    store(TASK_KEY, [sorting.by, sorting.dir, +kernel].join(' '));
    savePrefs({ processes: { by: sorting.by, dir: sorting.dir, kernel: kernel } });
  }
  function columnName(id) { return id === 'pid' ? 'PID' : t(id === 'cpu' || id === 'ram' ? id : 'task.' + id); }
  function stateName(p) { return STATES[p.state] ? t('state.' + STATES[p.state]) : '—'; }
  // Unter 0,05 % steht "<0,1 %", nur ohne jede Last eine glatte Null.
  function fine(v) { return !has(v) ? '—' : v > 0 && v < 0.05 ? '<' + pct1(0.1) : v ? pct1(v) : pct(0); }
  function pct1(v) { return (v / 100).toLocaleString(LOCALE, { style: 'percent', minimumFractionDigits: 1, maximumFractionDigits: 1 }); }
  // Die beiden größten Einheiten einer Laufzeit in Sekunden.
  function age(s) {
    if (!has(s)) return '—';
    var m = Math.floor(s / 60), h = Math.floor(m / 60), d = Math.floor(h / 24), part = WORDS.span.split('|');
    function put(i, k, v) { return part[i].replace('{' + k + '}', v); }
    return joined(m < 1 ? '<' + put(2, 'm', 1) : d ? put(0, 'd', d) + put(1, 'h', h % 24).trim() : h ? put(1, 'h', h) + put(2, 'm', m % 60) : put(2, 'm', m));
  }

  function buildTasks() {
    readSorting();
    $('task-table').firstChild.append.apply($('task-table').firstChild, Object.keys(COLUMNS).map(function (id) {
      var head = el('div', /pid|cpu|ram|threads|age/.test(id) ? 'r' : ''), button = head.appendChild(el('button'));
      head.setAttribute('role', 'columnheader');
      head.dataset.by = id;
      button.type = 'button';
      button.addEventListener('click', function () {
        sorting = { by: id, dir: sorting.by === id ? -sorting.dir : COLUMNS[id] };
        keepSorting();
        restart();
      });
      return head;
    }));
    // Neue Reihenfolge oder Auswahl: von vorn zeigen, aber nur, wenn der Anfang der Liste
    // schon nach oben hinausgelaufen ist.
    function restart() {
      drawTasks(data);
      var tools = document.querySelector('.tools'), edge = parseFloat(getComputedStyle(tools).top), past = edge - tools.parentNode.getBoundingClientRect().top;
      if (past > 0) scrollBy(0, -past);
    }
    var find = $('task-find');
    find.addEventListener('input', function () { query = find.value; restart(); });
    find.addEventListener('keydown', function (e) { if (e.key === 'Escape') clear(); });
    $('task-clear').addEventListener('click', function () { clear(); find.focus(); });
    function clear() { find.value = query = ''; restart(); }
    $('task-kernel').addEventListener('click', function () { kernel = !kernel; keepSorting(); restart(); });
    var waiting = 0;
    addEventListener('scroll', function () {
      if (view === 'processes' && !waiting) waiting = requestAnimationFrame(function () { waiting = 0; placeTasks(false); });
    }, { passive: true });
  }

  function drawTasks(d) {
    var list = tasks ? tasks.list : [], m = mode(), inside = 0, threads = 0, count = {};
    list.forEach(function (p) {
      inside += p.kernel;
      threads += p.threads || 0;
      count[STATES[p.state]] = (count[STATES[p.state]] || 0) + 1;
    });
    var ram = d && has(d.mem.used) && d.mem.total ? d.mem.used / d.mem.total : null, cpu = d && has(d.cpu.pct) ? d.cpu.pct / 100 : null;
    var odd = count.zombie ? 'zombie' : count.blocked ? 'blocked' : '', states = [t('state.running') + ' ' + (count.running || 0)];
    if (odd) states.push(t('state.' + odd) + ' ' + count[odd]);
    [[tasks ? String(list.length) : '—', tasks ? items.apply(null, states) : ''], [tasks ? String(threads) : '—', tasks ? t('task.kernel') + ' ' + inside : ''],
      [percent(cpu === null ? null : cpu * 100), t('load.total'), cpu], [percent(ram === null ? null : ram * 100), d ? t('mem.used', { size: size(d.mem.used) }) : '', ram]
    ].forEach(function (s, i) {
      var sum = $('task-sums').children[i];
      sum.style.setProperty('--c', has(s[2]) ? heat(s[2]) : C.text);
      dots(sum.children[1], s[0], m === 'd' ? 3 : 2, sum.clientWidth, 0, '0000');
      setText(sum.lastChild, s[1]);
    });

    // Ob dort zwei Zeilen nötig sind, entscheidet der längste mögliche Text, sonst rückte
    // die Liste mit jeder neuen Zahl.
    function long(id) { return t('state.running') + ' 99 · ' + t('state.' + id) + ' 999'; }
    $('processes').classList.toggle('deep', need(long('zombie'), long('blocked'), t('task.kernel') + ' 9999', t('mem.used', { size: joined('999 ' + unit(3)) })) > $('task-sums').children[1].clientWidth);
    var find = $('task-find'), names = [columnName('name'), 'PID', columnName('user')].join(', ');
    find.placeholder = need(names) > find.clientWidth ? t('search') : names;
    $('task-clear').hidden = !query;
    setText($('task-kernel').lastChild, t('kernel') + (tasks ? ' ' + inside : ''));
    $('task-kernel').firstChild.className = kernel ? 'led' : 'led wait';
    $('task-kernel').setAttribute('aria-pressed', String(kernel));
    setText(document.querySelector('.tools .hint'), t('task.scale', { all: pct(100), n: tasks ? tasks.threads : '—' }) + ' · ' + t('task.rss'));

    var words = query.toLowerCase().split(/\s+/).filter(Boolean), total = d && d.mem.total;
    shown = list.filter(function (p) {
      var text = (p.name + '\n' + p.user).toLowerCase(), pid = String(p.pid);
      return (kernel || !p.kernel) && words.every(function (w) { return text.indexOf(w) >= 0 || pid.indexOf(w) === 0; });
    });
    var by = sorting.by, dir = sorting.dir, collator = new Intl.Collator(LOCALE, { numeric: true });
    function value(p) {
      return by === 'ram' ? p.rss : by === 'state' ? (STATES[p.state] ? RANKS.indexOf(STATES[p.state]) : null) : p[by] === '' ? null : p[by];
    }
    // Unbekanntes steht immer am Ende. Bei gleicher CPU-Last zählt das RAM, sonst die PID,
    // damit gleiche Werte nicht bei jeder Messung die Plätze tauschen.
    shown.sort(function (a, b) {
      var x = value(a), y = value(b);
      if (x === null || y === null) return (x === null) - (y === null) || a.pid - b.pid;
      return dir * (typeof x === 'string' ? collator.compare(x, y) : x - y) || (by === 'cpu' ? b.rss - a.rss : 0) || a.pid - b.pid;
    });
    shown.forEach(function (p) { p.share = has(p.rss) && total ? 100 * p.rss / total : null; });
    setText($('task-hits'), !tasks || !query ? '' : shown.length + (m === 'm' ? '' : ' / ' + list.length));
    // Der Hinweis auf verborgene Prozesse steht über der Liste, sonst sähe ihn niemand.
    var note = $('task-note'), partly = !!tasks && tasks.hidden && shown.length > 0, table = $('task-table');
    setText(note, !tasks ? t('query.first') : partly ? t('task.hidden') : shown.length ? '' : t('task.none'));
    note.hidden = !note.textContent || !tasks && linkState === 'offline';
    if (partly !== (note.nextElementSibling === table)) table[partly ? 'before' : 'after'](note);
    planTable();
    placeTasks(true);
  }

  // Breite des längsten der Texte.
  function need() {
    ruler.font = 10 * P + 'px ' + FONT;
    return Math.ceil(Math.max.apply(null, Array.from(arguments, function (s) { return ruler.measureText(s).width; })));
  }
  // Breite der Spalten nach dem breitesten möglichen Inhalt, nicht nach dem gerade
  // sichtbaren: Beim Scrollen und mit neuen Werten verschiebt sich dadurch nichts.
  function planTable() {
    var table = $('task-table'), heads = table.firstChild.children, m = mode();
    Array.from(heads).forEach(function (h) {
      setText(h.firstChild, columnName(h.dataset.by));
      if (h.dataset.by === sorting.by) h.setAttribute('aria-sort', sorting.dir > 0 ? 'ascending' : 'descending');
      else h.removeAttribute('aria-sort');
    });
    $('processes').style.setProperty('--tools', document.querySelector('.tools').offsetHeight + 'px');
    var key = [table.clientWidth, P, m, lang, fontsReady].join();
    if (key === tableKey) return;
    tableKey = key;
    function head(id) { return columnName(id) + ' ↓'; }
    var states = RANKS.map(function (s) { return t('state.' + s); }), share = need(pct1(100)), room = need(joined(dec(0.99, 2) + ' ' + unit(3)), joined('999 ' + unit(2)));
    var pid = need('4194304'), old = need(age(86399), age(86400 * 999 - 1)), state = need.apply(null, states), w = table.clientWidth - 2 * (m === 'm' ? 9 : 13);
    var ram = Math.max(room + 5 * P + share, need(head('ram'))), cpu = Math.max(share, need(head('cpu')));
    var firm = [Math.max(pid, need(head('pid'))), cpu, ram, Math.max(state, need(head('state'))), need('99999', head('threads')), Math.max(old, need(head('age')))];
    var name = need('systemd-journal'), user = need('systemd-timesync', head('user'));
    var spare = w - sum(firm) - name - user - 7 * 8 * P, look, cols, lines = 1;
    if (spare >= 0) {
      // Übriger Platz: erst Punktbalken bei CPU und RAM, der Rest für Name und Benutzer.
      var bar = Math.min(14, Math.floor((spare - 40 * P) / 2 / 7)) * 7, extra = bar >= 56 ? bar : 0;
      look = 'full' + (extra ? ' bars' : '');
      if (extra) { firm[1] = share + 6 * P + extra; firm[2] = room + share + 10 * P + extra; }
      cols = [firm[0] + 'px', 'minmax(' + name + 'px,3fr)', 'minmax(' + user + 'px,2fr)'].concat(firm.slice(1).map(function (v) { return v + 'px'; }));
      barDots = extra / 7 || 1;
      table.style.setProperty('--bar', extra + 'px');
      table.style.setProperty('--size', room + 'px');
    } else {
      var first = Math.max(pid, state), both = Math.max(room + 5 * P + share, old), load = need(t('cpu') + ' ' + pct1(100)), many = need(t('threads', { n: 9999 }));
      lines = m !== 'm' ? 2 : w - first - 12 * P >= Math.max(40 * P + Math.max(both, load), many + old) ? 3 : 4;
      look = ['two', 'three', 'four'][lines - 2];
      cols = [first + 'px', 'minmax(0,1fr)'].concat(lines === 2 ? [Math.max(load, many) + 'px', both + 'px'] : lines === 3 ? Math.max(both, load) + 'px' : Math.max(room, share) + 'px');
      table.style.setProperty('--load', load + 'px');
      table.style.setProperty('--old', need(age(86400 * 100 - 1)) + 'px');
    }
    lineHeight = (lines === 1 ? 16 : 13 * lines + 6) * P;
    table.className = look;
    table.style.setProperty('--cols', cols.join(' '));
    table.style.setProperty('--share', lines < 4 ? share + 'px' : 'auto');
    table.style.setProperty('--line-h', lineHeight + 'px');
  }

  // Füllt die Zeilen von einem Bildschirm über dem sichtbaren Teil bis einen darunter.
  function placeTasks(fresh) {
    var box = $('task-table').lastChild, room = Math.ceil(innerHeight / lineHeight), step = 8;
    var from = Math.floor(-box.getBoundingClientRect().top / lineHeight) - room, count = 3 * room + step;
    from = Math.max(0, Math.min(shown.length - count, from));
    from -= from % step; // in Stufen, damit nicht jede Bewegung alles neu füllt
    if (!fresh && from === firstLine) return;
    firstLine = from;
    count = Math.min(count + step, shown.length - from);
    box.style.height = shown.length * lineHeight + 'px';
    box.style.paddingTop = from * lineHeight + 'px';
    while (box.children.length > count) box.lastChild.remove();
    while (box.children.length < count) box.append(taskRow());
    $('task-table').setAttribute('aria-rowcount', shown.length + 1);
    for (var i = 0; i < count; i++) fillTask(box.children[i], shown[from + i], from + i);
  }
  function taskRow() {
    var row = el('div', 'task');
    row.setAttribute('role', 'row');
    Object.keys(COLUMNS).forEach(function (id) {
      var cell = row.appendChild(el('div', 't-' + id + (id === 'name' || id === 'user' ? ' own' : '')));
      cell.setAttribute('role', 'cell');
      if (id === 'cpu' || id === 'ram') cell.append(el('span'), el('i', 'pips'), el('b'));
    });
    return row;
  }
  function fillTask(row, p, i) {
    var c = row.children, table = lineHeight < 20 * P, state = STATES[p.state];
    function level(cell, v) { // Farbe und Punktbalken eines Anteils in Prozent
      var some = has(v) && v >= 0.05, color = some ? heat(v / 100) : 'var(--muted)', on = 100 * lit(some ? v / 100 : 0, barDots) / barDots + '%';
      if (cell.color !== color) cell.style.setProperty('--c', cell.color = color);
      if (cell.on !== on) cell.style.setProperty('--on', cell.on = on);
      setText(cell.lastChild, fine(v));
    }
    row.setAttribute('aria-rowindex', i + 2);
    setText(c[0], String(p.pid));
    setText(c[1], p.name || '—');
    setText(c[2], p.user || '—');
    setText(c[3].firstChild, t('cpu') + ' ');
    level(c[3], p.cpu);
    setText(c[4].firstChild, size(p.rss));
    level(c[4], p.share);
    setText(c[5], stateName(p));
    var tone = state === 'running' ? 'var(--accent)' : state === 'zombie' || state === 'blocked' ? 'var(--g4)' : 'var(--muted)';
    if (c[5].tone !== tone) c[5].style.setProperty('--c', c[5].tone = tone);
    setText(c[6], !has(p.threads) ? '—' : table ? String(p.threads) : t('threads', { n: p.threads }));
    setText(c[7], age(p.age));
    // Längere Namen haben nur Kernel-Threads, sie stehen vollständig im Hinweis.
    var tip = p.name.length > 15 ? p.name : undefined;
    if (c[1].dataset.tip === tip) return;
    if (tip) c[1].dataset.tip = tip;
    else delete c[1].dataset.tip;
    if (c[1].matches(':hover')) $('tip').hidden = true; // gehörte zur vorigen Zeile
  }

  // ---- Laufwerke

  // Eigener Takt nur in der sichtbaren Ansicht. Beim Nachladen bleiben
  // die letzten Karten samt Alter stehen. Der Status-Abruf wartet nie mit.
  var driveRequest, driveTimer, driveData, driveArrays = [], driveAlerts, driveClock, driveError, driveRetry = 300;
  function stopDrives() {
    clearTimeout(driveTimer);
    if (driveRequest) driveRequest.abort();
    driveRequest = null;
    driveRetry = 300;
  }
  async function loadDrives() {
    var brief = view === 'dashboard';
    if ((!brief && view !== 'drives') || document.hidden || driveRequest) return;
    var abort = driveRequest = new AbortController(), delay = 60000;
    var limit = setTimeout(function () { abort.abort(); }, 10000);
    try {
      var update;
      if (demo) {
        update = demo.drives();
        if (brief) update.alerts = update.arrays.concat(update.drives).filter(function (d) { return d.alert; });
      } else {
        var res = await fetch(brief ? 'api/drives/alerts' : 'api/drives', { signal: abort.signal, cache: 'no-store' });
        if (!res.ok) throw new Error();
        update = await res.json();
      }
      if (driveRequest !== abort) return;
      if (brief) {
        if (update.alerts) driveAlerts = update.alerts;
      } else if (update.drives) {
        // Unveränderte Zeilen und ihr Fokus bleiben beim Nachladen erhalten.
        if (JSON.stringify(update.drives) !== JSON.stringify(driveData)) driveData = update.drives;
        if (JSON.stringify(update.arrays || []) !== JSON.stringify(driveArrays)) driveArrays = update.arrays || [];
        driveClock = update.now - Date.now();
      }
      driveError = false;
      if (update.pending) {
        delay = driveRetry;
        driveRetry = Math.min(driveRetry * 2, 5000);
      } else driveRetry = 300;
    } catch (e) {
      if (driveRequest !== abort) return;
      driveError = true;
      delay = 10000;
    } finally {
      clearTimeout(limit);
    }
    driveRequest = null;
    if (brief) { drawDriveAlerts(); queueDraw(); }
    else drawDrives();
    if (!demo) driveTimer = setTimeout(loadDrives, delay);
  }

  // Herstellerangaben und SMART-Schreibvolumen in dezimalen Einheiten.
  function driveSize(v) {
    if (!has(v)) return '—';
    var i = 0;
    while (v >= 1000 && i < 6) { v /= 1000; i++; }
    return joined(dec(v, v < 100 ? 1 : 0) + ' ' + ['B', 'kB', 'MB', 'GB', 'TB', 'PB', 'EB'][i]);
  }
  function amount(v) { return has(v) ? v.toLocaleString(LOCALE) : '—'; }
  function alertText(d) {
    if (d.alert === 'hot') return joined(d.temp + ' °C');
    if (d.alert === 'failed') return 'SMART ' + t('drive.failed');
    return t(['warning', 'worn', 'sectors'].includes(d.alert) ? 'drive.' + d.alert : 'raid.' + d.alert);
  }
  function drawDriveAlerts() {
    var link = $('drive-alerts'), alerts = driveAlerts || [];
    link.hidden = !alerts.length;
    if (link.hidden) return;
    var lines = alerts.slice(0, 2).map(function (a) { return a.name + '\u00a0' + alertText(a); });
    if (alerts.length > 2) lines.push('+' + (alerts.length - 2));
    var box = link.querySelector('span');
    if (box.key !== lines.join()) {
      box.key = lines.join();
      box.replaceChildren.apply(box, lines.map(function (line) { return el('span', '', line); }));
    }
  }
  function driveMark(warn, known) {
    var icon = el('i', warn ? 'ic danger' : known ? 'led' : 'led unknown', warn ? '/*warning*/' : '');
    icon.setAttribute('aria-hidden', 'true');
    return icon;
  }
  function diskRow(row, key, previous) {
    var d = row.disk, m = row.member, item = el('details', 'disk-row'), summary = el('summary');
    var line = el('span', 'disk-line'), id = el('span', 'disk-id'), values = el('span', 'disk-values');
    id.append(el('b', '', d.name), el('span', '', [d.size ? driveSize(d.size) : '', d.kind].filter(Boolean).join(' ')));
    if (m && m.role !== 'active') id.append(el('b', m.role === 'faulty' ? 'danger' : '', t('raid.' + m.role)));
    var health = el('span', 'disk-health'), data = el('span', 'disk-data'), state = d.health;
    var good = state === 'passed', missing = !state || state === 'standby';
    health.append(el('span', good ? 'ok' : missing ? '' : 'danger', 'SMART ' + (good ? 'OK' : missing ? '—' : t('drive.' + state))));
    if (d.alert === 'sectors') health.append(el('span', 'danger', t('drive.sectors')));
    if (d.standby || state === 'standby') {
      health.append(el('span', 'sleep', t('drive.standby')));
      if (d.at) health.append(driveAge('', d.at, 'drive.age'));
    }
    values.append(el('span', d.temp >= 55 ? 'danger' : '', has(d.temp) ? joined(d.temp + ' °C') : '—'),
      el('span', '', has(d.hours) ? joined(amount(d.hours) + ' h') : '—'));
    data.append(health, values);
    line.append(id, el('span', 'disk-model own', d.model || '—'), data);
    summary.append(driveMark(row.warn, good), line);
    item.append(summary);
    item.dataset.key = key + '/' + (m ? m.device : d.name);
    // Erst beim Öffnen die vollständigen SMART- und Dateityptabellen anlegen.
    function expand() {
      if (item.open && !summary.nextElementSibling) item.append(driveCard(d, m));
    }
    item.open = previous.get(item.dataset.key)?.open || false;
    expand();
    item.addEventListener('toggle', function () {
      expand();
      if (item.open) queueDraw();
    });
    return item;
  }
  function raidHeader(a, info) {
    var title = el('span', 'group-title'), sub = el('span', 'group-sub');
    var counts = a.expected ? ' ' + (has(a.active) ? a.active : '—') + '/' + a.expected : '';
    var bad = ['degraded', 'inactive', 'faulty'].includes(a.alert);
    var ok = !bad && a.expected && a.active === a.expected;
    title.append(el('b', '', items(a.name, a.level ? a.level.toUpperCase() : '—')),
      el('span', bad ? 'danger' : ok ? 'ok' : '', (bad ? t('raid.' + a.alert).toLocaleUpperCase(LOCALE) : ok ? 'OK' : '—') + counts));
    if (a.state === 'readonly' || a.state === 'read-auto') title.append(el('span', '', t('raid.readonly')));
    (a.mounts || []).forEach(function (fs, i) {
      if (!i) title.append(el('span', 'own', fs.mount));
      sub.append(el('span', '', (i ? fs.mount + ' · ' : '') + t('raid.used', { size: driveSize(fs.used) })));
    });
    if (a.degraded && (['raid4', 'raid5'].includes(a.level) || a.level === 'raid6' && a.degraded >= 2 || a.level === 'raid1' && a.active === 1)) {
      sub.append(el('span', 'danger', t('raid.exposed')));
    }
    if (a.action) {
      sub.append(el('span', a.action === 'check' ? '' : 'danger', t('raid.' + a.action) + (has(a.progress) ? ' ' + pct(a.progress, 1) : '')));
      if (has(a.progress)) {
        var meter = el('i', 'pips');
        meter.style.setProperty('--on', a.progress + '%');
        sub.append(meter);
      }
    }
    info.append(title);
    if (sub.childElementCount) info.append(sub);
  }
  function driveGroups(previous) {
    var disks = new Map(driveData.map(function (d) { return [d.name, d]; })), assigned = new Set(), groups = [];
    function group(a, rows) {
      if (!a && !rows.length) return;
      var key = a ? a.name : 'single', item = el('details', 'card drive-group'), head = el('summary'), info = el('span');
      rows.forEach(function (row) { row.warn = row.member?.role === 'faulty' || !!row.disk.alert; });
      rows.sort(function (x, y) { return y.warn - x.warn; });
      var danger = rows.filter(function (row) { return row.warn; });
      // Bei einem neuen Problem wieder öffnen. Ein neuer Prozentwert
      // allein ändert die vom Benutzer gewählte Ansicht nicht.
      var risk = a?.alert ? [a.alert, a.degraded, a.action].join(':') : '';
      danger.forEach(function (row) { risk += '/' + row.disk.name + ':' + (row.disk.alert || 'faulty'); });
      var old = previous.get(key);
      item.dataset.key = key;
      item.dataset.risk = risk;
      item.open = old && old.dataset.risk === risk ? old.open : !a || !!risk;
      if (a) {
        raidHeader(a, info);
        head.append(driveMark(!!a.alert, a.expected && a.active === a.expected));
      } else {
        info.appendChild(el('span', 'group-title')).append(el('b', '', t('raid.single')));
        var icon = el('i', 'ic', '/*drives*/');
        icon.setAttribute('aria-hidden', 'true');
        head.append(icon);
      }
      if (danger.length) {
        var d = danger[0].disk;
        info.append(el('span', 'group-sub collapsed-alert danger', d.name + ' ' + (d.alert ? alertText(d) : t('raid.faulty')) +
          (danger.length > 1 ? ' · +' + (danger.length - 1) : '')));
      }
      head.append(info);
      item.append(head);
      rows.forEach(function (row) { item.append(diskRow(row, key, previous)); });
      if (a && a.missing) {
        var missing = el('p', 'missing danger');
        missing.append(el('b', '', '×'), el('span', '', t('raid.missing', { n: a.missing })));
        item.append(missing);
      }
      var priority = a?.alert === 'degraded' || a?.alert === 'inactive' ? 3 : a?.alert ? 2 : risk ? 1 : 0;
      groups.push({ item: item, priority: priority });
    }
    driveArrays.forEach(function (a) {
      group(a, (a.members || []).map(function (m) {
        assigned.add(m.disk);
        return { disk: disks.get(m.disk) || { name: m.disk }, member: m };
      }));
    });
    group(null, driveData.filter(function (d) { return !assigned.has(d.name); }).map(function (d) { return { disk: d }; }));
    groups.sort(function (x, y) { return y.priority - x.priority; });
    return groups.map(function (g) { return g.item; });
  }
  function driveCard(d, member) {
    var card = el('section', 'drive'), label = el('div', 'drive-label'), body = el('div', 'drive-body'), smart = el('div');
    var icon = el('i', 'ic', d.kind === 'SSD' ? '/*disk*/' : '/*drives*/'), info = el('div');
    icon.setAttribute('aria-hidden', 'true');
    var name = member && member.device !== d.name ? d.name + ' (' + member.device + ')' : d.name;
    info.append(el('h2', 'own', d.model || '—'), el('p', '', items(name, d.kind || '—', d.size ? driveSize(d.size) : '—')));
    label.append(icon, info);

    var status = el('p', 'drive-state ' + d.health);
    status.append(el('span', '', 'SMART'), el('i', 'led'), el('b', '', d.health ? t('drive.' + d.health) : '—'));
    var wear = el('p', 'drive-wear'), meter = el('i', 'pips');
    meter.style.setProperty('--c', has(d.wear) ? heat(d.wear / 100) : C.free);
    meter.style.setProperty('--on', Math.min(100, d.wear || 0) + '%');
    wear.append(el('span', '', t('drive.wear')), meter, el('b', '', pct(d.wear)));

    var list = el('dl');
    facts(list, [
      [t('drive.hours'), has(d.hours) ? joined(amount(d.hours) + ' h') : '—'],
      [t('drive.temp'), has(d.temp) ? joined(d.temp + ' °C') : '—', d.temp >= 55 ? C.g5 : ''],
      [t('drive.reallocated'), amount(d.reallocated), d.reallocated > 0 ? C.g5 : ''],
      [t('drive.pending'), amount(d.pending), d.pending > 0 ? C.g5 : ''],
      [t('drive.uncorrectable'), amount(d.uncorrectable), d.uncorrectable > 0 ? C.g5 : ''],
      [t('drive.written'), driveSize(d.written)],
      [t('drive.spare'), pct(d.spare)],
      [t('drive.cycles'), amount(d.cycles)],
      [t('drive.unsafe'), amount(d.unsafe)],
      [t('drive.media'), amount(d.media), d.media > 0 ? C.g5 : ''],
      [t('drive.log'), amount(d.logEntries)],
      [t('drive.firmware'), d.firmware || '—']
    ]);
    var result = el('p', 'fw-result ' + (d.check || ''), d.check ? t('fw.' + d.check) :
      firmware && (firmware.last || firmware.reason) ? t('fw.unknown') : '—');
    smart.append(status);
    if (d.smartAt) smart.append(driveAge('', d.smartAt, 'drive.verdict'));
    smart.append(wear, list, result, driveAge('', d.at, 'drive.age'));
    if (d.standbyAt) smart.append(driveAge('', d.standbyAt, 'drive.sleepAge'));
    body.append(smart);
    if (d.types) body.append(typesPart(d.types));
    card.append(label, body);
    return card;
  }
  // Zeile für das Alter, mit wait stattdessen die Ladepunkte und dieser Text.
  function driveAge(wait, at, key) {
    var line = el('span', wait ? 'drive-age loading' : 'drive-age'), icon = el('i', wait ? '' : 'ic', wait ? '' : '/*clock*/');
    icon.setAttribute('aria-hidden', 'true');
    line.append(icon, el('span', '', wait || ''));
    line.at = at;
    line.ageKey = key;
    return line;
  }

  // Dateitypen in fester Folge mit ihrer Farbe, Medien auch einzeln. Zuletzt steht, was
  // belegt, aber nicht lesbar ist.
  var TYPES = [['media', 't0', ['image', 'audio', 'video']], ['program', 't1'], ['archive', 't2'], ['source', 't3'],
    ['document', 't4'], ['database', 't5'], ['other', 't6'], ['locked', 'free']];
  function typesPart(f) {
    var part = el('div', 'types'), groups = f.groups, sizes = [], files = 0;
    if (f.state === 'skipped' || f.state === 'none') {
      part.append(el('h3', '', t('types')), el('p', '', t('types.' + f.state)));
      return part;
    }
    var table = part.appendChild(el('table')), head = table.createTHead().insertRow(), body = table.createTBody();
    ['types', 'types.files', 'types.space'].forEach(function (key) { head.appendChild(el('th', '', t(key))).scope = 'col'; });
    var cell = body.insertRow().insertCell(), cv = cell.appendChild(el('div', 'tube')).appendChild(el('canvas', 'plot'));
    cell.colSpan = 3;
    cv.setAttribute('aria-hidden', 'true');
    // Bis zur ersten Zählung steht überall ein Strich, so bleibt die Karte danach gleich hoch.
    function line(name, count, bytes, color) {
      var row = body.insertRow(), title = row.appendChild(el('th'));
      title.scope = 'row';
      if (color) title.appendChild(el('i', 'led')).style.setProperty('--c', 'var(--' + color + ')');
      title.append(name);
      row.append(el('td', '', groups ? amount(count) : '—'), el('td', '', groups ? size(bytes) : '—'));
      return row;
    }
    function total(keys, what) { return sum(keys.map(function (key) { return groups && groups[key] ? groups[key][what] : 0; })); }
    TYPES.forEach(function (type) {
      var keys = type[2] || [type[0]], locked = type[0] === 'locked', bytes = locked ? f.locked : total(keys, 'bytes');
      line(t('types.' + type[0]), locked ? null : total(keys, 'files'), bytes, type[1]);
      if (type[2]) keys.forEach(function (key) { line(t('types.' + key), total([key], 'files'), total([key], 'bytes')).className = 'part'; });
      files += total(keys, 'files');
      sizes.push(bytes);
    });
    line(t('total'), files, sum(sizes));
    cv.sizes = sizes;
    if (f.shared) part.append(el('p', '', t('types.shared')));
    part.append(driveAge(groups ? '' : t('types.counting'), f.at, 'types.age'));
    return part;
  }
  // Auch die kleinste Gruppe bekommt eine Spalte, die größte gleicht das aus. Ohne
  // Ergebnis bleibt die Röhre leer.
  function drawTypes(cv) {
    paint(cv, cv.sizes.join(), function (pen, w, h) {
      pipe(pen, w, h, function (n) {
        var all = sum(cv.sizes), list = [];
        var cols = cv.sizes.map(function (v) { return v > 0 ? Math.max(1, Math.round(v / all * n)) : 0; });
        cols[all ? cols.indexOf(Math.max.apply(null, cols)) : cols.length - 1] += n - sum(cols);
        cols.forEach(function (count, k) { while (count-- > 0) list.push(C[TYPES[k][1]]); });
        return list;
      });
    });
  }
  function drawDrives() {
    var box = $('drive-list'), note = $('drive-note'), empty = driveData && !driveData.length && !driveArrays.length;
    note.hidden = !!driveData && !empty && !driveError;
    note.classList.toggle('loading', !driveData && !driveError);
    setText(note.lastChild, driveError ? say('unavailable') : empty ? t('nodata') : t('drive.loading'));
    if (!driveData) return;
    var key = [lang, LOCALE, root.dataset.theme, firmware && firmware.last, firmware && firmware.reason].join();
    if (box.data !== driveData || box.arrays !== driveArrays || box.key !== key) {
      var previous = new Map(), focused = document.activeElement?.parentElement?.dataset.key;
      box.querySelectorAll('details').forEach(function (item) { previous.set(item.dataset.key, item); });
      box.replaceChildren.apply(box, driveGroups(previous));
      if (focused && previous.has(focused)) box.querySelectorAll('details').forEach(function (item) {
        if (item.dataset.key === focused) item.firstChild.focus({ preventScroll: true });
      });
      box.key = key;
      box.arrays = driveArrays;
      box.data = driveData;
      $('drive-hint').hidden = !driveData.some(function (d) { return d.logEntries > 0; });
      $('types-hint').hidden = !driveData.some(function (d) { return d.types; });
      $('types-hint').lastChild.hidden = !driveData.some(function (d) { return d.types && d.types.state === 'skipped'; });
    }
    box.querySelectorAll('.drive-group[open] .drive-age:not(.loading)').forEach(function (line) {
      setText(line.lastChild, t(line.ageKey, { age: line.at ? ago(Date.now() + driveClock - line.at) : '—' }));
    });
    box.querySelectorAll('.drive-group[open] .disk-row[open] .types canvas').forEach(drawTypes);
  }

  // ---- Dienste

  var serviceKey = null;
  function buildServices(list) {
    var box = $('services');
    $('bottom').classList.toggle('none', !list.length);
    $('bottom').classList.toggle('many', list.length > 4);
    box.replaceChildren.apply(box, list.map(function (s, i) {
      var a = el('a', 'card svc'), bar = el('div', 'bar'), title = el('h2'), state = el('p', 'state'), icon = el('i', 'ic', '/*globe*/');
      icon.setAttribute('aria-hidden', 'true');
      title.append(icon, el('span', 'own', s.name.normalize()));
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
      setText(a.state, s.state === 'pending' ? t('svc.pending') : say(s.detail));
      setText(a.foot, !last ? t('svc.first') : joined(
        (last.ms !== null ? small(last.ms) + ' ms' : '—') + ' · ' + t('svc.ok', { good: good, all: s.checks.length })));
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
        return !c ? null : c.ms === null ? [[C.g5, t('svc.failed'), '']] : [[color, small(c.ms) + ' ms', t('svc.time')]];
      }
    };
  }

  // ---- AI Usage

  var PROVIDERS = {
    agy: ['Gemini · agy', '/*logo-agy*/'], codex: ['Codex', '/*logo-codex*/'],
    claude: ['Claude', '/*logo-claude*/'], zai: ['Z.AI', '/*logo-zai*/'],
    openrouter: ['OpenRouter', '/*logo-openrouter*/']
  };
  // Zeitpunkt mit Wochentag, ab sechs Tagen Abstand eindeutig mit Datum.
  function moment(ms) {
    var near = Math.abs(ms - data.history.now) < 518400000;
    return joined((near ? WORDS.weekdays.split(' ')[new Date(ms).getDay()] : dayMonth(ms)) + ' ' + clock(ms));
  }
  // Aufgerundet, damit Uhrzeit plus Restzeit den Reset ergibt.
  function span(ms) {
    var m = Math.ceil(ms / 60000), d = Math.floor(m / 1440), h = Math.floor(m / 60) % 24, part = WORDS.span.split('|');
    return joined((d ? part[0].replace('{d}', d) : '') + (d || h ? part[1].replace('{h}', h) : '') + part[2].replace('{m}', m % 60));
  }
  // Name eines Zeitfensters wie "5h", short kürzt Stunden für die Kurzform ab.
  function windowName(label, short) {
    var n = parseInt(label, 10), u = label.slice(-1);
    return !n ? t('win.quota') : short && u === 'h' ? t('win.short', { n: n }) : t('win.' + u, { n: n });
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
  // Anteil eines Fensters. Nach dem Reset gilt der alte Wert nicht mehr, der neue
  // kommt mit der nächsten Abfrage.
  function isOver(w) { return w.reset > 0 && w.reset <= data.history.now; }
  function shareOf(w) { return has(w.used) && !isOver(w) ? w.used / 100 : null; }
  function shareText(share) {
    return !has(share) ? '—' : share >= 1 ? '100%' : share > 0 && share < 0.005 ? '<1%' : Math.min(99, Math.round(share * 100)) + '%';
  }
  function setReset(line, name, at, why) {
    var left = at - data.history.now;
    setText(line.firstChild.lastChild, !at ? t(name + '.none') : left > 0 ? t(name + '.in', { span: span(left) }) : t(name + '.done'));
    setText(line.lastChild, at ? moment(at) : why);
  }

  var usageKey = null;
  function buildUsage(list) {
    $('usage').replaceChildren.apply($('usage'), list.map(function (p) {
      var card = el('section', 'card prov'), head = el('div', 'phead');
      head.innerHTML = PROVIDERS[p.id][1];
      head.append(el('h2', '', PROVIDERS[p.id][0]), el('p'));
      card.append(head, el('p', 'note'));
      if (p.resets) {
        var facts = card.appendChild(el('div', 'facts')), left = facts.appendChild(el('p', '', t('resets') + ' '));
        left.append(el('b'), el('span'));
        facts.append(el('p'));
      } else if (p.id === 'zai') {
        card.append(el('div', 'facts', 'GLM Coding Plan'));
      }
      if (p.credit) {
        var sums = el('div', 'sums');
        ['today', 'week', 'month', 'total'].forEach(function (name) {
          var sum = el('div', 'sum'), label = el('h3', '', t(name)), row = el('div');
          label.append(el('span', '', ' · USD'));
          row.append(el('p', 'big'), el('p', 'unit', 'USD'));
          sum.append(label, row);
          sums.append(sum);
        });
        card.append(sums, resetLine('renew'));
        card.lastChild.append(el('p', 'limit'));
        return card;
      }
      card.append(el('div', 'wins'));
      p.windows.forEach(function () {
        var win = el('div', 'win'), cap = el('div', 'cap'), mid = el('div', 'mid'), text = el('div');
        cap.append(el('h3'), el('p', 'lamp'));
        text.append(el('p', '', t('used')), el('p', 'big'), el('p'));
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
      var wide = !p.windows || (m === 'd' ? n === 1 : n % 2 === 1 && i === n - 1);
      cards[i].className = 'card prov' + (wide ? ' wide' : '') + (p.state === 'fail' ? ' fail' : '') +
        (p.windows && p.windows.length === 1 && !wide && m !== 'm' ? ' solo' : '');
      var note = cards[i].children[1];
      lamp(note, p.state === 'pending' ? t('query.first') : p.state === 'old' ? t('asof', { time: moment(p.at) }) + ' · ' + say(p.note) : say(p.note));
      note.firstChild.className = 'led' + (p.state === 'pending' ? ' wait' : '');
      setText(cards[i].firstChild.lastChild, p.credit ? t('payg') : t('plan', { plan: p.plan || '—' }));
      if (p.resets) drawResets(cards[i].children[2], p);
    });
    // Nebeneinander sind diese Zeilen gleich hoch, damit die Ringe fluchten.
    ['.phead', '.facts'].forEach(function (name) {
      var rows = document.querySelectorAll('.prov:not(.wide) ' + name), tall = 0;
      rows.forEach(function (row) { row.style.minHeight = ''; tall = Math.max(tall, row.offsetHeight); });
      if (m !== 'm') rows.forEach(function (row) { row.style.minHeight = tall + 'px'; });
    });
    list.forEach(function (p, i) { (p.windows ? drawWindows : drawCredit)(cards[i], p, m); });
  }
  // Zeile unter dem Namen: Zahl der Resets mit Ablauf, rechts Guthaben oder Grund.
  function drawResets(facts, p) {
    var r = p.resets, left = facts.firstChild, right = facts.lastChild, some = r.count > 0;
    left.className = some ? 'some' : '';
    setText(left.children[0], has(r.count) ? String(r.count) : '—');
    setText(left.children[1], some && r.until ? ' · ' + t('resets.until', { date: dayMonth(r.until) }) : '');
    right.className = p.extra ? 'extra' : '';
    setText(right, say(p.extra || r.note));
  }
  function drawWindows(card, p, m) {
    p.windows.forEach(function (w, i) {
      var win = card.lastChild.children[i], mid = win.children[1], text = mid.firstChild;
      var share = shareOf(w), color = has(share) ? heat(share) : C.free;
      setText(win.firstChild.firstChild, windowName(w.label));
      lamp(win.firstChild.lastChild, share >= 1 ? t('empty') : share >= NEARLY ? t('nearly') : '', color);
      dots(text.children[1], shareText(share), 3, card.classList.contains('solo') ? mid.clientWidth : mid.clientWidth - win.cv.offsetWidth - GAP);
      setText(text.lastChild, isOver(w) ? t('next') : has(share) ? t('ofall', { all: pct(100) }) : say(w.note) || '\u00a0');
      setReset(win.lastChild, 'reset', w.reset, has(w.used) ? say('unreported') : '');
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
    var texts = [c.day, c.week, c.month, c.total].map(dec2), longest = texts.slice().sort(function (a, b) { return b.length - a.length; })[0];
    texts.forEach(function (s, i) { dots(sums[i].lastChild.firstChild, s, m === 'd' ? 3 : 2, sums[0].clientWidth - (m === 'd' ? 48 : 0), 0, longest); });
    var side = card.lastChild.lastChild;
    lamp(side, p.at === 0 ? '' : !has(c.limit) ? t('nolimit') : t('left', { left: dec2(c.left), limit: dec2(c.limit) }), has(used) ? heat(used) : '');
    side.firstChild.hidden = !has(used);
    // Ohne Limit zählt nur, wann der Wochenbetrag neu beginnt.
    var renew = card.lastChild;
    if (c.reset && !has(c.limit)) {
      setText(renew.firstChild.lastChild, t('weekstart'));
      setText(renew.children[1], moment(c.reset));
    } else setReset(renew, 'limit', c.reset, '');
  }

  // Kurzform im Dashboard: je Anbieter das kürzeste Fenster mit Wert, es sei
  // denn, ein anderes ist fast aufgebraucht und voller.
  var NEARLY = 0.85;
  function drawBrief(d) {
    var list = d.usage || [], box = $('brief').querySelector('.cells');
    $('brief').hidden = !list.length;
    box.style.setProperty('--n', list.length);
    if (box.children.length !== list.length) {
      box.replaceChildren.apply(box, list.map(function (p) {
        var cell = el('div', 'cell'), head = el('h3'), row = el('p');
        head.innerHTML = PROVIDERS[p.id][1].replace(/gem-/g, 'mini-'); // eigene Verlaufs-IDs
        head.append(el('span', '', PROVIDERS[p.id][0]));
        row.append(el('span'), el('i', 'pips'), el('b'));
        cell.append(head, row);
        return cell;
      }));
    }
    list.forEach(function (p, i) {
      var cell = box.children[i], row = cell.lastChild, pips = row.children[1], best = null, share = null;
      (p.windows || []).forEach(function (w) {
        var s = shareOf(w);
        if (has(s) && (!best || (s >= NEARLY && s > share))) { best = w; share = s; }
      });
      var known = best || (p.credit && has(p.credit.day));
      cell.className = 'cell' + (p.state === 'old' ? ' old' : '');
      setText(row.firstChild, best ? windowName(best.label, true) : known ? t('today') :
        p.note ? say(p.note) : p.state === 'pending' ? t('query.pending') : say('unreported'));
      setText(row.lastChild, best ? shareText(share) : known ? dec2(p.credit.day) + '\u00a0USD' : '—');
      row.style.setProperty('--c', best ? heat(share) : C.text);
      pips.hidden = !best;
      var n = Math.max(1, Math.round(pips.clientWidth / 7));
      pips.style.setProperty('--on', 100 * lit(share, n) / n + '%');
    });
  }

  // ---- Firmware und gemeinsamer Zeitplan

  var firmware, fwTimer, fwRequest, fwError, fwDirty, fwWriting, fwMessage = '';
  function buildFirmware() {
    for (var i = 1; i <= 28; i++) $('fw-day').append(new Option(i, i));
    for (var d = 1; d <= 7; d++) {
      var b = el('button');
      b.type = 'button';
      b.value = d;
      b.setAttribute('aria-pressed', 'false');
      b.addEventListener('click', function () {
        this.setAttribute('aria-pressed', String(this.getAttribute('aria-pressed') !== 'true'));
        edit();
      });
      $('fw-week').append(b);
    }
    function edit() {
      fwDirty = true;
      fwMessage = '';
      drawFirmware();
    }
    $('fw-fields').addEventListener('input', edit);
    $('fw-save').addEventListener('click', function () { writeFirmware('schedule', schedule()); });
    $('fw-check').addEventListener('click', function () { writeFirmware('check', {}); });
  }
  function schedule() {
    var s = { mode: $('fw-mode').value };
    if (s.mode !== 'off' && s.mode !== 'daily') s.time = $('fw-time').value;
    if (s.mode === 'monthly') s.day = +$('fw-day').value;
    if (s.mode === 'weekly') {
      s.weekdays = Array.from($('fw-week').querySelectorAll('[aria-pressed=true]'), function (b) { return +b.value; });
    }
    return s;
  }
  function fillSchedule(s) {
    $('fw-mode').value = s.mode;
    $('fw-time').value = s.time || '09:00';
    $('fw-day').value = s.day || 1;
    $('fw-week').querySelectorAll('button').forEach(function (b) {
      b.setAttribute('aria-pressed', String((s.weekdays || []).indexOf(+b.value) >= 0));
    });
  }
  function drawFirmware() {
    var settings = view === 'settings', box = settings ? $('fw-settings') : $('fw-drives');
    var f = firmware || {}, s = schedule(), waiting = !fwError && (!firmware || f.pending || fwWriting === 'check');
    facts(box.querySelector('dl'), [
      [t('fw.server'), f.server || '—'], [t('fw.last'), f.last || '—'], [t('fw.next'), f.next || '—']
    ]);
    var note = box.querySelector('.fw-note'), message = box.querySelector('.fw-message');
    note.classList.toggle('loading', waiting);
    setText(note, fwError ? say('unavailable') : !firmware ? t('query.pending') : waiting ? t('fw.checking') :
      f.reason ? t('fw.' + f.reason) : f.catalog ? t('fw.catalog', { time: f.catalog }) : t('fw.hint'));
    message.classList.toggle('error', !!f.storageError || fwMessage === (settings ? 'storage' : 'failed'));
    if (!settings) {
      $('fw-check').disabled = !!(demo || waiting || fwWriting || f.retry || fwError || f.reason === 'disabled');
      setText(message, f.storageError ? t('fw.storage') : fwMessage === 'failed' ? t('fw.failed') : f.retry ? t('fw.retry', { time: f.retry }) : '');
      return;
    }
    $('fw-fields').disabled = !!(!firmware || fwWriting || f.reason === 'disabled');
    $('fw-time').parentNode.hidden = s.time === undefined;
    $('fw-day').parentNode.hidden = s.mode !== 'monthly';
    $('fw-week').hidden = s.mode !== 'weekly';
    $('fw-week').querySelectorAll('button').forEach(function (b) {
      setText(b, WORDS.weekdays.split(' ')[+b.value % 7]);
    });
    var empty = s.weekdays && !s.weekdays.length;
    $('fw-save').disabled = !!(demo || !fwDirty || empty || (s.time !== undefined && !$('fw-time').validity.valid));
    setText(message, demo ? t('fw.demo') : f.storageError || fwMessage === 'storage' ? t('fw.storage') :
      empty ? t('fw.choose') : fwMessage === 'saved' ? t('fw.saved') : '');
  }

  // Der Status-Abruf des Dashboards wartet weder auf den Katalog noch auf einen Schreibzugriff.
  function stopFirmware() {
    clearTimeout(fwTimer);
    if (fwRequest) fwRequest.abort();
    fwRequest = null;
  }
  async function loadFirmware() {
    if ((view !== 'settings' && view !== 'drives') || document.hidden || fwWriting || fwRequest) return;
    var abort = fwRequest = new AbortController(), limit = setTimeout(function () { abort.abort(); }, 10000);
    try {
      var update;
      if (demo) update = demo.firmware();
      else {
        var res = await fetch('api/firmware', { cache: 'no-store', signal: abort.signal });
        if (!res.ok) throw new Error();
        update = await res.json();
      }
      if (fwRequest !== abort) return;
      var changed = firmware && firmware.last !== update.last;
      if (!fwDirty && JSON.stringify(schedule()) !== JSON.stringify(update.schedule)) {
        fillSchedule(update.schedule);
      }
      firmware = update;
      fwError = false;
      if (changed && view === 'drives') { stopDrives(); loadDrives(); }
    } catch (e) {
      if (fwRequest !== abort) return;
      fwError = true;
    } finally { clearTimeout(limit); }
    fwRequest = null;
    drawFirmware();
    if (view === 'drives') drawDrives();
    fwTimer = setTimeout(loadFirmware, fwError ? 10000 : firmware.pending ? 700 : 30000);
  }
  async function writeFirmware(action, body) {
    if (demo || fwWriting) return;
    stopFirmware();
    fwWriting = action;
    fwMessage = '';
    drawFirmware();
    var abort = new AbortController(), limit = setTimeout(function () { abort.abort(); }, 10000);
    try {
      var res = await fetch('api/firmware/' + action, {
        method: action === 'check' ? 'POST' : 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body), signal: abort.signal, referrerPolicy: 'same-origin'
      });
      if (!res.ok && !(action === 'check' && res.status === 429)) throw new Error();
      if (action === 'schedule') {
        fwDirty = false;
        fwMessage = 'saved';
        if (view === 'settings') loadLog();
      }
    } catch (e) { fwMessage = action === 'check' ? 'failed' : 'storage'; }
    finally { clearTimeout(limit); }
    fwWriting = '';
    loadFirmware();
  }

  // ---- Geteilte Einstellungen & Protokoll

  function captureLegacyPrefs() {
    if (demo) return null;
    var leg = {};
    var lv = stored(LANG_KEY);
    if (lv !== null && (lv === 'system' || LANGS.hasOwnProperty(lv))) leg.lang = lv;
    var tv = stored(KEY);
    if (tv === 'system' || tv === 'light' || tv === 'dark') leg.theme = tv;
    var pv = stored(TASK_KEY);
    if (pv !== null) {
      var parts = pv.split(' ');
      if (COLUMNS.hasOwnProperty(parts[0])) {
        leg.processes = { by: parts[0], dir: parts[1] === '1' ? 1 : -1, kernel: parts[2] !== '0' };
      }
    }
    var mv = stored(MONO_KEY);
    if (mv === '0' || mv === '1') leg.terminal = { mono: mv === '1' };
    return leg;
  }
  function drawSettingsNote() {
    var note = $('settings-note');
    if (!note) return;
    note.classList.toggle('error', !demo && settingsStorageErr);
    setText(note, demo ? t('fw.demo') : settingsStorageErr ? t('fw.storage') : SETTINGS_ENDPOINT ? t('settings.shared') : '');
  }
  function applyServerSettings(srv, allowMigrate) {
    if (!srv || typeof srv !== 'object') return;
    settingsStorageErr = !!srv.storageError;
    var migrate = {}, changedLang = false, changedTheme = false, changedTasks = false, changedMono = false;
    if (typeof srv.lang === 'string' && (srv.lang === 'system' || LANGS.hasOwnProperty(srv.lang))) {
      if (langChoice !== srv.lang) { langChoice = srv.lang; changedLang = true; }
      store(LANG_KEY, langChoice);
    } else if (allowMigrate && settingsLegacy && settingsLegacy.lang) {
      migrate.lang = settingsLegacy.lang;
    }
    if (typeof srv.theme === 'string' && (srv.theme === 'system' || srv.theme === 'light' || srv.theme === 'dark')) {
      if (choice !== srv.theme) { choice = srv.theme; changedTheme = true; }
      store(KEY, choice);
    } else if (allowMigrate && settingsLegacy && settingsLegacy.theme) {
      migrate.theme = settingsLegacy.theme;
    }
    if (srv.processes && COLUMNS.hasOwnProperty(srv.processes.by) && (srv.processes.dir === 1 || srv.processes.dir === -1) && typeof srv.processes.kernel === 'boolean') {
      var p = srv.processes;
      if (sorting.by !== p.by || sorting.dir !== p.dir || kernel !== p.kernel) {
        sorting = { by: p.by, dir: p.dir };
        kernel = p.kernel;
        changedTasks = true;
      }
      store(TASK_KEY, [sorting.by, sorting.dir, +kernel].join(' '));
    } else if (allowMigrate && settingsLegacy && settingsLegacy.processes) {
      migrate.processes = settingsLegacy.processes;
    }
    if (srv.terminal && typeof srv.terminal.mono === 'boolean') {
      if (monoChoice !== srv.terminal.mono) {
        monoChoice = srv.terminal.mono;
        changedMono = true;
      }
      store(MONO_KEY, monoChoice ? '1' : '0');
    } else if (allowMigrate && settingsLegacy && settingsLegacy.terminal) {
      migrate.terminal = settingsLegacy.terminal;
    }
    if (changedTheme) applyTheme();
    if (changedLang) applyLang();
    if (changedTasks && view === 'processes') drawTasks(data);
    if (changedMono && terminal && terminal.setMono) terminal.setMono(monoChoice);
    drawSettingsNote();
    if (allowMigrate && !settingsStorageErr && Object.keys(migrate).length) savePrefs(migrate);
  }
  async function loadSettings() {
    if (demo || !SETTINGS_ENDPOINT || settingsWriting) return;
    var seq = settingsSeq;
    try {
      var res = await fetch(SETTINGS_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
      if (!res.ok) return;
      var srv = await res.json();
      if (seq !== settingsSeq || settingsWriting) return;
      var first = !settingsLoaded;
      settingsLoaded = true;
      applyServerSettings(srv, first);
      if (first) settingsLegacy = null;
    } catch (_) {}
  }
  function savePrefs(patch) {
    if (demo || !SETTINGS_ENDPOINT) return;
    settingsSeq++;
    settingsQueued = Object.assign(settingsQueued || {}, patch);
    if (settingsWriting) return;
    drainPrefs();
  }
  async function drainPrefs() {
    settingsWriting = true;
    while (settingsQueued) {
      var payload = settingsQueued;
      settingsQueued = null;
      try {
        var res = await fetch(SETTINGS_ENDPOINT, {
          method: 'PUT',
          credentials: 'same-origin',
          cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        });
        if (!res.ok) {
          settingsStorageErr = res.status >= 500;
          drawSettingsNote();
          continue;
        }
        var srv = await res.json();
        settingsStorageErr = !!srv.storageError;
        drawSettingsNote();
        if (view === 'settings') loadLog();
      } catch (_) {}
    }
    settingsWriting = false;
  }

  var logEntries = [], logFilter = 'all', logStateNote = '', logLockedLink = '', logUnlocked = false, logBusy = false;
  var LOG_SCOPES = ['all', 'chat', 'terminal', 'settings'];
  function buildLog() {
    var box = $('log-filters');
    if (!box) return;
    LOG_SCOPES.forEach(function (scope) {
      var labelKey = scope === 'all' ? 'log.all' : scope;
      var b = el('button', '', t(labelKey));
      b.type = 'button';
      b.dataset.scope = scope;
      b.onclick = function () {
        logFilter = scope;
        drawLog();
      };
      box.append(b);
    });
    $('log-refresh').onclick = loadLog;
    drawLog();
  }
  function formatLogChange(key, val) {
    var label = {
      lang: t('lang'),
      theme: t('look'),
      sessionDays: t('chat.duration'),
      'firmware.schedule': t('fw.title'),
      'processes.by': t('processes'),
      'processes.dir': t('processes'),
      'processes.kernel': t('kernel'),
      'terminal.mono': t('term.font')
    }[key] || key;
    return label + ': ' + val;
  }
  function scopeLabel(scope) {
    if (scope === 'firmware') return t('fw.title');
    if (scope === 'chat' || scope === 'terminal' || scope === 'settings') return t(scope);
    return scope;
  }
  function drawLog() {
    var card = $('activity-log');
    if (!card) return;
    var note = card.querySelector('.log-note'), list = $('log-list'), filters = $('log-filters'), refreshBtn = $('log-refresh');
    filters.querySelectorAll('button').forEach(function (b) {
      var sc = b.dataset.scope;
      setText(b, t(sc === 'all' ? 'log.all' : sc));
      b.setAttribute('aria-pressed', String(sc === logFilter));
    });
    var showData = demo || logUnlocked;
    filters.hidden = refreshBtn.hidden = !showData;
    list.hidden = !showData;
    note.classList.toggle('error', logStateNote === 'log.error');
    note.replaceChildren();
    if (demo) {
      note.textContent = t('log.demo');
    } else if (logStateNote) {
      note.append(t(logStateNote));
      if (logLockedLink) {
        var a = el('a', '', t(logLockedLink === '#chat' ? 'chat' : 'terminal'));
        a.href = logLockedLink;
        note.append(' ', a);
      }
    }
    if (!showData) {
      list.replaceChildren();
      return;
    }
    var visible = logEntries.filter(function (ev) {
      if (logFilter === 'all') return true;
      if (logFilter === 'settings') return ev.scope === 'settings' || ev.scope === 'firmware';
      return ev.scope === logFilter;
    });
    list.replaceChildren();
    if (!visible.length) {
      list.append(el('div', 'log-row', t('log.empty')));
      return;
    }
    visible.forEach(function (ev) {
      var cls = 'log-row' + (ev.outcome === 'failed' ? ' fail' : ev.outcome === 'expired' || ev.outcome === 'rate_limited' ? ' warn' : '');
      var row = el('div', cls);
      row.append(el('i', 'log-dot'));
      row.append(el('span', 'log-time', new Date(ev.time).toLocaleString(LOCALE)));
      row.append(el('span', 'log-scope', scopeLabel(ev.scope)));
      var evKey = 'log.ev.' + ev.event;
      row.append(el('span', 'log-ev', WORDS.hasOwnProperty(evKey) ? t(evKey) : ev.event));
      var details = [];
      if (ev.reason) {
        var rKey = 'log.r.' + ev.reason;
        details.push(WORDS.hasOwnProperty(rKey) ? t(rKey) : ev.reason);
      }
      if (ev.changes && typeof ev.changes === 'object') {
        Object.keys(ev.changes).sort().forEach(function (k) {
          details.push(formatLogChange(k, ev.changes[k]));
        });
      }
      if (details.length) row.append(el('span', 'log-detail', details.join(' · ')));
      if (ev.peer) row.append(el('span', 'log-peer', ev.peer));
      list.append(row);
    });
  }
  async function loadLog() {
    if (!$('activity-log')) return;
    if (demo) {
      logEntries = demo.log ? demo.log() : [];
      drawLog();
      return;
    }
    if (LOG_STATE !== 'live' || !LOG_ENDPOINT || !SESSION_ENDPOINT) {
      logUnlocked = false;
      logEntries = [];
      logLockedLink = '';
      logStateNote = LOG_STATE === 'blocked' ? 'log.blocked' : 'log.disabled';
      drawLog();
      return;
    }
    if (logBusy) return;
    logBusy = true;
    try {
      var sres = await fetch(SESSION_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
      if (!sres.ok) throw new Error();
      var info = await sres.json();
      if (!info.authenticated || (info.hasChat && !info.chat)) {
        logUnlocked = false;
        logEntries = [];
        logLockedLink = info.hasChat ? '#chat' : '#terminal';
        logStateNote = info.hasChat ? 'log.locked' : 'log.lockedTerm';
        drawLog();
        return;
      }
      var lres = await fetch(LOG_ENDPOINT, { cache: 'no-store', credentials: 'same-origin' });
      if (lres.status === 401 || lres.status === 403) {
        logUnlocked = false;
        logEntries = [];
        logLockedLink = info.hasChat ? '#chat' : '#terminal';
        logStateNote = info.hasChat ? 'log.locked' : 'log.lockedTerm';
        drawLog();
        return;
      }
      if (!lres.ok) throw new Error();
      var body = await lres.json();
      logUnlocked = true;
      logLockedLink = '';
      logStateNote = '';
      logEntries = body.entries || [];
      drawLog();
    } catch (_) {
      logUnlocked = false;
      logEntries = [];
      logLockedLink = '';
      logStateNote = 'log.error';
      drawLog();
    } finally {
      logBusy = false;
    }
  }

  // ---- Settings

  // Vorschau der Farbschemata mit festen Beispielwerten. "System" zeigt links
  // Hell und rechts Dunkel.
  function drawLooks() {
    document.querySelectorAll('.looks button').forEach(function (b) {
      paint(b.firstChild, '', function (pen, w, h) {
        var look = b.dataset.choice, own = [C, RAMP], ctx = pen.ctx;
        ['light', 'dark'].forEach(function (theme) {
          if (look !== theme && look !== 'system') return;
          var probe = b.appendChild(el('i'));
          probe.dataset.theme = theme;
          readColors(probe);
          probe.remove();
          if (look === 'system' && theme === 'dark') { ctx.beginPath(); ctx.rect(w / 2, 0, w / 2, h); ctx.clip(); }
          preview(pen, w, h);
        });
        C = own[0];
        RAMP = own[1];
      });
    });
  }
  function preview(pen, w, h) {
    var ctx = pen.ctx, s = w / 392, edge = 15 * s, half = (w - 2 * edge - 10 * s) / 2, tall = 60 * s, top = edge + tall + 10 * s, i, j;
    ctx.fillStyle = C.bg;
    ctx.fillRect(0, 0, w, h);
    ctx.fillStyle = C.panel;
    [[edge, edge, half, tall], [w - edge - half, edge, half, tall], [edge, top, w - 2 * edge, h - top - edge]].forEach(function (r) {
      ctx.beginPath();
      ctx.roundRect(r[0], r[1], r[2], r[3], 4 * s);
      ctx.fill();
    });
    [['3%', 0.03, edge], ['42%', 0.42, w - edge - half]].forEach(function (g) {
      var k = Math.max(1, Math.round(2.4 * s * pen.dpr)) / pen.dpr, x = g[2] + 11 * s, n = 26, on = lit(g[1], n);
      matrix(g[0]).forEach(function (rows) {
        rows.forEach(function (row, r) {
          for (i = 0; i < row.length; i++) if (row[i] === '1') pen.dot(x + i * k, edge + tall / 2 + (r - 3) * k, 0.45 * k, C.text);
        });
        x += (rows[0].length + 1) * k;
      });
      for (i = 0; i < n; i++) {
        var a = 2 * Math.PI * i / n;
        pen.dot(g[2] + half - 47 * s - 31 * s * Math.cos(a), edge + tall / 2 + 13 * s * Math.sin(a), 2.3 * s, i < on ? heat(g[1]) : C.free);
      }
    });
    var row = 11 * s, base = h - edge - 15 * s, n = Math.round((w - 2 * edge - 24 * s) / (6.9 * s)), most = Math.floor((base - top - 12 * s) / row);
    for (i = 0; i <= n; i++) {
      var x = edge + 12 * s + i * (w - 2 * edge - 24 * s) / n, up = Math.round(most * (0.42 + 0.22 * Math.sin(i / 3.1) + 0.2 * Math.sin(i / 7.3 + 4)));
      for (j = 0; j < up; j++) pen.dot(x, base - j * row, 1.7 * s, C.accent, 0.5);
      pen.dot(x, base - up * row, 2.8 * s, C.accent);
    }
    pen.flush();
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
    var at = e.type !== 'focusout' && e.pointerType !== 'touch' && e.target.closest('[data-tip]');
    $('tip').hidden = true;
    if (!at) return;
    $('tip').replaceChildren(el('p', at.dataset.tTip ? '' : 'own', at.dataset.tip));
    var box = at.getBoundingClientRect();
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
    var d = data;
    if (line) { switchView(); title(); }
    if (view === 'chat') { if (chat) chat.draw(); return; }
    if (view === 'terminal') { terminal.draw(); return; }
    if (view === 'drives') { drawDrives(); drawFirmware(); return; }
    if (view === 'settings') { drawLooks(); drawFirmware(); return; }
    if (view === 'processes') { drawTasks(d); return; } // zeigt auch das Warten auf die erste Antwort
    if (!d) return;
    if (view === 'usage') { drawUsage(d); return; }
    if (view === 'system') { drawMachine(d); return; }
    var used = 0, total = 0, temp = d.temp;
    var or = function (v) { return has(v) ? v : '—'; }, round = function (v) { return has(v) ? Math.round(v) : '—'; };
    (d.fs || []).forEach(function (fs) { used += fs.used; total += fs.total; });
    var mem = has(d.mem.used) && d.mem.total ? d.mem.used / d.mem.total : null, disk = total ? used / total : null;
    // Speicher, Dienste und Kurzform bestimmen die Kartenhöhen, deshalb zuerst.
    drawDriveAlerts();
    drawBrief(d);
    drawServices(d);
    drawStorage(d);
    gauge('cpu', has(d.cpu.pct) ? d.cpu.pct / 100 : null, percent(d.cpu.pct),
      items(t('cores', { n: or(d.cpu.cores) }), t('threads', { n: or(d.cpu.threads) })),
      items(dec2(d.cpu.ghz) + ' GHz', t('avg') + ' ' + (mode() === 'm' ? percent : pct)(d.cpu.avg)));
    gauge('ram', mem, percent(mem === null ? null : mem * 100),
      mem === null ? '—' : items(bytes(d.mem.used).join(' ')), mem === null ? '' : items(t('of', { total: bytes(d.mem.total).join(' ') })));
    gauge('disk', disk, percent(disk === null ? null : disk * 100),
      disk === null ? '—' : items(bytes(used).join(' ')), disk === null ? '' : items(t('of', { total: bytes(total).join(' ') })));
    // 0 bis 100 °C liegen wie im Entwurf direkt auf der Skala von 0 bis 100 %.
    gauge('temp', has(temp.now) ? clamp(temp.now / 100) : null, has(temp.now) ? Math.round(temp.now) + '°C' : '—',
      items(t('min') + ' ' + round(temp.min), t('avg') + ' ' + round(temp.avg)), items(t('max') + ' ' + round(temp.max) + (has(temp.max) ? ' °C' : '')));
    drawHistory(d);
    var marks = [t('read.mark'), t('write.mark')];
    stackRates([['↓', '↑', t('network')], marks.concat(t('diskio'))]);
    rates('network', d.history, d.history.rx, d.history.tx, [d.net.rx, d.net.tx], ['↓', '↑'], [t('down'), t('up'), t('network')]);
    rates('diskio', d.history, d.history.r, d.history.w, [d.io.r, d.io.w], marks, [t('read'), t('write'), t('diskio')]);
    drawServer(d);
  }
  // Angaben einer Zeile, umbrochen wird nur zwischen ihnen.
  function items() { return Array.from(arguments, joined).join('\u00a0· '); }

  // Das Alter zählt ab dem letzten Empfang, die Ausfallfrist nur im sichtbaren Tab.
  var demo = window.lilDemo, linkState = 'connecting', lastReply = 0, expiry = 0;
  function ago(ms) {
    var s = Math.max(0, Math.floor(ms / 1000));
    if (s < 60) return t('ago.s', { n: s });
    if (s < 3600) return t('ago.m', { n: Math.floor(s / 60) });
    if (s < 86400) return t('ago.h', { n: Math.floor(s / 3600) });
    return t('ago.d', { n: Math.floor(s / 86400) });
  }
  function connection() {
    var c = $('conn').firstChild, offline = linkState === 'offline';
    c.firstChild.className = 'led' + { connecting: ' wait', online: '', delayed: ' delayed', offline: ' off' }[linkState];
    setText(c.lastChild, demo ? 'Demo' : offline ? say('offline') : t(linkState));
    setText($('age'), offline && lastReply ? ago(Date.now() - lastReply) : '');
    root.classList.toggle('demo', !!demo);
    $('main').classList.toggle('stale', offline);
    if (view === 'processes' && !tasks) $('task-note').hidden = offline;
    title();
  }
  function delayed() {
    if (linkState === 'offline' || linkState === 'delayed') return;
    linkState = 'delayed';
    connection();
  }
  // Unabhängig vom Abruf, damit auch während eines zweiten Timeouts die Frist greift.
  function watchConnection() {
    clearTimeout(expiry);
    if (demo) return;
    expiry = setTimeout(function offline() {
      linkState = 'offline';
      connection();
      if (lastReply) expiry = setTimeout(offline, 1000);
    }, 15000);
  }

  var timer = 0, request = null;
  async function poll() {
    clearTimeout(timer);
    if (request || document.hidden) return;
    var abort = new AbortController(), listed = view === 'processes';
    request = abort;
    var slow = setTimeout(delayed, 3000), limit = setTimeout(function () { abort.abort(); }, 10000);
    async function get(name) {
      if (demo) return demo[name]();
      var r = await fetch('api/' + name, { signal: abort.signal, cache: 'no-store' });
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }
    var d;
    try {
      d = await Promise.all([get('status'), listed ? get('processes') : null]);
    } catch (e) {
      abort.abort(); // auch den zweiten Abruf beenden
    } finally {
      clearTimeout(slow);
      clearTimeout(limit);
    }
    if (request !== abort) return; // durch refresh ersetzt, keinen weiteren Poll planen
    request = null;
    if (!d) {
      delayed();
      timer = setTimeout(poll, 1000);
      return;
    }
    data = d[0];
    if (view === 'processes') tasks = d[1] || tasks;
    lastReply = Date.now();
    linkState = 'online';
    watchConnection();
    connection();
    draw();
    timer = setTimeout(poll, view === 'processes' && !listed ? 0 : 2000); // gerade erst geöffnet
  }
  function refresh(e) {
    clearTimeout(timer);
    if (request) { request.abort(); request = null; }
    if (document.hidden || e.type === 'pagehide') {
      stopDrives();
      stopFirmware();
      clearTimeout(expiry);
      expiry = 0;
      return;
    }
    if (e.type !== 'pageshow' || e.persisted) {
      stopDrives();
      loadDrives();
      stopFirmware();
      loadFirmware();
      loadSettings();
      if (view === 'settings') loadLog();
    }
    if (!expiry) {
      if (linkState === 'offline') {
        linkState = lastReply ? 'delayed' : 'connecting';
        connection();
      }
      watchConnection();
    }
    poll();
  }

  var terminal, chat;
  /*CHAT-CODE*/
  /*TERMINAL-CODE*/

  // Ansichten, gewählt über die Adresse. Ohne oder mit fremdem Anker gilt
  // das Dashboard, ebenso #usage, wenn alle Anbieter abgeschaltet sind.
  var VIEWS = ['dashboard', 'system', 'processes', 'drives', 'usage', 'chat', 'settings'], view = '';
  function switchView() {
    var on = !data || !!data.usage, next = location.hash.slice(1);
    if (VIEWS.indexOf(next) < 0 || (next === 'usage' && !on)) next = 'dashboard';
    document.querySelector('nav a[href="#usage"]').hidden = !on;
    if (next !== view) {
      if (view === 'terminal') terminal.leave();
      if (view === 'chat' && chat) chat.leave();
      view = next;
      stopDrives();
      loadDrives();
      stopFirmware();
      loadFirmware();
      if (view === 'settings' || view === 'processes' || view === 'terminal') loadSettings();
      if (view === 'settings') loadLog();
      tasks = null; // beim nächsten Öffnen wäre die Liste veraltet
      endHover();
      $('main').dataset.view = view;
      VIEWS.forEach(function (id) { $(id).hidden = id !== view; });
      document.querySelector('.scale').hidden = view === 'settings' || view === 'drives' || view === 'terminal' || view === 'chat';
      document.querySelectorAll('nav a').forEach(function (a) {
        if (a.hash === '#' + view) a.setAttribute('aria-current', 'page');
        else a.removeAttribute('aria-current');
      });
    }
    setText(document.querySelector('h1'), t(view));
    // Der Name des Servers steht in einem eigenen Feld, er folgt nicht der Sprache.
    var live = view === 'system' || view === 'processes', own = !demo && (view === 'dashboard' || view === 'drives' || view === 'terminal' || view === 'chat' || live), rest = '';
    if (demo) rest = t('demo');
    else if (live && data) rest = '\u00a0· ' + t('asof', { time: moment(data.history.now) });
    else if (view === 'usage') rest = t('asof', { time: usageTime() });
    $('host').classList.toggle('full', own || !!rest);
    $('host').firstChild.className = 'own';
    setText($('host').firstChild, own ? data && data.host || '—' : '');
    setText($('host').children[1], rest);
    $('version').hidden = !own && !rest;
  }

  chooseLang();
  readChoice();
  applyTheme(); // ruft über draw() auch pitch() auf
  prefersDark.addEventListener('change', applyTheme);
  addEventListener('languagechange', applyLang);
  addEventListener('storage', function (e) {
    if (demo) return;
    if (e.key === LANG_KEY) applyLang();
    if (e.key === KEY) { readChoice(); applyTheme(); }
    if (e.key === TASK_KEY) { readSorting(); if (view === 'processes') drawTasks(data); }
    if (e.key === MONO_KEY) { monoChoice = stored(MONO_KEY) === '1'; if (terminal && terminal.setMono) terminal.setMono(monoChoice); }
  });
  addEventListener('lilsession', function () {
    if (view === 'settings') loadLog();
  });

  document.addEventListener('DOMContentLoaded', function () {
    line = $('cursor');
    settingsLegacy = captureLegacyPrefs();
    monoChoice = stored(MONO_KEY) === '1';
    buildTasks();
    buildFirmware();
    buildLog();
    drawSettingsNote();
    if ($('chat-panel')) {
      chat = buildChat();
      addEventListener('pagehide', chat.hide || chat.leave);
    }
    if ($('terminal')) {
      VIEWS.push('terminal');
      terminal = buildTerminal();
      addEventListener('pagehide', terminal.hide || terminal.leave);
    }
    applyTheme();
    Object.keys(LANGS).forEach(function (code) {
      var b = el('button', '', LANGS[code].name);
      b.type = 'button';
      b.lang = code;
      b.dataset.lang = code;
      document.querySelector('.langs div').appendChild(b);
    });
    document.querySelectorAll('.langs button').forEach(function (b) {
      b.addEventListener('click', function () {
        langChoice = b.dataset.lang;
        store(LANG_KEY, langChoice);
        savePrefs({ lang: langChoice });
        applyLang();
      });
    });
    document.querySelectorAll('.looks button').forEach(function (b) {
      b.addEventListener('click', function () {
        choice = b.dataset.choice;
        store(KEY, choice);
        savePrefs({ theme: choice });
        applyTheme();
      });
    });
    document.querySelectorAll('.value, #server dd').forEach(function (n) { dots(n, '—', mode() === 'm' ? 1.5 : 2, 100); });
    document.querySelectorAll('canvas.plot').forEach(function (cv) { watcher.observe(cv); });
    document.querySelectorAll('.plot[tabindex]').forEach(bindHover);
    addEventListener('scroll', function () { endHover(); $('tip').hidden = true; }, { passive: true });
    ['pointerover', 'focusin', 'focusout'].forEach(function (type) { document.addEventListener(type, note); });
    root.addEventListener('pointerleave', note);
    addEventListener('hashchange', function () {
      draw();
      scrollTo(0, 0);
      if (view === 'processes') poll();
    });
    document.addEventListener('visibilitychange', refresh);
    addEventListener('online', refresh);
    addEventListener('pagehide', refresh);
    addEventListener('pageshow', refresh); // auch der erste Abruf
    new ResizeObserver(queueDraw).observe($('main'));
    applyLang();
    loadSettings();
    if (view === 'settings') loadLog();
  });
})();
`
