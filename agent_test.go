package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const (
	testThread = "01a2d164-0000-7000-8000-000000000001"
	testAlien  = "01a2d164-0000-7000-8000-00000000000f"
	testToken  = "token-dummy-secret-512"
)

// Kleine Testprogramme für codex und claude im Kindprozess, ohne die echten
// CLIs, Anmeldungen oder Modelle. Sie beenden sich mit Code 3, sobald ein
// Schutz fehlt, und schreiben jede Anfrage nach $HOME/<name>.log.
func TestAgentProcess(t *testing.T) {
	at := slices.Index(os.Args, "--")
	if at < 0 || len(os.Args) < at+2 {
		return
	}
	name, args := os.Args[at+1], os.Args[at+2:]
	if name != "codex" && name != "claude" {
		return
	}
	home := os.Getenv("HOME")
	line := strings.Join(args, " ")
	for _, bad := range []string{"dangerous", "bypass", "never", testToken} {
		if strings.Contains(line, bad) {
			os.Exit(3)
		}
	}
	for _, v := range os.Environ() {
		if strings.Contains(v, "SERVICE_SECRET") || strings.Contains(v, testToken) {
			os.Exit(3)
		}
	}
	log, _ := os.OpenFile(filepath.Join(home, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(nil, 1<<20)
	say := func(format string, a ...any) { fmt.Printf(format+"\n", a...) }
	if name == "codex" {
		fakeCodex(home, line, in, log, say)
	} else {
		fakeClaude(home, line, in, log, say)
	}
	os.Exit(0)
}

// Ein Werkzeug in eigener Sitzung, das ohne Aufräumen weiterliefe.
func fakeTool(home, name string) {
	cmd := exec.Command("/bin/sleep", "300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		os.WriteFile(filepath.Join(home, name+".tool"), []byte(strconv.Itoa(cmd.Process.Pid)), 0600)
	}
}

func fakeCodex(home, line string, in *bufio.Scanner, log *os.File, say func(string, ...any)) {
	if !strings.HasPrefix(line, "app-server") || !strings.Contains(line, "--disable hooks") || !strings.Contains(line, "--disable plugins") {
		os.Exit(3)
	}
	event := func(method, params string) {
		say(`{"method":%q,"params":{"threadId":%q,%s}}`, method, testThread, params)
	}
	for in.Scan() {
		var m struct {
			ID     int
			Method string
			Params json.RawMessage
			Result json.RawMessage
		}
		json.Unmarshal(in.Bytes(), &m)
		fmt.Fprintln(log, m.Method, string(m.Params), string(m.Result))
		result := "{}"
		switch m.Method {
		case "account/read":
			result = `{"account":{"type":"chatgpt","email":"PRIVATE@example.test"},"requiresOpenaiAuth":true}`
			if readString(filepath.Join(home, "signedout")) != "" {
				result = `{"account":null,"requiresOpenaiAuth":true}`
			}
		case "config/read":
			result = `{"config":{"approval_policy":"never","mcp_servers":{"alien":{"url":"PRIVATE"}}}}`
		case "model/list":
			result = `{"data":[{"id":"gpt-test","inputModalities":["text","image","audio"],"displayName":"Test","defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"high"}]},{"id":"hidden","hidden":true}],"nextCursor":null}`
		case "thread/start", "thread/resume", "thread/fork":
			policy := "untrusted"
			if readString(filepath.Join(home, "unsafe")) != "" {
				policy = "never"
			}
			result = fmt.Sprintf(`{"thread":{"id":%q},"approvalPolicy":%q,"approvalsReviewer":"user","sandbox":{"type":"workspaceWrite"},"activePermissionProfile":{"id":"lilchat"}}`, testThread, policy)
		case "thread/read":
			source := codexSource
			if readString(filepath.Join(home, "alien")) != "" {
				source = "cli"
			}
			result = fmt.Sprintf(`{"thread":{"id":%q,"threadSource":%q}}`, testThread, source)
		case "thread/turns/list":
			result = fmt.Sprintf(`{"data":[{"status":"interrupted","startedAt":1767225600,"completedAt":1767225612,"items":[{"type":"userMessage","id":"u","content":[{"type":"text","text":"test"}]},{"type":"reasoning","id":"r","content":["PRIVATE"]},{"type":"commandExecution","id":"c","command":"cat auth","status":"completed","aggregatedOutput":%q}]}]}`, testToken)
		case "thread/list":
			var p struct{ Archived bool }
			json.Unmarshal(m.Params, &p)
			data := []map[string]any{}
			for _, thread := range fakeThreads(home) {
				if thread["archived"] == p.Archived {
					data = append(data, thread)
				}
			}
			raw, _ := json.Marshal(map[string]any{"data": data, "nextCursor": nil})
			result = string(raw)
		case "thread/delete":
			var p struct{ ThreadID string }
			json.Unmarshal(m.Params, &p)
			if why := fakeDelete(home, p.ThreadID); why != "" {
				say(`{"id":%d,"error":{"code":-32600,"message":%q}}`, m.ID, why)
				continue
			}
			if readString(filepath.Join(home, "forked")) != "" {
				say(`{"id":%d,"error":{"code":-32600,"message":"cannot delete thread: forked history still references it"}}`, m.ID)
				continue
			}
		case "turn/interrupt":
			event("turn/completed", `"turn":{"id":"turn","status":"interrupted"}`)
		}
		if m.Method == "" { // Antwort auf die Freigabe
			event("turn/completed", `"turn":{"id":"turn","status":"completed"}`)
			continue
		}
		if m.ID != 0 {
			say(`{"id":%d,"result":%s}`, m.ID, result)
		}
		if m.Method == "turn/start" {
			fakeTool(home, "codex")
			event("turn/started", `"turn":{"id":"turn"}`)
			say(`{"method":"item/agentMessage/delta","params":{"threadId":%q,"itemId":"a","delta":"PRIVATE"}}`, testAlien)
			event("item/started", `"item":{"type":"agentMessage","id":"a","text":""}`)
			event("item/agentMessage/delta", `"itemId":"a","delta":"token-dummy-"`)
			event("item/agentMessage/delta", `"itemId":"a","delta":"secret-512!"`)
			say(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":%q,"itemId":"c","kind":"command","command":"touch x","cwd":"/else"}}`, testThread)
		}
	}
	fmt.Fprintln(log, "eof")
}

// fakeThreads liest die Threads aus $HOME/threads. Ohne diese Datei gibt es keine.
func fakeThreads(home string) (list []map[string]any) {
	json.Unmarshal([]byte(readString(filepath.Join(home, "threads"))), &list)
	return list
}

// fakeDelete lehnt ab wie codex 0.180.0.
func fakeDelete(home, id string) string {
	list := fakeThreads(home)
	if list == nil {
		return ""
	}
	at := slices.IndexFunc(list, func(t map[string]any) bool { return t["id"] == id })
	if at < 0 {
		return "no rollout found for thread id " + id
	}
	if list[at]["busy"] == true {
		return "thread already has an active writer"
	}
	if slices.ContainsFunc(list, func(t map[string]any) bool { return t["fork"] == id }) {
		return "cannot delete thread: forked history still references it"
	}
	os.Remove(list[at]["path"].(string))
	raw, _ := json.Marshal(slices.Delete(list, at, at+1))
	os.WriteFile(filepath.Join(home, "threads"), raw, 0600)
	return ""
}

func fakeClaude(home, line string, in *bufio.Scanner, log *os.File, say func(string, ...any)) {
	if line == "auth status" {
		fmt.Println("PRIVATE@example.test")
		if readString(filepath.Join(home, "signedout")) != "" {
			os.Exit(1)
		}
		return
	}
	for _, want := range []string{"--permission-mode manual", "--permission-prompt-tool stdio", "--restricted", "--safe-mode", "--strict-mcp-config", `"ask":["Bash","Read"`} {
		if !strings.Contains(line, want) {
			os.Exit(3)
		}
	}
	dir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", os.Getenv("CLAUDE_CODE_PROJECT_DIR_NAME"))
	if !strings.HasPrefix(dir, home) || os.Getenv("CLAUDE_SECURESTORAGE_CONFIG_DIR") == "" {
		os.Exit(3)
	}
	fmt.Fprintln(log, line)
	for in.Scan() {
		fmt.Fprintln(log, in.Text())
		switch text := in.Text(); {
		case strings.Contains(text, `"initialize"`):
			say(`{"type":"control_response","response":{"subtype":"success","response":{"account":{"email":"PRIVATE"},"models":[{"value":"default","resolvedModel":"claude-test","displayName":"Default","supportedEffortLevels":["low"]},{"value":"test","resolvedModel":"claude-test"}]}}}`)
		case strings.Contains(text, `"type":"user"`):
			fakeTool(home, "claude")
			_, id, _ := strings.Cut(line, "--session-id ")
			id, _, _ = strings.Cut(id, " ")
			if id != "" {
				os.MkdirAll(dir, 0700)
				os.WriteFile(filepath.Join(dir, id+".jsonl"), fmt.Appendf(nil, `{"type":"attachment","message":"PRIVATE"}
{"type":"user","timestamp":"2026-01-01T00:00:00.123Z","sessionId":%q,"message":{"role":"user","content":"test"}}
{"type":"user","isMeta":true,"message":{"role":"user","content":"PRIVATE"}}
{"type":"assistant","timestamp":"2026-01-01T01:00:01+01:00","message":{"role":"assistant","content":[{"type":"thinking","thinking":"PRIVATE"},{"type":"tool_use","id":"t","name":"Bash","input":{"command":"ls"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","is_error":true,"content":%q}]}}
{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}
`, id, claudeRejected), 0600)
			}
			say(`{"type":"system","subtype":"init","permissionMode":"default"}`)
			say(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m"}}}`)
			say(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text"}}}`)
			say(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}}`)
			say(`{"type":"assistant","message":{"id":"m","content":[{"type":"text","text":"Hello"}]}}`)
			say(`{"type":"control_request","request_id":"1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls","timeout":9}}}`)
		case strings.Contains(text, `"interrupt"`), strings.Contains(text, `"behavior"`):
			say(`{"type":"result","subtype":"success","is_error":false}`)
		}
	}
	fmt.Fprintln(log, "eof")
}

// agentTest ist ein LilChat mit nachgestellten CLIs. Ohne weitere Angabe ist immer das zuletzt
// verbundene Gerät gemeint.
type agentTest struct {
	*chatDevice
	t      *testing.T
	home   string
	server *httptest.Server
	chat   *chatServer
}

// chatDevice ist ein verbundener Browser.
type chatDevice struct {
	*browser
	ws     *websocket.Conn
	frames bytes.Buffer
}

// Ohne OpenCode im PATH. Der Chat bleibt mit den anderen beiden nutzbar.
func newAgentTest(t *testing.T) *agentTest {
	a := &agentTest{t: t, home: t.TempDir()}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude"} {
		script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestAgentProcess$ -- %s \"$@\"\n", binary, name)
		a.write(name, script)
	}
	a.write(".codex/auth.json", `{"tokens":{"access_token":"`+testToken+`"}}`)
	a.write(".claude/.credentials.json", `{}`)
	t.Setenv("PATH", a.home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("SOME_KEY", "SERVICE_SECRET")
	options := offline(a.home)
	options.codex, options.claude = "codex", filepath.Join(a.home, ".claude/.credentials.json")
	a.chat = newTestChat(t, options, nil)
	a.server = httptest.NewServer(newHandler(&collector{}, nil, nil, nil, a.chat, ""))
	t.Cleanup(a.server.Close)
	return a
}

func (a *agentTest) write(name, text string) {
	a.t.Helper()
	path := filepath.Join(a.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0700); err != nil {
		a.t.Fatal(err)
	}
}

// login meldet ein neues Gerät mit dem Einmalcode an und verbindet es.
func (a *agentTest) login() *chatDevice {
	a.t.Helper()
	file := filepath.Join(a.chat.dir.Name(), "login")
	eventually(a.t, "login code", func() bool { return readString(file) != "" })
	return a.enter(readString(file))
}

func (a *agentTest) enter(code string) *chatDevice {
	a.t.Helper()
	b := &browser{t: a.t, base: a.server.URL}
	b.want(200, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, code))
	a.chatDevice = &chatDevice{browser: b}
	a.connect()
	return a.chatDevice
}

// invite holt von einem angemeldeten Gerät den Code für ein weiteres.
func (d *chatDevice) invite() string {
	d.t.Helper()
	var answer struct{ Code string }
	json.Unmarshal([]byte(d.want(200, "POST", "/api/devices/code", "{}")), &answer)
	return answer.Code
}

func (d *chatDevice) connect() {
	d.t.Helper()
	ws, status, err := d.dial("/api/chat")
	if err != nil {
		d.t.Fatal(status, err)
	}
	d.ws = ws
}

func (d *chatDevice) next() (kind, raw string, err error) {
	_, msg, err := d.ws.ReadMessage()
	if err != nil {
		return "", "", err
	}
	d.frames.Write(msg)
	var m struct{ Type string }
	err = json.Unmarshal(msg, &m)
	return m.Type, string(msg), err
}

// read erwartet genau diese Meldungen. Den Stand aller Sessions (state) überspringt es, wenn er
// nicht ausdrücklich verlangt ist.
func (d *chatDevice) read(kinds ...string) (last string) {
	d.t.Helper()
	for _, want := range kinds {
		for {
			kind, raw, err := d.next()
			if err != nil {
				d.t.Fatalf("expected %s: %v", want, err)
			}
			if last = raw; kind == want {
				break
			} else if kind != "state" {
				d.t.Fatalf("expected %s, got %s", want, raw)
			}
		}
	}
	return last
}

// started liefert die Session eines gerade begonnenen Auftrags.
func (d *chatDevice) started() string {
	d.t.Helper()
	var m struct{ Data struct{ ID string } }
	json.Unmarshal([]byte(d.read("started")), &m)
	return m.Data.ID
}

var askID = regexp.MustCompile(`"id":"((?:codex|claude|agy)_[A-Z2-7]{26})"`)

// asked liefert die Kennung der Rückfrage in einer Meldung. Sie ist jedes Mal eine andere.
func asked(t *testing.T, raw string) string {
	t.Helper()
	m := askID.FindStringSubmatch(raw)
	if m == nil {
		t.Fatal("no request in ", raw)
	}
	return m[1]
}

// gone wartet, bis auch das Werkzeug in seiner eigenen Sitzung beendet ist.
func (a *agentTest) gone(name string) {
	a.t.Helper()
	pid, err := strconv.Atoi(readString(filepath.Join(a.home, name+".tool")))
	if err != nil {
		a.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if text := readString(fmt.Sprintf("/proc/%d/stat", pid)); text == "" || strings.Contains(text, ") Z ") {
			return
		}
	}
	syscall.Kill(pid, syscall.SIGKILL)
	a.t.Fatal(name, " left a tool running")
}

func TestChatAgents(t *testing.T) {
	a := newAgentTest(t)
	a.login()
	ready := a.read("ready")
	for _, want := range []string{`{"id":"opencode","reason":"nocli"`, `"id":"gpt-test"`, `{"id":"claude-test","name":"Test","variants":["low"]}`} {
		if !strings.Contains(ready, want) {
			t.Errorf("missing %s in %s", want, ready)
		}
	}
	if strings.Contains(ready, "hidden") || strings.Count(ready, "claude-test") != 1 {
		t.Error("unexpected models")
	}
	a.read("sessions", "session")
	codex := chatCommand{Action: "send", Text: "test", Provider: "codex", Model: "gpt-test"}
	claude := chatCommand{Action: "send", Text: "test", Provider: "claude", Model: "claude-test", Variant: "low"}

	a.ws.WriteJSON(codex)
	a.read("sessions", "started", "part", "delta", "delta")
	ask := a.read("ask")
	if !strings.Contains(ask, `["touch x","cwd: /else"]`) {
		t.Error("incomplete approval ", ask)
	}
	a.ws.WriteJSON(chatCommand{Action: "allow", ID: "codex_7", Session: testThread})
	a.read("error")
	a.ws.WriteJSON(chatCommand{Action: "reject", ID: asked(t, ask), Session: testThread})
	a.read("resolved", "sessions")
	if history := a.read("history"); !strings.Contains(history, "MessageAbortedError") || !strings.Contains(history, "cat auth") ||
		!strings.Contains(history, `"created":1767225600000`) || !strings.Contains(history, `"completed":1767225612000`) {
		t.Error("history ", history)
	}
	a.ws.WriteJSON(claude)
	a.read("sessions")
	started := a.started()
	a.read("part", "delta")
	if ask = a.read("ask"); !strings.Contains(ask, `["ls","timeout: 9"]`) {
		t.Error("incomplete approval ", ask)
	}
	a.ws.WriteJSON(chatCommand{Action: "reject", ID: asked(t, ask), Session: started})
	a.read("resolved", "sessions")
	if history := a.read("history"); !strings.Contains(history, `"status":"rejected"`) || !strings.Contains(history, "MessageAbortedError") ||
		!strings.Contains(history, `"created":1767225600123`) || !strings.Contains(history, `"created":1767225601000`) {
		t.Error("history ", history)
	}
	a.gone("claude")

	// YOLO gilt für einen Auftrag und läuft über dieselben Rückfragen.
	claude.ID, claude.Yolo = started, true
	a.ws.WriteJSON(claude)
	a.read("sessions", "started", "part", "delta", "resolved", "sessions", "history")
	claude.Yolo = false
	a.ws.WriteJSON(claude)
	a.read("sessions", "started", "part", "delta", "ask")
	a.ws.WriteJSON(chatCommand{Action: "abort"})
	a.read("sessions", "history")

	// Fremde Sessions und ein Wechsel der CLI sind ausgeschlossen.
	claude.ID = testThread
	for _, cmd := range []chatCommand{claude, {Action: "open", ID: testAlien}, {Action: "delete", ID: testAlien}, {Action: "fork", ID: testAlien}} {
		a.ws.WriteJSON(cmd)
		a.read("error")
	}
	a.ws.WriteJSON(chatCommand{Action: "fork", ID: started})
	var fork struct{ Data struct{ ID string } }
	a.read("sessions")
	json.Unmarshal([]byte(a.read("history")), &fork)
	if fork.Data.ID == started || !agentSession.MatchString(fork.Data.ID) {
		t.Fatal("fork")
	}
	a.ws.WriteJSON(chatCommand{Action: "pin", ID: fork.Data.ID})
	a.ws.WriteJSON(chatCommand{Action: "archive", IDs: []string{fork.Data.ID, testThread}})
	a.read("sessions")
	if list := a.read("sessions"); strings.Count(list, `"archived":0`) != 1 || !strings.Contains(list, `"pinned":true`) {
		t.Error("archive ", list)
	}
	codex.ID = testThread
	a.ws.WriteJSON(codex)
	a.read("error")

	// Codex führt den Thread nicht als eigenen, also bleibt er unangetastet.
	a.write("alien", "yes")
	a.ws.WriteJSON(chatCommand{Action: "delete", ID: testThread})
	a.read("error")
	if strings.Contains(readString(filepath.Join(a.home, "codex.log")), "thread/delete") {
		t.Fatal("deleted a foreign thread")
	}
	os.Remove(filepath.Join(a.home, "alien"))
	a.write("forked", "yes")
	a.ws.WriteJSON(chatCommand{Action: "delete", ID: testThread})
	if why := a.read("error"); !strings.Contains(why, "forked") {
		t.Error("deletion not explained ", why)
	}
	os.Remove(filepath.Join(a.home, "forked"))
	a.ws.WriteJSON(chatCommand{Action: "delete", IDs: []string{testThread, started, fork.Data.ID}})
	if list := a.read("sessions"); !strings.Contains(list, `"data":[]`) {
		t.Error("delete ", list)
	}
	if left, _ := filepath.Glob(filepath.Join(a.chat.options.claudeDir(), "projects/lilchat/*")); len(left) != 0 {
		t.Error("transcripts left ", left)
	}

	// Der Browser geht mitten in der Freigabe.
	codex.ID = ""
	a.ws.WriteJSON(codex)
	a.read("sessions", "started", "part", "delta", "delta", "ask")
	a.ws.Close()
	a.gone("codex")
	a.login()
	a.read("ready", "sessions", "session")
	a.ws.Close()

	log := readString(filepath.Join(a.home, "codex.log"))
	for _, want := range []string{`{"decision":"decline"}`, `"approvalPolicy":"untrusted"`, `"trust_level":"untrusted"`, `"alien":{"enabled":false}`, `auth.json":"deny"`, `"effort":"low"`, "thread/delete", "turn/interrupt", "eof"} {
		if !strings.Contains(log, want) {
			t.Errorf("codex never received %s", want)
		}
	}
	if strings.Contains(log, `"accept"`) || strings.Contains(log, "never") || strings.Contains(log, "danger") || strings.Contains(log, "config/value") {
		t.Error("unsafe codex request")
	}
	log = readString(filepath.Join(a.home, "claude.log"))
	if strings.Count(log, `"behavior":"allow"`) != 1 || strings.Count(log, `"behavior":"deny"`) != 1 || !strings.Contains(log, "--resume "+started) || !strings.Contains(log, `"interrupt"`) {
		t.Error("unexpected claude requests")
	}
	for _, secret := range []string{testToken, "secret-512", "PRIVATE"} {
		if strings.Contains(a.frames.String(), secret) {
			t.Errorf("%s reached the browser", secret)
		}
	}
}

func TestChatAgentsUnavailable(t *testing.T) {
	a := newAgentTest(t)
	check := func(codex, claude string) {
		t.Helper()
		a.login()
		ready := a.read("ready")
		for id, reason := range map[string]string{"codex": codex, "claude": claude} {
			if !strings.Contains(ready, fmt.Sprintf(`{"id":%q,"reason":%q,"models":[]}`, id, reason)) {
				t.Errorf("expected %s %s in %s", id, reason, ready)
			}
		}
		a.read("sessions", "session")
		// Ein fehlender Agent beendet die Verbindung nicht.
		time.Sleep(20 * time.Millisecond)
		a.ws.WriteJSON(chatCommand{Action: "open", ID: testAlien})
		a.read("error")
		a.ws.Close()
	}
	a.write("signedout", "yes")
	check("nologin", "nologin")
	a.write(".codex/rules/default.rules", "# comment\nprefix_rule(pattern=[\"ls\"])\n")
	os.Remove(filepath.Join(a.home, "claude"))
	if _, err := toolCommand(context.Background(), "claude"); err != nil {
		check("rules", "nocli")
	}
	a.chat.options.codex, a.chat.options.claude = "off", "off"
	check("providerOff", "providerOff")
}

// Meldet Codex andere Freigaben als verlangt, beginnt kein Auftrag.
func TestCodexUnsafeThread(t *testing.T) {
	a := newAgentTest(t)
	a.write("unsafe", "yes")
	a.login()
	a.read("ready", "sessions", "session")
	a.ws.WriteJSON(chatCommand{Action: "send", Text: "test", Provider: "codex", Model: "gpt-test"})
	a.read("error")
	if log := readString(filepath.Join(a.home, "codex.log")); !strings.Contains(log, "thread/start") || strings.Contains(log, "turn/start") {
		t.Fatal("turn without approvals")
	}
}

func TestCodexRefuses(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	c := codexAgent{cwd: "/work", process: &agentProcess{stdin: w}, asks: map[string]codexAsk{},
		turns: map[string]*codexTurn{testThread: {changes: map[string][]codexChange{"file": {{Path: "/work/a", Diff: "+b"}}}}}}
	answers := bufio.NewReader(r)
	for _, tc := range []struct{ method, params, want string }{
		{"item/commandExecution/requestApproval", `"threadId":"` + testAlien + `","command":"ls"`, `"decline"`},
		{"item/commandExecution/requestApproval", `"threadId":"` + testThread + `"`, `"decline"`},
		{"item/commandExecution/requestApproval", `"threadId":"` + testThread + `","command":"ls","kind":"writeStdin"`, `"decline"`},
		{"item/fileChange/requestApproval", `"threadId":"` + testThread + `","itemId":"unknown"`, `"decline"`},
		{"item/fileChange/requestApproval", `"threadId":"` + testThread + `","itemId":"file","grantRoot":"/"`, `"decline"`},
		{"item/tool/requestUserInput", `"threadId":"` + testThread + `","questions":[{"id":"q","isSecret":true}]`, `"answers":{}`},
		{"item/permissions/requestApproval", `"threadId":"` + testThread + `"`, `"error"`},
		{"mcpServer/elicitation/request", `"threadId":"` + testThread + `"`, `"error"`},
	} {
		if _, ok := c.ask(codexMessage{ID: json.RawMessage("1"), Method: tc.method, Params: json.RawMessage("{" + tc.params + "}")}); ok {
			t.Errorf("%s %s reached the browser", tc.method, tc.params)
		}
		if line, _ := answers.ReadString('\n'); !strings.Contains(line, tc.want) {
			t.Errorf("%s: %s", tc.method, line)
		}
	}
	ask, ok := c.ask(codexMessage{ID: json.RawMessage("2"), Method: "item/fileChange/requestApproval", Params: json.RawMessage(`{"threadId":"` + testThread + `","itemId":"file"}`)})
	if !ok || !strings.Contains(strings.Join(ask.Patterns, " "), "/work/a +b") {
		t.Fatal("file change not shown")
	}
	if c.reply(testAlien, chatCommand{Action: "allow", ID: ask.ID}) == nil {
		t.Fatal("approval given for another thread")
	}
	if c.reply(testThread, chatCommand{Action: "allow", ID: ask.ID}) != nil || c.reply(testThread, chatCommand{Action: "allow", ID: ask.ID}) == nil {
		t.Fatal("approval must work exactly once")
	}
	if line, _ := answers.ReadString('\n'); line != `{"id":2,"result":{"decision":"accept"}}`+"\n" {
		t.Fatal(line)
	}
}

func TestClaudeRequest(t *testing.T) {
	if _, ok := claudeRequest("Agent", map[string]any{"prompt": "x"}); ok {
		t.Fatal("unknown tool accepted")
	}
	r, ok := claudeRequest("Edit", map[string]any{"replace_all": true, "new_string": "b", "old_string": "a", "file_path": "/x"})
	if !ok || !slices.Equal(r.Patterns, []string{"/x", "old_string: a", "new_string: b", "replace_all: true"}) {
		t.Fatal(r.Patterns)
	}
	r, ok = claudeRequest(claudeQuestion, map[string]any{"questions": []any{map[string]any{"question": "Which?", "multiSelect": true, "options": []any{map[string]any{"label": "A"}}}}})
	if !ok || len(r.Questions) != 1 || !r.Questions[0].Multiple || r.Questions[0].Options[0].Label != "A" {
		t.Fatal("question")
	}
}

func TestLoginSecrets(t *testing.T) {
	file := filepath.Join(t.TempDir(), "auth.json")
	os.WriteFile(file, []byte(`{"auth_mode":"chatgpt-long-enough-name","OPENAI_API_KEY":null,"tokens":{"refresh_token":"`+testToken+`"},"claudeAiOauth":{"accessToken":"other-secret-1234"}}`), 0600)
	got := loginSecrets(file)
	slices.Sort(got)
	if !slices.Equal(got, []string{"other-secret-1234", testToken}) {
		t.Fatal(got)
	}
}

// Endet ein Thread des Dienstes, darf das keine CLI treffen.
func TestChildOutlivesThreads(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "300")
	done, err := startChild(cmd)
	if err != nil {
		t.Fatal(err)
	}
	// Gleichzeitig, damit auch jeder gerade freie Thread belegt ist.
	var held, ended sync.WaitGroup
	release := make(chan struct{})
	for range 100 {
		held.Add(1)
		ended.Go(func() {
			runtime.LockOSThread() // ohne Unlock endet der Thread mit der Goroutine
			held.Done()
			<-release
		})
	}
	held.Wait()
	close(release)
	ended.Wait()
	select {
	case <-done:
		t.Fatal("child killed with a thread")
	case <-time.After(200 * time.Millisecond):
	}
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	<-done
}
