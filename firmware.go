package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Nur der Status wird gespeichert. Der Schlüssel bindet ihn an das Gerät
// dieses Boots und den ausgelesenen Firmwarestand, auch nach einem Hotplug.
func firmwareKey(d drive, boot, seq string) string {
	if boot == "" || seq == "" || d.Firmware == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{boot, seq, d.Name, d.Model, d.Firmware}, "\x00")))
	return hex.EncodeToString(sum[:])
}

type firmwareDisk struct {
	key, plugin, model, version, serial string
}

// Auch ein lesender Aufruf kann fwupd samt Geräteerkennung starten. Bei
// rotierenden oder unbekannten Platten vorher abbrechen. Nur sysfs/udev,
// keine Geräte, SMART-Protokolle oder Temperatursensoren öffnen.
func firmwareDisks(root string) ([]firmwareDisk, string) {
	entries, err := os.ReadDir(root + "/sys/block")
	if err != nil {
		return nil, "failed"
	}
	boot := readString(root + "/proc/sys/kernel/random/boot_id")
	var disks []firmwareDisk
	for _, entry := range entries {
		name := entry.Name()
		dir := root + "/sys/block/" + name
		if !diskName.MatchString(name) {
			continue
		}
		if readString(dir+"/queue/rotational") != "0" {
			return nil, "protected"
		}
		plugin := "ata"
		if strings.HasPrefix(name, "nvme") {
			plugin = "nvme"
		}
		seq := readString(dir + "/diskseq")
		d := drive{Name: name}
		serial := cmp.Or(d.identity(root, dir, plugin == "nvme")...)
		key := firmwareKey(d, boot, seq)
		if key != "" && seq == readString(dir+"/diskseq") {
			disks = append(disks, firmwareDisk{key, plugin, d.Model, d.Firmware, serial})
		}
	}
	if len(disks) == 0 {
		return nil, "unknown"
	}
	return disks, ""
}

// Nur Felder für die Zuordnung lesen. Keine Kommandoausgaben, Freitexte,
// Seriennummern oder URLs an den Browser, die Einstellungsdatei oder ins Log.
type fwupdDevice struct {
	DeviceID, Plugin, Name, Serial, Version string
	Flags                                   []string
	Releases                                []struct {
		Version string
		Flags   []string
	}
}

// Fehlt die Seriennummer auf einer Seite, muss das Modell exakt passen.
// In beiden Richtungen darf es nur einen Treffer geben.
func (dev fwupdDevice) matches(d firmwareDisk) bool {
	if dev.Plugin != d.plugin || dev.Version != d.version {
		return false
	}
	if dev.Serial != "" && d.serial != "" {
		return dev.Serial == d.serial
	}
	return d.model != "" && dev.Name == d.model
}

func catalogDevice(disk firmwareDisk, disks []firmwareDisk, devices []fwupdDevice) *fwupdDevice {
	var match *fwupdDevice
	for i := range devices {
		if devices[i].matches(disk) {
			if match != nil {
				return nil
			}
			match = &devices[i]
		}
	}
	if match == nil || match.DeviceID == "" || !slices.Contains(match.Flags, "supported") {
		return nil
	}
	for _, other := range disks {
		if disk.key != other.key && match.matches(other) {
			return nil
		}
	}
	return match
}

// get-devices enthält auch ältere Releases. Nur get-updates entscheidet,
// was fwupd tatsächlich als Upgrade anbietet.
func parseFirmware(disks []firmwareDisk, inventory, updates []byte) (map[string]string, string) {
	var all, newer struct{ Devices []fwupdDevice }
	if json.Unmarshal(inventory, &all) != nil || json.Unmarshal(updates, &newer) != nil ||
		all.Devices == nil || newer.Devices == nil {
		return nil, "failed"
	}
	upgrades := make(map[string]fwupdDevice)
	for _, dev := range newer.Devices {
		if dev.DeviceID == "" || upgrades[dev.DeviceID].DeviceID != "" {
			return nil, "failed"
		}
		upgrades[dev.DeviceID] = dev
	}
	results := make(map[string]string)
	for _, disk := range disks {
		match := catalogDevice(disk, disks, all.Devices)
		if match == nil {
			continue
		}
		if dev, ok := upgrades[match.DeviceID]; ok {
			if !dev.matches(disk) || len(dev.Releases) == 0 || dev.Releases[0].Version == "" ||
				dev.Releases[0].Version == match.Version || slices.Contains(dev.Releases[0].Flags, "is-downgrade") {
				return nil, "failed"
			}
			results[disk.key] = "update"
		} else if match.noUpgrade() {
			results[disk.key] = "none"
		}
	}
	if len(results) == 0 {
		return nil, "unknown"
	}
	return results, ""
}

// Ein leeres get-updates allein beweist nichts. Auch das Gerät und seine
// Katalogeinträge müssen eindeutig sein, ohne blockierte neuere Version.
func (dev fwupdDevice) noUpgrade() bool {
	if !slices.Contains(dev.Flags, "updatable") || len(dev.Releases) == 0 {
		return false
	}
	for _, release := range dev.Releases {
		if release.Version == "" || slices.Contains(release.Flags, "is-upgrade") ||
			(release.Version != dev.Version && !slices.Contains(release.Flags, "is-downgrade")) {
			return false
		}
	}
	return true
}

type firmwareOutput struct{ data bytes.Buffer }

func (b *firmwareOutput) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 4<<20 {
		return 0, io.ErrShortWrite
	}
	return b.data.Write(p)
}

func checkFirmware(ctx context.Context) (map[string]string, string) {
	path, err := exec.LookPath("fwupdmgr")
	if err != nil {
		return nil, "missing"
	}
	disks, reason := firmwareDisks("")
	if reason != "" {
		return nil, reason
	}
	return queryFirmware(ctx, path, disks)
}

func queryFirmware(ctx context.Context, path string, disks []firmwareDisk) (map[string]string, string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var inventory, updates firmwareOutput
	query := func(action string, out *firmwareOutput) error {
		cmd := exec.CommandContext(ctx, path, action, "--json", "--no-metadata-check", "--no-unreported-check", "--no-remote-check")
		cmd.Stdout = out
		cmd.WaitDelay = time.Second
		return cmd.Run()
	}
	if query("get-devices", &inventory) != nil || query("get-updates", &updates) != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "timeout"
		}
		return nil, "failed"
	}
	return parseFirmware(disks, inventory.data.Bytes(), updates.data.Bytes())
}
