package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Erzeugte Sessions in einem eigenen HOME. Echte CLIs und echte Speicher kommen hier nicht vor.
const (
	sysCodex   = "01b00000-0000-7000-8000-000000000001"
	sysAgent   = "01b00000-0000-7000-8000-000000000002"
	sysArchive = "01b00000-0000-7000-8000-000000000003"
	sysForked  = "01b00000-0000-7000-8000-000000000004"
	sysFork    = "01b00000-0000-7000-8000-000000000005"
	sysBusy    = "01b00000-0000-7000-8000-000000000006"
	sysClaude  = "c1b00000-0000-4000-8000-000000000001"
	sysOther   = "c1b00000-0000-4000-8000-000000000002"
	sysAgy     = "a9b00000-0000-4000-8000-000000000001"
	sysBrain   = "a9b00000-0000-4000-8000-000000000002"
)

// Wie opencode 1.19.5: Rückgabe als JSON, Löschen auch aus einem anderen Ordner.
const fakeOpenCode = `#!/bin/sh
d="$XDG_DATA_HOME/opencode"
[ "$1" = --pure ] && [ "$PWD" = / ] && [ -z "$SOME_KEY" ] || exit 3
case "$2 $3" in
"db select"*) s=; printf '['; for f in "$d"/rows/*; do [ -f "$f" ] || continue; printf %s "$s"; /bin/cat "$f"; s=,; done; printf ']' ;;
"export ses_"*) /bin/cat "$d/export" ;;
"session delete") /bin/rm "$d/rows/$4" ;;
*) exit 3 ;;
esac
`

// Wie agy 1.6.7: nur die Datenbank verschwindet, eine benutzte Session bleibt ohne Fehler stehen.
const fakeAgy = `#!/bin/sh
d="$HOME/.gemini/antigravity-cli"
[ "$1 $3 $4 $5" = "--log-file conversations clean --yes" ] || exit 3
[ -f "$d/conversations/$6.db" ] || exit 1
[ -f "$d/busy" ] || /bin/rm "$d/conversations/$6.db"
`

const agySteps = `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nCount files\n</USER_REQUEST>\n<META>PRIVATE</META>"}
{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"I look.","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"ls\"","toolSummary":"PRIVATE"}},{"name":"view_file","args":{"AbsolutePath":"/work/a"}}]}
{"step_index":2,"type":"RUN_COMMAND","status":"DONE","content":"a b"}
{"step_index":3,"type":"VIEW_FILE","status":"ERROR","content":"no such file"}
{"step_index":4,"type":"SYSTEM_MESSAGE","content":"PRIVATE"}
{"step_index":5,"type":"PLANNER_RESPONSE","status":"DONE","content":"Two."}
`

func claudeLines(id, text string) string {
	return fmt.Sprintf(`{"type":"user","cwd":"/work/demo","sessionId":%q,"message":{"role":"user","content":"<command-name>/clear</command-name>"}}
{"type":"user","cwd":"/work/demo","sessionId":%[1]q,"message":{"role":"user","content":%[2]q}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"answer"}]}}
`, id, text)
}

// systemTest ist ein HOME mit Sessions aller vier CLIs, alle seit einer Stunde unbenutzt.
type systemTest struct {
	*agentTest
	sessions map[string]systemSession // letzte Auflistung nach Titel
}

func newSystemTest(t *testing.T) *systemTest {
	s := &systemTest{agentTest: newAgentTest(t)}
	t.Setenv("HOME", s.home) // auch die Suche nach Programmen bleibt in diesem Ordner
	s.write("opencode", fakeOpenCode)
	s.write("test-agy", fakeAgy)
	s.chat.options.agy = "test-agy"
	s.chat.options.cwd = filepath.Join(s.home, "work")
	s.write("work/project.txt", "keep")

	codex := filepath.Join(s.home, ".codex")
	thread := func(id, title string, more map[string]any) map[string]any {
		path := filepath.Join(codex, "sessions/2026/12/30/rollout-"+id+".jsonl")
		s.write(strings.TrimPrefix(path, s.home), strings.Repeat("x", 100))
		out := map[string]any{"id": id, "preview": title, "cwd": filepath.Join(s.home, "work"), "path": path, "archived": false,
			"updatedAt": time.Now().Add(-time.Hour).Unix(), "source": "cli"}
		maps.Copy(out, more)
		return out
	}
	raw, _ := json.Marshal([]map[string]any{
		thread(sysCodex, "first\nline", nil),
		thread(sysAgent, "helper", map[string]any{"source": map[string]any{"subAgent": map[string]any{"thread_spawn": map[string]any{"parent_thread_id": sysCodex}}}}),
		thread(sysArchive, "old", map[string]any{"archived": true, "name": "Codex archived"}),
		thread(sysForked, "Codex origin", nil),
		thread(sysFork, "Codex fork", map[string]any{"fork": sysForked}),
		thread(sysBusy, "Codex busy", map[string]any{"busy": true}),
	})
	s.write("threads", string(raw))
	s.write(".codex/config.toml", "keep")
	s.write(".codex/history.jsonl", "keep")

	s.write(".claude/projects/-work-demo/"+sysClaude+".jsonl", claudeLines(sysClaude, "Claude one"))
	s.write(".claude/projects/-work-demo/"+sysClaude+"/subagents/agent-1.jsonl", "{}")
	s.write(".claude/projects/-work-demo/memory/MEMORY.md", "keep")
	s.write(".claude/projects/-work-other/"+sysOther+".jsonl", claudeLines(sysOther, "Claude two")+`{"type":"custom-title","customTitle":"Claude named"}`+"\n")
	for _, rel := range []string{"file-history/%s/a@v1", "session-env/%s/env", "tasks/%s/1.json", "image-cache/%s/1.png", "todos/%s-agent-1.json", "debug/%s.txt"} {
		s.write(".claude/"+fmt.Sprintf(rel, sysClaude), "x")
		s.write(".claude/"+fmt.Sprintf(rel, sysOther), "x")
	}
	s.write(".claude/sessions/4194305.json", fmt.Sprintf(`{"pid":4194305,"sessionId":%q,"procStart":"1"}`, sysClaude))
	s.write(".claude/history.jsonl", fmt.Sprintf(`{"display":"Claude one","sessionId":%q}
{"display":"Claude two","sessionId":%q}
`, sysClaude, sysOther))
	s.write(".claude/settings.json", "{}")
	s.write(".claude/CLAUDE.md", "keep")

	for i, title := range []string{"OpenCode one", "OpenCode child", "OpenCode two"} {
		parent := "null"
		if i == 1 {
			parent = `"ses_1"`
		}
		s.write(fmt.Sprintf(".local/share/opencode/rows/ses_%d", i+1),
			fmt.Sprintf(`{"id":"ses_%d","title":%q,"directory":"/work/open","parent":%s,"updated":%d,"size":70}`, i+1, title, parent, 1767000000000+i))
	}
	s.write(".local/share/opencode/opencode.db", "keep")
	s.write(".local/share/opencode/auth.json", "keep")
	s.write(".local/share/opencode/export", `{"info":{},"messages":[{"info":{"role":"user"},"parts":[{"id":"p","type":"text","text":"question"}]},
		{"info":{"role":"assistant"},"parts":[{"id":"r","type":"reasoning","text":"PRIVATE"},{"id":"q","type":"text","text":"reply"}]}]}`)

	s.write(filepath.Join(agyConfig, "conversations", sysAgy+".db"), "db")
	for _, id := range []string{sysAgy, sysBrain} {
		s.write(filepath.Join(agyConfig, "brain", id, agyLogs, "transcript.jsonl"), strings.ReplaceAll(agySteps, "Count files", "agy "+id[35:]))
	}
	s.write(filepath.Join(agyConfig, "settings.json"), "keep")
	s.write(filepath.Join(agyConfig, "antigravity-oauth-token"), "keep")
	s.age(s.home, time.Hour)
	return s
}

func (s *systemTest) age(dir string, by time.Duration) {
	at := time.Now().Add(-by)
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type()&fs.ModeSymlink == 0 {
			os.Chtimes(path, at, at)
		}
		return nil
	})
}

// files nennt alles, was Sessions, Einstellungen und Projekte enthält, samt Inhalt.
func (s *systemTest) files() map[string]string {
	out := map[string]string{}
	for _, dir := range []string{".codex", ".claude", ".gemini", ".local/share/opencode", "work"} {
		filepath.WalkDir(filepath.Join(s.home, dir), func(path string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				raw, _ := os.ReadFile(path)
				rel, _ := filepath.Rel(s.home, path)
				out[rel] = string(raw)
			}
			return nil
		})
	}
	return out
}

func (s *systemTest) connect() {
	s.login()
	s.read("ready", "sessions", "session")
}

func (s *systemTest) list() (raw string, reasons map[string]string) {
	s.t.Helper()
	s.ws.WriteJSON(chatCommand{Action: "system"})
	var m struct {
		Data struct {
			Sessions []systemSession
			Reasons  map[string]string
		}
	}
	raw = s.read("system")
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		s.t.Fatal(err)
	}
	s.sessions = map[string]systemSession{}
	for _, e := range m.Data.Sessions {
		s.sessions[e.Title] = e
	}
	return raw, m.Data.Reasons
}

func (s *systemTest) key(title string) string {
	s.t.Helper()
	e, ok := s.sessions[title]
	if !ok {
		s.t.Fatal("not listed: ", title)
	}
	return e.Key
}

// remove löscht nach Titeln und nennt je Titel das Ergebnis.
func (s *systemTest) remove(titles ...string) map[string]string {
	s.t.Helper()
	keys, names := []string{}, map[string]string{}
	for _, title := range titles {
		keys = append(keys, s.key(title))
		names[s.key(title)] = title
	}
	s.ws.WriteJSON(chatCommand{Action: "systemDelete", IDs: keys})
	return s.outcome(names)
}

func (s *systemTest) outcome(names map[string]string) map[string]string {
	s.t.Helper()
	for {
		kind, raw, err := s.next()
		if err != nil {
			s.t.Fatal(err)
		}
		if kind != "systemDeleted" {
			if kind != "systemProgress" && kind != "sessions" && kind != "state" {
				s.t.Fatal(raw)
			}
			continue
		}
		var m struct{ Data []systemResult }
		json.Unmarshal([]byte(raw), &m)
		out := map[string]string{}
		for _, r := range m.Data {
			name := r.Key
			if names[r.Key] != "" {
				name = names[r.Key]
			}
			out[name] = strings.TrimSpace(r.Outcome + " " + r.Reason)
		}
		return out
	}
}

func wantMap(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", what, got, want)
	}
}

// hold lässt einen anderen Prozess dieses Kontos laufen, mit offener Datei oder Befehlszeile.
func (s *systemTest) hold(file string, args ...string) (release func()) {
	s.t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{"-c", "echo; read x"}, args...)...)
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			s.t.Fatal(err)
		}
		defer f.Close()
		cmd.ExtraFiles = []*os.File{f}
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	out.Read(make([]byte, 1))
	stop := func() { in.Close(); cmd.Wait() }
	s.t.Cleanup(stop)
	return stop
}

func TestSystemList(t *testing.T) {
	s := newSystemTest(t)
	// Links führen nirgendwohin, auch nicht zu einem gültigen Verlauf.
	secret := filepath.Join(t.TempDir(), "-secret")
	putFile(t, filepath.Join(secret, testAlien+".jsonl"), claudeLines(testAlien, "SECRET"))
	os.Symlink(secret, filepath.Join(s.home, ".claude/projects/-secret"))
	os.Symlink(filepath.Join(secret, testAlien+".jsonl"), filepath.Join(s.home, ".claude/projects/-work-demo", testAlien+".jsonl"))
	os.Symlink(filepath.Join(secret, testAlien+".jsonl"), filepath.Join(s.home, agyConfig, "conversations", testAlien+".db"))
	os.Symlink(secret, filepath.Join(s.home, agyConfig, "brain", testAlien))

	s.connect()
	before := s.files()
	raw, reasons := s.list()
	if len(reasons) != 0 {
		t.Error("reasons ", reasons)
	}
	if strings.Contains(raw, s.home) || strings.Contains(raw, "SECRET") || strings.Contains(raw, "PRIVATE") || strings.Contains(raw, ".jsonl") {
		t.Error("the browser needs no paths ", raw)
	}
	type row struct {
		provider, folder string
		agents           int
	}
	got := map[string]row{}
	for title, e := range s.sessions {
		if e.Locked != "" || e.LilChat || e.Size == 0 || e.Updated == 0 || len(e.Key) != 24 {
			t.Errorf("%+v", e)
		}
		got[title] = row{e.Provider, e.Folder, e.Agents}
	}
	want := map[string]row{
		"first line": {"codex", "~/work", 1}, "Codex archived": {"codex", "~/work", 0}, "Codex origin": {"codex", "~/work", 0},
		"Codex fork": {"codex", "~/work", 0}, "Codex busy": {"codex", "~/work", 0},
		"Claude one": {"claude", "/work/demo", 0}, "Claude named": {"claude", "/work/demo", 0},
		"OpenCode one": {"opencode", "/work/open", 1}, "OpenCode two": {"opencode", "/work/open", 0},
		"agy 1": {"agy", "", 0}, "agy 2": {"agy", "", 0},
	}
	if !maps.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	// Mit sqlite3 kennt agy auch Ordner und eigene Titel.
	s.write("sqlite3", `#!/bin/sh
[ "$3 $4" = "-readonly -json" ] && printf '[{"id":"`+sysAgy+`","title":"agy named","workspaces":"[\"file:///work/with%%20space\"]"}]'
`)
	s.list()
	if e := s.sessions["agy named"]; e.Folder != "/work/with space" {
		t.Errorf("%+v", e)
	}

	// Verläufe sind nur zum Lesen da, sie ändern nichts.
	for title, want := range map[string][]string{
		"first line": {"cat auth"}, "Claude named": {"Claude two", "answer"}, "OpenCode one": {"question", "reply"},
		"agy named": {`"text":"agy 1"`, "I look.", `"command":"ls"`, `"output":"a b"`, "no such file", "Two."},
	} {
		s.ws.WriteJSON(chatCommand{Action: "systemOpen", ID: s.key(title)})
		raw := s.read("systemHistory")
		for _, text := range append(want, s.key(title)) {
			if !strings.Contains(raw, text) {
				t.Errorf("%s: missing %s in %s", title, text, raw)
			}
		}
		if strings.Contains(raw, "PRIVATE") || strings.Contains(raw, testToken) {
			t.Error(title, " shows private parts ", raw)
		}
	}
	for _, id := range []string{"", sysClaude, "../../.claude/settings.json", filepath.Join(s.home, ".claude/settings.json")} {
		s.ws.WriteJSON(chatCommand{Action: "systemOpen", ID: id})
		if raw := s.read("systemHistory"); !strings.Contains(raw, `"error":"systemGone"`) {
			t.Error(id, raw)
		}
	}
	wantMap(t, "reading must not change anything", s.files(), before)
}

func TestSystemDelete(t *testing.T) {
	s := newSystemTest(t)
	s.chat.auth.audit = newAudit(t, s.home)
	s.connect()
	before := s.files()
	s.list()

	// Nur Kennungen aus der Auflistung zählen, weder Pfade noch IDs der CLI.
	bad := []string{sysClaude, "../../.claude/settings.json", filepath.Join(s.home, ".claude/CLAUDE.md"), ""}
	s.ws.WriteJSON(chatCommand{Action: "systemDelete", IDs: bad})
	got := s.outcome(nil)
	if len(got) != len(bad) || slices.ContainsFunc(slices.Collect(maps.Values(got)), func(v string) bool { return v != "failed systemGone" }) {
		t.Error("unknown ", got)
	}
	wantMap(t, "unknown sessions", s.files(), before)

	wantMap(t, "results", s.remove("first line", "Codex archived", "Codex origin", "Codex busy", "Claude one", "OpenCode one", "agy 1", "agy 2"), map[string]string{
		"first line": "deleted", "Codex archived": "deleted", "Codex origin": "failed forked", "Codex busy": "skipped open",
		"Claude one": "deleted", "OpenCode one": "deleted", "agy 1": "deleted", "agy 2": "deleted",
	})
	// Genau die Dateien dieser Sessions sind weg, alles andere ist unverändert.
	gone := []string{".claude/projects/-work-demo/" + sysClaude + ".jsonl", ".claude/projects/-work-demo/" + sysClaude + "/subagents/agent-1.jsonl",
		".claude/sessions/4194305.json", filepath.Join(agyConfig, "conversations", sysAgy+".db"), ".local/share/opencode/rows/ses_1"}
	for _, rel := range []string{"file-history/%s/a@v1", "session-env/%s/env", "tasks/%s/1.json", "image-cache/%s/1.png", "todos/%s-agent-1.json", "debug/%s.txt"} {
		gone = append(gone, ".claude/"+fmt.Sprintf(rel, sysClaude))
	}
	for _, id := range []string{sysAgy, sysBrain} {
		gone = append(gone, filepath.Join(agyConfig, "brain", id, agyLogs, "transcript.jsonl"))
	}
	for _, id := range []string{sysCodex, sysAgent, sysArchive} {
		gone = append(gone, ".codex/sessions/2026/12/30/rollout-"+id+".jsonl")
	}
	want := maps.Clone(before)
	for _, path := range gone {
		if _, ok := want[path]; !ok {
			t.Fatal("test data ", path)
		}
		delete(want, path)
	}
	want[".claude/history.jsonl"] = fmt.Sprintf(`{"display":"Claude two","sessionId":%q}`+"\n", sysOther)
	wantMap(t, "files", s.files(), want)
	if left, _ := filepath.Glob(filepath.Join(s.home, ".claude/*/*"+sysClaude+"*")); len(left) != 0 {
		t.Error("left behind ", left)
	}
	if left, _ := filepath.Glob(filepath.Join(s.home, ".claude/*.lock")); len(left) != 0 {
		t.Error("lock ", left)
	}

	// Zusammen mit seiner Verzweigung lässt sich auch der Ursprung löschen, in jeder Reihenfolge.
	s.list()
	wantMap(t, "forks", s.remove("Codex origin", "Codex fork", "Claude named"), map[string]string{"Codex origin": "deleted", "Codex fork": "deleted", "Claude named": "deleted"})
	if _, err := os.Stat(filepath.Join(s.home, ".claude/projects/-work-other")); err == nil {
		t.Error("an empty project folder remains")
	}
	if readString(filepath.Join(s.home, ".claude/projects/-work-demo/memory/MEMORY.md")) != "keep" {
		t.Error("memory")
	}
	s.list()
	if len(s.sessions) != 3 { // "Codex busy", "OpenCode two" und das vom falschen CLI zurückgelassene Kind
		t.Error(s.sessions)
	}
	log := readString(filepath.Join(s.home, ".local/share/lildashboard/log/events.jsonl"))
	if !strings.Contains(log, `"chat.deleted"`) || !strings.Contains(log, `"claude":"1"`) || strings.Contains(log, "Claude one") || strings.Contains(log, sysClaude) {
		t.Error("audit ", log)
	}
}

func TestSystemLocks(t *testing.T) {
	s := newSystemTest(t)
	s.connect()
	s.list()
	locked := func(title, want string) {
		t.Helper()
		// Gelistet war sie noch frei. Es zählt der Stand unmittelbar vor dem Löschen.
		before := s.files()
		wantMap(t, title, s.remove(title), map[string]string{title: strings.TrimSpace("skipped " + want)})
		wantMap(t, title, s.files(), before)
		s.list()
		if got := s.sessions[title].Locked; got != want {
			t.Errorf("%s: listed as %q, want %q", title, got, want)
		}
	}
	lock := filepath.Join(s.home, ".codex/thread-writer-locks", sysCodex+".lock")
	putFile(t, lock, "")
	release := s.hold(lock)
	locked("first line", "open")
	release()
	release = s.hold("", "codex", "resume", sysAgent) // ein Unteragent sperrt die ganze Session
	locked("first line", "open")
	release()

	release = s.hold("", "claude", "--resume", sysClaude)
	locked("Claude one", "open")
	release()
	live := s.hold("", "claude")
	pid := ""
	entries, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, file := range entries {
		if text := readString(file); strings.Contains(text, fmt.Sprintf(" %d ", os.Getpid())) && parentProcess(pidOf(file)) == os.Getpid() {
			pid = fmt.Sprint(pidOf(file))
			stat, _ := parseProcStat(text)
			s.write(".claude/sessions/"+pid+".json", fmt.Sprintf(`{"pid":%s,"sessionId":%q,"procStart":"%d"}`, pid, sysClaude, stat.start))
			break
		}
	}
	if pid == "" {
		t.Fatal("no child process")
	}
	locked("Claude one", "open")
	live()
	os.Remove(filepath.Join(s.home, ".claude/sessions", pid+".json"))
	now := time.Now()
	sub := filepath.Join(s.home, ".claude/projects/-work-demo", sysClaude, "subagents/agent-1.jsonl")
	os.Chtimes(sub, now, now)
	locked("Claude one", "recent")
	s.age(filepath.Join(s.home, ".claude"), systemRecent+time.Minute)

	release = s.hold(filepath.Join(s.home, ".local/share/opencode/opencode.db"))
	locked("OpenCode two", "open")
	release()

	presence := filepath.Join(s.home, agyConfig, "presence", sysAgy+".lock")
	putFile(t, presence, "")
	release = s.hold(presence)
	locked("agy 1", "open")
	release()
	os.Chtimes(filepath.Join(s.home, agyConfig, "conversations", sysAgy+".db"), now, now)
	locked("agy 1", "recent")
	s.age(filepath.Join(s.home, agyConfig), time.Hour)
	s.write(filepath.Join(agyConfig, "busy"), "") // die CLI selbst lehnt ohne Fehler ab
	s.list()
	wantMap(t, "agy", s.remove("agy 1"), map[string]string{"agy 1": "skipped open"})
	if _, err := os.Stat(filepath.Join(s.home, agyConfig, "brain", sysAgy)); err != nil {
		t.Error("the transcript of a used session is gone")
	}
	os.Remove(filepath.Join(s.home, agyConfig, "busy"))

	// Nach allen Sperren ist wieder alles frei.
	s.list()
	wantMap(t, "released", s.remove("first line", "Claude one", "OpenCode two", "agy 1"),
		map[string]string{"first line": "deleted", "Claude one": "deleted", "OpenCode two": "deleted", "agy 1": "deleted"})

	// Ein Claude Code ohne Eintrag sperrt sein ganzes Projekt, aber kein anderes.
	store := &claudeStore{dir: filepath.Join(s.home, ".claude")}
	project := claudePath.ReplaceAllString(filepath.Join(s.home, "work"), "-")
	for _, name := range []string{project, project + "-sub"} {
		s.write(".claude/projects/"+name+"/"+testAlien+".jsonl", "{}")
	}
	s.age(filepath.Join(s.home, ".claude"), time.Hour)
	if err := os.Symlink("/bin/sh", filepath.Join(s.home, "work/claude")); err != nil {
		t.Fatal(err)
	}
	why := func(name string) string {
		return store.locked(&systemSession{id: testAlien, file: "projects/" + name + "/" + testAlien + ".jsonl"}, openProcesses())
	}
	if why(project) != "" {
		t.Error("locked too early")
	}
	cmd := exec.Command(filepath.Join(s.home, "work/claude"), "-c", "echo; read x")
	cmd.Dir = filepath.Join(s.home, "work")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out.Read(make([]byte, 1))
	if why(project) != "open" || why(project+"-sub") != "" {
		t.Errorf("unlisted process: %q %q", why(project), why(project+"-sub"))
	}
	s.write(fmt.Sprintf(".claude/sessions/%d.json", cmd.Process.Pid), "{}")
	if why(project) != "" {
		t.Error("a listed process names its session")
	}
	in.Close()
	cmd.Wait()

	// Ohne Blick auf die Prozesse gilt alles als benutzt.
	if !(processes{}).use("x") {
		t.Error("unknown processes")
	}
}

func pidOf(stat string) (pid int) {
	fmt.Sscanf(stat, "/proc/%d/stat", &pid)
	return pid
}

func TestSystemSymlinks(t *testing.T) {
	s := newSystemTest(t)
	outside := t.TempDir()
	putFile(t, filepath.Join(outside, "keep"), "keep")
	// Ein Link unter den Resten einer Session: nur der Link selbst verschwindet.
	history := filepath.Join(s.home, ".claude/file-history", sysClaude)
	os.RemoveAll(history)
	os.Symlink(outside, history)
	os.Symlink(outside, filepath.Join(s.home, agyConfig, "brain", sysBrain, "linked"))
	s.connect()
	s.list()
	wantMap(t, "links inside", s.remove("Claude one", "agy 2"), map[string]string{"Claude one": "deleted", "agy 2": "deleted"})
	if _, err := os.Lstat(history); err == nil {
		t.Error("the link remains")
	}

	// Nach der Auflistung wird aus dem Projektordner ein Link.
	project := filepath.Join(s.home, ".claude/projects/-work-other")
	moved := filepath.Join(outside, "moved")
	if err := os.Rename(project, moved); err != nil {
		t.Fatal(err)
	}
	os.Symlink(moved, project)
	brain := filepath.Join(s.home, agyConfig, "brain")
	os.Rename(brain, filepath.Join(outside, "brain"))
	os.Symlink(filepath.Join(outside, "brain"), brain)
	wantMap(t, "swapped folder", s.remove("Claude named"), map[string]string{"Claude named": "failed systemFailed"})
	if got := s.remove("agy 1")["agy 1"]; got != "failed systemFailed" {
		t.Error("swapped brain ", got)
	}
	s.ws.WriteJSON(chatCommand{Action: "systemOpen", ID: s.key("Claude named")})
	if raw := s.read("systemHistory"); !strings.Contains(raw, `"error":"systemUnread"`) {
		t.Error(raw)
	}
	if readString(filepath.Join(outside, "keep")) != "keep" || readString(filepath.Join(moved, sysOther+".jsonl")) == "" ||
		readString(filepath.Join(outside, "brain", sysAgy, agyLogs, "transcript.jsonl")) == "" {
		t.Error("followed a link")
	}
	for _, rel := range []string{"../x", "/etc/passwd", ""} {
		if removeTree(s.home, rel) == nil {
			t.Error("accepted ", rel)
		}
	}
}

// Sessions aus LilChat selbst, in diesem und in einem anderen Arbeitsverzeichnis.
func TestSystemLilChat(t *testing.T) {
	s := newSystemTest(t)
	root := s.chat.options.root
	here, there := filepath.Base(s.chat.options.directory()), strings.Repeat("ab", 32)
	list := func(id, title string) string {
		return fmt.Sprintf(`[{"id":%q,"title":%q,"time":{"updated":1,"archived":0},"metadata":{"pinned":false},"model":{"id":"m","providerID":"claude"}}]`, id, title)
	}
	folder := strings.Repeat("A", 26)
	for space, id := range map[string]string{here: sysClaude, there: sysOther} {
		dir := filepath.Join(root, space)
		putFile(t, filepath.Join(dir, "agents.json"), list(id, "Mine "+space[:2]))
		putFile(t, filepath.Join(dir, "claude/projects/lilchat", id+".jsonl"), claudeLines(id, "text"))
		files := filepath.Join(filepath.Dir(root), "attachments", space)
		putFile(t, filepath.Join(files, folder, folder, "a.txt"), "a")
		putFile(t, filepath.Join(files, "index.json"), fmt.Sprintf(`{%q:[{"id":%q,"name":"a.txt","size":1,"Folder":%q}]}`, id, folder, folder))
	}
	saved, err := loadChatFiles(filepath.Join(filepath.Dir(root), "attachments", here)) // wie nach einem Neustart
	if err != nil {
		t.Fatal(err)
	}
	f := s.chat.files
	f.mu.Lock()
	f.dir, f.index, f.sessions = saved.dir, saved.index, saved.sessions
	f.mu.Unlock()
	putFile(t, filepath.Join(root, there, "agy", agyConfig, "brain", testAlien, agyLogs, "transcript.jsonl"), agySteps)
	s.connect()
	first := s.chatDevice
	s.enter(first.invite())
	s.read("ready", "sessions", "session")
	s.list()
	mine, other := "Mine "+here[:2], "Mine ab"
	for _, title := range []string{mine, other, "Count files"} {
		if e := s.sessions[title]; !e.LilChat || e.Locked != "" { // gerade geändert, aber nur LilChat arbeitet dort
			t.Errorf("%s %+v", title, e)
		}
	}
	if s.sessions["Claude one"].LilChat {
		t.Error("the same id in another store is not ours")
	}
	wantMap(t, "results", s.remove(mine, other), map[string]string{mine: "deleted", other: "deleted"})
	if raw := first.read("sessions"); !strings.Contains(raw, `"data":[]`) {
		t.Error("list of LilChat ", raw)
	}
	if raw := first.read("systemGone"); strings.Count(raw, `"`) < 8 {
		t.Error(raw)
	}
	for _, space := range []string{here, there} {
		if got := readString(filepath.Join(root, space, "agents.json")); got != "[]" {
			t.Error(space, got)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(root), "attachments", space, folder, "*"))
		if len(left) != 0 {
			t.Error("attachments ", left)
		}
	}
}

func TestSystemRunning(t *testing.T) {
	s := newSystemTest(t)
	s.connect()
	s.ws.WriteJSON(chatCommand{Action: "send", Text: "test", Provider: "claude", Model: "claude-test", Variant: "low"})
	s.read("sessions")
	id := s.started()
	s.read("part", "delta", "ask")
	s.list()
	if s.sessions["test"].Locked != "open" {
		t.Errorf("%+v", s.sessions["test"])
	}
	wantMap(t, "own job", s.remove("test"), map[string]string{"test": "skipped open"})
	s.ws.WriteJSON(chatCommand{Action: "abort"})
	s.read("sessions", "history")

	// Während des Löschens beginnt in dieser Session nichts Neues, und auch kein zweites Löschen.
	c := s.chat.hub.chat
	task := c.removing
	if task != nil || c.busy() {
		t.Fatal("still busy")
	}
	s.list()
	wantMap(t, "finished", s.remove("test"), map[string]string{"test": "deleted"})
	if got := readString(filepath.Join(s.chat.options.directory(), "agents.json")); strings.Contains(got, id) {
		t.Error(got)
	}
}

func TestSystemDeleting(t *testing.T) {
	var sent []string
	var work func()
	done := 0
	v := viewer(&sent)
	dir := t.TempDir()
	c := &chatSession{ctx: context.Background(), options: chatOptions{home: dir, root: filepath.Join(dir, "chat")}, views: []*chatView{v},
		sessions: map[string]*chatSummary{sysClaude: {ID: sysClaude}}, system: map[string]*systemSession{},
		providers: []chatProvider{{ID: "claude", Models: []chatModel{{ID: "m"}}}}}
	c.store = &chatStore{path: filepath.Join(dir, "agents.json")}
	c.later = func(w, finish func()) { work = func() { w(); finish(); done++ } }
	c.system["key"] = &systemSession{Key: "key", id: sysClaude, Provider: "claude", file: "projects/p/" + sysClaude + ".jsonl", store: &claudeStore{dir: dir, space: "x"}}
	putFile(t, filepath.Join(dir, "projects/p", sysClaude+".jsonl"), "{}")
	if err := c.command(v, chatCommand{Action: "systemDelete", IDs: []string{"key", "key"}}); err != nil {
		t.Fatal(err)
	}
	for cmd, want := range map[*chatCommand]error{
		{Action: "systemDelete", IDs: []string{"key"}}: errJobs, {Action: "refresh"}: errJobs,
		{Action: "send", ID: sysClaude, Text: "x", Provider: "claude", Model: "m"}: errBusy, {Action: "rename", ID: sysClaude, Text: "x"}: errBusy,
	} {
		if err := c.command(v, *cmd); err != want {
			t.Errorf("%s: %v", cmd.Action, err)
		}
	}
	work()
	if done != 1 || c.busy() || len(c.system) != 0 {
		t.Fatal("unfinished")
	}
	if got := only(sent, "systemDeleted"); len(got) != 1 || strings.Count(got[0], `"deleted"`) != 1 {
		t.Error(got)
	}

	// Endet LilChat mittendrin, bleibt der Rest stehen und gilt als nicht gelöscht.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	task := &systemTask{ctx: ctx, o: c.options}
	putFile(t, filepath.Join(dir, "projects/p", sysClaude+".jsonl"), "{}")
	got := task.remove([]*systemSession{{Key: "key", id: sysClaude, file: "projects/p/" + sysClaude + ".jsonl", store: &claudeStore{dir: dir, space: "x"}}}, func(int) {})
	if len(got) != 1 || got[0].Reason != "systemStopped" || readString(filepath.Join(dir, "projects/p", sysClaude+".jsonl")) == "" {
		t.Error(got)
	}
}

// Fehlt eine CLI, sind ihre Daten trotzdem zu erkennen. Ohne Daten fragt niemand danach.
func TestSystemMissingCLI(t *testing.T) {
	s := newSystemTest(t)
	s.connect()
	for _, name := range []string{"opencode", "test-agy"} {
		os.Remove(filepath.Join(s.home, name))
	}
	_, reasons := s.list()
	wantMap(t, "reasons", reasons, map[string]string{"opencode": "nocli"})
	wantMap(t, "agy", s.remove("agy 1", "agy 2"), map[string]string{"agy 1": "failed nocli", "agy 2": "deleted"})
	s.write("opencode", "#!/bin/sh\necho broken\n")
	if _, reasons = s.list(); reasons["opencode"] != "systemUnread" {
		t.Error(reasons)
	}
	os.RemoveAll(filepath.Join(s.home, ".local/share/opencode"))
	if _, reasons = s.list(); len(reasons) != 0 {
		t.Error(reasons)
	}
}

func TestSystemLongHistory(t *testing.T) {
	s := newSystemTest(t)
	var text strings.Builder
	for i := range systemShown + 7 {
		fmt.Fprintf(&text, `{"type":"user","cwd":"/work/demo","message":{"role":"user","content":"no %d"}}`+"\n", i)
	}
	s.write(".claude/projects/-work-long/"+testAlien+".jsonl", text.String())
	s.connect()
	s.list()
	s.ws.WriteJSON(chatCommand{Action: "systemOpen", ID: s.key("no 0")})
	raw := s.read("systemHistory")
	if !strings.Contains(raw, `"more":7`) || strings.Contains(raw, `"no 6"`) || !strings.Contains(raw, `"no 7"`) || !strings.Contains(raw, fmt.Sprintf(`"no %d"`, systemShown+6)) {
		t.Error("expected the newest messages")
	}
	if s.sessions["no 0"].Locked != "recent" {
		t.Error("just written")
	}

	// Auch wenige Nachrichten können zu groß sein. Die neuesten Teile bleiben.
	big := strings.Repeat("x", agentOutput)
	list := make([]chatMessage, 3)
	for i := range list {
		for k := range 50 {
			list[i].Parts = append(list[i].Parts, chatPart{ID: fmt.Sprint(i, k), Type: "text", Text: big})
		}
	}
	shown, more := newest(list)
	last := shown[len(shown)-1].Parts
	if more != 2 || len(shown) != 2 || len(last) != 50 || len(shown[0].Parts) != 13 || shown[0].Parts[12].ID != "1 49" {
		t.Error(more, len(shown), len(last), len(shown[0].Parts))
	}
	if shown, more = newest(nil); len(shown) != 0 || more != 0 {
		t.Error("empty")
	}
}

// Die Datenbank des laufenden Chats gehört dessen Server. Er löscht selbst, und niemand sonst hält sie offen.
func TestSystemOwnOpenCode(t *testing.T) {
	var calls []string
	status := http.StatusOK
	c, _ := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.WriteHeader(status)
		io.WriteString(w, "true")
	})
	space := filepath.Base(c.options.directory())
	if err := os.MkdirAll(filepath.Join(c.options.directory(), "data/opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(c.options.directory(), "data/opencode/opencode.db"), "")
	c.ctx, c.options.home = context.Background(), t.TempDir()
	task := c.systemTask()
	stores := task.stores()["opencode"]
	if len(stores) != 1 {
		t.Fatal("stores ", stores)
	}
	s := &systemSession{Key: "k", id: "ses_9", Provider: "opencode", space: space, store: stores[0]}
	if why := s.store.locked(s, processes{text: "opencode/opencode.db", ok: true}); why != "" {
		t.Error("locked by its own server: ", why)
	}
	if got := task.remove([]*systemSession{s}, func(int) {}); got[0].Outcome != "deleted" || !slices.Equal(calls, []string{"DELETE /session/ses_9"}) {
		t.Error(got, calls)
	}
	status = http.StatusInternalServerError
	if got := task.remove([]*systemSession{s}, func(int) {}); got[0].Outcome != "failed" || got[0].Reason != "systemFailed" {
		t.Error(got)
	}
}
