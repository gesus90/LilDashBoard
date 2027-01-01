package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestFileType(t *testing.T) {
	seen := map[string]string{}
	for group, list := range typeExtensions {
		for _, ext := range strings.Fields(list) {
			if other, twice := seen[ext]; twice || ext != strings.ToLower(ext) {
				t.Errorf("%s: %s und %s", ext, group, other)
			}
			seen[ext] = group
		}
	}
	for _, tc := range []struct {
		name string
		size int64
		exec bool
		want string
	}{
		{"logo.svg", 1, false, "image"}, {"IMG_1.PNG", 1, true, "image"}, {"song.mp3", 1, false, "audio"}, {"film.mkv", 1, false, "video"},
		{"backup.tar.gz", 1, false, "archive"}, {"swap.img", 1, false, "other"}, {"disk.img", 1, false, "archive"},
		{"app.ts", 9000, false, "source"}, {"recording.ts", 3 << 30, false, "video"}, {"index.d.mts", 400, false, "source"},
		{"run.sh", 1, true, "source"}, {"report.pdf", 1, false, "document"},
		{"app.sqlite", 1, false, "database"}, {"app.db-wal", 1, false, "database"}, {"app.sqlite3-journal", 1, false, "database"},
		{"nginx", 1, true, "program"}, {"python3.14", 1, true, "program"}, {"libc.so.6", 1, false, "program"}, {"model.gguf", 1, false, "program"},
		{"README", 1, false, "other"}, {".gitignore", 1, false, "other"}, {"trailing.", 1, false, "other"}, {"system.journal", 1, false, "other"},
	} {
		if got := fileType(tc.name, tc.size, tc.exec); got != tc.want {
			t.Errorf("%s: %s statt %s", tc.name, got, tc.want)
		}
	}
}

// volumeFixture baut Blockgeräte wie in /sys und hängt Ordner unter dir ein. Die Zeilen
// beginnen mit Kennung, Elternmount, Gerät und Ordner im Dateisystem.
func volumeFixture(t *testing.T, root, dir string, disks map[string]string, mounts ...string) []*volume {
	t.Helper()
	for path, dev := range disks { // Pfad unter /sys/devices -> Gerätenummer
		path, name := filepath.Join(root, "sys/devices", path), filepath.Base(path)
		driveFixture(t, path, map[string]string{"dev": dev})
		links := []string{"sys/class/block/" + name, "sys/dev/block/" + dev}
		if _, err := os.Stat(filepath.Dir(path) + "/dev"); err != nil {
			links = append(links, "sys/block/"+name)
		}
		for _, link := range links {
			link = filepath.Join(root, link)
			if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path, link); err != nil {
				t.Fatal(err)
			}
		}
	}
	info := ""
	for _, line := range mounts {
		f := strings.Fields(line) // id parent dev root path fstype source
		f[4] = filepath.Join(dir, f[4])
		info += fmt.Sprintf("%s %s %s %s %s rw shared:1 - %s %s rw\n", f[0], f[1], f[2], f[3], f[4], f[5], f[6])
	}
	driveFixture(t, root, map[string]string{"proc/self/mountinfo": info, "proc/sys/kernel/random/boot_id": "boot"})
	return readVolumes(root)
}

func TestVolumes(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	for _, path := range []string{"nix/store", "srv/copy", "boot", "media/disk", "media/nas", "pool", "home", "vm", "iscsi", "fabric", "sub", "mixed", "clone", "other"} {
		if err := os.MkdirAll(filepath.Join(dir, path), 0755); err != nil {
			t.Fatal(err)
		}
	}
	driveFixture(t, dir, map[string]string{"etc/hosts": ""})
	disk := func(name, rotational string) {
		driveFixture(t, root, map[string]string{"sys/devices/" + name + "/queue/rotational": rotational})
	}
	disk("pci/sda", "0")
	disk("pci/sdb", "1")
	disk("pci/sdc", "0")
	disk("host/session3/sdd", "0")
	disk("fabrics/nvme1n1", "0")
	driveFixture(t, root, map[string]string{
		"sys/devices/pci/sda/sda1/partition": "1", "sys/devices/pci/sda/sda2/partition": "2", "sys/devices/pci/sda/sda3/partition": "3",
		"sys/devices/pci/sda/sda4/partition": "4", "sys/devices/pci/sda/sda5/partition": "5", "sys/devices/pci/sda/sda6/partition": "6",
		"sys/devices/pci/sdb/sdb1/partition": "1", "sys/devices/pci/sdb/sdb2/partition": "2", "sys/devices/pci/sdc/sdc1/partition": "1",
		"sys/devices/virtual/dm-0/slaves/sda3/x": "", "sys/devices/virtual/dm-0/slaves/sdb1/x": "",
		"sys/devices/fabrics/nvme1n1/device/nvme1/transport": "tcp",
		"sys/fs/btrfs/uuid-1/devices/sdc1":                   "",
		"sys/fs/btrfs/uuid-2/devices/sda4":                   "", "sys/fs/btrfs/uuid-2/devices/sdb2": "",
		"run/udev/data/b8:1": "E:ID_FS_TYPE=ext4\nE:ID_FS_UUID=1234-abcd\n",
		"run/udev/data/b8:2": "E:ID_FS_UUID=5678\n", "run/udev/data/b8:5": "E:ID_FS_UUID=5678\n", // geklont
	})
	list := volumeFixture(t, root, dir, map[string]string{
		"pci/sda": "8:0", "pci/sda/sda1": "8:1", "pci/sda/sda2": "8:2", "pci/sda/sda3": "8:3", "pci/sda/sda4": "8:4", "pci/sda/sda5": "8:5", "pci/sda/sda6": "8:6",
		"pci/sdb": "8:16", "pci/sdb/sdb1": "8:17", "pci/sdb/sdb2": "8:18", "pci/sdc": "8:32", "pci/sdc/sdc1": "8:33",
		"host/session3/sdd": "8:48", "fabrics/nvme1n1": "259:5", "virtual/dm-0": "252:0", "virtual/loop0": "7:0",
	},
		"20 1 8:1 / / ext4 /dev/sda1",
		"21 20 8:1 /nix/store /nix/store ext4 /dev/sda1",
		"22 20 8:1 /var /srv/copy ext4 /dev/sda1",
		"23 20 8:1 /etc/hosts /etc/hosts ext4 /dev/sda1", // einzelne Datei
		"24 20 8:2 / /boot vfat /dev/sda2",
		"25 20 8:5 / /clone ext4 /dev/sda5",
		"26 20 252:0 / /pool xfs /dev/mapper/data",         // LVM über SSD und HDD
		"27 20 0:30 /@home /home btrfs /dev/sdc1",          // Subvolumes eines Dateisystems
		"28 20 0:30 /@vm /vm btrfs /dev/sdc1",              // noch eines
		"29 20 0:31 / /mixed btrfs /dev/sda4",              // die HDD sdb2 nennt nur sysfs
		"30 20 0:32 / /other bcachefs /dev/sda6",           // weitere Laufwerke unbekannt
		"31 20 7:0 / /media/disk squashfs /dev/loop0",      // Abbild in einer Datei
		"32 20 0:50 / /media/nas cifs //nas.example/share", // Netzlaufwerk
		"33 20 8:48 / /iscsi ext4 /dev/sdd",
		"34 20 259:5 / /fabric ext4 /dev/nvme1n1", // NVMe über TCP
	)
	want := map[string]struct {
		drives       []string
		awake, modes bool
		paths        []string
	}{
		"1234-abcd": {[]string{"sda"}, true, true, []string{"", "srv/copy", "nix/store"}},
		"5678 sda2": {[]string{"sda"}, true, false, []string{"boot"}},
		"5678 sda5": {[]string{"sda"}, true, true, []string{"clone"}},
		"dm-0 boot": {[]string{"sda", "sdb"}, false, true, []string{"pool"}},
		"sdc1 boot": {[]string{"sdc"}, true, true, []string{"vm", "home"}},
		"sda4 boot": {[]string{"sda", "sdb"}, false, true, []string{"mixed"}},
		"sda6 boot": {[]string{"sda"}, false, true, []string{"other"}},
	}
	if len(list) != len(want) {
		t.Errorf("%d Dateisysteme statt %d", len(list), len(want))
	}
	for _, v := range list {
		w, paths := want[v.key], []string{}
		for _, m := range v.mounts {
			rel, _ := filepath.Rel(dir, m.path)
			paths = append(paths, strings.TrimPrefix(rel, "."))
		}
		if !reflect.DeepEqual(v.drives, w.drives) || v.awake != w.awake || v.modes != w.modes || !reflect.DeepEqual(paths, w.paths) || !v.points[filepath.Join(dir, "media/nas")] {
			t.Errorf("%s: %v awake=%v modes=%v %q", v.key, v.drives, v.awake, v.modes, paths)
		}
	}
}

// Über oder vor einem lokalen Mount kann ein Netzlaufwerk liegen. Dann darf ihn niemand
// ansehen, schon der Weg dorthin fragt den Server.
func TestReachableVolumes(t *testing.T) {
	const system, data = "1 0 8:0 / / ext4 /dev/sda", "2 1 8:16 / /mnt/data ext4 /dev/sdb"
	disks := map[string]string{"pci/sda": "8:0", "pci/sdb": "8:16"}
	for name, tc := range map[string]struct {
		lines []string
		want  int
	}{
		"frei":                {[]string{system, data}, 2},
		"verdeckt":            {[]string{system, data, "3 2 0:40 / /mnt/data nfs4 nas:/data"}, 1},
		"darüber":             {[]string{system, data, "3 1 0:40 / /mnt nfs4 nas:/data"}, 1},
		"darunter":            {[]string{system, "3 1 0:40 / /mnt nfs4 nas:/data", "2 3 8:16 / /mnt/data ext4 /dev/sdb"}, 1},
		"unter FUSE":          {[]string{system, "3 1 0:40 / /mnt fuse.sshfs /dev/fuse", "2 3 8:16 / /mnt/data ext4 /dev/sdb"}, 1},
		"unter tmpfs":         {[]string{system, "3 1 0:40 / /mnt tmpfs tmpfs", "2 3 8:16 / /mnt/data ext4 /dev/sdb"}, 2},
		"ähnlicher Name":      {[]string{system, data, "3 1 0:40 / /mnt/dat nfs4 nas:/data"}, 2},
		"autofs, Netz":        {[]string{system, "2 1 0:41 / /mnt/data autofs systemd-1", "3 2 0:40 / /mnt/data cifs //nas/data"}, 1},
		"autofs, lokal":       {[]string{system, "3 1 0:41 / /mnt/data autofs systemd-1", "2 3 8:16 / /mnt/data ext4 /dev/sdb"}, 2},
		"Ordner auf sich":     {[]string{system, data, "3 1 8:0 /mnt /mnt ext4 /dev/sda", "4 3 8:16 / /mnt/data ext4 /dev/sdb"}, 2},
		"Ordner, ohne Platte": {[]string{system, data, "3 1 8:0 /mnt /mnt ext4 /dev/sda"}, 1},
		"nur System":          {[]string{system}, 1},
	} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "mnt/data"), 0755); err != nil {
			t.Fatal(err)
		}
		if list := volumeFixture(t, t.TempDir(), dir, disks, tc.lines...); len(list) != tc.want {
			t.Errorf("%s: %d Dateisysteme statt %d", name, len(list), tc.want)
		}
	}
}

func TestParseMounts(t *testing.T) {
	list := parseMounts("40 1 0:50 / /mnt/Mein\u00a0NAS\u3000neu\\040a rw,relatime shared:7 - cifs //nas/a\\040b rw\nkaputt\n")
	if want := (mount{"40", "1", "0:50", "/", "/mnt/Mein\u00a0NAS\u3000neu a", "cifs", "//nas/a b"}); len(list) != 1 || list[0] != want {
		t.Errorf("%q", list)
	}
}

func blocks(t *testing.T, path string) int64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return int64(st.Blocks) * 512
}

func TestCountTypes(t *testing.T) {
	dir := t.TempDir()
	body := strings.Repeat("x", 20000)
	driveFixture(t, dir, map[string]string{
		"a/one.png": body, "a/two.JPG": body, "a/b/three.mp4": body, "a/b/four.go": body, "a/b/five": body, "tool": body,
		"locked/secret.zip": body, "other-mount/film.mkv": body,
	})
	for _, err := range []error{
		os.Link(filepath.Join(dir, "a/one.png"), filepath.Join(dir, "a/b/link.png")), // dieselbe Datei, nur einmal belegt
		os.Symlink(filepath.Join(dir, "a/b/three.mp4"), filepath.Join(dir, "again.mp4")),
		os.Symlink(dir, filepath.Join(dir, "a/loop")),
		os.Truncate(filepath.Join(dir, "a/b/four.go"), 1<<30), // lang, aber fast nichts belegt
		os.Chmod(filepath.Join(dir, "tool"), 0700),
		os.Chmod(filepath.Join(dir, "locked"), 0),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	defer os.Chmod(filepath.Join(dir, "locked"), 0700)
	v := &volume{modes: true, mounts: []mount{{path: dir}}, points: map[string]bool{filepath.Join(dir, "other-mount"): true}}
	got := v.count(context.Background()).Groups
	size := func(names ...string) (sum int64) {
		for _, name := range names {
			sum += blocks(t, filepath.Join(dir, name))
		}
		return sum
	}
	want := map[string]typeSum{
		"image": {3, size("a/one.png", "a/two.JPG")}, "video": {1, size("a/b/three.mp4")}, "source": {1, size("a/b/four.go")},
		"program": {1, size("tool")}, "audio": {}, "archive": {}, "document": {}, "database": {},
		"other": {1, size("a/b/five", "", "a", "a/b", "locked", "again.mp4", "a/loop")},
	}
	if os.Getuid() == 0 { // root liest auch gesperrte Ordner
		want["archive"] = typeSum{1, size("locked/secret.zip")}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	// Weitere Mounts desselben Dateisystems: schon gesehen, doppelt, und hinter einem Einhängepunkt.
	v.mounts = append(v.mounts, mount{path: filepath.Join(dir, "a/b")}, mount{path: dir + "/"})
	if got := v.count(context.Background()).Groups; !reflect.DeepEqual(got, want) {
		t.Errorf("Bind-Mounts doppelt gezählt: %v", got)
	}
	v.mounts = append(v.mounts, mount{path: filepath.Join(dir, "other-mount")})
	if got := v.count(context.Background()).Groups; got["video"].Files != 2 || got["image"] != want["image"] {
		t.Errorf("verdeckter Ordner fehlt: %v", got)
	}
	v.modes = false
	if got := v.count(context.Background()).Groups; got["program"].Files != 0 || got["other"].Files != 2 {
		t.Error("Ausführungsrecht zählt ohne echte Rechte")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := v.count(ctx).Groups["image"]; got.Files != 0 {
		t.Error("Abbruch wirkt nicht")
	}
}

func waitForTypes(t *testing.T, c *typeCounter) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		c.mu.Lock()
		running := c.running
		c.mu.Unlock()
		if !running {
			return
		}
	}
	t.Fatal("Zählung endet nicht")
}

func TestTypeCounter(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir := t.TempDir()
	driveFixture(t, dir, map[string]string{"ssd/private-name.mkv": "film", "ssd/private-list.sqlite": "data", "hdd/song.flac": "song"})
	ssd := &volume{key: "a", drives: []string{"sda"}, awake: true, mounts: []mount{{path: filepath.Join(dir, "ssd")}}}
	hdd := &volume{key: "b", drives: []string{"sdb", "sdd"}, mounts: []mount{{path: filepath.Join(dir, "hdd")}}}
	raid := &volume{key: "c", drives: []string{"sdc", "sdd"}, awake: true, mounts: []mount{{path: filepath.Join(dir, "ssd")}}}
	drives := func() []drive {
		return []drive{{Name: "sda", Kind: "SSD"}, {Name: "sdb", Kind: "HDD"}, {Name: "sdc", Kind: "SSD"}, {Name: "sdd", Kind: "SSD"}, {Name: "sde"}}
	}
	states := func(list []drive) (s string) {
		for _, d := range list {
			s += d.Types.State + ","
		}
		return s
	}
	var reads atomic.Int32
	release := make(chan struct{})
	start := func(all bool) *typeCounter {
		c := newTypeCounter(context.Background(), all)
		c.read = func() []*volume {
			reads.Add(1)
			<-release
			return []*volume{ssd, hdd, raid}
		}
		return c
	}
	later := func(c *typeCounter) { c.looked = time.Now().Add(-2 * time.Minute) }

	// Viele gleichzeitige Abrufe, ein Lauf. Auch wenn er hängt, wartet niemand auf ihn.
	c := start(false)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list := drives()
			if !c.fill(list) || states(list) != "counting,skipped,counting,counting,skipped," {
				t.Error("erster Abruf:", states(list))
			}
		}()
	}
	wg.Wait()
	close(release)
	waitForTypes(t, c)
	list := drives()
	if c.fill(list) || states(list) != ",skipped,,,none," || reads.Load() != 3 { // zwei Dateisysteme, dann nichts mehr fällig
		t.Fatal("ein Lauf ohne HDD:", states(list), reads.Load())
	}
	if a := list[0].Types; a.Groups["video"].Files != 1 || a.Groups["database"].Files != 1 || a.Shared || a.At == 0 {
		t.Error("Summen fehlen:", a)
	}
	if !list[2].Types.Shared || !reflect.DeepEqual(list[2].Types, list[3].Types) {
		t.Error("Verbund nicht gekennzeichnet")
	}

	// Ein Neustart zählt nicht neu, erst nach einem Tag. Bis dahin bleibt der alte Stand sichtbar.
	info, err := os.Stat(c.path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("Cache fehlt oder ist für andere lesbar:", err)
	}
	at := c.results[ssd.key].At
	c = start(false)
	c.fill(nil) // schon der erste Abruf sieht nach, auch bevor die Laufwerke bekannt sind
	waitForTypes(t, c)
	if list := drives(); c.fill(list) || reads.Load() != 4 || states(list) != ",skipped,,,none," || list[0].Types.At != at {
		t.Fatal("nach dem Neustart neu gezählt")
	}
	c.results["verschwunden"] = fileTypes{At: 1}
	for _, age := range []time.Duration{typesEvery - time.Minute, typesEvery + time.Minute, -time.Hour} {
		old := c.results[ssd.key]
		old.At = time.Now().Add(-age).UnixMilli()
		c.results[ssd.key] = old
		later(c)
		list := drives()
		if c.fill(list); list[0].Types.At != old.At {
			t.Error("alter Stand nicht sichtbar")
		}
		waitForTypes(t, c)
		if due := age != typesEvery-time.Minute; (c.results[ssd.key].At != old.At) != due {
			t.Errorf("Alter %v: fällig=%v", age, !due)
		}
	}
	if _, left := c.results["verschwunden"]; left {
		t.Error("altes Ergebnis bleibt für immer im Cache")
	}

	// HDDs nur mit der Startoption.
	c = start(true)
	c.fill(nil)
	waitForTypes(t, c)
	if list := drives(); c.fill(list) || states(list) != ",,,,none," || list[1].Types.Groups["audio"].Files != 1 || list[3].Types.Groups["audio"].Files != 1 || list[3].Types.Groups["video"].Files != 1 {
		t.Error("HDD nicht gezählt oder nicht addiert:", states(list))
	}

	// Ohne lesbaren Cache beginnt alles von vorn, nach dem Beenden startet nichts mehr.
	if err := os.WriteFile(c.path, []byte(`{"a":{"at":"x"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c := newTypeCounter(ctx, false); len(c.results) != 0 || c.fill(drives()) {
		t.Error("defekter Cache oder Lauf nach dem Ende")
	}
}

// Ohne Anmeldung sieht jeder diese Antwort: nur Summe und Anzahl je Gruppe.
func TestTypesPrivacy(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dir := filepath.Join(t.TempDir(), "private-folder")
	driveFixture(t, dir, map[string]string{"private-film.mkv": "x", "private-note.secretext": "x"})
	v := &volume{key: "private-id", drives: []string{"sda"}, awake: true, mounts: []mount{{path: dir, source: "/dev/private"}}}
	c := newTypeCounter(context.Background(), false)
	c.read = func() []*volume { return []*volume{v} }
	reader := &driveReader{updated: time.Now(), list: []drive{{Name: "sda", Kind: "SSD"}}, types: c}
	get := func() string {
		w := httptest.NewRecorder()
		reader.ServeHTTP(w, httptest.NewRequest("GET", "/api/drives", nil))
		return w.Body.String()
	}
	if body := get(); !strings.Contains(body, `"pending":true`) || !strings.Contains(body, `"state":"counting"`) {
		t.Fatal(body)
	}
	waitForTypes(t, c)
	body := get()
	var answer struct {
		Pending bool
		Drives  []struct{ Types map[string]any }
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Pending || len(answer.Drives) != 1 {
		t.Fatal(err, body)
	}
	for key, value := range answer.Drives[0].Types {
		switch key {
		case "at", "locked":
		case "groups":
			for group, sum := range value.(map[string]any) {
				if _, known := typeExtensions[group]; !known && group != "other" || len(sum.(map[string]any)) != 2 {
					t.Error("unerwartete Gruppe", group, sum)
				}
			}
		default:
			t.Error("unerwartetes Feld", key)
		}
	}
	cache, _ := os.ReadFile(c.path)
	for _, word := range []string{"private-folder", "film", "mkv", "secretext", "/dev/"} {
		if strings.Contains(body, word) || strings.Contains(string(cache), word) || strings.Contains(body, "private-id") {
			t.Errorf("%q verlässt den Scan", word)
		}
	}
}
