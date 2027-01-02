package main

import (
	"os"
	"strings"
	"testing"

	"lildashboard/internal/smart"
)

func TestSample(t *testing.T) {
	raw := []byte(`{"serial_number":"PRIVATE","smartctl":{"messages":["PRIVATE"]},
		"temperature":{"current":40},"power_on_time":{"hours":1516},"power_cycle_count":96,
		"smart_status":{"passed":true},"nvme_smart_health_information_log":{
		"critical_warning":0,"percentage_used":23,"available_spare":100,"data_units_written":63816815,
		"media_errors":0,"unsafe_shutdowns":6,"num_err_log_entries":128}}`)
	r, ok := parseReport(raw, 0)
	if !ok || r.Health() != "passed" || *r.Temp != 40 || *r.Hours != 1516 || *r.Written != 32674209280000 || *r.LogEntries != 128 {
		t.Fatal("wrong counters")
	}
	dir := t.TempDir()
	if !saveReport(dir, "nvme0n1", 14, raw, 0, 1) {
		t.Fatal("not saved")
	}
	b, err := os.ReadFile(dir + "/nvme0n1.json")
	if err != nil || strings.Contains(string(b), "PRIVATE") || !strings.Contains(string(b), `"diskSeq":14`) {
		t.Fatal("unexpected sample")
	}
}

func TestPowerAndHealth(t *testing.T) {
	if r, ok := parseReport(nil, 3); !ok || r.Health() != "standby" || r.Passed != nil {
		t.Fatal("standby")
	}
	if r, ok := parseReport([]byte(`{"smart_status":{"passed":false}}`), 8); !ok || r.Health() != "failed" {
		t.Fatal("SMART failure")
	}
	for _, code := range []int{-1, 0, 1, 2, 4, 5} {
		if _, ok := parseReport([]byte("invalid"), code); ok {
			t.Fatalf("accepted exit %d", code)
		}
	}
}

func TestFixedTransport(t *testing.T) {
	const hba = "/sys/devices/pci0000:00/0000:05:00.0/host6/port-6:0/end_device-6:0/target6:0:0/6:0:0:0/block/sdf"
	const ata = "/sys/devices/pci0000:00/ata3/host2/target2:0:0/2:0:0:0/block/sda"
	for _, device := range []struct{ name, path string }{{"sdf", hba}, {"sda", ata}} {
		args := arguments(device.name, device.path, "ATA")
		if strings.Join(args, " ") != "-j -q noserial -H -A -d sat -n standby,3,5 /dev/"+device.name {
			t.Errorf("unsafe command: %v", args)
		}
	}
	for _, tc := range []struct{ name, path, vendor string }{
		{"sdf", hba, "SAS"}, {"sdf", hba, ""}, {"sda1", ata, "ATA"}, {"../sda", ata, "ATA"},
		{"sda", "/sys/usb2" + ata, "ATA"}, {"sda", "/sys/session2" + hba, "ATA"},
		{"sda", "/sys/host1/target1:0:0/block/sda", "ATA"}, {"md0", ata, "ATA"},
	} {
		if got := arguments(tc.name, tc.path, tc.vendor); got != nil {
			t.Errorf("unexpected probe: %v", got)
		}
	}
	if got := arguments("nvme0n1", "/sys/devices/pci0000:00/nvme/nvme0/nvme0n1", ""); strings.Join(got, " ") != "-j -q noserial -H -A -d nvme /dev/nvme0n1" {
		t.Errorf("NVMe: %v", got)
	}
	if collect("no-such-disk") {
		t.Error("collected values of a disk that does not exist")
	}
}

func TestSATReports(t *testing.T) {
	for _, tc := range []struct {
		file                                               string
		exit                                               int
		health                                             string
		temp                                               int
		hours, cycles, reallocated, pending, uncorrectable uint64
	}{
		{"sata", 0, "passed", 44, 8189, 49, 0, 0, 0},
		{"sata", 4, "passed", 44, 8189, 49, 0, 0, 0},
		{"sas-hba", 28, "failed", 60, 31745, 17, 451, 3, 2},
	} {
		raw, err := os.ReadFile("testdata/" + tc.file + ".json")
		if err != nil {
			t.Fatal(err)
		}
		r, ok := parseReport(raw, tc.exit)
		if !ok || r.Health() != tc.health || *r.Temp != tc.temp || *r.Hours != tc.hours || *r.Cycles != tc.cycles ||
			*r.Reallocated != tc.reallocated || *r.Pending != tc.pending || *r.Uncorrectable != tc.uncorrectable {
			t.Fatalf("%s: wrong reading %+v", tc.file, r)
		}
	}
	if _, ok := parseReport([]byte(`{"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":0}}]}}`), 4); ok {
		t.Error("invented verdict after an unsuccessful read")
	}
}

func TestSleepingDisk(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/sdf.json"
	raw, err := os.ReadFile("testdata/sas-hba.json")
	if err != nil {
		t.Fatal(err)
	}
	if !saveReport(dir, "sdf", 8, raw, 28, 1000) || !saveReport(dir, "sdf", 8, nil, 3, 2000) ||
		!saveReport(dir, "sdf", 8, nil, 3, 3000) || saveReport(dir, "sdf", 8, raw, 5, 4000) {
		t.Fatal("standby / unknown power mode")
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "PRIVATE") || strings.Contains(string(b), "87654321") || strings.Contains(string(b), "serial") {
		t.Fatal("unsafe publication")
	}
	if r := smart.Load(path, 8); !r.Standby || r.StandbyAt != 3000 || r.At != 1000 || *r.Pending != 3 || r.Health() != "failed" {
		t.Fatal("lost last measurement or failure on standby")
	}
	if !saveReport(dir, "sdf", 9, nil, 3, 5000) {
		t.Fatal("first observation in standby")
	}
	if r := smart.Load(path, 9); !r.Standby || r.At != 0 || r.Passed != nil || r.Pending != nil {
		t.Fatal("stale data after replacement")
	}
}
