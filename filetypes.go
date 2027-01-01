package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Hier steht, wie viel Platz welche Dateitypen je Laufwerk belegen. Gelesen werden nur
// Metadaten, zugeordnet wird nach Endung und Ausführungsrecht, also nur ungefähr. Weil
// die Seite keine Anmeldung hat, verlassen allein Summe und Anzahl je Gruppe den Scan,
// nie Namen, Pfade oder Endungen.

// typesEvery ist der Mindestabstand zweier Zählungen, auch über Neustarts hinweg.
const typesEvery = 24 * time.Hour

// Programme umfassen auch andere Binärdaten wie KI-Modelle, Archive auch Pakete und
// Abbilder von Datenträgern. Alles Übrige gehört zur Gruppe "other".
var typeExtensions = map[string]string{
	"image": "svg svgz png apng jpg jpeg jpe jfif gif webp avif heic heif jxl jp2 bmp tif tiff ico icns cur tga " +
		"psd psb xcf kra ai eps exr hdr dng cr2 cr3 nef arw orf rw2 raf pef srw xpm ppm pgm pbm",
	"audio": "mp3 flac ogg oga opus m4a m4b aac wav wma aif aiff mid midi ape wv mka ac3 dts amr caf dsf",
	"video": "mkv mp4 m4v avi mov webm wmv flv mpg mpeg m2ts vob ogv 3gp asf rmvb mxf y4m",
	"program": "so a o ko lo exe dll sys msi bin elf efi appimage pyc pyo pyd wasm node class dex odex oat vdex beam " +
		"rlib rmeta dylib obj lib pdb gch pch syso fw dat pak mo qm gguf ggml safetensors onnx pt pth ckpt tflite h5 npy npz pkl",
	"archive": "zip tar gz tgz bz2 tbz tbz2 xz txz zst tzst lz lz4 lzma lzo br z 7z rar cab arj cpio deb rpm apk ipa snap flatpak " +
		"jar war ear aar whl egg gem crate nupkg vsix xpi crx asar pack iso img raw dmg vhd vhdx vdi vmdk qcow qcow2 ova wim squashfs",
	"source": "go mod c h cc cpp cxx hh hpp hxx inc inl rs zig m mm swift kt kts java scala groovy gradle clj erl hrl ex exs hs lhs ml mli fs el lisp jl r " +
		"pl pm tcl lua rb erb php py pyi pyx ipynb js mjs cjs jsx ts mts cts tsx vue svelte astro html htm xhtml css scss sass less " +
		"json json5 jsonc map xml xsl xslt xsd dtd yaml yml toml ini cfg conf cmake mk ac am in m4 bzl gn gni nix tf hcl diff patch po pot " +
		"sh bash zsh fish ps1 bat cmd awk sql graphql gql proto thrift asm s ld f f90 cs vb dart glsl vert frag wgsl hlsl cl cu",
	"document": "pdf ps djvu xps epub mobi azw3 fb2 cbz cbr doc docx docm dot dotx rtf odt ott xls xlsx xlsm xlsb ods numbers csv tsv " +
		"ppt pptx ppsx odp odg vsd vsdx txt text md mdx markdown rst adoc org tex bib eml mbox pst ics vcf",
	"database": "db db3 sqlite sqlite3 mdb accdb dbf ibd frm myd myi mai mad ldb sst wt rdb aof kdbx duckdb parquet arrow mdf ldf wal",
}

// typeOf ordnet jeder bekannten Endung ihre Gruppe zu.
var typeOf = func() map[string]string {
	all := map[string]string{}
	for group, list := range typeExtensions {
		for _, ext := range strings.Fields(list) {
			all[ext] = group
		}
	}
	return all
}()

func fileType(name string, size int64, executable bool) string {
	name = strings.ToLower(name)
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	for _, side := range []string{"-wal", "-shm", "-journal"} { // SQLite legt daneben etwa app.db-wal an
		ext = strings.TrimSuffix(ext, side)
	}
	switch group := typeOf[ext]; {
	case (ext == "ts" || ext == "mts") && size >= 16<<20: // so groß ist kein TypeScript, sondern eine Aufnahme
		return "video"
	case name == "swap.img": // Auslagerungsdatei von Ubuntu, kein Abbild eines Datenträgers
		return "other"
	case group != "":
		return group
	case executable, strings.Contains(name, ".so."): // z.B. libc.so.6
		return "program"
	}
	return "other"
}

type typeSum struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// fileTypes geht an den Browser und je Dateisystem in den Cache.
type fileTypes struct {
	State  string             `json:"state,omitempty"`  // leer = gezählt, sonst "counting", "skipped" oder "none"
	At     int64              `json:"at,omitempty"`     // Ende der Zählung in ms
	Shared bool               `json:"shared,omitempty"` // Dateisystem liegt auf mehreren Laufwerken
	Locked int64              `json:"locked"`           // belegt, aber ohne root nicht zuzuordnen
	Groups map[string]typeSum `json:"groups,omitempty"`
}

func (t fileTypes) due(now time.Time) bool {
	age := now.Sub(time.UnixMilli(t.At))
	return age < 0 || age >= typesEvery // negativ nach einer Uhrkorrektur
}

// ---------------------------------------------------------------- Dateisysteme

// volume ist ein eingehängtes Dateisystem auf lokalen Laufwerken.
type volume struct {
	key    string          // bleibt auch nach einem Neustart des Servers gleich
	name   string          // Kernelname des Blockgeräts
	drives []string        // Kernelnamen der Laufwerke, bei RAID oder LVM auch mehrere
	awake  bool            // nur SSDs, das Zählen kann keine schlafende Platte wecken
	modes  bool            // das Ausführungsrecht stammt von der Datei, nicht vom Treiber
	mounts []mount         // der größte Ausschnitt zuerst
	points map[string]bool // alle Einhängepunkte, dort beginnt etwas anderes
}

// readVolumes sucht Dateisysteme auf lokalen Blockgeräten. Netzlaufwerke werden nicht
// einmal angesehen: Ein hängender Server hielte den Scan an.
func readVolumes(root string) (list []*volume) {
	mounts := parseMounts(readString(root + "/proc/self/mountinfo"))
	byID, points := map[string]mount{}, map[string]bool{}
	for _, m := range mounts {
		byID[m.id], points[m.path] = m, true
	}
	// Führt der Pfad wirklich zu diesem Mount, und das nur durch lokale Dateisysteme? Auf
	// jeder Stufe kann etwas anderes davor eingehängt sein, womöglich aus dem Netz.
	reachable := func(m mount) bool {
		before := func(n mount) bool { return n.parent == m.id && n.path == m.path }
		for !slices.ContainsFunc(mounts, before) {
			child, parent := m, byID[m.parent]
			if parent.id == "" || parent.id == child.id {
				return true
			}
			if !parent.local() {
				return false
			}
			before = func(n mount) bool { return n.parent == parent.id && n.id != child.id && within(child.path, n.path) }
			m = parent
		}
		return false
	}
	slices.SortStableFunc(mounts, func(a, b mount) int {
		return cmp.Or(len(a.root)-len(b.root), len(a.path)-len(b.path))
	})
	byDev, keys := map[string]*volume{}, map[string]int{}
	for _, m := range mounts {
		if !strings.HasPrefix(m.source, "/dev/") || !reachable(m) {
			continue
		}
		v := byDev[m.dev]
		if v == nil {
			if v = newVolume(root, m); v == nil {
				continue
			}
			v.points = points
		}
		if st, err := os.Stat(m.path); err != nil || !st.IsDir() {
			continue // Docker bindet auch einzelne Dateien wie /etc/hosts ein
		}
		if v.mounts = append(v.mounts, m); len(v.mounts) == 1 {
			byDev[m.dev] = v
			list = append(list, v)
			keys[v.key]++
		}
	}
	for _, v := range list {
		if keys[v.key] > 1 { // geklonte Dateisysteme haben dieselbe Kennung
			v.key += " " + v.name
		}
	}
	return list
}

// local heißt: Ein Weg durch dieses Dateisystem wartet nie auf einen Server.
func (m mount) local() bool {
	if strings.HasPrefix(m.source, "/dev/") {
		return m.fstype != "fuse" && !strings.HasPrefix(m.fstype, "fuse.")
	}
	return slices.Contains([]string{"rootfs", "ramfs", "tmpfs", "devtmpfs", "overlay", "aufs", "zfs", "ubifs", "autofs"}, m.fstype)
}

// newVolume ordnet ein Dateisystem seinen Laufwerken zu, nil heißt: nicht lokal.
func newVolume(root string, m mount) *volume {
	v := &volume{name: filepath.Base(m.source), awake: true}
	if link, err := os.Readlink(root + "/sys/dev/block/" + m.dev); err == nil {
		v.name = filepath.Base(link)
	} else if real, err := filepath.EvalSymlinks(m.source); err == nil {
		v.name = filepath.Base(real)
	}
	members := []string{v.name}
	if strings.HasPrefix(m.dev, "0:") {
		// Btrfs hat eine eigene Gerätenummer und nennt nur eines seiner Geräte, sysfs kennt
		// alle. Bei anderen solchen Dateisystemen bleibt offen, ob eine HDD dazugehört.
		found, _ := filepath.Glob(root + "/sys/fs/btrfs/*/devices/" + v.name)
		v.awake = len(found) == 1
		for _, path := range found {
			devices, _ := os.ReadDir(filepath.Dir(path))
			for _, device := range devices {
				members = append(members, device.Name())
			}
		}
	}
	for _, name := range members {
		v.drives = append(v.drives, drivesBelow(root, name)...)
	}
	if len(v.drives) == 0 {
		return nil
	}
	slices.Sort(v.drives)
	v.drives = slices.Compact(v.drives)
	for _, drive := range v.drives {
		dir := root + "/sys/block/" + drive
		if !diskName.MatchString(drive) || fromNetwork(dir) {
			return nil
		}
		v.awake = v.awake && readString(dir+"/queue/rotational") == "0"
	}
	// Ohne Kennung des Dateisystems gilt das Ergebnis nur bis zum Neustart des Servers.
	v.key = v.name + " " + readString(root+"/proc/sys/kernel/random/boot_id")
	dev := readString(root + "/sys/class/block/" + v.name + "/dev")
	for _, line := range strings.Split(readString(root+"/run/udev/data/b"+dev), "\n") {
		if uuid, ok := strings.CutPrefix(line, "E:ID_FS_UUID="); ok {
			v.key = uuid
		}
	}
	// Diese Dateisysteme kennen kein Ausführungsrecht, meist gilt es dort für jede Datei.
	v.modes = !slices.Contains([]string{"vfat", "msdos", "exfat", "ntfs", "ntfs3", "fuseblk"}, m.fstype)
	return v
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// drivesBelow führt ein Blockgerät durch LVM, Verschlüsselung und RAID auf seine Laufwerke zurück.
func drivesBelow(root, name string) (drives []string) {
	dir, err := filepath.EvalSymlinks(root + "/sys/class/block/" + name)
	if err != nil {
		return nil
	}
	if _, err := os.Stat(dir + "/partition"); err == nil {
		dir = filepath.Dir(dir)
	}
	below, _ := os.ReadDir(dir + "/slaves")
	if len(below) == 0 {
		return []string{filepath.Base(dir)}
	}
	for _, member := range below {
		drives = append(drives, drivesBelow(root, member.Name())...)
	}
	return drives
}

var iscsiPath = regexp.MustCompile(`/session[0-9]+/`)

// fromNetwork erkennt Laufwerke, die per iSCSI oder NVMe-oF aus dem Netz kommen.
func fromNetwork(dir string) bool {
	if real, _ := filepath.EvalSymlinks(dir); iscsiPath.MatchString(real) {
		return true
	}
	for _, pattern := range []string{"/device/transport", "/device/nvme*/transport"} {
		paths, _ := filepath.Glob(dir + pattern)
		for _, path := range paths {
			if slices.Contains([]string{"tcp", "rdma", "fc"}, readString(path)) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------- Zählen

// inode erkennt einen Ordner wieder, egal über welchen Pfad.
type inode struct{ dev, ino uint64 }

// typeScan läuft durch ein Dateisystem. Ordner, Links und Ähnliches belegen auch Platz,
// sie zählen ohne Anzahl zu "other".
type typeScan struct {
	ctx    context.Context
	modes  bool
	uid    uint32
	dev    uint64
	sums   map[string]typeSum
	roots  map[inode]bool // oberste Ordner der Mounts, true = schon gezählt
	points map[string]bool
	read   time.Time // so alt ist points
}

func (v *volume) count(ctx context.Context) fileTypes {
	s := typeScan{ctx: ctx, modes: v.modes, uid: uint32(os.Getuid()), sums: map[string]typeSum{"other": {}},
		roots: map[inode]bool{}, points: map[string]bool{}, read: time.Now()}
	for group := range typeExtensions {
		s.sums[group] = typeSum{}
	}
	maps.Copy(s.points, v.points)
	tops := make([]syscall.Stat_t, len(v.mounts))
	for i, m := range v.mounts {
		if syscall.Lstat(m.path, &tops[i]) == nil {
			s.roots[inode{uint64(tops[i].Dev), uint64(tops[i].Ino)}] = false
		}
	}
	// Ein Bind-Mount zeigt oft nur einen Ordner, an dem der Scan schon vorbeikam. Liegt der
	// dort verdeckt oder gesperrt, ist der Bind-Mount der einzige Weg zu ihm.
	for i, m := range v.mounts {
		if done, known := s.roots[inode{uint64(tops[i].Dev), uint64(tops[i].Ino)}]; known && !done {
			s.dev = uint64(tops[i].Dev)
			s.folder(m.path, &tops[i])
		}
	}
	t := fileTypes{At: time.Now().UnixMilli(), Groups: s.sums}
	var fs syscall.Statfs_t
	if len(v.mounts) > 0 && syscall.Statfs(v.mounts[0].path, &fs) == nil {
		t.Locked = int64(fs.Blocks-fs.Bfree) * int64(fs.Bsize)
		for _, sum := range s.sums {
			t.Locked -= sum.Bytes
		}
		// Komprimiert oder mehrfach genutzt kann weniger belegt sein, als die Dateien groß sind.
		t.Locked = max(0, t.Locked)
	}
	return t
}

func (s *typeScan) add(group string, files, bytes int64) {
	sum := s.sums[group]
	s.sums[group] = typeSum{sum.Files + files, sum.Bytes + bytes}
}

func (s *typeScan) folder(path string, st *syscall.Stat_t) {
	id := inode{uint64(st.Dev), uint64(st.Ino)}
	if _, top := s.roots[id]; top {
		s.roots[id] = true
	}
	s.add("other", 0, int64(st.Blocks)*512)
	flags := os.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW
	if st.Uid == s.uid {
		flags |= syscall.O_NOATIME // lässt die Zugriffszeit stehen, erlaubt nur bei eigenen Ordnern
	}
	dir, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return // gesperrt, der Inhalt fehlt in den Summen
	}
	defer dir.Close()
	// Ein Lauf kann lange dauern. Was unterdessen eingehängt wird, bleibt nach spätestens
	// einer Sekunde ebenfalls außen vor.
	if now := time.Now(); now.Sub(s.read) > time.Second {
		s.read = now
		for _, m := range parseMounts(readString("/proc/self/mountinfo")) {
			s.points[m.path] = true
		}
	}
	for s.ctx.Err() == nil {
		names, err := dir.Readdirnames(256) // in Stücken, auch ein riesiger Ordner bleibt so klein im RAM
		for _, name := range names {
			s.entry(filepath.Join(path, name), name)
		}
		if err != nil {
			return
		}
	}
}

func (s *typeScan) entry(path, name string) {
	var st syscall.Stat_t
	// Ein anderes Gerät ist auch ein Btrfs-Subvolume. Es kann ein Snapshot sein, dessen Daten
	// schon gezählt sind, deshalb zählt es nur mit eigenem Mount.
	if s.points[path] || syscall.Lstat(path, &st) != nil || uint64(st.Dev) != s.dev {
		return
	}
	bytes := int64(st.Blocks) * 512 // belegt, nicht die Länge: Dateien können Lücken haben
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		s.folder(path, &st)
	case syscall.S_IFREG:
		// Hardlinks teilen sich den Platz, so braucht es keine Liste der schon gezählten.
		s.add(fileType(name, st.Size, s.modes && st.Mode&0o111 != 0), 1, bytes/max(1, int64(st.Nlink)))
	default:
		s.add("other", 0, bytes)
	}
}

// typeCounter zählt, wenn jemand die Laufwerke ansieht und das letzte Ergebnis zu alt
// ist. Alle Besucher teilen sich einen Lauf und dessen Ergebnis.
type typeCounter struct {
	ctx  context.Context
	all  bool   // auch HDDs und Laufwerke unbekannter Bauart
	path string // Cache, leer = nur im RAM
	read func() []*volume

	mu      sync.Mutex
	running bool
	looked  time.Time // Ende des letzten Laufs, danach ist volumes höchstens so alt
	volumes []*volume
	results map[string]fileTypes // nach volume.key
}

func newTypeCounter(ctx context.Context, all bool) *typeCounter {
	c := &typeCounter{ctx: ctx, all: all, read: func() []*volume { return readVolumes("") }}
	if dir, err := os.UserCacheDir(); err == nil {
		c.path = filepath.Join(dir, "lildashboard", "filetypes.json")
	}
	b, _ := os.ReadFile(c.path)
	if json.Unmarshal(b, &c.results) != nil || c.results == nil {
		c.results = map[string]fileTypes{}
	}
	return c
}

func (c *typeCounter) allowed(v *volume) bool { return v.awake || c.all }

// fill ergänzt die Laufwerke um ihre Summen. Höchstens einmal je Minute sieht dazu ein Lauf
// im Hintergrund nach den Dateisystemen und zählt, was fällig ist. Auf ihn wartet hier
// niemand. counting heißt, dass er noch nicht fertig ist.
func (c *typeCounter) fill(list []drive) (counting bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && time.Since(c.looked) >= time.Minute && c.ctx.Err() == nil {
		c.running = true
		go c.run()
	}
	for i := range list {
		t := fileTypes{State: "none"}
		if c.looked.IsZero() && c.volumes == nil { // noch kein Blick auf die Dateisysteme
			if t.State = "counting"; !c.all && list[i].Kind != "SSD" {
				t.State = "skipped"
			}
		}
		for _, v := range c.volumes {
			if !slices.Contains(v.drives, list[i].Name) {
				continue
			}
			if !c.allowed(v) {
				if t.State == "none" {
					t.State = "skipped"
				}
				continue
			}
			part, known := c.results[v.key]
			if !known || t.State == "counting" {
				t = fileTypes{State: "counting"}
				continue
			}
			t.add(part, len(v.drives) > 1)
		}
		list[i].Types = &t
	}
	return c.running
}

// add rechnet ein weiteres Dateisystem desselben Laufwerks dazu.
func (t *fileTypes) add(part fileTypes, shared bool) {
	if t.Groups == nil {
		*t = fileTypes{At: part.At, Groups: map[string]typeSum{}}
	}
	t.At, t.Shared, t.Locked = min(t.At, part.At), t.Shared || shared, t.Locked+part.Locked
	for group, sum := range part.Groups {
		old := t.Groups[group]
		t.Groups[group] = typeSum{old.Files + sum.Files, old.Bytes + sum.Bytes}
	}
}

// Der Hauptthread endet nie, ihn darf run deshalb nicht bremsen. So gehört er immer main.
func init() { runtime.LockOSThread() }

func (c *typeCounter) run() {
	// Beides gilt unter Linux nur für diesen Thread. Er wird nie freigegeben und endet
	// deshalb mit der Goroutine, der übrige Server läuft ungebremst weiter. Mit 19 statt 10
	// käme er unter Volllast so selten dran, dass Gos Speicherbereinigung und damit der
	// ganze Server bis zu einer Sekunde auf ihn warten müsste.
	runtime.LockOSThread()
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
	syscall.Syscall(syscall.SYS_IOPRIO_SET, 1, 0, 3<<13) // nur ungenutzte Zeit der Laufwerke (idle)
	for warned := false; ; {
		// Vor jedem Dateisystem neu lesen, inzwischen kann dort etwas anderes hängen.
		volumes := c.read()
		c.mu.Lock()
		c.volumes = volumes
		next := slices.IndexFunc(volumes, func(v *volume) bool {
			return c.allowed(v) && c.results[v.key].due(time.Now())
		})
		if next < 0 || c.ctx.Err() != nil {
			c.running, c.looked = false, time.Now()
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()

		t := volumes[next].count(c.ctx)
		if c.ctx.Err() != nil {
			continue // unvollständig
		}
		c.mu.Lock()
		c.results[volumes[next].key] = t
		maps.DeleteFunc(c.results, func(key string, t fileTypes) bool { // verschwundene Dateisysteme
			return t.due(time.Now()) && !slices.ContainsFunc(volumes, func(v *volume) bool { return v.key == key })
		})
		c.mu.Unlock()
		// Nur diese Goroutine ändert results, lesen darf sie es ohne Sperre.
		if err := saveJSON(c.path, c.results); err != nil && !warned {
			log.Printf("File type counts are only kept until the next restart: %v", err)
			warned = true
		}
	}
}

// saveJSON ersetzt die Datei in einem Schritt, ein Abbruch lässt die alte stehen.
func saveJSON(path string, v any) error {
	if path == "" {
		return errors.New("no home directory")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
