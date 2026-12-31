package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Hier steht die Ansicht "Prozesse". Sie liest nur und schickt keinem Prozess ein Signal.
// Weil die Seite keine Anmeldung hat, verlässt nur der kurze Name (comm) den Server.
// Befehlszeile, Umgebung, Pfade und offene Dateien werden gar nicht erst gelesen.

const (
	// Gemessen wird nur auf Anfrage, für alle Betrachter zusammen höchstens so oft.
	processFresh = 1500 * time.Millisecond
	// Nach so langer Pause taugt die letzte Messung nicht mehr als Vergleich.
	processStale = 10 * time.Second
	// Abstand der beiden Messungen, wenn ein Vergleich fehlt.
	processFirst = 500 * time.Millisecond

	// Einheit der Zeiten in /proc/<pid>/stat: USER_HZ, auf allen von Go unterstützten
	// Linux-Architekturen 100.
	ticksPerSecond = 100

	kernelThread = 0x00200000 // PF_KTHREAD
)

// process geht an den Browser.
type process struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`  // leer = nicht lesbar
	User    string `json:"user"`  // Name, ersatzweise die Nummer
	CPU     num    `json:"cpu"`   // Prozent, 100 = alle Threads der CPU zusammen
	RSS     num    `json:"rss"`   // Byte
	State   string `json:"state"` // Buchstabe des Kernels oder leer
	Threads num    `json:"threads"`
	Age     num    `json:"age"` // Laufzeit in Sekunden
	Kernel  bool   `json:"kernel"`
}

type processList struct {
	Threads int       `json:"threads"` // Threads der CPU, sie sind zusammen 100 %
	Hidden  bool      `json:"hidden"`  // das System verbirgt fremde Prozesse (hidepid)
	List    []process `json:"list"`
}

// procStat sind die gebrauchten Felder aus /proc/<pid>/stat, Zeiten in Ticks.
type procStat struct {
	name    string
	state   string
	kernel  bool
	cpu     uint64 // Rechenzeit seit dem Start
	threads int
	start   uint64 // seit dem Systemstart
}

// parseProcStat liest /proc/<pid>/stat. Der Name steht in Klammern und darf selbst
// Klammern, Leerzeichen und Zeilenumbrüche enthalten, deshalb zählt die letzte Klammer.
func parseProcStat(text string) (p procStat, ok bool) {
	open, end := strings.IndexByte(text, '('), strings.LastIndexByte(text, ')')
	if open < 0 || end < open {
		return p, false
	}
	f := strings.Fields(text[end+1:]) // beginnt mit Feld 3 laut proc(5)
	if len(f) < 20 || len(f[0]) != 1 {
		return p, false
	}
	flags, err1 := strconv.ParseUint(f[6], 10, 64)
	utime, err2 := strconv.ParseUint(f[11], 10, 64)
	stime, err3 := strconv.ParseUint(f[12], 10, 64)
	threads, err4 := strconv.Atoi(f[17])
	start, err5 := strconv.ParseUint(f[19], 10, 64)
	if errors.Join(err1, err2, err3, err4, err5) != nil {
		return p, false
	}
	return procStat{cleanName(text[open+1 : end]), f[0], flags&kernelThread != 0, utime + stime, threads, start}, true
}

// cleanName ersetzt, was sich nicht anzeigen lässt. Jeder Prozess darf seinen Namen frei
// wählen, und der Kernel kürzt ihn auf 15 Byte, auch mitten in einem Zeichen.
func cleanName(s string) string {
	return strings.Map(func(r rune) rune {
		if !strconv.IsPrint(r) {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// parseStatm liest das belegte RAM (RSS) aus /proc/<pid>/statm. In /proc/<pid>/stat steht
// es auch, dort aber laut Kernel nur ungefähr.
func parseStatm(text string, page int) num {
	f := strings.Fields(text)
	if len(f) < 2 {
		return none
	}
	return parseNum(f[1]) * num(page)
}

// cpuUse ist eine Messung der Rechenzeit. start erkennt neu vergebene Nummern.
type cpuUse struct {
	start, cpu uint64
	at         time.Time
}

// share ist die Auslastung seit der vorigen Messung in Prozent aller Threads der CPU.
// before ist deren Zeitpunkt: Was erst danach gestartet ist, stand da noch bei null.
func (u cpuUse) share(prev cpuUse, seen bool, before time.Time, age time.Duration, threads int) num {
	if !seen || prev.start != u.start {
		if before.IsZero() || u.at.Sub(before) < age {
			return none
		}
		prev = cpuUse{at: before}
	}
	seconds := u.at.Sub(prev.at).Seconds()
	if seconds <= 0 || threads < 1 || u.cpu < prev.cpu {
		return none
	}
	return num(min(100, 100*float64(u.cpu-prev.cpu)/ticksPerSecond/seconds/float64(threads)))
}

// processReader misst, wenn jemand die Ansicht offen hat. root ist nur in Tests gesetzt.
type processReader struct {
	root string

	mu    sync.Mutex
	at    time.Time // letzte Messung
	last  map[int]cpuUse
	users map[uint32]string
	json  []byte
}

// current liefert die Liste als JSON. Anfragen teilen sich eine Messung.
func (r *processReader) current() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	pause := time.Since(r.at)
	if pause < processFresh {
		return r.json
	}
	if pause > processStale {
		r.at, r.last, r.users = time.Time{}, nil, nil
		r.measure()
		time.Sleep(processFirst)
	}
	b, err := json.Marshal(r.measure())
	if err != nil {
		log.Printf("JSON: %v", err)
		return nil
	}
	r.json = b
	return b
}

func (r *processReader) measure() processList {
	out := processList{List: []process{}}
	for id := range parseStat(readString(r.root + "/proc/stat")) {
		if id != allCPUs {
			out.Threads++
		}
	}
	dir, err := os.Open(r.root + "/proc")
	if err != nil {
		return out
	}
	names, _ := dir.Readdirnames(-1)
	dir.Close()
	if r.users == nil {
		r.users = map[uint32]string{}
	}
	text, _, _ := strings.Cut(readString(r.root+"/proc/uptime"), " ")
	before, start, uptime := r.at, time.Now(), parseNum(text)
	next := make(map[int]cpuUse, len(names))
	buf := make([]byte, 4096)
	out.List = make([]process, 0, len(names))
	out.Hidden = true // bis Prozess 1 auftaucht
	for _, name := range names {
		pid, err := strconv.Atoi(name)
		if err != nil || pid < 1 {
			continue
		}
		path := r.root + "/proc/" + name
		// Das Verzeichnis gehört immer dem effektiven Benutzer des Prozesses.
		var owner syscall.Stat_t
		if syscall.Stat(path, &owner) != nil {
			continue // inzwischen beendet
		}
		if pid == 1 {
			out.Hidden = false
		}
		p := process{PID: pid, User: r.userName(owner.Uid), CPU: none, RSS: none, Threads: none, Age: none}
		text, err := readProc(path+"/stat", buf)
		now := time.Now()
		if errors.Is(err, os.ErrPermission) {
			out.List = append(out.List, p)
			continue
		}
		stat, ok := parseProcStat(text)
		if err != nil || !ok {
			continue
		}
		p.Name, p.State, p.Threads, p.Kernel = stat.name, stat.state, num(stat.threads), stat.kernel
		if uptime.ok() {
			p.Age = max(0, uptime+num(now.Sub(start).Seconds())-num(stat.start)/ticksPerSecond)
			use := cpuUse{stat.start, stat.cpu, now}
			prev, seen := r.last[pid]
			p.CPU = use.share(prev, seen, before, time.Duration(float64(p.Age)*float64(time.Second)), out.Threads)
			next[pid] = use
		}
		if text, err := readProc(path+"/statm", buf); err == nil {
			p.RSS = parseStatm(text, os.Getpagesize())
		}
		out.List = append(out.List, p)
	}
	// Mit hidepid=1 sind fremde Prozesse zu sehen, aber nicht zu lesen.
	for _, p := range out.List {
		out.Hidden = out.Hidden || p.State == ""
	}
	r.at, r.last = start, next
	return out
}

// userName fragt das System je Benutzer nur einmal, solange die Ansicht offen ist.
func (r *processReader) userName(uid uint32) string {
	name, ok := r.users[uid]
	if !ok {
		name = strconv.FormatUint(uint64(uid), 10)
		if u, err := user.LookupId(name); err == nil && u.Username != "" {
			name = cleanName(u.Username)
		}
		r.users[uid] = name
	}
	return name
}

// readProc liest eine kleine Datei mit drei Systemaufrufen. os.ReadFile braucht mehr als
// doppelt so viele, das zählt bei tausend Prozessen.
func readProc(path string, buf []byte) (string, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	n, err := syscall.Read(fd, buf)
	if err != nil {
		return "", err
	}
	return string(buf[:n]), nil
}

func (r *processReader) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	b := r.current()
	if b == nil {
		http.Error(w, "processes are not readable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Vary", "Accept-Encoding")
	if !strings.Contains(req.Header.Get("Accept-Encoding"), "gzip") {
		w.Write(b)
		return
	}
	// Aus rund 100 KB alle zwei Sekunden werden so etwa 15, das hilft unterwegs im VPN.
	w.Header().Set("Content-Encoding", "gzip")
	z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	z.Write(b)
	z.Close()
}
