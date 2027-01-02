package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Die vier Speicher der Ansicht "Alle auf dem System". Codex, OpenCode und agy löschen selbst, über
// app-server und ihre Befehle. Claude Code kann nur ganze Projekte löschen, samt Memory und
// Einstellungen, deshalb entfernt LilChat dort die Dateien der einen Session.

// ---------------------------------------------------------------- Dateien

// realDir öffnet dir und prüft, dass darunter kein Ordner auf dem Weg zu rel ein Link ist.
func realDir(dir, rel string) (*os.Root, error) {
	if !filepath.IsLocal(rel) {
		return nil, errChatFile
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	for at := filepath.Dir(rel); at != "."; at = filepath.Dir(at) {
		if fi, err := root.Lstat(at); err != nil || !fi.IsDir() {
			root.Close()
			return nil, errors.Join(err, errChatFile)
		}
	}
	return root, nil
}

// removeTree löscht rel unter dir. Links entfernt es, ohne ihnen zu folgen. Was fehlt, ist schon weg.
func removeTree(dir, rel string) error {
	root, err := realDir(dir, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(rel)
}

// treeSize zählt Dateien unter path und nennt die letzte Änderung.
func treeSize(path string) (size int64, changed time.Time) {
	filepath.WalkDir(path, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		if fi, err := e.Info(); err == nil {
			size += fi.Size()
			if fi.ModTime().After(changed) {
				changed = fi.ModTime()
			}
		}
		return nil
	})
	return size, changed
}

func readPlain(dir, rel string) ([]byte, error) {
	f, err := plainFile(dir, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw := bytes.Buffer{}
	_, err = raw.ReadFrom(f)
	return raw.Bytes(), err
}

// recent gilt nur außerhalb der eigenen Ordner, darin arbeitet niemand außer LilChat.
func recent(space string, changed time.Time) string {
	if space == "" && time.Since(changed) < systemRecent {
		return "recent"
	}
	return ""
}

// ---------------------------------------------------------------- Codex

// codexStore nutzt den laufenden app-server des Chats. Fehlt er, etwa ohne Anmeldung, startet es
// für diesen Durchgang einen eigenen.
type codexStore struct {
	task  *systemTask
	agent *codexAgent
	own   bool
}

var codexSources = []string{"cli", "vscode", "exec", "appServer", "subAgent", "subAgentReview", "subAgentCompact", "subAgentThreadSpawn", "subAgentOther", "unknown"}

func (s *codexStore) with(t *systemTask) systemStore { return t.codex }

func (s *codexStore) open() (*codexAgent, error) {
	if s.agent != nil {
		return s.agent, nil
	}
	// Ein angefangenes Löschen soll auch beim Schließen des Chats noch fertig werden.
	agent, why := spawnCodex(context.WithoutCancel(s.task.ctx), s.task.o, newAgentQueue())
	if why == "nocli" {
		return nil, errNoCLI
	} else if why != "" {
		return nil, errAgent
	}
	s.agent, s.own = agent, true
	return agent, nil
}

func (s *codexStore) list() (list []*systemSession, err error) {
	agent, err := s.open()
	if err != nil {
		return nil, err
	}
	home := s.task.o.codexHome()
	for _, archived := range []bool{false, true} {
		for cursor := ""; ; {
			var page struct {
				Data []struct {
					ID, Name, Preview, Cwd, Path, ParentThreadID string
					UpdatedAt                                    int64
					Source                                       json.RawMessage
				}
				NextCursor string
			}
			params := chatFields{"limit": 100, "sourceKinds": codexSources, "modelProviders": []string{}, "archived": archived}
			if cursor != "" {
				params["cursor"] = cursor
			}
			if err := agent.call("thread/list", params, &page); err != nil {
				return list, err
			}
			for _, t := range page.Data {
				if !agentSession.MatchString(t.ID) {
					continue
				}
				e := &systemSession{id: t.ID, Title: t.Name, Folder: t.Cwd, Updated: t.UpdatedAt * 1000, parent: t.ParentThreadID}
				if e.Title == "" {
					e.Title = t.Preview
				}
				var source struct {
					SubAgent struct {
						Spawn struct {
							Parent string `json:"parent_thread_id"`
						} `json:"thread_spawn"`
					}
				}
				if json.Unmarshal(t.Source, &source) == nil && source.SubAgent.Spawn.Parent != "" {
					e.parent = source.SubAgent.Spawn.Parent
				}
				if rel, err := filepath.Rel(home, t.Path); err == nil && filepath.IsLocal(rel) {
					if fi, err := os.Lstat(t.Path); err == nil {
						e.Size = fi.Size()
					}
				}
				list = append(list, e)
			}
			if page.NextCursor == "" || page.NextCursor == cursor {
				break
			}
			cursor = page.NextCursor
		}
	}
	return list, nil
}

// locked: Codex hält für jede offene Session eine Sperrdatei mit ihrer ID und lehnt das Löschen sonst
// auch selbst ab.
func (s *codexStore) locked(e *systemSession, p processes) string {
	if p.use(slices.Concat(e.children, []string{e.id})...) {
		return "open"
	}
	return ""
}

func (s *codexStore) history(e *systemSession) ([]chatMessage, error) {
	agent, err := s.open()
	if err != nil {
		return nil, err
	}
	return agent.history(e.id)
}

func (s *codexStore) remove(e *systemSession) error {
	agent, err := s.open()
	if err != nil {
		return err
	}
	for _, id := range slices.Backward(e.children) {
		if err := agent.delete(id); err != nil {
			return err
		}
	}
	return agent.delete(e.id)
}

// ---------------------------------------------------------------- Claude Code

// claudeStore ist ein Konfigurationsordner von Claude Code. file ist projects/<Projekt>/<ID>.jsonl.
type claudeStore struct{ dir, space string }

func (s *claudeStore) with(*systemTask) systemStore { return s }

func (s *claudeStore) list() (list []*systemSession, err error) {
	projects, err := os.ReadDir(filepath.Join(s.dir, "projects"))
	if err != nil {
		return nil, err
	}
	for _, project := range projects {
		if !project.IsDir() { // auch kein Link auf einen Ordner
			continue
		}
		files, _ := os.ReadDir(filepath.Join(s.dir, "projects", project.Name()))
		for _, file := range files {
			id, ok := strings.CutSuffix(file.Name(), ".jsonl")
			fi, err := file.Info()
			if !ok || !agentSession.MatchString(id) || err != nil || !fi.Mode().IsRegular() {
				continue
			}
			e := &systemSession{id: id, space: s.space, file: filepath.Join("projects", project.Name(), file.Name()), Updated: fi.ModTime().UnixMilli()}
			more, _ := treeSize(filepath.Join(s.dir, "projects", project.Name(), id))
			e.Size = fi.Size() + more
			s.describe(e, fi.Size())
			list = append(list, e)
		}
	}
	return list, nil
}

// describe liest Ordner und Titel, ohne den ganzen Verlauf zu laden. Die erste Nachricht steht am
// Anfang, ein eigener Titel meist am Ende.
func (s *claudeStore) describe(e *systemSession, size int64) {
	f, err := plainFile(s.dir, e.file)
	if err != nil {
		return
	}
	defer f.Close()
	var first string
	const head, tail = 2 << 20, 64 << 10
	scan := func(limit int64, line func([]byte) bool) {
		lines := bufio.NewReader(f)
		for read := int64(0); read < limit; {
			raw, err := lines.ReadBytes('\n')
			read += int64(len(raw))
			if len(raw) > 0 && !line(raw) || err != nil {
				return
			}
		}
	}
	scan(head, func(raw []byte) bool {
		var m struct {
			claudeMessage
			Cwd string
		}
		if decode(raw, &m) != nil {
			return true
		}
		if e.Folder == "" {
			e.Folder = m.Cwd
		}
		if m.Type == "user" && !m.IsMeta && !m.IsSidechain && !m.IsCompactSummary && first == "" {
			for _, b := range m.Message.Content {
				// Befehle wie /clear stehen in Tags, sie sagen nichts über den Inhalt.
				if text := strings.TrimSpace(b.Text); text != "" && text[0] != '<' && !strings.HasPrefix(text, "Caveat:") {
					first = text
					break
				}
			}
		}
		return first == "" || e.Folder == ""
	})
	if _, err := f.Seek(max(0, size-tail), 0); err != nil {
		return
	}
	var custom, generated string
	scan(tail, func(raw []byte) bool {
		var m struct{ Type, CustomTitle, AITitle, Summary string }
		if bytes.Contains(raw, []byte(`itle"`)) || bytes.Contains(raw, []byte(`"summary"`)) {
			if decode(raw, &m) == nil {
				switch m.Type {
				case "custom-title":
					custom = m.CustomTitle
				case "ai-title":
					generated = m.AITitle
				case "summary":
					generated = m.Summary
				}
			}
		}
		return true
	})
	for _, title := range []string{custom, generated, first} {
		if e.Title == "" {
			e.Title = title
		}
	}
}

// running liest, welche Prozesse Claude Code selbst als offen führt. Einträge beendeter Prozesse
// bleiben dort liegen, daher zählt auch ihre Startzeit.
func (s *claudeStore) running(id string) (live bool, old []string) {
	files, _ := filepath.Glob(filepath.Join(s.dir, "sessions", "*.json"))
	for _, file := range files {
		var r struct {
			PID       int
			SessionID string
			ProcStart string
		}
		raw, err := readLimited(file, 1<<20)
		if err != nil || decode(raw, &r) != nil || r.SessionID != id {
			continue
		}
		stat, ok := parseProcStat(readString(fmt.Sprintf("/proc/%d/stat", r.PID)))
		if ok && (r.ProcStart == "" || r.ProcStart == fmt.Sprint(stat.start)) {
			live = true
		} else {
			old = append(old, filepath.Join("sessions", filepath.Base(file)))
		}
	}
	return live, old
}

// unlisted: Ältere Versionen führen ihre Prozesse nicht. Dann kann es jede Session im Projekt sein.
// Claude Code benennt den Ordner nach dem Pfad und kürzt ihn nach 200 Zeichen.
func (s *claudeStore) unlisted(e *systemSession, p processes) bool {
	project := filepath.Base(filepath.Dir(e.file))
	for pid, cwd := range p.claude {
		if _, err := os.Lstat(filepath.Join(s.dir, "sessions", fmt.Sprintf("%d.json", pid))); err == nil {
			continue
		}
		name := claudePath.ReplaceAllString(cwd, "-")
		if name == project || len(name) > 200 && strings.HasPrefix(project, name[:200]) {
			return true
		}
	}
	return false
}

var claudePath = regexp.MustCompile(`[^a-zA-Z0-9]`)

func (s *claudeStore) locked(e *systemSession, p processes) string {
	if live, _ := s.running(e.id); live || p.use(e.id) || s.unlisted(e, p) {
		return "open"
	}
	fi, err := os.Lstat(filepath.Join(s.dir, e.file))
	if err != nil {
		return ""
	}
	_, changed := treeSize(filepath.Join(s.dir, strings.TrimSuffix(e.file, ".jsonl")))
	if fi.ModTime().After(changed) {
		changed = fi.ModTime()
	}
	return recent(s.space, changed)
}

func (s *claudeStore) history(e *systemSession) ([]chatMessage, error) {
	raw, err := readPlain(s.dir, e.file)
	if err != nil {
		return nil, err
	}
	return claudeHistory(raw), nil
}

// remove folgt der Liste von "claude purge", nur für eine Session statt für ein Projekt, und nimmt auch
// eingefügte Bilder mit. Der Verlauf geht zuletzt. Bleibt vorher etwas liegen, steht die Session
// weiter in der Liste.
func (s *claudeStore) remove(e *systemSession) error {
	_, rest := s.running(e.id)
	for _, dir := range []string{"file-history", "session-env", "tasks", "image-cache"} {
		rest = append(rest, filepath.Join(dir, e.id))
	}
	rest = append(rest, filepath.Join("debug", e.id+".txt"))
	todos, _ := filepath.Glob(filepath.Join(s.dir, "todos", e.id+"*.json"))
	for _, file := range todos {
		rest = append(rest, filepath.Join("todos", filepath.Base(file)))
	}
	rest = append(rest, strings.TrimSuffix(e.file, ".jsonl"))
	if err := s.dropPrompts(e.id); err != nil {
		return err
	}
	for _, rel := range rest {
		if err := removeTree(s.dir, rel); err != nil {
			return err
		}
	}
	if err := removeTree(s.dir, e.file); err != nil {
		return err
	}
	if root, err := realDir(s.dir, e.file); err == nil {
		root.Remove(filepath.Dir(e.file)) // nur wenn leer, Memory bleibt also
		root.Close()
	}
	return nil
}

// dropPrompts entfernt die Eingaben dieser Session aus history.jsonl, mit derselben Sperre und
// demselben Austausch der Datei wie Claude Code.
func (s *claudeStore) dropPrompts(id string) error {
	const name = "history.jsonl"
	raw, err := readPlain(s.dir, name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !bytes.Contains(raw, []byte(id)) {
		return nil
	} else if err != nil {
		return err
	}
	lock := filepath.Join(s.dir, name+".lock")
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err = os.Mkdir(lock, 0700); err == nil {
			break
		}
		if fi, e := os.Lstat(lock); e == nil && time.Since(fi.ModTime()) > 10*time.Second {
			os.Remove(lock) // von einem abgestürzten Programm
		} else if time.Now().After(end) {
			return err
		}
	}
	defer os.Remove(lock)
	if raw, err = readPlain(s.dir, name); err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Collect(bytes.Lines(raw)), func(line []byte) bool {
		var entry struct{ SessionID string }
		return decode(line, &entry) == nil && entry.SessionID == id
	})
	return replaceFile(filepath.Join(s.dir, name), bytes.Join(kept, nil))
}

// ---------------------------------------------------------------- OpenCode

// openCodeStore ist eine Datenbank von OpenCode. Die des laufenden Chats löscht über dessen Server.
type openCodeStore struct {
	task        *systemTask
	data, space string
	env         []string
	api         *openCode
}

var openCodeID = regexp.MustCompile(`^ses_[a-zA-Z0-9]{1,128}$`)

func (s *openCodeStore) with(t *systemTask) systemStore {
	next := *s
	next.task = t
	if s.api != nil {
		next.api = t.api
	}
	return &next
}

// run ruft die CLI in diesem Datenordner auf. Ihre Ausgabe geht in eine Datei, denn in eine Pipe
// schreibt OpenCode 1.19.5 beim Export nur die ersten 64 KiB.
func (s *openCodeStore) run(args ...string) ([]byte, error) {
	out, err := os.CreateTemp(s.task.o.root, "opencode-*")
	if err != nil {
		return nil, err
	}
	defer out.Close()
	os.Remove(out.Name())
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.task.ctx), time.Minute)
	defer cancel()
	env := append([]string{"OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_PROJECT_CONFIG=true"}, s.env...)
	cmd, err := agentCommand(ctx, s.task.o, "opencode", env, append([]string{"--pure"}, args...)...)
	if err != nil {
		return nil, errNoCLI
	}
	cmd.Dir, cmd.Stdout = "/", out
	if err := cmd.Run(); err != nil {
		return nil, errOpenCode
	}
	raw := bytes.Buffer{}
	if _, err := out.Seek(0, 0); err != nil {
		return nil, err
	}
	_, err = raw.ReadFrom(out)
	return raw.Bytes(), err
}

func (s *openCodeStore) list() (list []*systemSession, err error) {
	raw, err := s.run("db", "select id, title, directory, parent_id as parent, time_updated as updated, "+
		"(select coalesce(sum(length(cast(data as blob))), 0) from message where session_id = session.id) + "+
		"(select coalesce(sum(length(cast(data as blob))), 0) from part where session_id = session.id) as size from session", "--format", "json")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID, Title, Directory, Parent string
		Updated, Size                int64
	}
	if err := decode(raw, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if openCodeID.MatchString(r.ID) {
			list = append(list, &systemSession{id: r.ID, space: s.space, parent: r.Parent, Title: r.Title, Folder: r.Directory, Updated: r.Updated, Size: r.Size})
		}
	}
	return list, nil
}

// locked: Welche Session ein OpenCode gerade zeigt, steht nirgends. Solange ein Programm die
// Datenbank offen hält, gelten alle darin als benutzt.
func (s *openCodeStore) locked(e *systemSession, p processes) string {
	if s.api == nil && p.use(filepath.Join(s.data, "opencode/opencode.db"), e.id) {
		return "open"
	}
	return ""
}

func (s *openCodeStore) history(e *systemSession) ([]chatMessage, error) {
	raw, err := s.run("export", e.id)
	if err != nil {
		return nil, err
	}
	var out struct{ Messages []chatMessage }
	return out.Messages, decode(raw, &out)
}

func (s *openCodeStore) remove(e *systemSession) error {
	if s.api != nil {
		return s.api.call("DELETE", "/session/"+e.id, nil, nil)
	}
	_, err := s.run("session", "delete", e.id)
	return err
}

// ---------------------------------------------------------------- agy

// agyStore ist ein Ordner der Antigravity CLI. Den Verlauf schreibt sie als JSON-Zeilen nach
// brain/<ID>, daneben gibt es je Session eine Datenbank in einem eigenen Format. "conversations clean"
// löscht nur die Datenbank, ältere Verläufe liegen deshalb oft allein in brain.
type agyStore struct {
	task             *systemTask
	home, dir, space string
}

const agyLogs = ".system_generated/logs"

func (s *agyStore) with(t *systemTask) systemStore {
	next := *s
	next.task = t
	return &next
}

func (s *agyStore) list() (list []*systemSession, err error) {
	ids := map[string]bool{}
	files, _ := os.ReadDir(filepath.Join(s.dir, "conversations"))
	for _, f := range files {
		if id, ok := strings.CutSuffix(f.Name(), ".db"); ok && f.Type().IsRegular() && agentSession.MatchString(id) {
			ids[id] = true
		}
	}
	dirs, _ := os.ReadDir(filepath.Join(s.dir, "brain"))
	for _, d := range dirs {
		if d.IsDir() && agentSession.MatchString(d.Name()) {
			ids[d.Name()] = true
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	names := s.names()
	for id := range ids {
		e := &systemSession{id: id, space: s.space, Title: names[id].Title, Folder: names[id].folder()}
		size, changed := s.measure(id)
		e.Size, e.Updated = size, changed.UnixMilli()
		if e.Title == "" {
			if messages, err := s.history(e); err == nil {
				for _, m := range messages {
					if m.Info.Role == "user" && len(m.Parts) > 0 {
						e.Title = m.Parts[0].Text
						break
					}
				}
			}
		}
		list = append(list, e)
	}
	return list, nil
}

type agyName struct{ ID, Title, Workspaces string }

func (n agyName) folder() string {
	var uris []string
	if json.Unmarshal([]byte(n.Workspaces), &uris) != nil || len(uris) == 0 {
		return ""
	}
	u, err := url.Parse(uris[0])
	if err != nil || u.Scheme != "file" {
		return ""
	}
	return u.Path
}

// names liest Titel und Ordner aus der Übersicht von agy. Dafür braucht es das Programm sqlite3, ohne
// es kommt der Titel aus dem Verlauf und der Ordner fehlt.
func (s *agyStore) names() map[string]agyName {
	out := map[string]agyName{}
	tool, err := exec.LookPath("sqlite3")
	if err != nil {
		return out
	}
	ctx, cancel := context.WithTimeout(s.task.ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, "-init", os.DevNull, "-readonly", "-json", filepath.Join(s.dir, "conversation_summaries.db"),
		"select conversation_id as id, title, workspace_uris as workspaces from conversation_summaries")
	raw, err := cmd.Output()
	var rows []agyName
	if err != nil || decode(raw, &rows) != nil {
		return out
	}
	for _, r := range rows {
		out[r.ID] = r
	}
	return out
}

func (s *agyStore) database(id string) string { return filepath.Join(s.dir, "conversations", id+".db") }

func (s *agyStore) measure(id string) (size int64, changed time.Time) {
	for _, path := range []string{s.database(id), s.database(id) + "-wal", filepath.Join(s.dir, "brain", id)} {
		n, at := treeSize(path)
		size += n
		if at.After(changed) {
			changed = at
		}
	}
	return size, changed
}

// locked: agy hält für jede geladene Session presence/<ID>.lock offen.
func (s *agyStore) locked(e *systemSession, p processes) string {
	if p.use(e.id) {
		return "open"
	}
	_, changed := s.measure(e.id)
	return recent(s.space, changed)
}

func (s *agyStore) history(e *systemSession) ([]chatMessage, error) {
	var raw []byte
	err := errNoSession
	for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
		if raw, err = readPlain(s.dir, filepath.Join("brain", e.id, agyLogs, name)); err == nil {
			return agyTranscript(raw), nil
		}
	}
	return nil, err
}

var agyRequest = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)

// agyTranscript baut den Verlauf aus den Schritten. Ergebnisse folgen ihren Aufrufen in derselben
// Reihenfolge, eine Kennung haben sie nicht.
func agyTranscript(raw []byte) []chatMessage {
	list := []chatMessage{}
	var open []*chatToolState
	last := func() *chatMessage {
		if len(list) == 0 || list[len(list)-1].Info.Role != "assistant" {
			list = append(list, newMessage("assistant"))
		}
		return &list[len(list)-1]
	}
	for line := range bytes.Lines(raw) {
		var step struct {
			Index                         int `json:"step_index"`
			Type, Status, Content, Source string
			Calls                         []struct {
				Name string
				Args map[string]json.RawMessage
			} `json:"tool_calls"`
		}
		if decode(line, &step) != nil {
			continue
		}
		id := fmt.Sprint(step.Index)
		switch step.Type {
		case "USER_INPUT":
			text := step.Content
			if m := agyRequest.FindStringSubmatch(text); m != nil {
				text = m[1]
			}
			user := newMessage("user")
			user.Parts = append(user.Parts, chatPart{ID: id, Type: "text", Text: text})
			list, open = append(list, user), nil
		case "PLANNER_RESPONSE":
			m := last()
			if step.Content != "" {
				m.Parts = append(m.Parts, chatPart{ID: id, Type: "text", Text: step.Content})
			}
			for i, call := range step.Calls {
				arg := func(key string) (text string) {
					json.Unmarshal(call.Args[key], &text)
					json.Unmarshal([]byte(text), &text) // im kürzeren Verlauf doppelt verpackt
					return text
				}
				var rest []string
				for _, key := range slices.Sorted(maps.Keys(call.Args)) {
					if v := arg(key); v != "" && key != "toolSummary" && len(v) < 200 {
						rest = append(rest, v)
					}
				}
				p := agentPart(fmt.Sprintf("%s:%d", id, i), call.Name, "completed", arg("CommandLine"), strings.Join(rest, " "), "")
				m.Parts, open = append(m.Parts, p), append(open, p.State)
			}
		case "SYSTEM_MESSAGE":
		default:
			if len(open) == 0 {
				continue
			}
			open[0].Output = clip(step.Content)
			if step.Status == "ERROR" || step.Status == "CANCELED" {
				open[0].Status = "error"
			}
			open = open[1:]
		}
	}
	return list
}

func (s *agyStore) remove(e *systemSession) error {
	return removeAgy(s.task.ctx, s.task.o, s.home, e.id)
}

// removeAgy löscht über die CLI und danach den Verlauf, den sie liegen lässt. Eine benutzte Session
// überspringt sie, ohne das als Fehler zu melden. Ob es geklappt hat, zeigt erst die Datenbank.
func removeAgy(ctx context.Context, o chatOptions, home, id string) error {
	dir, err := filepath.EvalSymlinks(filepath.Join(home, agyConfig))
	if err != nil {
		return err
	}
	database := (&agyStore{dir: dir}).database(id)
	if _, err := os.Lstat(database); err == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		cmd, err := o.agyCommandIn(ctx, home, "--log-file", os.DevNull, "conversations", "clean", "--yes", id)
		if err != nil {
			return errNoCLI
		}
		cmd.Dir = "/"
		if cmd.Run() != nil {
			return errAgent
		}
		if _, err := os.Lstat(database); err == nil {
			return errOpenSession
		}
	}
	return removeTree(dir, filepath.Join("brain", id))
}
