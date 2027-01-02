package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const chatFilePath = "/api/chat/files"
const mib = 1 << 20

type fileLimits struct {
	File    int64 `json:"fileMiB"`
	Session int64 `json:"sessionMiB"`
	Count   int   `json:"perMessage"`
}

var defaultFileLimits = fileLimits{64, 512, 12}
var errChatFile = errors.New("attachment unavailable")
var errFileLimit = errors.New("attachment limit reached")
var fileID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

func decodeFileLimits(raw json.RawMessage) (fileLimits, bool) {
	l := defaultFileLimits
	fields, err := strictObject(raw)
	if err != nil {
		return l, false
	}
	for k, v := range fields {
		n, ok := strictValue[int64](v)
		if !ok || n <= 0 {
			return l, false
		}
		switch k {
		case "fileMiB":
			l.File = n
		case "sessionMiB":
			l.Session = n
		case "perMessage":
			if n > 64 {
				return l, false
			}
			l.Count = int(n)
		default:
			return l, false
		}
	}
	return l, l.File <= l.Session && l.Session <= 1<<20
}

// Der Browser kennt nur zufällige Kennungen. Weder WebSocket noch HTTP nehmen
// einen Pfad oder einen vom Browser bestimmten Medientyp entgegen.
type chatFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	MIME string `json:"mime"`
	Mode string `json:"mode,omitempty"` // native, tools oder unavailable
}

type savedFile struct {
	chatFile
	Folder    string
	Inherited bool   `json:",omitempty"`
	Group     string // erste Upload-ID der Nachricht
	Reply     string // bei Antworten stattdessen der Schlüssel der Fundstelle
}

// Neue Dateien der Verzweigung bekommen wieder einen eigenen Ordner.
func fileFolder(files []savedFile) string {
	for _, a := range files {
		if !a.Inherited {
			return a.Folder
		}
	}
	return rand.Text()
}

func (f savedFile) path() string { return filepath.Join(f.Folder, f.ID, f.Name) }

type draftFile struct {
	chatFile
	device string
	until  time.Time
}

// Eigene Ablage neben chat/, damit die Sperre von Codex für Anmeldungen und
// interne Agentendaten bestehen bleibt. Nur der Chat-Hub ändert die Zuordnung
// zu Sessions. HTTP liest sie und verwaltet kurzlebige Entwürfe.
type chatFiles struct {
	dir, index string
	limits     fileLimits
	mu         sync.Mutex
	drafts     map[string]draftFile
	sessions   map[string][]savedFile
}

func openChatFiles(o chatOptions, settings *settingsStore) (*chatFiles, error) {
	base := filepath.Join(filepath.Dir(o.root), "attachments")
	if err := privateDir(base, "attachments"); err != nil {
		return nil, err
	}
	dir := filepath.Join(base, filepath.Base(o.directory()))
	if err := privateDir(dir, "attachments"); err != nil {
		return nil, err
	}
	f, err := loadChatFiles(dir)
	if err != nil {
		return nil, err
	}
	if settings != nil {
		settings.mu.Lock()
		if l := settings.state.files; l != nil {
			f.limits = *l
		}
		settings.mu.Unlock()
	}
	// Nach einem Neustart kann kein Browser mehr einen alten Entwurf senden.
	if err = os.RemoveAll(filepath.Join(dir, "draft")); err != nil {
		return nil, err
	}
	return f, os.Mkdir(filepath.Join(dir, "draft"), 0700)
}

func loadChatFiles(dir string) (*chatFiles, error) {
	f := &chatFiles{dir: dir, index: filepath.Join(dir, "index.json"), limits: defaultFileLimits, drafts: map[string]draftFile{}, sessions: map[string][]savedFile{}}
	raw, err := os.ReadFile(f.index)
	if err == nil {
		if json.Unmarshal(raw, &f.sessions) != nil || f.sessions == nil {
			return nil, errChatFile
		}
		for _, files := range f.sessions {
			for _, a := range files {
				if !fileID.MatchString(a.Folder) || !fileID.MatchString(a.ID) || a.Name != safeFileName(a.Name) || a.Size < 0 {
					return nil, errChatFile
				}
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return f, nil
}

func safeFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		if b.Len()+utf8.RuneLen(r) > 160 {
			break
		}
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("._- ", r) {
			r = '_'
		}
		b.WriteRune(r)
	}
	if s := strings.Trim(b.String(), " .-"); s != "" {
		return s
	}
	return "file"
}

// Kein Folgen von Links, auch nicht im letzten Moment oder innerhalb des
// Arbeitsordners in versteckte Verzeichnisse. O_NONBLOCK schützt vor FIFOs.
func regularFile(base, rel string) (*os.File, error) {
	if strings.HasPrefix(rel, ".") || strings.Contains(rel, "/.") {
		return nil, errChatFile
	}
	return plainFile(base, rel)
}

func plainFile(base, rel string) (*os.File, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return nil, errChatFile
	}
	fd, err := syscall.Open(base, syscall.O_CLOEXEC|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(rel, "/") {
		next, err := syscall.Openat(fd, part, syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0)
		syscall.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), rel)
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Nlink != 1 {
		f.Close()
		return nil, errChatFile
	}
	return f, nil
}

func fileMIME(name string, head []byte) string {
	const binary = "application/octet-stream"
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".svg", ".svgz", ".html", ".htm", ".xhtml", ".mhtml", ".xml":
		return binary
	}
	if bytes.Contains(bytes.ToLower(head), []byte("<svg")) {
		return binary
	}
	typ, _, _ := mime.ParseMediaType(http.DetectContentType(head))
	switch typ {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "application/pdf", "video/mp4", "video/webm", "audio/mpeg", "audio/wave", "audio/ogg", "audio/aiff", "text/plain":
		if typ == "audio/wave" {
			return "audio/wav"
		}
		if typ == "video/mp4" && ext == ".m4a" {
			return "audio/mp4"
		}
		if typ == "video/webm" && ext == ".weba" {
			return "audio/webm"
		}
		return typ
	}
	if bytes.HasPrefix(head, []byte("OggS")) {
		if ext == ".ogv" {
			return "video/ogg"
		}
		return "audio/ogg"
	}
	if bytes.HasPrefix(head, []byte("fLaC")) {
		return "audio/flac"
	}
	if len(head) > 2 && head[0] == 255 && head[1]&0xe0 == 0xe0 && ext == ".mp3" {
		return "audio/mpeg"
	}
	return binary
}

func (f *chatFiles) write(folder string, a *chatFile, src io.Reader, limit int64) error {
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join(folder, a.ID)
	if err = root.Mkdir(dir, 0700); err != nil {
		return err
	}
	out, err := root.OpenFile(filepath.Join(dir, a.Name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		a.Size, err = io.Copy(out, io.LimitReader(src, limit+1))
		if a.Size > limit {
			err = errFileLimit
		}
		if err == nil {
			var head [512]byte
			n, _ := out.ReadAt(head[:], 0)
			a.MIME = fileMIME(a.Name, head[:n])
			err = out.Sync()
		}
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		root.RemoveAll(dir)
	}
	return err
}

func (f *chatFiles) discard(id string) {
	delete(f.drafts, id)
	if root, err := os.OpenRoot(f.dir); err == nil {
		defer root.Close()
		root.RemoveAll(filepath.Join("draft", id))
	}
}

func (f *chatFiles) sweep() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, d := range f.drafts {
		if !d.until.IsZero() && time.Now().After(d.until) {
			f.discard(id)
		}
	}
}

// Auch vor dem ersten Senden sind Platz und Anzahl begrenzt. Reservieren
// unter Sperre, den möglicherweise langsamen Browser aber ohne Sperre lesen.
func (f *chatFiles) upload(s *chatServer, device string, r *http.Request) (chatFile, error) {
	name, err := url.PathUnescape(r.Header.Get("X-LilChat-Name"))
	if err != nil || name == "" || r.Header.Get("Content-Type") != "application/octet-stream" {
		return chatFile{}, errChatFile
	}
	a := chatFile{ID: rand.Text(), Name: safeFileName(name), Size: r.ContentLength}
	if a.Size < 0 || a.Size > f.limits.File*mib {
		return a, errFileLimit
	}
	f.sweep()
	f.mu.Lock()
	total := a.Size
	for _, d := range f.drafts {
		total += d.Size
	}
	if total > f.limits.Session*mib || len(f.drafts) >= f.limits.Count*chatConnCap {
		f.mu.Unlock()
		return a, errFileLimit
	}
	f.drafts[a.ID] = draftFile{chatFile: a, device: device}
	f.mu.Unlock()
	err = f.write("draft", &a, r.Body, r.ContentLength)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil || a.Size != r.ContentLength || !s.allowed(device) {
		f.discard(a.ID)
		return a, errChatFile
	}
	f.drafts[a.ID] = draftFile{a, device, time.Now().Add(time.Hour)}
	return a, nil
}

func (s *chatServer) handleFile(w http.ResponseWriter, r *http.Request) {
	id, mode := r.PathValue("id"), r.PathValue("mode")
	path := chatFilePath
	if id != "" {
		if !fileID.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		path += "/" + id
	}
	if mode != "" {
		if mode != "preview" && mode != "download" && mode != "thumbnail" {
			http.NotFound(w, r)
			return
		}
		if !s.gate.checkGet(w, r, path+"/"+mode) {
			return
		}
	} else if _, ok := s.gate.checkMutate(w, r, path); !ok {
		return
	}
	_, rec, _, ok := s.auth.signedIn(w, r)
	if !ok {
		return
	}
	if !rec.Chat {
		http.Error(w, "chat login required", 403)
		return
	}
	f := s.files
	ctl := http.NewResponseController(w)
	deadline := time.Now().Add(15 * time.Minute)
	ctl.SetWriteDeadline(deadline)
	switch r.Method {
	case "POST":
		ctl.SetReadDeadline(deadline)
		a, err := f.upload(s, rec.ID, r)
		if errors.Is(err, errFileLimit) {
			http.Error(w, "limit", 413)
			return
		}
		if err != nil {
			http.Error(w, "upload failed", 400)
			return
		}
		writeJSON(w, 201, a)
	case "DELETE":
		f.mu.Lock()
		defer f.mu.Unlock()
		if d := f.drafts[id]; d.device == rec.ID && !d.until.IsZero() {
			f.discard(id)
		}
		w.WriteHeader(204)
	default:
		f.serve(w, r, id, mode, rec.ID)
	}
}

func (f *chatFiles) lookup(id, device string) savedFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.drafts[id]; ok && d.device == device && time.Now().Before(d.until) {
		return savedFile{chatFile: d.chatFile, Folder: "draft"}
	}
	for _, files := range f.sessions {
		for _, a := range files {
			if a.ID == id {
				return a
			}
		}
	}
	return savedFile{}
}

func (f *chatFiles) serve(w http.ResponseWriter, r *http.Request, id, mode, device string) {
	a := f.lookup(id, device)
	if a.ID == "" {
		http.NotFound(w, r)
		return
	}
	file, err := regularFile(f.dir, a.path())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil || fi.Size() != a.Size {
		http.NotFound(w, r)
		return
	}
	var head [512]byte
	n, _ := file.ReadAt(head[:], 0)
	typ := fileMIME(a.Name, head[:n])
	if mode == "thumbnail" {
		if typ != a.MIME || !strings.HasPrefix(typ, "image/") {
			http.NotFound(w, r)
			return
		}
		f.serveThumbnail(w, r, a, file, fi)
		return
	}
	disp := "attachment"
	csp := "default-src 'none'; sandbox; frame-ancestors 'none'"
	if mode == "preview" && typ == a.MIME && typ != "application/octet-stream" {
		disp = "inline"
		if typ == "text/plain" {
			typ += "; charset=utf-8"
		}
		if typ == "application/pdf" {
			csp = "default-src 'none'; object-src 'self'; frame-ancestors 'self'"
		}
	} else {
		typ = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("Content-Security-Policy", csp)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": a.Name}))
	http.ServeContent(w, r, a.Name, time.Time{}, file)
}

func (f *chatFiles) save() error {
	raw, err := json.Marshal(f.sessions)
	if err != nil {
		return err
	}
	return replaceFile(f.index, raw)
}

// Eine Verzweigung behält ihre Dateien bis zum Löschen der letzten Referenz.
func (f *chatFiles) fork(from, to string) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sessions[from]) == 0 {
		return nil
	}
	f.sessions[to] = slices.Clone(f.sessions[from])
	for i := range f.sessions[to] {
		f.sessions[to][i].Inherited = true
	}
	return f.save()
}

func (f *chatFiles) remove(id string) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.sessions[id]
	if len(old) == 0 {
		return nil
	}
	delete(f.sessions, id)
	if err := f.save(); err != nil {
		return err
	}
	used := map[string]bool{}
	for _, files := range f.sessions {
		for _, a := range files {
			used[a.ID] = true
		}
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, a := range old {
		if !used[a.ID] {
			if e := root.RemoveAll(filepath.Join(a.Folder, a.ID)); e != nil {
				err = e
			}
			root.Remove(a.Folder) // nur wenn leer
		}
	}
	return err
}
