// Optionaler systemd-Timer. Separat bauen, niemals Teil des Webservers.
package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"lildashboard/internal/smart"
)

// Vor dem Bauen anpassen. Nur direkt angeschlossene Geräte, keine Erkennung.
var devices = []string{
	"nvme0n1",
	// "sda", // nur direktes SATA
}

const outputDir = "/run/lildashboard-smart"

func main() {
	failed := false
	for _, name := range devices {
		if !collect(name) {
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}

func collect(name string) bool {
	dir := "/sys/block/" + name
	sequence := func() uint64 {
		b, _ := os.ReadFile(dir + "/diskseq")
		n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		return n
	}
	seq := sequence()
	if seq == 0 {
		return false
	}

	args := []string{"-j", "-q", "noserial", "-H", "-A"}
	path, _ := filepath.EvalSymlinks(dir)
	switch {
	case strings.HasPrefix(name, "nvme") && strings.Contains(path, "/nvme/"):
		args = append(args, "-d", "nvme")
	case strings.HasPrefix(name, "sd") && strings.Contains(path, "/ata") && !strings.Contains(path, "/usb"):
		// 3 bei Standby, 5 wenn der Energiesparzustand nicht prüfbar ist.
		args = append(args, "-d", "ata", "-n", "standby,3,5")
	default:
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/smartctl", append(args, "/dev/"+name)...)
	raw, _ := cmd.Output() // Auch ein negativer SMART-Befund setzt Statusbits.
	if cmd.ProcessState == nil || seq != sequence() {
		return false
	}
	r, ok := parseReport(raw, cmd.ProcessState.ExitCode())
	if !ok {
		return false
	}
	r.At = time.Now().UnixMilli()
	return publish(outputDir, name, smart.Sample{DiskSeq: seq, Reading: r})
}

// Weder das Original-JSON noch stderr landen auf der Platte oder im Journal.
func parseReport(raw []byte, exit int) (smart.Reading, bool) {
	var r smart.Reading
	if exit == 3 {
		r.Standby = true
		return r, true
	}
	if exit&7 != 0 {
		return r, false
	}
	var report struct {
		Status struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temp struct {
			Current *int `json:"current"`
		} `json:"temperature"`
		Time struct {
			Hours *uint64 `json:"hours"`
		} `json:"power_on_time"`
		Cycles *uint64 `json:"power_cycle_count"`
		Log    struct {
			Critical *uint64 `json:"critical_warning"`
			Spare    *uint64 `json:"available_spare"`
			Wear     *uint64 `json:"percentage_used"`
			Units    *uint64 `json:"data_units_written"`
			Unsafe   *uint64 `json:"unsafe_shutdowns"`
			Media    *uint64 `json:"media_errors"`
			Entries  *uint64 `json:"num_err_log_entries"`
		} `json:"nvme_smart_health_information_log"`
	}
	if json.Unmarshal(raw, &report) != nil {
		return r, false
	}
	log := report.Log
	r = smart.Reading{
		Passed: report.Status.Passed, Temp: report.Temp.Current, Hours: report.Time.Hours, Cycles: report.Cycles,
		Critical: log.Critical, Spare: log.Spare, Wear: log.Wear, Written: smart.WrittenBytes(log.Units),
		Unsafe: log.Unsafe, Media: log.Media, LogEntries: log.Entries,
	}
	return r, r.Passed != nil || r.Critical != nil
}

func publish(dir, name string, s smart.Sample) bool {
	f, err := os.CreateTemp(dir, ".reading-")
	if err != nil {
		return false
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if f.Close() != nil || err != nil || os.Chmod(f.Name(), 0644) != nil {
		return false
	}
	return os.Rename(f.Name(), filepath.Join(dir, name+".json")) == nil
}
