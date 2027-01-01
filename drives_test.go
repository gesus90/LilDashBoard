package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sampleTime = "2020-10-29 11:23:56;"
const nvmeLine = sampleTime + "\tcritical-warning;0;\ttemperature;43;\tavailable-spare;100;\tpercentage-used;3;" +
	"\tdata-units-written;13864540;\tpower-cycles;686;\tpower-on-hours;4582;\tunsafe-shutdowns;196;\tmedia-errors;0;\tnum-err-log-entries;128;"

func TestNVMeLog(t *testing.T) {
	r, ok := parseAttrLine(nvmeLine, true)
	at := time.Date(2020, 10, 29, 11, 23, 56, 0, time.Local)
	if !ok || r.At != at.UnixMilli() || r.Health() != "passed" ||
		*r.Critical != 0 || *r.Temp != 43 || *r.Spare != 100 || *r.Wear != 3 ||
		*r.Written != 7098644480000 || *r.Cycles != 686 || *r.Hours != 4582 ||
		*r.Unsafe != 196 || *r.Media != 0 || *r.LogEntries != 128 {
		t.Fatal("NVMe reading or local timestamp")
	}
	for _, tc := range []struct{ fields, health string }{
		{"critical-warning;2;", "warning"},
		{"media-errors;1;critical-warning;0;", "warning"},
		{"percentage-used;112;critical-warning;0;", "worn"},
		{"num-err-log-entries;1000;", ""},
		{"critical-warning;0;num-err-log-entries;1000;", "passed"},
		{"temperature;0;", ""},
	} {
		r, ok := parseAttrLine(sampleTime+tc.fields, true)
		if !ok || r.Health() != tc.health {
			t.Errorf("%s: got %q", tc.fields, r.Health())
		}
	}
}

func TestATALog(t *testing.T) {
	line := sampleTime + "\t9;97;12563;\t12;100;414;\t190;79;21;\t194;66;7714;\t233;90;15;\t241;99;9000123;"
	r, ok := parseAttrLine(line, false)
	if !ok || *r.Temp != 34 || *r.Hours != 12563 || *r.Cycles != 414 || r.Health() != "" ||
		r.Wear != nil || r.Written != nil || r.Media != nil {
		t.Fatal("ATA attributes, raw temperature or inferred values")
	}
}

func TestBrokenLog(t *testing.T) {
	for _, line := range []string{"", "10;critical-warning;1;", sampleTime + "power-on-hours;42", sampleTime + "temperature;-273;",
		"2500-01-01 12:00:00;temperature;30;", sampleTime + "temperature;bad;",
		sampleTime + "data-units-written;18446744073709551615;", sampleTime + "critical-warning;-1;",
		sampleTime + "percentage-used;256;", sampleTime + "power-on-hours;0.12;", sampleTime + "unknown;0;"} {
		if _, ok := parseAttrLine(line, true); ok {
			t.Errorf("accepted %q", line)
		}
	}
	r, ok := parseAttrLine(sampleTime+"unknown;5;media-errors;0;critical-warning;bad;", true)
	if !ok || *r.Media != 0 || r.Critical != nil || r.Health() != "" {
		t.Fatal("missing values should stay unknown")
	}
}

func driveFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for path, body := range files {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDriveSources(t *testing.T) {
	root := t.TempDir()
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)
	const nv = "/sys/block/nvme0n1/"
	const sd = "/sys/block/sda/"
	const base = "/var/lib/smartmontools/attrlog."
	driveFixture(t, root, map[string]string{
		nv + "device/model": "Example SSD 1.0   \n", nv + "device/serial": "PRIVATE-A\n", nv + "device/firmware_rev": "ABC1\n",
		nv + "size": "1000215216", nv + "queue/rotational": "0", nv + "nsid": "1", nv + "diskseq": "14",
		base + "Example_SSD_1_0-PRIVATE_A.nvme.csv": strings.Repeat("x", 32000) + "\n" + nvmeLine + "\ninvalid\n" + sampleTime + "critical-warning;5;",
		base + "Example_SSD_1_0-OLD.nvme.csv":       sampleTime + "critical-warning;3;\n",
		sd + "device/type":                          "0", sd + "device/model": "ExampleDisk", sd + "device/rev": "FW1", sd + "size": "8000000", sd + "dev": "8:0",
		sd + "queue/rotational": "1", sd + "device/hwmon0/temp1_input": "47000",
		"/run/udev/data/b8:0":                    "E:ID_MODEL=ExampleDisk_XL\nE:ID_SERIAL_SHORT=PRIVATE2\nE:ID_REVISION=FW123456\n",
		base + "ExampleDisk_XL-PRIVATE2.ata.csv": sampleTime + "9;100;88;\n",
		"/sys/block/loop0/device/model":          "Loop", "/sys/block/sdb/device/type": "5", "/sys/block/sdc/size": "0", "/sys/block/sdc/device/type": "0",
		"/sys/block/nvme0n1p1/device/model": "Partition",
		"/sys/block/sdd/device/model":       "Disk PRIVATE3", "/sys/block/sdd/device/serial": "PRIVATE3",
		"/sys/block/sdd/device/rev": "PRIVATE3",
	})
	list := readDrives(root)
	if len(list) != 3 {
		t.Fatalf("got %d drives", len(list))
	}
	n, s := list[0], list[1]
	if n.Model != "Example SSD 1.0" || n.Firmware != "ABC1" || n.Size != 512110190592 || n.Health != "passed" || n.Kind != "SSD" || *n.LogEntries != 128 {
		t.Fatal("wrong NVMe or incomplete tail")
	}
	if s.Model != "ExampleDisk XL" || s.Firmware != "FW123456" || s.Kind != "HDD" || *s.Hours != 88 || s.Temp != nil || s.Health != "" {
		t.Fatal("SATA or hwmon")
	}
	b, err := json.Marshal(list)
	if err != nil || bytes.Contains(b, []byte("PRIVATE")) || bytes.Contains(b, []byte("serial")) || logs.Len() != 0 {
		t.Fatal("unexpected output or log")
	}

	driveFixture(t, root, map[string]string{
		base + "Example_SSD_1_0-PRIVATE_A-n1.nvme.csv": "2020-10-30 12:00:00;critical-warning;1;\n",
		"/run/lildashboard-smart/nvme0n1.json":         `{"diskSeq":13,"at":1607600000000,"standby":true}`,
	})
	if readDrives(root)[0].Health != "warning" {
		t.Fatal("namespace log or stale disk sequence")
	}
	driveFixture(t, root, map[string]string{"/run/lildashboard-smart/nvme0n1.json": `{"diskSeq":14,"at":1607600000000,"hours":42,"passed":true,"other":"PRIVATE"}`})
	if n := readDrives(root)[0]; n.Health != "passed" || *n.Hours != 42 || n.LogEntries != nil {
		t.Fatal("use newest sample as a whole")
	}
}

// sysfs und udev kennen bei SATA oft nur 16 Zeichen des Modells, hinter einem SAS-HBA
// auch nicht die Seriennummer unter ihrem üblichen Namen.
func TestTruncatedATAModel(t *testing.T) {
	const log = "/var/lib/smartmontools/attrlog."
	hours := func(n int) string { return fmt.Sprintf("%s9;100;%d;\n", sampleTime, n) }
	hba := func(model, serial string) string {
		return "E:ID_BUS=scsi\nE:ID_MODEL=" + model + "\nE:ID_SERIAL_SHORT=5000c500test0001\nE:ID_SCSI_SERIAL=" + serial + "\n"
	}
	sata := func(model, serial string) string {
		return "E:ID_BUS=ata\nE:ID_MODEL=" + model + "\nE:ID_SERIAL_SHORT=" + serial + "\n"
	}
	for name, tc := range map[string]struct {
		model, udev string // Feld aus sysfs und Angaben von udev
		logs        []string
		want        string // angezeigtes Modell
		found       bool
	}{
		"HBA":                 {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-TESTAA01"}, "ST5000LM000-2AN170", true},
		"direkt":              {"WDC WDS120G2G0B-", sata("WDC_WDS120G2G0B-", "TEST-02"), []string{"WDC_WDS120G2G0B_00EPW0-TEST_02"}, "WDC WDS120G2G0B-00EPW0", true},
		"Leerzeichen":         {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "    TESTAA01"), []string{"ST5000LM000_2AN170-TESTAA01"}, "ST5000LM000-2AN170", true},
		"volles Modell":       {"ST5000LM000-2AN1", sata("ST5000LM000-2AN170", "TESTAA01"), []string{"ST5000LM000_2AN170-TESTAA01"}, "ST5000LM000-2AN170", true},
		"kurzes Modell":       {"CT500TEST1SSD1  ", sata("CT500TEST1SSD1", "TESTAA01"), []string{"CT500TEST1SSD1-TESTAA01"}, "CT500TEST1SSD1", true},
		"genau 16 Zeichen":    {"TEST SSD 1234567", sata("TEST_SSD_1234567", "TESTAA01"), []string{"TEST_SSD_1234567-TESTAA01"}, "TEST SSD 1234567", true},
		"am Wortende":         {"Testung SSD 870 ", hba("Testung_SSD_870", "TESTAA01"), []string{"Testung_SSD_870_EVO_1TB-TESTAA01"}, "Testung SSD 870", true}, // _ kann auch ein - sein
		"zwei Leerzeichen":    {"WDC  WDS500TEST-", sata("WDC_WDS500TEST-00SM50", "TESTAA01"), []string{"WDC__WDS500TEST_00SM50-TESTAA01"}, "WDC WDS500TEST-00SM50", true},
		"WWN passt nicht":     {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-5000c500test0001"}, "ST5000LM000-2AN1", false},
		"ausgebaut":           {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-TESTAA02", "ST5000LM000_2AN1-TESTBB01"}, "ST5000LM000-2AN1", false},
		"Seriennummer länger": {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-XTESTAA01", "ST5000LM000_2AN170-TESTAA01X"}, "ST5000LM000-2AN1", false},
		"ohne Seriennummer":   {"ST5000LM000-2AN1", "E:ID_MODEL=ST5000LM000-2AN1\n", []string{"ST5000LM000_2AN170-TESTAA01", "ST5000LM000_2AN1-"}, "ST5000LM000-2AN1", false},
		"anderes Modell":      {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM001_2AN170-TESTAA01", "ST5000LM000-TESTAA01"}, "ST5000LM000-2AN1", false},
		"anderer Rest":        {"ST5000LM000-2AN1", sata("ST5000LM000-2AN170", "TESTAA01"), []string{"ST5000LM000_2AN999-TESTAA01"}, "ST5000LM000-2AN170", false},
		"kürzer als 16":       {"TESTDISK 100    ", sata("TESTDISK_100", "TESTAA01"), []string{"TESTDISK_1000-TESTAA01", "TESTDISK_100_PRO-TESTAA01"}, "TESTDISK 100", false},
		"mehrdeutig":          {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-TESTAA01", "ST5000LM000_2AN172-TESTAA01"}, "ST5000LM000-2AN1", false},
		"mehrdeutig, exakt":   {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN1-TESTAA01", "ST5000LM000_2AN170-TESTAA01"}, "ST5000LM000-2AN1", false},
		"fremder Dateiname":   {"ST5000LM000-2AN1", hba("ST5000LM000-2AN1", "TESTAA01"), []string{"ST5000LM000_2AN170-TESTBB01-TESTAA01"}, "ST5000LM000-2AN1", false},
	} {
		root := t.TempDir()
		files := map[string]string{
			"/sys/block/sda/device/model": tc.model + "\n", "/sys/block/sda/device/rev": "0001", "/sys/block/sda/device/type": "0",
			"/sys/block/sda/dev": "8:0", "/sys/block/sda/diskseq": "3", "/sys/block/sda/queue/rotational": "0",
			"/run/udev/data/b8:0": tc.udev, "/proc/sys/kernel/random/boot_id": "boot",
		}
		for i, file := range tc.logs {
			files[log+file+".ata.csv"] = hours(1000 + i)
		}
		driveFixture(t, root, files)
		d := readDrives(root)[0]
		if d.Model != tc.want || (d.Hours != nil) != tc.found || tc.found && *d.Hours != 1000 {
			t.Errorf("%s: %q, Werte %v", name, d.Model, d.Hours != nil)
		}
		// Der Firmware-Check kennt nur das gekürzte Modell und muss das Laufwerk trotzdem wiederfinden.
		if disks, _ := firmwareDisks(root); len(disks) != 1 || disks[0].key != d.key {
			t.Errorf("%s: Schlüssel für den Firmware-Check weicht ab", name)
		}
		if b, _ := json.Marshal(d); bytes.Contains(b, []byte("TESTAA")) || bytes.Contains(b, []byte("TEST-02")) || bytes.Contains(b, []byte("5000c500")) {
			t.Errorf("%s: Seriennummer oder WWN in der Antwort: %s", name, b)
		}
	}
}

// Ein Protokoll, das zu zwei Laufwerken passt, gehört keinem sicher. Gleiche Modelle mit
// eigenen Seriennummern behalten ihre Werte.
func TestATALogOwners(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"/var/lib/smartmontools/attrlog.ST5000LM000_2AN170-TESTAA01.ata.csv": sampleTime + "9;100;11;\n",
		"/var/lib/smartmontools/attrlog.ST5000LM000_2AN170-TESTAA02.ata.csv": sampleTime + "9;100;22;\n",
		"/var/lib/smartmontools/attrlog.ST5000LM000_2AN170-TESTAA03.ata.csv": sampleTime + "9;100;33;\n"}
	for i, serial := range []string{"TESTAA01", "TESTAA02", "TESTAA03", "TESTAA03"} {
		name := "sd" + string(rune('a'+i))
		files["/sys/block/"+name+"/device/model"] = "ST5000LM000-2AN1\n"
		files["/sys/block/"+name+"/dev"] = fmt.Sprintf("8:%d", 16*i)
		files[fmt.Sprintf("/run/udev/data/b8:%d", 16*i)] = "E:ID_MODEL=ST5000LM000-2AN1\nE:ID_SCSI_SERIAL=" + serial + "\n"
	}
	driveFixture(t, root, files)
	got := ""
	for _, d := range readDrives(root) {
		hours := uint64(0)
		if d.Hours != nil {
			hours = *d.Hours
		}
		got += fmt.Sprint(d.Name, hours, " ")
	}
	if got != "sda11 sdb22 sdc0 sdd0 " {
		t.Error(got)
	}
}

func TestDrivesWithoutLog(t *testing.T) {
	root := t.TempDir()
	driveFixture(t, root, map[string]string{
		"/sys/block/nvme0n1/device/model": "NVMe SSD", "/sys/block/nvme0n1/queue/rotational": "0",
		"/sys/block/nvme0n1/device/hwmon1/temp1_input":           "38500",
		"/var/lib/smartmontools/attrlog.NVMe_SSD-OTHER.nvme.csv": nvmeLine + "\n",
	})
	d := readDrives(root)[0]
	if d.Health != "" || d.Hours != nil || *d.Temp != 38 || d.At == 0 {
		t.Fatal("no match without a serial")
	}
}

func TestDriveCache(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{}, 2)
	defer close(release)
	d := driveReader{read: func() ([]drive, []raidArray) {
		n := calls.Add(1)
		<-release
		return []drive{{Name: fmt.Sprint(n)}}, nil
	}}
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		d.ServeHTTP(w, httptest.NewRequest("GET", "/api/drives", nil))
		return w
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := get()
			if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"pending":true`) {
				t.Error("expected pending")
			}
		}()
	}
	wg.Wait()
	wait := func(name string) {
		t.Helper()
		release <- struct{}{}
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			w := get()
			if w.Code == 200 && strings.Contains(w.Body.String(), `"pending":false`) && strings.Contains(w.Body.String(), `"name":"`+name+`"`) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("cache refresh timed out")
	}
	wait("1")
	for range 8 {
		get()
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate reads")
	}
	d.mu.Lock()
	d.updated = time.Now().Add(-time.Hour)
	d.mu.Unlock()
	if w := get(); w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"1"`) || !strings.Contains(w.Body.String(), `"pending":true`) {
		t.Fatal("stale data missing")
	}
	wait("2")
}

func TestDriveAlerts(t *testing.T) {
	reader := &driveReader{updated: time.Now(), list: []drive{{Name: "sda", Alert: "hot", Model: "PRIVATE"}, {Name: "sdb"}},
		arrays:  []raidArray{{Name: "md0", Alert: "degraded", Level: "raid5"}, {Name: "md1"}},
		results: func() (map[string]string, bool) { t.Fatal("firmware read in summary"); return nil, false },
		types:   &typeCounter{}}
	w := httptest.NewRecorder()
	reader.alerts(w, httptest.NewRequest("GET", "/api/drives/alerts", nil))
	body := w.Body.String()
	if !json.Valid(w.Body.Bytes()) || !strings.Contains(body, "md0") || !strings.Contains(body, "sda") ||
		strings.Contains(body, "PRIVATE") || strings.Contains(body, "sdb") || strings.Contains(body, "md1") {
		t.Error(body)
	}
}

func TestATAVerdictAndWarnings(t *testing.T) {
	root := t.TempDir()
	const base = "/sys/block/sda/"
	const log = "/var/lib/smartmontools/attrlog.ExampleDisk-PRIVATE.ata.csv"
	const timer = "/run/lildashboard-smart/sda.json"
	driveFixture(t, root, map[string]string{
		base + "device/model": "ExampleDisk", base + "device/serial": "PRIVATE", base + "diskseq": "21",
		log:   sampleTime + "9;100;122;194;71;55;5;100;0;197;100;0;198;100;0;\n",
		timer: `{"diskSeq":21,"at":1600000000000,"passed":false,"hours":100,"temp":44,"serial_number":"PRIVATE","standby":true,"standbyAt":1610000000000}`,
	})
	d := readDrives(root)[0]
	if d.Alert != "failed" || d.Health != "failed" || *d.Hours != 122 || *d.Temp != 55 || *d.Pending != 0 || !d.Standby || d.At <= d.SmartAt || d.SmartAt != 1600000000000 {
		t.Fatal(d)
	}
	if raw, _ := json.Marshal(d); strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "serial") {
		t.Fatal("identity leak")
	}
	driveFixture(t, root, map[string]string{timer: `{"diskSeq":21,"at":1600000000000,"passed":true,"pending":3,"standby":true,"standbyAt":1600000050000}`})
	if d = readDrives(root)[0]; d.Health != "passed" || d.Alert != "hot" || d.Standby || *d.Pending != 0 {
		t.Fatal(d)
	}
	for _, id := range []string{"5", "197", "198"} {
		driveFixture(t, root, map[string]string{log: sampleTime + "194;100;54;" + id + ";100;1;\n"})
		if d = readDrives(root)[0]; d.Alert != "sectors" || d.Health != "passed" {
			t.Error(id, d)
		}
	}
	driveFixture(t, root, map[string]string{base + "diskseq": "22", log: sampleTime + "194;100;54;\n"})
	if d = readDrives(root)[0]; d.Alert != "" || d.Health != "" || d.Pending != nil {
		t.Fatal("wrong warning or stale verdict", d)
	}
}

// Vor 1.6.4 enthielt eine Standby-Meldung keine Messung. Auch nach dem
// Update muss das letzte smartd-Protokoll mit seinem echten Alter bleiben.
func TestLegacyStandby(t *testing.T) {
	root := t.TempDir()
	driveFixture(t, root, map[string]string{
		"/sys/block/sda/device/model": "HDD", "/sys/block/sda/device/serial": "PRIVATE", "/sys/block/sda/diskseq": "23",
		"/var/lib/smartmontools/attrlog.HDD-PRIVATE.ata.csv": sampleTime + "9;100;234;197;100;1;\n",
		"/run/lildashboard-smart/sda.json":                   `{"diskSeq":23,"at":1610000000000,"standby":true}`,
	})
	d := readDrives(root)[0]
	if !d.Standby || d.StandbyAt != 1610000000000 || d.At == 0 || d.At >= d.StandbyAt || *d.Hours != 234 || d.Alert != "sectors" || d.Passed != nil {
		t.Fatal(d)
	}
}
