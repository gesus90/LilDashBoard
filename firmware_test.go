package main

import (
	"encoding/xml"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func nvmeFixture(t *testing.T, root, name, model, version, vendor, device string) {
	t.Helper()
	dir := "/sys/block/" + name + "/"
	driveFixture(t, root, map[string]string{
		"/proc/sys/kernel/random/boot_id": "boot",
		dir + "queue/rotational":          "0", dir + "diskseq": "25",
		dir + "device/serial": "PRIVATE-ABC123 \n", dir + "device/model": model + "   \n", dir + "device/firmware_rev": version + " \n",
		dir + "device/device/vendor": vendor + "\n", dir + "device/device/device": device + "\n",
		dir + "device/device/subsystem_vendor": vendor + "\n", dir + "device/device/subsystem_device": "0xa801\n",
	})
}

func TestFirmwareDisks(t *testing.T) {
	// Vergleichswerte mit Pythons uuid berechnet, die erste steht so im LVFS-Katalog.
	for _, tc := range []struct{ model, version, vendor, device, want, guid string }{
		{"SAMSUNG MZVLB512HBJQ-000L7", "4M2QEXF7", "0x144d", "0xa808", "4M2QEXF7", "f4ceb2a8-09c4-55c0-af2a-13ccd63925b1"},
		{"NVME SSD 512GB", "GT540005", "0x1e4b", "0x1202", "540005", "e36c445a-b768-59fc-b497-0410a890ac09"},
		{"Example SSD_1TB", "E1", "0x1987", "0x5013", "E1", "9c385802-32bc-504d-8af0-11915276d4d4"},
		{"Example SSD_1TB", "E1", "0x1987", "0x5013", "E1", "0bd996f1-e68c-54f3-b14a-d12827059842"},
		{"Lexar", "1.2-3", "0x1d97", "0x1602", "", ""},
		{"Dell drive", "80002101", "0x1c5c", "0x1327", "", ""},
		{"Dell drive", "80002101", "0x1028", "0x1327", "", ""},
		{"Fabrics", "A", "", "", "", ""},
	} {
		root := t.TempDir()
		nvmeFixture(t, root, "nvme0n1", tc.model, tc.version, tc.vendor, tc.device)
		// Schlafende Platten und alles andere bleiben außen vor.
		driveFixture(t, root, map[string]string{"/sys/block/sda/queue/rotational": "1", "/sys/block/nvme0c0n1/diskseq": "9"})
		disks := firmwareDisks(root)
		if tc.want == "" {
			if len(disks) != 0 {
				t.Errorf("%s: unexpected match data", tc.model)
			}
			continue
		}
		if len(disks) != 1 || disks[0].version != tc.want || !slices.Contains(disks[0].guids, tc.guid) {
			t.Errorf("%s: got %+v", tc.model, disks)
		}
		driveFixture(t, root, map[string]string{"/sys/class/dmi/id/sys_vendor": "Dell Inc.\n"})
		if len(firmwareDisks(root)) != 0 {
			t.Error("ignored possible Dell identifiers")
		}
	}
}

// Werte und Kennungen eines ThinkPad T440s aus den Tests von fwupd.
func TestHardwareIDs(t *testing.T) {
	root := t.TempDir()
	if readHardwareIDs(root) != nil {
		t.Error("IDs without DMI")
	}
	const dmi = "/sys/class/dmi/id/"
	driveFixture(t, root, map[string]string{
		dmi + "sys_vendor": "LENOVO\n", dmi + "product_family": "ThinkPad T440s\n", dmi + "product_name": "20ARS19C0C\n",
		dmi + "product_sku": "LENOVO_MT_20AR_BU_Think_FM_ThinkPad T440s\n", dmi + "board_vendor": "LENOVO\n", dmi + "board_name": "20ARS19C0C\n",
		dmi + "bios_vendor": "LENOVO\n", dmi + "bios_version": "GJET75WW (2.25 )\n", dmi + "bios_release": "2.25\n", dmi + "chassis_type": "10\n",
	})
	ids := readHardwareIDs(root)
	want := strings.Fields(`147efce9-f201-5fc8-ab0c-c859751c3440 b7cceb67-774c-537e-bf8b-22c6107e9a74 f5ff077f-3eeb-5bae-be1c-e98ffe8ce5f8
		3faec92a-3ae3-5744-be88-495e90a7d541 660ccba8-1b78-5a33-80e6-9fb8354ee873 8dc9b7c5-f5d5-5850-9ab3-bd6f0549d814
		178cd22d-ad9f-562d-ae0a-34009822cdbe da1da9b6-62f5-5f22-8aaa-14db7eeda2a4 059eb22d-6dc7-59af-abd3-94bbe017f67c
		0cf8618d-9eff-537c-9f35-46861406eb9c f4275c1f-6130-5191-845c-3426247eb6a1 db73af4c-4612-50f7-b8a7-787cf4871847
		e093d715-70f7-51f4-b6c8-b4a7e31def85 f8e1de5f-b68c-5f52-9d1a-f1ba52f1f773 6de5d951-d755-576b-bd09-c5cf66b27234`)
	for i, id := range want {
		if !ids[id] {
			t.Errorf("HardwareID-%02d is missing", i)
		}
	}
	if len(ids) != len(want) {
		t.Error("unexpected IDs")
	}
}

func TestFirmwareMatch(t *testing.T) {
	disk := firmwareDisk{key: "key", version: "B200", vendor: "144D", guids: []string{"guid"}}
	hardware := map[string]bool{"mine": true}
	entry := func(releases, requires string, more ...string) string {
		var b strings.Builder
		for _, v := range strings.Fields(releases) {
			b.WriteString(`<release version="` + v + `"><location>x.cab</location></release>`)
		}
		return `<component><provides><firmware type="flashed">guid</firmware></provides><custom><value key="LVFS::UpdateProtocol">org.nvmexpress</value>` +
			`<value key="LVFS::VersionFormat">plain</value></custom><releases>` + b.String() + `</releases><requires>` + requires + `</requires>` + strings.Join(more, "") + `</component>`
	}
	newer := entry("B300 B100", "")
	for _, tc := range []struct {
		desc, want string
		entries    []string
	}{
		{"not listed", "", nil},
		{"newer", "update", []string{newer}},
		{"same and older", "none", []string{entry("B200 B100", "")}},
		{"as text, not as number", "none", []string{entry("B1000", "")}},
		{"no releases", "", []string{entry("", "")}},
		{"no download", "none", []string{strings.ReplaceAll(newer, "x.cab", "")}},
		{"other protocol", "", []string{strings.ReplaceAll(newer, "org.nvmexpress", "org.t13.ata")}},
		{"other format", "", []string{strings.ReplaceAll(newer, "plain", "triplet")}},
		{"several formats", "update", []string{strings.ReplaceAll(newer, `</custom>`, `<value key="LVFS::VersionFormat">quad</value></custom>`)}},
		{"no format", "update", []string{strings.ReplaceAll(newer, "LVFS::VersionFormat", "other")}},
		{"other branch", "", []string{entry("B300", "", "<branch>oem</branch>")}},
		{"bootloader GUID", "", []string{strings.ReplaceAll(newer, "flashed", "other")}},

		{"vendor", "update", []string{entry("B300", `<firmware compare="regex" version="NVME:0x1344|NVME:0x144D">vendor-id</firmware>`)}},
		{"other vendor", "", []string{entry("B300", `<firmware compare="eq" version="NVME:0x1344">vendor-id</firmware>`)}},
		{"version range", "update", []string{entry("B300", `<firmware compare="ge" version="B200"/><firmware compare="lt" version="B300"/><firmware compare="ne" version="B250"/>`)}},
		{"too old", "", []string{entry("B300", `<firmware compare="ge" version="B250"/>`)}},
		{"other family", "none", []string{entry("C300", `<firmware compare="glob" version="C*"/>`), entry("B200", `<firmware compare="glob" version="?2*"/>`)}},
		{"glob is anchored", "", []string{entry("B300", `<firmware compare="glob" version="20?"/>`)}},
		{"regex", "update", []string{entry("B300", `<firmware compare="regex" version="A100|B200"/>`)}},
		{"Perl regex", "", []string{entry("B300", `<firmware compare="regex" version="(?=B)B"/>`)}},
		{"ambiguous list", "", []string{entry("B300", `<firmware compare="eq" version="A100|B200"/>`)}},
		{"unknown operator", "", []string{entry("B300", `<firmware compare="like" version="B200"/>`)}},
		{"other device", "", []string{entry("B300", `<firmware compare="ge" version="1" depth="1"/>`)}},
		{"bootloader", "", []string{entry("B300", `<firmware compare="ge" version="A">bootloader</firmware>`)}},
		{"this computer", "update", []string{entry("B300", `<hardware>theirs|mine</hardware>`)}},
		{"another computer", "", []string{entry("B300", `<hardware>theirs</hardware>`)}},
		{"excluded computer", "", []string{entry("B300", `<not_hardware>theirs|mine</not_hardware>`)}},
		{"not excluded", "update", []string{entry("B300", `<not_hardware>theirs</not_hardware>`)}},
		{"fwupd", "update", []string{entry("B300", `<id compare="ge" version=" 1.1.0">org.freedesktop.fwupd</id>`)}},
		{"newer fwupd", "", []string{entry("B300", `<id compare="ge" version="2.1.11">org.freedesktop.fwupd</id>`)}},
		{"kernel", "", []string{entry("B300", `<id compare="ge" version="5">org.kernel</id>`)}},
		{"phased", "", []string{entry("B300", `<phased_update>5</phased_update>`)}},
		{"future rule", "", []string{entry("B300", `<moon phase="full"/>`)}},
		{"recommendation", "", []string{entry("B300", "", `<recommends><client>x</client></recommends>`)}},

		{"unclear but newer", "", []string{entry("B200", ""), entry("B300", `<client>x</client>`)}},
		{"unclear but not newer", "none", []string{entry("B200", ""), entry("B100", `<client>x</client>`)}},
		{"clear and newer", "update", []string{entry("B300", `<client>x</client>`), newer}},
	} {
		var entries []component
		for _, e := range tc.entries {
			var c component
			if err := xml.Unmarshal([]byte(e), &c); err != nil {
				t.Fatal(err)
			}
			if c.provides(disk.guids) {
				entries = append(entries, c)
			}
		}
		if got := disk.status(entries, hardware); got != tc.want {
			t.Errorf("%s: got %q", tc.desc, got)
		}
	}
	var c component
	xml.Unmarshal([]byte(entry("B300", `<hardware>theirs</hardware>`)), &c)
	if c.applies(disk, nil) != unclear {
		t.Error("guessed an unknown computer")
	}
}

func TestFirmwareCache(t *testing.T) {
	root := t.TempDir()
	nvmeFixture(t, root, "nvme0n1", "Example", "A", "0x144d", "0xa808")
	d := readDrives(root)[0]
	if disks := firmwareDisks(root); len(disks) != 1 || disks[0].key != d.key || firmwareKey(d, "boot", "26") == d.key || firmwareKey(d, "reboot", "25") == d.key {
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
}
