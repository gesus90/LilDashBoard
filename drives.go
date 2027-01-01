package main

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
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
	Size     uint64 `json:"size"`
	Health   string `json:"health"`
	smart.Reading
}

// Ein gemeinsamer Cache für alle Besucher. Nur ein Abruf stößt eine Messung
// an, auch bei langsamen Dateizugriffen bleiben HTTP und Status-Poll frei.
type driveReader struct {
	read    func() []drive
	results func() (map[string]string, bool)
	mu      sync.Mutex
	list    []drive
	updated time.Time
	pending bool
}

func (d *driveReader) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	if !d.pending && time.Since(d.updated) >= time.Minute {
		d.pending = true
		go func() {
			list := d.read()
			d.mu.Lock()
			d.list, d.updated, d.pending = list, time.Now(), false
			d.mu.Unlock()
		}()
	}
	list, pending := d.list, d.pending
	d.mu.Unlock()
	if d.results != nil && list != nil {
		if results, checked := d.results(); checked {
			list = append([]drive{}, list...)
			for i := range list {
				status := results[list[i].key]
				if list[i].key == "" || (status != "update" && status != "none") {
					status = "unknown"
				}
				list[i].Check = status
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if pending && list == nil {
		w.WriteHeader(http.StatusAccepted)
	}
	json.NewEncoder(w).Encode(struct {
		Now     int64   `json:"now"`
		Pending bool    `json:"pending"`
		Drives  []drive `json:"drives"`
	}{time.Now().UnixMilli(), pending, list})
}

var diskName = regexp.MustCompile(`^(nvme[0-9]+n[0-9]+|[shv]d[a-z]+|xvd[a-z]+|mmcblk[0-9]+)$`)

func readDrives(root string) []drive {
	list := []drive{}
	boot := readString(root + "/proc/sys/kernel/random/boot_id")
	disks, _ := os.ReadDir(root + "/sys/block")
	for _, disk := range disks {
		name := disk.Name()
		dir := root + "/sys/block/" + name
		if !diskName.MatchString(name) {
			continue
		}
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
		serial := d.identity(root, dir, nvme)
		d.Reading = smartLog(root+"/var/lib/smartmontools", d.Model, serial, nvme, dir)
		if s := timerReading(root+"/run/lildashboard-smart/"+name+".json", seq); s.At > d.At {
			d.Reading = s
		}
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
		if serial != "" {
			if strings.Contains(smartID(d.Model), smartID(serial)) {
				d.Model = ""
			}
			if strings.Contains(smartID(d.Firmware), smartID(serial)) {
				d.Firmware = ""
			}
		}
		d.key = firmwareKey(d, boot, seq)
		d.Health = d.Reading.Health()
		list = append(list, d)
	}
	return list
}

// Die Seriennummer wird nur zum Zuordnen des Protokolls gebraucht.
// Sie gehört nie zum Antworttyp drive.
func (d *drive) identity(root, dir string, nvme bool) string {
	d.Model = readString(dir + "/device/model")
	serial := readString(dir + "/device/serial")
	if nvme {
		d.Firmware = readString(dir + "/device/firmware_rev")
		return serial
	}
	// SCSI kürzt Modell und Revision bei SATA. udev hält die
	// vollständigen ATA-Angaben vom Booten im Speicher.
	d.Firmware = readString(dir + "/device/rev")
	dev := readString(dir + "/dev")
	if dev == "" {
		return serial
	}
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
			serial = v
		}
	}
	return serial
}

func timerReading(path, seq string) smart.Reading {
	var s smart.Sample
	if seq == "" {
		return smart.Reading{}
	}
	f, err := os.Open(path)
	if err != nil {
		return smart.Reading{}
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &s) != nil || s.DiskSeq == 0 ||
		strconv.FormatUint(s.DiskSeq, 10) != seq || s.At <= 0 || s.At > time.Now().UnixMilli() {
		return smart.Reading{}
	}
	return s.Reading
}

// smartd ersetzt jedes nicht alphanumerische Byte durch einen Unterstrich.
// Nur den exakten Namen öffnen, nie nach Modell allein suchen. Pfad und
// Dateifehler bleiben lokal, sie enthalten die Seriennummer.
func smartID(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '_'
		}
	}
	return string(b)
}

func smartLog(logDir, model, serial string, nvme bool, dir string) smart.Reading {
	if model == "" || serial == "" {
		return smart.Reading{}
	}
	base := logDir + "/attrlog." + smartID(model) + "-" + smartID(serial)
	if !nvme {
		return readAttrLog(base+".ata.csv", false)
	}
	r := readAttrLog(base+".nvme.csv", true)
	if ns, err := strconv.ParseUint(readString(dir+"/nsid"), 10, 32); err == nil {
		if specific := readAttrLog(base+"-n"+strconv.FormatUint(ns, 10)+".nvme.csv", true); specific.At > r.At {
			r = specific
		}
	}
	return r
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
		} else {
			ataAttribute(&r, key, n)
		}
	}
	if r == (smart.Reading{}) {
		return r, false
	}
	r.At = at.UnixMilli()
	return r, true
}

// Nur verbreitete ATA-Werte. Einheit von 241 und Bedeutung
// der Verschleißattribute hängen vom Hersteller ab.
func ataAttribute(r *smart.Reading, key string, n uint64) {
	switch key {
	case "9":
		hours := n & 0xffffffff
		r.Hours = &hours
	case "12":
		r.Cycles = &n
	case "190", "194":
		if c := int(n & 255); c <= 150 && (key == "194" || r.Temp == nil) {
			r.Temp = &c
		}
	}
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
