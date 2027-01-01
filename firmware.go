package main

import (
	"cmp"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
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

// firmwareDisk sind die Kennungen, unter denen fwupd ein Laufwerk im Katalog sucht.
// Sie bleiben auf dem Server.
type firmwareDisk struct {
	key, version, vendor string
	guids                []string
}

// Laufwerke von Dell tragen eine eigene Kennung, die nur root lesen kann. Ihre
// Firmware heißt im Katalog fast immer wie hier, acht Ziffern.
var dellVersion = regexp.MustCompile(`^[0-9]{8}$`)

// firmwareDisks liest nur NVMe-Angaben aus sysfs, die der Kernel beim Start erfasst
// hat. Platten werden nicht angefasst. Für SATA hat der Katalog keine Einträge.
func firmwareDisks(root string) []firmwareDisk {
	boot := readString(root + "/proc/sys/kernel/random/boot_id")
	maker := readString(root + "/sys/class/dmi/id/sys_vendor")
	dirs, _ := filepath.Glob(root + "/sys/block/nvme*")
	var disks []firmwareDisk
	for _, dir := range dirs {
		d := drive{Name: filepath.Base(dir)}
		if !diskName.MatchString(d.Name) {
			continue
		}
		seq := readString(dir + "/diskseq")
		serial := d.identity(root, dir, true)[0]
		id := func(name string) string { // z.B. 0x144d
			n, err := strconv.ParseUint(readString(dir+"/device/device/"+name), 0, 16)
			if err != nil || n == 0 {
				return ""
			}
			return fmt.Sprintf("%04X", n)
		}
		vendor, device := id("vendor"), id("device")
		subVendor, subDevice := id("subsystem_vendor"), id("subsystem_device")
		disk := firmwareDisk{key: firmwareKey(d, boot, seq), version: d.Firmware, vendor: vendor}
		if disk.key == "" || vendor == "" || device == "" || d.Model == "" || seq != readString(dir+"/diskseq") ||
			strings.HasPrefix(maker, "Dell") || subVendor == "1028" || dellVersion.MatchString(d.Firmware) {
			continue
		}

		// Wie plugins/nvme in fwupd, samt den Sonderregeln je Hersteller.
		ids := []string{d.Model, "NVME\\VEN_" + vendor + "&DEV_" + device}
		if subVendor != "" && subDevice != "" {
			ids = append(ids, ids[1]+"&SUBSYS_"+subVendor+subDevice)
		}
		suffix := map[string]int{"1987": 6, "1D97": 5, "1E4B": 5}[vendor] // Phison, Lexar, Maxio
		if suffix > 0 && len(serial) > suffix {
			tail := ids[1] + "&SNSUFFIX_" + serial[len(serial)-suffix:]
			ids = append(ids, tail, tail+"&NAME_"+instanceName(d.Model))
		}
		if suffix == 5 {
			if disk.version = numericVersion(d.Firmware); disk.version == "" {
				continue
			}
		}
		for _, id := range ids {
			disk.guids = append(disk.guids, guid(dnsSpace, []byte(id)))
		}
		disks = append(disks, disk)
	}
	return disks
}

// instanceName ersetzt Trennzeichen durch einzelne Striche.
func instanceName(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r < ' ' || r > '~' || strings.ContainsRune(` _&/\-(),`, r)
	}), "-")
}

// numericVersion macht wie ensure-semver aus GT540005 die 540005. Andere Formen
// mit Trennzeichen sind nicht eindeutig.
func numericVersion(s string) string {
	if strings.ContainsAny(s, ".-~") || strings.HasPrefix(s, "0x") {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

const (
	dnsSpace      = "\x6b\xa7\xb8\x10\x9d\xad\x11\xd1\x80\xb4\x00\xc0\x4f\xd4\x30\xc8"
	hardwareSpace = "\x70\xff\xd8\x12\x4c\x7f\x4c\x7d\x00\x00\x00\x00\x00\x00\x00\x00"
)

// guid ist eine UUID der Version 5 nach RFC 9562.
func guid(space string, data []byte) string {
	b := sha1.Sum(append([]byte(space), data...))
	b[6], b[8] = b[6]&0x0f|0x50, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// readHardwareIDs berechnet die Kennungen des Rechners (CHID), an die manche
// Einträge gebunden sind. nil heißt unbekannt, etwa auf ARM ohne DMI.
func readHardwareIDs(root string) map[string]bool {
	dmi := func(name string) string {
		return strings.TrimLeft(readString(root+"/sys/class/dmi/id/"+name), "0")
	}
	hex := func(s string) string {
		n, err := strconv.ParseUint(s, 10, 8)
		if err != nil {
			return ""
		}
		return fmt.Sprintf("%02x", n)
	}
	maker := dmi("sys_vendor")
	if maker == "" {
		return nil
	}
	major, minor, _ := strings.Cut(readString(root+"/sys/class/dmi/id/bios_release"), ".")
	family, name, sku := dmi("product_family"), dmi("product_name"), dmi("product_sku")
	board, product := dmi("board_vendor"), dmi("board_name")
	bios := []string{dmi("bios_vendor"), dmi("bios_version"), hex(major), hex(minor)}
	ids := map[string]bool{}
	for _, parts := range [][]string{ // HardwareID-00 bis -14
		append([]string{family, name, sku}, bios...),
		append([]string{family, name}, bios...),
		append([]string{name}, bios...),
		{family, name, sku, board, product},
		{family, name, sku},
		{family, name},
		{sku, board, product},
		{sku},
		{name, board, product},
		{name},
		{family, board, product},
		{family},
		{strings.TrimLeft(hex(dmi("chassis_type")), "0")},
		{board, product},
		{},
	} {
		if slices.Contains(parts, "") {
			continue
		}
		var data []byte
		for _, unit := range utf16.Encode([]rune(strings.Join(append([]string{maker}, parts...), "&"))) {
			data = append(data, byte(unit), byte(unit>>8))
		}
		ids[guid(hardwareSpace, data)] = true
	}
	return ids
}

// component ist ein Eintrag im Katalog, nur mit den Feldern für den Abgleich.
type component struct {
	Firmware []struct {
		Type string `xml:"type,attr"`
		GUID string `xml:",chardata"`
	} `xml:"provides>firmware"`
	Custom []struct {
		Key   string `xml:"key,attr"`
		Value string `xml:",chardata"`
	} `xml:"custom>value"`
	Branch     string       `xml:"branch"`
	Requires   requirements `xml:"requires"`
	Recommends requirements `xml:"recommends"`
	Suggests   requirements `xml:"suggests"`
	Releases   []struct {
		Version  string `xml:"version,attr"`
		Location string `xml:"location"`
	} `xml:"releases>release"`
}

type requirements struct {
	List []requirement `xml:",any"`
}

type requirement struct {
	XMLName xml.Name
	Compare string  `xml:"compare,attr"`
	Version string  `xml:"version,attr"`
	Depth   *string `xml:"depth,attr"`
	Text    string  `xml:",chardata"`
}

// fulfilled ist dreiwertig, damit eine unklare Bedingung nie als erfüllt oder verletzt
// gilt. Für mehrere Bedingungen zählt der kleinste Wert.
type fulfilled int

const (
	no fulfilled = iota
	unclear
	yes
)

func sure(ok bool) fulfilled {
	if ok {
		return yes
	}
	return no
}

func (c component) provides(guids []string) bool {
	for _, f := range c.Firmware {
		if f.Type == "flashed" && slices.Contains(guids, f.GUID) {
			return true
		}
	}
	return false
}

func (c component) custom(key string) (values []string) {
	for _, v := range c.Custom {
		if v.Key == key {
			values = append(values, v.Value)
		}
	}
	return values
}

// applies sagt, ob fwupd diesen Eintrag dem Laufwerk anbieten würde. NVMe-Versionen
// haben dort immer das Format "plain".
func (c component) applies(d firmwareDisk, hardware map[string]bool) fulfilled {
	formats := c.custom("LVFS::VersionFormat")
	if !slices.Equal(c.custom("LVFS::UpdateProtocol"), []string{"org.nvmexpress"}) || c.Branch != "" ||
		len(formats) > 0 && !slices.Contains(formats, "plain") {
		return no
	}
	result := yes
	for _, r := range slices.Concat(c.Requires.List, c.Recommends.List, c.Suggests.List) {
		result = min(result, r.check(d, hardware))
	}
	return result
}

// Bis zu dieser Version von fwupd sind die Regeln hier bekannt. Verlangt ein
// Eintrag eine neuere, könnte er neue Regeln nutzen.
const fwupdRules = "2.1.10"

func (r requirement) check(d firmwareDisk, hardware map[string]bool) fulfilled {
	text := strings.TrimSpace(r.Text)
	switch r.XMLName.Local {
	case "id":
		want := strings.TrimSpace(r.Version)
		if text == "org.freedesktop.fwupd" && r.Compare == "ge" && dottedVersion.MatchString(want) && compareDotted(want, fwupdRules) <= 0 {
			return yes
		}
	case "firmware":
		if r.Depth != nil {
			return unclear // ein anderes Gerät
		}
		switch text {
		case "":
			return compareVersion(r.Compare, d.version, r.Version)
		case "vendor-id": // immer ein regulärer Ausdruck
			return compareVersion("regex", "NVME:0x"+d.vendor, r.Version)
		}
	case "hardware", "not_hardware":
		if hardware == nil || text == "" {
			return unclear
		}
		found := slices.ContainsFunc(strings.Split(text, "|"), func(id string) bool { return hardware[id] })
		return sure(found == (r.XMLName.Local == "hardware"))
	}
	return unclear
}

var dottedVersion = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,9})*$`)

func compareDotted(a, b string) int {
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(a, b string) int {
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return cmp.Compare(x, y)
	})
}

// compareVersion vergleicht im Format "plain", also Zeichen für Zeichen.
func compareVersion(op, version, want string) fulfilled {
	if want == "" {
		return unclear
	}
	if op != "regex" && strings.ContainsAny(want, "|=") {
		return unclear // Listen versteht fwupd je nach Version verschieden
	}
	c := strings.Compare(version, want)
	switch op {
	case "eq":
		return sure(c == 0)
	case "ne":
		return sure(c != 0)
	case "lt":
		return sure(c < 0)
	case "le":
		return sure(c <= 0)
	case "gt":
		return sure(c > 0)
	case "ge":
		return sure(c >= 0)
	case "glob": // nur * und ? sind besonders
		want = `(?s)\A` + strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(want)) + `\z`
	case "regex":
	default:
		return unclear
	}
	re, err := regexp.Compile(want)
	if err != nil {
		return unclear // Perl kennt mehr als Go
	}
	return sure(re.MatchString(version))
}

// status fasst alle Einträge zusammen, die das Laufwerk nennen. "none" gilt nur, wenn
// ein Eintrag sicher passt und kein unklarer etwas Neueres hat. Leer = nicht feststellbar.
func (d firmwareDisk) status(matches []component, hardware map[string]bool) string {
	listed, doubt := false, false
	for _, c := range matches {
		newer := false
		for _, r := range c.Releases {
			newer = newer || r.Location != "" && r.Version > d.version
		}
		switch c.applies(d, hardware) {
		case yes:
			if newer {
				return "update"
			}
			listed = listed || len(c.Releases) > 0
		case unclear:
			doubt = doubt || newer
		}
	}
	if listed && !doubt {
		return "none"
	}
	return ""
}
