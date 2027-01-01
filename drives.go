package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"lildashboard/internal/smart"
)

type drive struct {
	Name     string `json:"name"` // Kernelname, z.B. nvme0n1
	Kind     string `json:"kind"`
	Model    string `json:"model"`
	Firmware string `json:"firmware"`
	Check    string `json:"check,omitempty"`
	key      string
	Size     uint64     `json:"size"`
	Health   string     `json:"health"`
	Alert    string     `json:"alert,omitempty"`
	SmartAt  int64      `json:"smartAt,omitempty"` // älteres ATA-Gesamturteil
	Types    *fileTypes `json:"types,omitempty"`
	smart.Reading
}

// Ein gemeinsamer Cache für alle Besucher. Nur ein Abruf stößt eine Messung
// an, auch bei langsamen Dateizugriffen bleiben HTTP und Status-Poll frei.
type driveReader struct {
	read    func() ([]drive, []raidArray)
	results func() (map[string]string, bool)
	types   *typeCounter // nil = abgeschaltet
	mu      sync.Mutex
	list    []drive
	arrays  []raidArray
	updated time.Time
	pending bool
}

func (d *driveReader) cached() ([]drive, []raidArray, bool) {
	d.mu.Lock()
	if !d.pending && time.Since(d.updated) >= time.Minute {
		d.pending = true
		go func() {
			list, arrays := d.read()
			d.mu.Lock()
			d.list, d.arrays, d.updated, d.pending = list, arrays, time.Now(), false
			d.mu.Unlock()
		}()
	}
	list, arrays, pending := d.list, d.arrays, d.pending
	d.mu.Unlock()
	return list, arrays, pending
}

// Die Kurzform löst weder eine Dateizählung noch einen Firmware-Check aus.
// Der erste Abruf wartet auch bei einem langsamen Laufwerk nicht.
func (d *driveReader) alerts(w http.ResponseWriter, _ *http.Request) {
	list, arrays, pending := d.cached()
	type alert struct {
		Name  string `json:"name"`
		Alert string `json:"alert"`
		Temp  *int   `json:"temp,omitempty"`
	}
	var alerts []alert
	if list != nil {
		alerts = []alert{}
		for _, a := range arrays {
			if a.Alert != "" {
				alerts = append(alerts, alert{a.Name, a.Alert, nil})
			}
		}
		for _, disk := range list {
			if disk.Alert != "" {
				alerts = append(alerts, alert{disk.Name, disk.Alert, disk.Temp})
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if pending && list == nil {
		w.WriteHeader(http.StatusAccepted)
	}
	json.NewEncoder(w).Encode(struct {
		Pending bool    `json:"pending"`
		Alerts  []alert `json:"alerts"`
	}{pending, alerts})
}

func (d *driveReader) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	cached, arrays, pending := d.cached()
	list, counting := slices.Clone(cached), false
	if d.results != nil {
		if results, checked := d.results(); checked {
			for i := range list {
				status := results[list[i].key]
				if list[i].key == "" || (status != "update" && status != "none") {
					status = "unknown"
				}
				list[i].Check = status
			}
		}
	}
	if d.types != nil {
		counting = d.types.fill(list)
	}
	w.Header().Set("Content-Type", "application/json")
	if pending && list == nil {
		w.WriteHeader(http.StatusAccepted)
	}
	json.NewEncoder(w).Encode(struct {
		Now     int64       `json:"now"`
		Pending bool        `json:"pending"`
		Drives  []drive     `json:"drives"`
		Arrays  []raidArray `json:"arrays"`
	}{time.Now().UnixMilli(), pending || counting, list, arrays})
}

var diskName = regexp.MustCompile(`^(nvme[0-9]+n[0-9]+|[shv]d[a-z]+|xvd[a-z]+|mmcblk[0-9]+)$`)

func readDrives(root string) []drive {
	list := []drive{}
	boot := readString(root + "/proc/sys/kernel/random/boot_id")
	disks, _ := os.ReadDir(root + "/sys/block")
	disks = slices.DeleteFunc(disks, func(disk os.DirEntry) bool { return !diskName.MatchString(disk.Name()) })
	// SATA vorab zuordnen: Passt ein Protokoll zu zwei Laufwerken, gehört es keinem sicher.
	const logs = "/var/lib/smartmontools/attrlog."
	found, owners := map[string]attrLog{}, map[string]int{}
	for _, disk := range disks {
		if name := disk.Name(); !strings.HasPrefix(name, "nvme") {
			found[name] = findATALog(root, root+"/sys/block/"+name, root+logs)
			owners[found[name].path]++
		}
	}
	for _, disk := range disks {
		name := disk.Name()
		dir := root + "/sys/block/" + name
		if _, err := os.Stat(dir + "/device"); err != nil {
			continue
		}
		if typ := readString(dir + "/device/type"); typ != "" && typ != "0" && typ != "MMC" {
			continue // z.B. optisches Laufwerk oder SD-Karte
		}
		sectors, err := strconv.ParseUint(readString(dir+"/size"), 10, 64)
		if err == nil && sectors == 0 {
			continue // leerer Kartenleser
		}
		seq := readString(dir + "/diskseq")
		var d drive
		d.Name = name
		if err == nil && sectors <= math.MaxUint64/512 {
			d.Size = sectors * 512 // sysfs zählt immer Sektoren zu 512 Bytes
		}
		switch readString(dir + "/queue/rotational") {
		case "0":
			d.Kind = "SSD"
		case "1":
			d.Kind = "HDD"
		}
		nvme := strings.HasPrefix(name, "nvme")
		serials := d.identity(root, dir, nvme)
		d.key = firmwareKey(d, boot, seq) // vor dem vollen Modellnamen, den der Firmware-Check nicht kennt
		if nvme {
			d.Reading = nvmeLog(root+logs, d.Model, serials[0], dir)
		} else if log := found[name]; owners[log.path] == 1 {
			d.Reading = readAttrLog(log.path, false)
			d.Model = cmp.Or(log.model, d.Model)
		}
		number, _ := strconv.ParseUint(seq, 10, 64)
		d.addSample(smart.Load(root+"/run/lildashboard-smart/"+name+".json", number), nvme)
		// Nur NVMe: hwmon kann bei einer HDD den Motor starten. Niemals
		// ein Gerät öffnen oder aus dem Alter des Logs Standby ableiten.
		if nvme && d.At == 0 && d.Kind == "SSD" {
			sensors, _ := filepath.Glob(dir + "/device/hwmon*/temp1_input")
			for _, path := range sensors {
				v, err := strconv.Atoi(readString(path))
				if err == nil && v >= -50000 && v <= 150000 {
					temp := v / 1000
					d.Temp, d.At = &temp, time.Now().UnixMilli()
					break
				}
			}
		}
		if seq != readString(dir+"/diskseq") {
			continue
		}
		for _, serial := range serials {
			if serial != "" && strings.Contains(smartID(d.Model), smartID(serial)) {
				d.Model = ""
			}
			if serial != "" && strings.Contains(smartID(d.Firmware), smartID(serial)) {
				d.Firmware = ""
			}
		}
		d.Health, d.Alert = d.Reading.Health(), d.Reading.Alert()
		list = append(list, d)
	}
	return list
}

// Die Seriennummern werden nur zum Zuordnen des Protokolls gebraucht, die erste nicht
// leere gilt. Sie gehören nie zum Antworttyp drive.
func (d *drive) identity(root, dir string, nvme bool) []string {
	d.Model = readString(dir + "/device/model")
	serial := readString(dir + "/device/serial")
	if nvme {
		d.Firmware = readString(dir + "/device/firmware_rev")
		return []string{serial}
	}
	// SCSI kürzt Modell und Revision bei SATA. udev hält meist die
	// vollständigen ATA-Angaben vom Booten im Speicher.
	d.Firmware = readString(dir + "/device/rev")
	dev := readString(dir + "/dev")
	if dev == "" {
		return []string{serial}
	}
	var short, scsi string
	for _, line := range strings.Split(readString(root+"/run/udev/data/b"+dev), "\n") {
		key, v, _ := strings.Cut(line, "=")
		if v == "" {
			continue
		}
		switch key {
		case "E:ID_MODEL":
			d.Model = strings.ReplaceAll(v, "_", " ")
		case "E:ID_REVISION":
			d.Firmware = v
		case "E:ID_SERIAL_SHORT":
			short = v // hinter einem SAS-HBA oft nur die WWN
		case "E:ID_SCSI_SERIAL":
			scsi = strings.TrimSpace(v) // die Nummer, die auch smartd liest
		}
	}
	return []string{scsi, short, serial}
}

// smartd schreibt oft nach dem Timer. Ein jüngeres ATA-Protokoll darf das
// Gesamturteil nicht löschen oder dessen Alter verkürzen. Bei Standby zählt
// das Alter der echten Messung, nicht das der letzten Abfrage.
func (d *drive) addSample(s smart.Reading, nvme bool) {
	if s.At > 0 && s.At >= d.At {
		d.Reading = s
		return
	}
	if nvme {
		return
	}
	if s.Passed != nil {
		d.Passed, d.SmartAt = s.Passed, s.At
		d.Reallocated = cmp.Or(d.Reallocated, s.Reallocated)
		d.Pending = cmp.Or(d.Pending, s.Pending)
		d.Uncorrectable = cmp.Or(d.Uncorrectable, s.Uncorrectable)
	}
	if s.Standby && s.StandbyAt >= d.At {
		d.Standby, d.StandbyAt = true, s.StandbyAt
	}
}

// smartd nennt seine Protokolle <Modell>-<Seriennummer> und ersetzt darin jedes nicht
// alphanumerische Byte durch einen Unterstrich. Die Seriennummer muss immer genau passen,
// sonst erschienen Werte ausgebauter Platten. Pfad und Dateifehler bleiben lokal, sie
// enthalten die Seriennummer.
func smartID(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '_'
		}
	}
	return string(b)
}

func nvmeLog(logs, model, serial, dir string) smart.Reading {
	if model == "" || serial == "" {
		return smart.Reading{}
	}
	base := logs + smartID(model) + "-" + smartID(serial)
	r := readAttrLog(base+".nvme.csv", true)
	if ns, err := strconv.ParseUint(readString(dir+"/nsid"), 10, 32); err == nil {
		if specific := readAttrLog(base+"-n"+strconv.FormatUint(ns, 10)+".nvme.csv", true); specific.At > r.At {
			r = specific
		}
	}
	return r
}

type attrLog struct {
	path  string
	model string // voller Name, leer = nicht sicher bekannt
}

var underscores = regexp.MustCompile(`_+`)

// findATALog sucht das Protokoll eines SATA-Laufwerks. Oft ist nur das SCSI-Feld mit den
// ersten 16 Zeichen des Modells bekannt, aufgefüllt mit Leerzeichen. Dann zählt auch ein
// Protokoll, dessen Modell genau so beginnt. Passen mehrere, gilt keines.
func findATALog(root, dir, logs string) (log attrLog) {
	var d drive
	serial := cmp.Or(d.identity(root, dir, false)...)
	if serial == "" || d.Model == "" {
		return log
	}
	raw, _ := os.ReadFile(dir + "/device/model")
	field := strings.TrimSuffix(string(raw), "\n")
	cut := len(field) == 16 && len(d.Model) <= 16
	squeeze := func(s string) string { return underscores.ReplaceAllString(s, "_") } // udev fasst Leerzeichen zusammen
	end := "-" + smartID(serial) + ".ata.csv"
	paths, _ := filepath.Glob(logs + "*" + end)
	for _, path := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(path, logs), end)
		rest, begins := strings.CutPrefix(name, smartID(field))
		begins = begins && cut && !strings.Contains(rest, "-")
		if !begins && squeeze(name) != squeeze(smartID(d.Model)) {
			continue
		}
		if log.path != "" {
			return attrLog{}
		}
		log.path = path
		// Ein Unterstrich im ergänzten Teil stand für ein unbekanntes Zeichen.
		if begins && !strings.Contains(rest, "_") {
			log.model = strings.Join(strings.Fields(field+rest), " ")
		}
	}
	return log
}

// Nur das Ende lesen. Die letzte Zeile kann noch geschrieben werden.
func readAttrLog(path string, nvme bool) smart.Reading {
	f, err := os.Open(path)
	if err != nil {
		return smart.Reading{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return smart.Reading{}
	}
	b := make([]byte, min(st.Size(), 16384))
	if _, err := f.ReadAt(b, st.Size()-int64(len(b))); err != nil {
		return smart.Reading{}
	}
	lines := bytes.Split(b, []byte{'\n'})
	for i := len(lines) - 2; i >= 0; i-- {
		if r, ok := parseAttrLine(strings.TrimSpace(string(lines[i])), nvme); ok {
			return r
		}
	}
	return smart.Reading{}
}

func parseAttrLine(line string, nvme bool) (smart.Reading, bool) {
	var r smart.Reading
	ts, fields, ok := strings.Cut(line, ";")
	at, err := time.ParseInLocation(time.DateTime, ts, time.Local)
	if !ok || err != nil || at.UnixMilli() <= 0 || at.After(time.Now()) || !strings.HasSuffix(fields, ";") {
		return r, false
	}
	parts := strings.Split(strings.TrimSuffix(fields, ";"), ";")
	stride := 3 // ATA: Nummer, normierter Wert, Rohwert
	if nvme {
		stride = 2
	}
	if len(parts)%stride != 0 {
		return r, false
	}
	for len(parts) > 0 {
		key := strings.TrimSpace(parts[0])
		raw := strings.TrimSpace(parts[stride-1])
		parts = parts[stride:]
		if nvme && key == "temperature" {
			if n, err := strconv.Atoi(raw); err == nil && n >= -50 && n <= 150 {
				r.Temp = &n
			}
			continue
		}
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			continue
		}
		if nvme {
			nvmeAttribute(&r, key, n)
		} else if id, err := strconv.Atoi(key); err == nil {
			r.ATA(id, n)
		}
	}
	if r == (smart.Reading{}) {
		return r, false
	}
	r.At = at.UnixMilli()
	return r, true
}

func nvmeAttribute(r *smart.Reading, key string, n uint64) {
	switch key {
	case "critical-warning":
		if n <= 255 {
			r.Critical = &n
		}
	case "percentage-used":
		if n <= 255 {
			r.Wear = &n
		}
	case "available-spare":
		if n <= 100 {
			r.Spare = &n
		}
	case "data-units-written":
		r.Written = smart.WrittenBytes(&n)
	case "power-on-hours":
		r.Hours = &n
	case "power-cycles":
		r.Cycles = &n
	case "unsafe-shutdowns":
		r.Unsafe = &n
	case "media-errors":
		r.Media = &n
	case "num-err-log-entries":
		r.LogEntries = &n
	}
}
