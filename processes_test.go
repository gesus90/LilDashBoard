package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// statLine baut eine Zeile wie in /proc/<pid>/stat.
func statLine(pid int, name, state string, flags, utime, stime, threads, start int) string {
	return fmt.Sprintf("%d (%s) %s 1 %d %d 0 -1 %d 120 0 0 0 %d %d 7 8 20 0 %d 0 %d 223748096 3410 18446744073709551615 1 1 0 0 0 0",
		pid, name, state, pid, pid, flags, utime, stime, threads, start)
}

func TestParseProcStat(t *testing.T) {
	for _, c := range []struct {
		text string
		want procStat
		ok   bool
	}{
		{statLine(812, "nginx", "S", 0x400140, 250, 50, 4, 900), procStat{"nginx", "S", false, 300, 4, 900}, true},
		{statLine(9, "kworker/0:1H-kblockd", "I", 0x4208060, 0, 3, 1, 2), procStat{"kworker/0:1H-kblockd", "I", true, 3, 1, 2}, true},
		// Der Name ist frei wählbar und darf wie das Ende des Feldes aussehen.
		{statLine(7, "a) R 1 (b", "Z", 0, 1, 1, 1, 5), procStat{"a) R 1 (b", "Z", false, 2, 1, 5}, true},
		{statLine(7, "tmux: server", "S", 0, 0, 0, 1, 5), procStat{"tmux: server", "S", false, 0, 1, 5}, true},
		{statLine(7, "zwei\nZeilen", "S", 0, 0, 0, 1, 5), procStat{"zwei?Zeilen", "S", false, 0, 1, 5}, true},
		{statLine(7, "", "S", 0, 0, 0, 1, 5), procStat{"", "S", false, 0, 1, 5}, true},
		{"", procStat{}, false},
		{"12 (kurz) S 1 12", procStat{}, false},
		{"12 ohne Klammern S 1 12 12 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 5", procStat{}, false},
		{strings.Replace(statLine(7, "kaputt", "S", 0, 77, 0, 1, 5), " 77 ", " x ", 1), procStat{}, false},
	} {
		if got, ok := parseProcStat(c.text); ok != c.ok || got != c.want {
			t.Errorf("%q: %+v %v, erwartet %+v %v", c.text, got, ok, c.want, c.ok)
		}
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":       "nginx",
		"größe":       "größe",
		"abc\xc3":     "abc", // mitten im Zeichen gekürzt
		"a\x1b[31m":   "a?[31m",
		"x‮gnp.exe":   "x?gnp.exe", // kehrt die Schreibrichtung um
		"<b>&\"'</b>": "<b>&\"'</b>",
		"バックアップ":      "バックアップ",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

func TestParseStatm(t *testing.T) {
	if got := parseStatm("55000 3410 900 200 0 5000 0", 4096); got != 3410*4096 {
		t.Error(got)
	}
	for _, text := range []string{"", "12", "12 x"} {
		if got := parseStatm(text, 4096); got.ok() {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestCPUShare(t *testing.T) {
	before := time.Now()
	at := before.Add(2 * time.Second)
	old := cpuUse{start: 5, cpu: 1000, at: before}
	for _, c := range []struct {
		name    string
		now     cpuUse
		prev    cpuUse
		seen    bool
		before  time.Time
		age     time.Duration
		threads int
		want    float64 // -1 = unbekannt
	}{
		{"ein Thread von vieren voll", cpuUse{5, 1200, at}, old, true, before, time.Hour, 4, 25},
		{"alle vier voll", cpuUse{5, 1800, at}, old, true, before, time.Hour, 4, 100},
		{"Messfehler nach oben", cpuUse{5, 1810, at}, old, true, before, time.Hour, 4, 100},
		{"nichts zu tun", cpuUse{5, 1000, at}, old, true, before, time.Hour, 4, 0},
		{"erste Messung", cpuUse{5, 1000, at}, cpuUse{}, false, time.Time{}, time.Hour, 4, -1},
		{"seit der vorigen Messung gestartet", cpuUse{900, 100, at}, cpuUse{}, false, before, time.Second, 4, 12.5},
		{"Nummer neu vergeben", cpuUse{900, 100, at}, old, true, before, time.Second, 4, 12.5},
		{"älter, aber vorher nicht zu sehen", cpuUse{5, 9000, at}, cpuUse{}, false, before, time.Hour, 4, -1},
		{"Zähler läuft rückwärts", cpuUse{5, 900, at}, old, true, before, time.Hour, 4, -1},
		{"Zahl der Threads unbekannt", cpuUse{5, 1200, at}, old, true, before, time.Hour, 0, -1},
	} {
		got := float64(c.now.share(c.prev, c.seen, c.before, c.age, c.threads))
		if math.IsNaN(got) {
			got = -1
		}
		if math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

func byPID(list processList) map[int]process {
	out := map[int]process{}
	for _, p := range list.List {
		out[p.PID] = p
	}
	return out
}

func TestMeasureProcesses(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		"proc/stat":         "cpu 1 1 1 1 1 1 1\ncpu0 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1",
		"proc/uptime":       "1000.50 1900.00",
		"proc/version":      "kein Prozess",
		"proc/1/stat":       statLine(1, "systemd", "S", 0x400100, 100, 100, 1, 10),
		"proc/1/statm":      "5000 1000 800 10 0 900 0",
		"proc/2/stat":       statLine(2, "kthreadd", "S", 0x208040, 0, 0, 1, 10),
		"proc/2/statm":      "0 0 0 0 0 0 0",
		"proc/300/stat":     statLine(300, "worker", "R", 0, 500, 0, 8, 90050),
		"proc/300/statm":    "9000 2000 800 10 0 900 0",
		"proc/300/cmdline":  "worker\x00--password=geheim",
		"proc/300/environ":  "TOKEN=geheim",
		"proc/400/statm":    "1 1 1 1 1 1 1", // endet gerade, stat fehlt schon
		"proc/self/ignored": "",
	})
	r := &processReader{root: root}
	first := r.measure()
	if first.Threads != 2 || first.Hidden || len(first.List) != 3 {
		t.Fatalf("%+v", first)
	}
	worker := byPID(first)[300]
	if worker.CPU.ok() || worker.RSS != num(2000*os.Getpagesize()) || worker.State != "R" || worker.Threads != 8 || math.Abs(float64(worker.Age)-100) > 0.5 {
		t.Errorf("%+v", worker)
	}
	if me, err := user.Current(); err == nil && worker.User != me.Username {
		t.Errorf("Benutzer %q, erwartet %q", worker.User, me.Username)
	}
	if !byPID(first)[2].Kernel || worker.Kernel {
		t.Error("Kernel-Threads falsch erkannt")
	}

	// Eine Sekunde später: ein ganzer Thread von zweien beschäftigt.
	r.at = r.at.Add(-time.Second)
	for pid, use := range r.last {
		use.at = use.at.Add(-time.Second)
		r.last[pid] = use
	}
	stat := filepath.Join(root, "proc/300/stat")
	if err := os.WriteFile(stat, []byte(statLine(300, "worker", "R", 0, 600, 0, 8, 90050)), 0o644); err != nil {
		t.Fatal(err)
	}
	second := byPID(r.measure())
	if got := float64(second[300].CPU); math.Abs(got-50) > 5 {
		t.Errorf("CPU %v, erwartet rund 50", got)
	}
	if second[1].CPU != 0 {
		t.Errorf("CPU %v, erwartet 0", second[1].CPU)
	}
}

// Mit hidepid=1 sind fremde Prozesse zu sehen, aber nicht zu lesen, mit hidepid=2 fehlen
// sie ganz.
func TestHiddenProcesses(t *testing.T) {
	files := map[string]string{
		"proc/stat":     "cpu0 1 1 1 1 1 1 1",
		"proc/uptime":   "1000 1000",
		"proc/300/stat": statLine(300, "eigener", "S", 0, 0, 0, 1, 10),
	}
	if out := (&processReader{root: fakeRoot(t, files)}).measure(); !out.Hidden || len(out.List) != 1 {
		t.Errorf("hidepid=2: %+v", out)
	}
	if os.Getuid() == 0 {
		t.Skip("root darf alles lesen")
	}
	files["proc/1/stat"] = "geheim"
	root := fakeRoot(t, files)
	if err := os.Chmod(filepath.Join(root, "proc/1/stat"), 0); err != nil {
		t.Fatal(err)
	}
	out := (&processReader{root: root}).measure()
	p := byPID(out)[1]
	if !out.Hidden || len(out.List) != 2 || p.PID != 1 || p.Name != "" || p.State != "" || p.RSS.ok() || p.CPU.ok() || p.Threads.ok() || p.Age.ok() {
		t.Errorf("hidepid=1: %+v", out)
	}
}

// Die Seite hat keine Anmeldung: Mehr als diese Felder darf sie nicht zeigen.
func TestProcessFields(t *testing.T) {
	root := fakeRoot(t, map[string]string{
		"proc/stat":      "cpu0 1 1 1 1 1 1 1",
		"proc/uptime":    "1000 1000",
		"proc/1/stat":    statLine(1, "init", "S", 0, 0, 0, 1, 10),
		"proc/1/statm":   "5 5 5 5 5 5 5",
		"proc/1/cmdline": "init\x00--token=geheim",
	})
	req := httptest.NewRequest("GET", "/api/processes", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	res := httptest.NewRecorder()
	(&processReader{root: root}).ServeHTTP(res, req)
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ List []map[string]any }
	if err := json.Unmarshal(body, &out); err != nil || len(out.List) != 1 {
		t.Fatalf("%v %s", err, body)
	}
	var keys []string
	for key := range out.List[0] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if want := []string{"age", "cpu", "kernel", "name", "pid", "rss", "state", "threads", "user"}; !slices.Equal(keys, want) {
		t.Errorf("Felder %v, erwartet %v", keys, want)
	}
	if strings.Contains(string(body), "geheim") {
		t.Errorf("Befehlszeile in der Antwort: %s", body)
	}
}

// Mehrere Betrachter teilen sich eine Messung.
func TestSharedMeasurement(t *testing.T) {
	r := &processReader{root: fakeRoot(t, map[string]string{"proc/stat": "cpu0 1 1 1 1 1 1 1", "proc/uptime": "9 9"})}
	first := r.current()
	at := r.at
	if second := r.current(); &first[0] != &second[0] || r.at != at {
		t.Error("zweite Anfrage hat neu gemessen")
	}
}
