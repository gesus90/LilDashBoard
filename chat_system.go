package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Die Ansicht "Alle auf dem System" zeigt jede Session von Codex, Claude Code, OpenCode und agy, die
// dem Dienstkonto gehört, auch aus dem Terminal oder aus anderen Arbeitsordnern von LilChat. Sie
// lassen sich nur lesen und löschen. Was wo liegt, wissen die Speicher in chat_stores.go.
type systemSession struct {
	Key      string `json:"id"` // Der Browser nennt nur diese Kennung, nie einen Pfad.
	Provider string `json:"provider"`
	Title    string `json:"title"`
	Folder   string `json:"folder"`
	Updated  int64  `json:"updated"`
	Size     int64  `json:"size"`
	Agents   int    `json:"agents,omitempty"`  // Sessions von Unteragenten, sie gehören dazu
	Locked   string `json:"locked,omitempty"`  // "open" oder "recent"
	LilChat  bool   `json:"lilchat,omitempty"` // in LilChat angelegt

	id, parent string
	children   []string
	file       string // relativ zum Ordner des Speichers
	space      string // Ordner dieses Arbeitsverzeichnisses unter chat/, sonst leer
	store      systemStore
}

// systemStore ist ein Ort, an dem eine CLI ihre Sessions ablegt.
type systemStore interface {
	with(t *systemTask) systemStore // derselbe Ort in einem neuen Durchgang
	list() ([]*systemSession, error)
	// locked prüft unmittelbar vor dem Löschen und beim Auflisten, ob jemand die Session benutzt.
	locked(s *systemSession, p processes) string
	history(s *systemSession) ([]chatMessage, error)
	remove(s *systemSession) error
}

const (
	// So lange nach der letzten Änderung gilt eine Session als benutzt, wenn sich das bei einer
	// CLI nicht sicher erkennen lässt.
	systemRecent = 5 * time.Minute
	// So viele Nachrichten und Bytes zeigt der Verlauf höchstens, die neuesten.
	systemShown = 200
	systemBytes = 4 << 20
)

var (
	chatSpace    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errNoSession = errors.New("session not found")
	errNoCLI     = errors.New("program not found")
)

// systemTask ist ein Durchgang: auflisten, lesen oder löschen. Er läuft neben dem Chat und arbeitet
// deshalb nur mit Kopien seiner Werte.
type systemTask struct {
	ctx    context.Context
	o      chatOptions
	api    *openCode
	codex  *codexStore
	titles map[string]chatSummary // eigene Sessions nach ID
	spaces map[string]string      // ihr Ordner unter chat/
}

func (c *chatSession) systemTask() *systemTask {
	t := &systemTask{ctx: c.ctx, o: c.options, api: c.api, titles: map[string]chatSummary{}, spaces: map[string]string{}}
	agent, _ := c.agents["codex"].(*codexAgent)
	t.codex = &codexStore{task: t, agent: agent}
	here := filepath.Base(c.options.directory())
	for _, s := range slices.Concat(c.listed, c.store.all()) {
		t.titles[s.ID], t.spaces[s.ID] = s, here
	}
	return t
}

func (t *systemTask) close() {
	if t.codex.own {
		t.codex.agent.process.stop()
	}
}

// chatSpaces nennt die Ordner aller Arbeitsverzeichnisse, in denen LilChat schon lief. Solange dieser
// Dienst läuft, benutzt sie sonst niemand (lockedDir).
func (o chatOptions) chatSpaces() (names []string) {
	entries, _ := os.ReadDir(o.root)
	for _, e := range entries {
		if e.IsDir() && chatSpace.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names
}

// stores nennt alle Speicher, die es gibt. Ohne Daten fragt niemand nach der CLI dazu.
func (t *systemTask) stores() map[string][]systemStore {
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	out := map[string][]systemStore{}
	add := func(provider, path string, s systemStore) {
		if exists(path) {
			out[provider] = append(out[provider], s)
		}
	}
	add("codex", filepath.Join(t.o.codexHome(), "sessions"), t.codex)
	claude := filepath.Join(t.o.home, ".claude")
	if t.o.claude != "off" {
		claude = filepath.Dir(t.o.claude)
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(t.o.home, ".local/share")
	}
	for _, space := range append([]string{""}, t.o.chatSpaces()...) {
		agy, env := t.o.home, []string(nil)
		api := (*openCode)(nil)
		if space != "" {
			dir := filepath.Join(t.o.root, space)
			claude, data, agy = filepath.Join(dir, "claude"), filepath.Join(dir, "data"), filepath.Join(dir, "agy")
			for _, xdg := range []string{"CACHE", "CONFIG", "STATE"} {
				env = append(env, "XDG_"+xdg+"_HOME="+filepath.Join(dir, strings.ToLower(xdg)))
			}
			if dir == t.o.directory() {
				api = t.api
			}
		} else {
			for _, xdg := range []string{"CACHE", "CONFIG", "STATE"} {
				if v := os.Getenv("XDG_" + xdg + "_HOME"); filepath.IsAbs(v) {
					env = append(env, "XDG_"+xdg+"_HOME="+v)
				}
			}
		}
		// Der Ordner selbst steht in der Konfiguration und darf ein Link sein, nichts darunter.
		if dir, err := filepath.EvalSymlinks(claude); err == nil {
			add("claude", filepath.Join(dir, "projects"), &claudeStore{dir: dir, space: space})
		}
		add("opencode", filepath.Join(data, "opencode/opencode.db"), &openCodeStore{task: t, data: data, env: append(env, "XDG_DATA_HOME="+data), space: space, api: api})
		if dir, err := filepath.EvalSymlinks(filepath.Join(agy, agyConfig)); err == nil {
			add("agy", dir, &agyStore{task: t, home: agy, dir: dir, space: space})
		}
	}
	return out
}

func (t *systemTask) off(provider string) bool {
	return map[string]string{"codex": t.o.codex, "claude": t.o.claude, "agy": t.o.agy}[provider] == "off"
}

// list liest alle Speicher gleichzeitig. reasons nennt, was nicht lesbar war, in denselben Worten
// wie die Modellauswahl.
func (t *systemTask) list() (list []*systemSession, reasons map[string]string) {
	t.readStores()
	reasons = map[string]string{}
	var mu sync.Mutex
	var wait sync.WaitGroup
	for provider, stores := range t.stores() {
		if t.off(provider) {
			reasons[provider] = "providerOff"
			continue
		}
		for _, store := range stores {
			wait.Go(func() {
				found, err := store.list()
				found = foldAgents(found)
				mu.Lock()
				defer mu.Unlock()
				if errors.Is(err, errNoCLI) {
					reasons[provider] = "nocli"
				} else if err != nil {
					reasons[provider] = "systemUnread"
				}
				for _, s := range found {
					s.Provider, s.store = provider, store
					list = append(list, s)
				}
			})
		}
	}
	wait.Wait()
	procs := openProcesses()
	folders := map[string]string{}
	for _, s := range append([]*systemSession{{Folder: t.o.cwd}}, list...) {
		folders[fmt.Sprintf("%x", sha256.Sum256([]byte(s.Folder)))] = s.Folder
	}
	for _, s := range list {
		if s.Provider == "codex" { // ein gemeinsamer Ordner für alle
			s.space = t.spaces[s.id]
		}
		if own, ok := t.titles[s.id]; ok && s.space == t.spaces[s.id] {
			if own.Title != "" {
				s.Title = own.Title
			}
		}
		if s.space != "" {
			s.LilChat = true
			if s.Folder == "" {
				s.Folder = folders[s.space]
			}
		}
		s.Key = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{s.Provider, s.space, s.file, s.id}, "\x00"))))[:24]
		s.Title, s.Folder = oneLine(s.Title, 160), t.o.short(s.Folder)
		s.Locked = s.store.locked(s, procs)
	}
	slices.SortFunc(list, func(a, b *systemSession) int {
		return cmp.Or(cmp.Compare(b.Updated, a.Updated), strings.Compare(a.Key, b.Key))
	})
	return list, reasons
}

// readStores ergänzt Titel aus den anderen Arbeitsverzeichnissen von LilChat.
func (t *systemTask) readStores() {
	for _, space := range t.o.chatSpaces() {
		if space == filepath.Base(t.o.directory()) {
			continue // dafür gilt der Stand des Chats
		}
		if store, err := openChatStore(filepath.Join(t.o.root, space, "agents.json")); err == nil {
			for _, s := range store.list {
				t.titles[s.ID], t.spaces[s.ID] = s, space
			}
		}
	}
}

// foldAgents legt Sessions von Unteragenten zu der Session, aus der sie stammen. Mit ihr
// verschwinden sie auch bei der CLI.
func foldAgents(list []*systemSession) []*systemSession {
	byID := map[string]*systemSession{}
	for _, s := range list {
		byID[s.id] = s
	}
	root := func(s *systemSession) *systemSession {
		for range len(list) { // auch bei einem Kreis endet die Suche
			next := byID[s.parent]
			if next == nil || next == s {
				return s
			}
			s = next
		}
		return s
	}
	return slices.DeleteFunc(list, func(s *systemSession) bool {
		top := root(s)
		if top == s {
			return false
		}
		top.Agents++
		top.Size += s.Size
		top.Updated = max(top.Updated, s.Updated)
		top.children = append(top.children, s.id)
		return true
	})
}

func (o chatOptions) short(path string) string {
	if path == o.home || strings.HasPrefix(path, o.home+"/") {
		return "~" + strings.TrimPrefix(path, o.home)
	}
	return path
}

func oneLine(text string, n int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	return string(runes[:min(n, len(runes))])
}

// ---------------------------------------------------------------- Prozesse

// processes nennt Befehlszeilen und offene Dateien aller anderen Prozesse des Dienstkontos. Wer eine
// Session fortsetzt, nennt ihre ID beim Start oder hält eine Datei mit ihrer ID offen.
type processes struct {
	text   string
	ok     bool
	claude map[int]string // Arbeitsordner aller Claude Code nach PID
}

func (p processes) use(names ...string) bool {
	return !p.ok || slices.ContainsFunc(names, func(name string) bool { return strings.Contains(p.text, name) })
}

// openProcesses lässt den Dienst und die von ihm gestarteten CLIs aus. Deren Aufträge kennt der Chat.
func openProcesses() processes {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return processes{}
	}
	var out strings.Builder
	self, parents, claude := os.Getpid(), map[int]int{}, map[int]string{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		group, err := syscall.Getpgid(pid)
		if err != nil {
			continue
		}
		parent, seen := parents[group]
		if !seen {
			parent = parentProcess(group)
			parents[group] = parent
		}
		if parent == self && group != syscall.Getpgrp() {
			continue
		}
		line, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		out.WriteString(strings.ReplaceAll(string(line), "\x00", " ") + "\n")
		if readString(filepath.Join(dir, "comm")) == "claude" {
			claude[pid], _ = os.Readlink(filepath.Join(dir, "cwd"))
		}
		files, _ := os.ReadDir(filepath.Join(dir, "fd")) // fremde Konten bleiben verborgen
		for _, f := range files {
			if target, err := os.Readlink(filepath.Join(dir, "fd", f.Name())); err == nil && target[0] == '/' {
				out.WriteString(target + "\n")
			}
		}
	}
	return processes{out.String(), true, claude}
}

func parentProcess(pid int) int {
	text := readString(fmt.Sprintf("/proc/%d/stat", pid))
	fields := strings.Fields(text[strings.LastIndexByte(text, ')')+1:])
	if len(fields) < 2 {
		return 0
	}
	parent, _ := strconv.Atoi(fields[1])
	return parent
}

// ---------------------------------------------------------------- Befehle aus dem Browser

func (c *chatSession) listSystem(v *chatView) {
	if v.listing {
		return // die Antwort kommt noch
	}
	v.listing = true
	task := c.systemTask()
	var list []*systemSession
	var reasons map[string]string
	c.background(func() {
		defer task.close()
		list, reasons = task.list()
	}, func() {
		v.listing = false
		c.system = make(map[string]*systemSession, len(list))
		for _, s := range list {
			if c.jobs[s.id] != nil {
				s.Locked = "open"
			}
			c.system[s.Key] = s
		}
		if list == nil {
			list = []*systemSession{}
		}
		c.send([]*chatView{v}, "system", "", chatFields{"sessions": list, "reasons": reasons})
	})
}

// openSystem zeigt einen Verlauf nur zum Lesen. Der Browser verlässt dafür seinen Chat.
func (c *chatSession) openSystem(v *chatView, key string) {
	v.ticket++
	v.current, v.opening = "", ""
	c.forget()
	answer := func(data chatFields) {
		data["id"] = key
		c.send([]*chatView{v}, "systemHistory", "", data)
	}
	s := c.system[key]
	if s == nil {
		answer(chatFields{"error": "systemGone"})
		return
	}
	ticket, task := v.ticket, c.systemTask()
	var list []chatMessage
	var err error
	c.background(func() {
		defer task.close()
		list, err = s.store.with(task).history(s)
	}, func() {
		if v.ticket != ticket {
			return // inzwischen zeigt er etwas anderes
		}
		if err != nil {
			answer(chatFields{"error": "systemUnread"})
			return
		}
		shown := []chatMessage{}
		for _, m := range list {
			m.Files, m.FileError = nil, false // Anhänge bleiben, wo sie sind
			m.Parts = slices.DeleteFunc(append([]chatPart{}, m.Parts...), func(p chatPart) bool { return !p.visible() })
			for i := range m.Parts {
				m.Parts[i].Text = clip(m.Parts[i].Text)
			}
			if len(m.Parts) > 0 || m.Info.Error != nil {
				shown = append(shown, m)
			}
		}
		shown, more := newest(shown)
		answer(chatFields{"messages": shown, "more": more})
	})
}

// newest kürzt einen langen Verlauf von vorn. more zählt auch eine nur noch zum Teil gezeigte Nachricht.
func newest(list []chatMessage) (shown []chatMessage, more int) {
	size := 0
	for i := len(list) - 1; i >= max(0, len(list)-systemShown); i-- {
		for k := len(list[i].Parts) - 1; k >= 0; k-- {
			raw, _ := json.Marshal(list[i].Parts[k])
			if size += len(raw); size <= systemBytes {
				continue
			}
			if list[i].Parts = list[i].Parts[k+1:]; len(list[i].Parts) == 0 {
				return list[i+1:], i + 1
			}
			return list[i:], i + 1
		}
	}
	more = max(0, len(list)-systemShown)
	return list[more:], more
}

type systemResult struct {
	Key     string `json:"id"`
	Outcome string `json:"outcome"`          // deleted, skipped oder failed
	Reason  string `json:"reason,omitempty"` // Name eines Hinweises
}

// deleteSystem löscht nur, was die letzte Auflistung kannte. Solange es läuft, beginnt in diesen
// Sessions kein Auftrag.
func (c *chatSession) deleteSystem(v *chatView, keys []string) error {
	if c.cleaned != nil {
		return errJobs
	}
	results := []systemResult{}
	var work []*systemSession
	seen := map[string]bool{}
	c.removing = map[string]bool{}
	for _, key := range keys {
		s := c.system[key]
		switch {
		case seen[key]:
		case s == nil:
			results = append(results, systemResult{key, "failed", "systemGone"})
		case c.jobs[s.id] != nil:
			results = append(results, systemResult{key, "skipped", "open"})
		default:
			work = append(work, s)
			c.removing[s.id] = true
		}
		seen[key] = true
	}
	task, total := c.systemTask(), len(work)
	c.cleaned = func() {
		c.cleaned, c.removing = nil, nil
		c.finishSystem(v, results)
	}
	c.background(func() {
		defer task.close()
		results = append(results, task.remove(work, func(done int) {
			if msg, err := json.Marshal(chatFields{"type": "systemProgress", "data": chatFields{"done": done, "total": total}}); err == nil {
				v.write(msg)
			}
		})...)
	}, func() { c.cleaned() })
	return nil
}

// finishSystem nimmt Gelöschtes auch aus der Liste von LilChat und meldet jedes Ergebnis.
func (c *chatSession) finishSystem(v *chatView, results []systemResult) {
	gone, own, counts := []string{}, false, map[string]string{}
	deleted := map[string]int{}
	for _, r := range results {
		s := c.system[r.Key]
		if r.Outcome != "deleted" || s == nil {
			continue
		}
		gone = append(gone, r.Key)
		deleted[s.Provider]++
		counts[s.Provider] = strconv.Itoa(deleted[s.Provider])
		delete(c.system, r.Key)
		if c.sessions[s.id] == nil || s.space != filepath.Base(c.options.directory()) {
			continue
		}
		own = true
		c.store.remove(s.id)
		c.listed = slices.DeleteFunc(c.listed, func(l chatSummary) bool { return l.ID == s.id })
		if agy, ok := c.agents["agy"].(*agyAgent); ok {
			agy.forget(s.id)
		}
		if err := c.files.remove(s.id); err != nil {
			log.Print("chat: could not remove the attachments of a deleted session")
		}
	}
	if own {
		if err := c.store.save(); err != nil {
			log.Print("chat: could not save the session list")
		}
		c.publish()
	}
	if len(gone) > 0 {
		c.send(without(c.views, v), "systemGone", "", gone)
		if c.audit != nil {
			c.audit(counts)
		}
	}
	c.send([]*chatView{v}, "systemDeleted", "", results)
}

// remove löscht nacheinander und prüft jede Session unmittelbar davor. Bei Codex braucht ein Verlauf
// seine Verzweigungen nicht mehr, sobald sie selbst gelöscht sind, deshalb kommen solche noch einmal dran.
func (t *systemTask) remove(work []*systemSession, progress func(done int)) (results []systemResult) {
	for len(work) > 0 {
		var forked []*systemSession
		for _, s := range work {
			r := systemResult{Key: s.Key, Outcome: "deleted"}
			if t.ctx.Err() != nil {
				r.Outcome, r.Reason = "failed", "systemStopped"
			} else {
				store := s.store.with(t)
				if why := store.locked(s, openProcesses()); why != "" {
					r.Outcome, r.Reason = "skipped", why
				} else if err := store.remove(s); errors.Is(err, errForked) {
					forked = append(forked, s)
					continue
				} else if errors.Is(err, errOpenSession) {
					r.Outcome, r.Reason = "skipped", "open"
				} else if errors.Is(err, errNoCLI) {
					r.Outcome, r.Reason = "failed", "nocli"
				} else if err != nil {
					r.Outcome, r.Reason = "failed", "systemFailed"
				} else if err := t.forget(s); err != nil {
					r.Outcome, r.Reason = "failed", "systemFailed"
				}
			}
			results = append(results, r)
			progress(len(results))
		}
		if len(forked) == len(work) {
			for _, s := range forked {
				results = append(results, systemResult{s.Key, "failed", "forked"})
			}
			break
		}
		work = forked
	}
	return results
}

// forget räumt Eintrag und Anhänge in einem anderen Arbeitsverzeichnis von LilChat auf. Um das
// eigene kümmert sich finishSystem.
func (t *systemTask) forget(s *systemSession) error {
	if s.space == "" || s.space == filepath.Base(t.o.directory()) {
		return nil
	}
	store, err := openChatStore(filepath.Join(t.o.root, s.space, "agents.json"))
	if err != nil {
		return err
	}
	if store.find(s.id) != nil {
		store.remove(s.id)
		if err := store.save(); err != nil {
			return err
		}
	}
	dir := filepath.Join(filepath.Dir(t.o.root), "attachments", s.space)
	if _, err := os.Stat(filepath.Join(dir, "index.json")); err != nil {
		return nil
	}
	files, err := loadChatFiles(dir)
	if err != nil {
		return err
	}
	return files.remove(s.id)
}
