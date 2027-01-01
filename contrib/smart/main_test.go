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
	if !publish(dir, "nvme0n1", smart.Sample{DiskSeq: 14, Reading: r}) {
		t.Fatal("publish")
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
