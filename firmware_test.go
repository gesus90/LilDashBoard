package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFirmwareCatalog(t *testing.T) {
	disk := firmwareDisk{"key", "nvme", "Example", "1.1", "PRIVATE"}
	const device = `"DeviceId":"id","Plugin":"nvme","Name":"Example","Serial":"PRIVATE","Version":"1.1", "Flags":["supported","updatable"]`
	const inventory = `{"Devices":[{` + device + `,"Releases":[{"Version":"1.1"},{"Version":"1.0","Flags":["is-downgrade"]}]}]}`
	const update = `{"Devices":[{` + device + `,"Releases":[{"Version":"1.2","Flags":["is-upgrade"],"Description":"PRIVATE"}]}]}`
	const empty = `{"Devices":[]}`
	for _, tc := range []struct{ desc, all, upgrades, status, reason string }{
		{"upgrade", inventory, update, "update", ""},
		{"older", inventory, empty, "none", ""},
		{"redacted", strings.ReplaceAll(inventory, "PRIVATE", ""), empty, "none", ""},
		{"not in catalog", empty, empty, "", "unknown"},
		{"missing inventory", empty, update, "", "unknown"},
		{"missing releases", `{"Devices":[{` + device + `}]}`, empty, "", "unknown"},
		{"unsupported", strings.ReplaceAll(inventory, "supported", "unrelated"), empty, "", "unknown"},
		{"other drive", strings.ReplaceAll(inventory, "PRIVATE", "OTHER"), empty, "", "unknown"},
		{"wrong plugin", strings.ReplaceAll(inventory, "nvme", "uefi"), empty, "", "unknown"},
		{"version changed", strings.ReplaceAll(inventory, "1.1", "1.2"), empty, "", "unknown"},
		{"inhibited", strings.ReplaceAll(inventory, "updatable", "updatable-hidden"), empty, "", "unknown"},
		{"blocked upgrade", strings.ReplaceAll(inventory, "is-downgrade", "is-upgrade"), empty, "", "unknown"},
		{"ambiguous", `{"Devices":[{` + device + `},{` + device + `}]}`, update, "", "unknown"},
		{"downgrade", inventory, strings.ReplaceAll(update, "is-upgrade", "is-downgrade"), "", "failed"},
		{"serial changed", inventory, strings.ReplaceAll(update, "PRIVATE", "OTHER"), "", "failed"},
		{"missing update ID", inventory, `{"Devices":[{}]}`, "", "failed"},
		{"broken", inventory, `{"Devices":`, "", "failed"},
		{"no list", inventory, `{"Devices":null}`, "", "failed"},
		{"not json", "PRIVATE", update, "", "failed"},
		{"bad upgrade", inventory, strings.ReplaceAll(update, "1.2", "1.1"), "", "failed"},
	} {
		result, reason := parseFirmware([]firmwareDisk{disk}, []byte(tc.all), []byte(tc.upgrades))
		if result["key"] != tc.status || reason != tc.reason {
			t.Errorf("%s: got %v, %q", tc.desc, result, reason)
		}
	}
	other := disk
	other.key, other.serial = "other", "DIFFERENT"
	disks := []firmwareDisk{disk, other}
	got, _ := parseFirmware(disks, []byte(inventory), []byte(update))
	if got["key"] != "update" || got["other"] != "" {
		t.Error("identical models confused")
	}
	if got, _ := parseFirmware(disks, []byte(strings.ReplaceAll(inventory, "PRIVATE", "")), []byte(empty)); len(got) != 0 {
		t.Error("matched identical drives without serial")
	}
}

func TestFirmwareSources(t *testing.T) {
	root := t.TempDir()
	const disk = "/sys/block/nvme0n1/"
	driveFixture(t, root, map[string]string{
		"/proc/sys/kernel/random/boot_id": "boot",
		disk + "queue/rotational":         "0", disk + "diskseq": "25",
		disk + "device/serial": "PRIVATE", disk + "device/model": "Example", disk + "device/firmware_rev": "A",
	})
	disks, reason := firmwareDisks(root)
	if len(disks) != 1 || reason != "" || disks[0].serial != "PRIVATE" {
		t.Fatal("missing SSD")
	}
	d := readDrives(root)[0]
	if disks[0].key == "" || d.key != disks[0].key || firmwareKey(d, "boot", "26") == d.key || firmwareKey(d, "reboot", "25") == d.key {
		t.Fatal("cache key not tied to disk")
	}
	d.Firmware = "B"
	if firmwareKey(d, "boot", "25") == d.key {
		t.Fatal("cache reused after firmware change")
	}
	d.Firmware = "A"
	reader := driveReader{updated: time.Now(), list: []drive{d}, results: func() (map[string]string, bool) { return map[string]string{d.key: "update"}, true }}
	w := httptest.NewRecorder()
	reader.ServeHTTP(w, httptest.NewRequest("GET", "/api/drives", nil))
	body := w.Body.String()
	if strings.Contains(body, "PRIVATE") || strings.Contains(body, d.key) || !strings.Contains(body, `"check":"update"`) || reader.list[0].Check != "" {
		t.Fatal("unexpected output or modified drive cache")
	}
	for _, rot := range []string{"1", ""} {
		driveFixture(t, root, map[string]string{"/sys/block/sda/queue/rotational": rot})
		if _, reason := firmwareDisks(root); reason != "protected" {
			t.Error("did not skip potential HDD")
		}
	}
}

func TestFirmwareCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prev)
	if _, reason := checkFirmware(context.Background()); reason != "missing" {
		t.Fatal("missing tool")
	}
	// Nur synthetische Daten. Das Programm bricht bei anderen Optionen ab.
	const fake = `#!/bin/sh
echo PRIVATE >&2
test "$#" = 5 && test "$2 $3 $4 $5" = "--json --no-metadata-check --no-unreported-check --no-remote-check" || exit 1
case "$1" in
get-devices) echo '{"Devices":[{"Plugin":"nvme","DeviceId":"id","Serial":"PRIVATE","Version":"A","Flags":["supported"]}]}' ;;
get-updates) echo '{"Devices":[{"Plugin":"nvme","DeviceId":"id","Serial":"PRIVATE","Version":"A","Releases":[{"Version":"B"}]}]}' ;;
*) exit 1 ;;
esac
`
	path := filepath.Join(dir, "fwupdmgr")
	if err := os.WriteFile(path, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	disks := []firmwareDisk{{"key", "nvme", "Example", "A", "PRIVATE"}}
	res, reason := queryFirmware(context.Background(), path, disks)
	if reason != "" || res["key"] != "update" {
		t.Fatal("command or flags")
	}
	out, _ := json.Marshal(res)
	if bytes.Contains(out, []byte("PRIVATE")) || logs.Len() != 0 {
		t.Fatal("leaked private data")
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, reason := queryFirmware(ctx, path, disks); reason != "timeout" {
		t.Fatal("deadline ignored")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho PRIVATE\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, reason := queryFirmware(context.Background(), path, disks); reason != "failed" || logs.Len() != 0 {
		t.Fatal("error not sanitized")
	}
}
