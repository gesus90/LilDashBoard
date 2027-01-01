// Optionaler systemd-Timer. Separat bauen, niemals Teil des Webservers.
package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lildashboard/internal/smart"
)

// Vor dem Bauen zusammen mit DeviceAllow in der Unit anpassen. Kein Scan.
var devices = []string{
	"nvme0n1",
	// "sda", // SATA direkt oder per SAT an einem SAS-HBA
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

var (
	sataName = regexp.MustCompile(`^sd[a-z]+$`)
	nvmeName = regexp.MustCompile(`^nvme[0-9]+n[0-9]+$`)
	ataPort  = regexp.MustCompile(`/ata[0-9]+/`)
	sasPort  = regexp.MustCompile(`/end_device-[0-9:]+/`)
)

// Nur bekannte Transportwege. Kein "-d auto": Schon die Typabfrage kann
// eine schlafende Platte wecken. Hinter dem HBA muss es SATA mit SAT sein.
func arguments(name, path, vendor string) []string {
	if filepath.Base(path) != name || strings.Contains(path, "/usb") || strings.Contains(path, "/session") {
		return nil
	}
	args := []string{"-j", "-q", "noserial", "-H", "-A", "-d"}
	switch {
	case nvmeName.MatchString(name) && strings.Contains(path, "/nvme/"):
		args = append(args, "nvme")
	case sataName.MatchString(name) && (ataPort.MatchString(path) || sasPort.MatchString(path) && vendor == "ATA"):
		// Linux libata und SAS-HBA mit ATA-Passthrough. Bei Standby
		// (3) oder unbekanntem Energiestatus (5) sofort abbrechen.
		args = append(args, "sat", "-n", "standby,3,5")
	default:
		return nil
	}
	return append(args, "/dev/"+name)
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
	path, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	vendor, _ := os.ReadFile(dir + "/device/vendor")
	args := arguments(name, path, strings.TrimSpace(string(vendor)))
	if args == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/smartctl", args...)
	cmd.Env = []string{"LC_ALL=C"}
	raw, _ := cmd.Output() // Auch ein negativer SMART-Befund setzt Statusbits.
	if cmd.ProcessState == nil || seq != sequence() {
		return false
	}
	return saveReport(outputDir, name, seq, raw, cmd.ProcessState.ExitCode(), time.Now().UnixMilli())
}

func saveReport(dir, name string, seq uint64, raw []byte, exit int, now int64) bool {
	r, ok := parseReport(raw, exit)
	if !ok {
		return false
	}
	if r.Standby {
		r = smart.Load(filepath.Join(dir, name+".json"), seq)
		r.Standby, r.StandbyAt = true, now
	} else {
		r.At = now
	}
	return publish(dir, name, smart.Sample{DiskSeq: seq, Reading: r})
}

// Weder das Original-JSON noch stderr landen auf der Platte oder im Journal.
func parseReport(raw []byte, exit int) (smart.Reading, bool) {
	var r smart.Reading
	if exit == 3 {
		r.Standby = true
		return r, true
	}
	// Bit 2 kann bei SAT trotz verwertbarem Gesamturteil gesetzt sein,
	// etwa wenn smartctl dafür die Attributschwellen heranzieht.
	if exit < 0 || exit&3 != 0 {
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
		ATA    struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value *uint64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		Log struct {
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
		Passed:   report.Status.Passed,
		Critical: log.Critical, Spare: log.Spare, Wear: log.Wear, Written: smart.WrittenBytes(log.Units),
		Unsafe: log.Unsafe, Media: log.Media, LogEntries: log.Entries,
	}
	for _, attr := range report.ATA.Table {
		if attr.Raw.Value != nil {
			r.ATA(attr.ID, *attr.Raw.Value)
		}
	}
	// Explizite Messwerte berücksichtigen herstellerspezifische Einheiten.
	if report.Temp.Current != nil {
		r.Temp = report.Temp.Current
	}
	if report.Time.Hours != nil {
		r.Hours = report.Time.Hours
	}
	if report.Cycles != nil {
		r.Cycles = report.Cycles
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
