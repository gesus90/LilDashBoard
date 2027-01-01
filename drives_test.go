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
	d := driveReader{read: func() []drive {
		n := calls.Add(1)
		<-release
		return []drive{{Name: fmt.Sprint(n)}}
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
