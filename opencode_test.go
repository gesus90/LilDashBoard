package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openCodeChat ist eine laufende Session mit einer nachgestellten API von OpenCode und einem
// Browser, der sie zeigt. Den Stand aller Sessions (state) lässt frames weg.
func openCodeChat(t *testing.T, api http.HandlerFunc) (c *chatSession, frames func() string) {
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	var sent []string
	v := viewer(&sent)
	v.current = "ses_1"
	c = &chatSession{
		options: chatOptions{root: t.TempDir(), cwd: "/work"},
		api:     &openCode{ctx: context.Background(), client: server.Client(), url: server.URL},
		views:   []*chatView{v},
	}
	if err := c.options.writeShell(); err != nil {
		t.Fatal(err)
	}
	c.begin("ses_1", "", false, nil)
	return c, func() string {
		var out strings.Builder
		for _, raw := range sent {
			if !strings.Contains(raw, `"type":"state"`) {
				out.WriteString(raw + "\n")
			}
		}
		sent = nil
		return out.String()
	}
}

func (c *chatSession) receive(t *testing.T, raw string) {
	t.Helper()
	var e chatEvent
	if err := decode([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if err := c.event(e); err != nil {
		t.Fatal(raw, err)
	}
}

// Am 01.01.2027 endete die Verbindung in 1.8.2 bei einer Websuche. OpenCode 1.19.5 kann die
// Liste offener Rückfragen nicht ausgeben, wenn dem Werkzeug eine Angabe fehlt.
func TestOpenCodeApprovals(t *testing.T) {
	var calls []string
	refuse := false
	c, frames := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(raw))
		if r.Method == "GET" || refuse {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"name":"BadRequest","data":{"message":"Expected JSON value, got undefined\n  at [0][\"metadata\"][\"numResults\"]"}}`)
			return
		}
		io.WriteString(w, "true")
	})
	asked := func(id, permission, pattern, metadata string) string {
		return fmt.Sprintf(`{"type":"permission.asked","properties":{"id":%q,"sessionID":"ses_1","permission":%q,"patterns":[%q],"metadata":{%s}}}`, id, permission, pattern, metadata)
	}
	for _, tc := range []struct{ event, want string }{
		{asked("per_1", "websearch", "OpenCode", `"query":"OpenCode","provider":"parallel"`), `"patterns":["OpenCode"]`},
		{asked("per_2", "glob", "*.go", `"pattern":"*.go"`), `"patterns":["*.go"]`},
		{asked("per_3", "bash", "echo no", `"command":"cd /; echo no"`), `"patterns":["cd /; echo no"]`},
		{asked("per_4", "edit", "a.txt", `"diff":"Index: PRIVATE\n@@ -1 +1 @@\n-old\n+new","filepath":"PRIVATE"`), `"patterns":["a.txt","@@ -1 +1 @@\n-old\n+new"]`},
		{asked("per_5", "external_directory", "/etc/*", `"command":"cat /etc/hosts"`), `"patterns":["/etc/*","cat /etc/hosts"]`},
		{`{"type":"question.asked","properties":{"id":"que_1","sessionID":"ses_1","questions":[{"question":"Which?","options":[]}]}}`, `"question":"Which?"`},
	} {
		c.receive(t, tc.event)
		if got := frames(); !strings.Contains(got, `"type":"ask"`) || !strings.Contains(got, tc.want) || strings.Contains(got, "PRIVATE") {
			t.Errorf("expected %s in %s", tc.want, got)
		}
	}
	c.receive(t, asked("per_1", "websearch", "again", ""))
	c.receive(t, strings.Replace(asked("per_9", "bash", "ls", ""), "ses_1", "ses_2", 1))
	if got := frames(); got != "" || len(calls) != 0 {
		t.Fatal("repeated or foreign request ", got, calls)
	}

	// Die Shell führt nur aus, was hier erlaubt wurde.
	shell := func(command string) string {
		out, _ := exec.Command(c.options.shell(), "-c", command).Output()
		return string(out)
	}

	// Eine Ablehnung beendet bei OpenCode alle offenen Rückfragen der Session.
	v := c.views[0]
	if err := c.command(v, chatCommand{Action: "reject", ID: "per_3", Session: "ses_1"}); err != nil {
		t.Fatal(err)
	}
	if got := shell("cd /; echo no"); got != "" {
		t.Fatal("rejected command ran ", got)
	}
	for _, id := range []string{"per_3", "per_2", "per_0"} {
		c.receive(t, `{"type":"permission.replied","properties":{"sessionID":"ses_1","requestID":"`+id+`","reply":"reject"}}`)
	}
	c.receive(t, `{"type":"question.rejected","properties":{"sessionID":"ses_1","requestID":"que_1"}}`)
	if got := frames(); strings.Count(got, "resolved") != 3 || c.command(v, chatCommand{Action: "allow", ID: "per_2", Session: "ses_1"}) != errStale {
		t.Fatal("stale approvals ", got)
	}

	// YOLO beantwortet nur neue Rückfragen. Scheitert das, entscheidet der Browser.
	c.begin("ses_1", "", true, nil)
	calls = nil
	c.receive(t, asked("per_6", "bash", "echo yes", `"command":"echo yes"`))
	if got := frames(); !strings.Contains(got, `"resolved"`) || len(calls) != 1 || calls[0] != `POST /permission/per_6/reply {"reply":"once"}` {
		t.Fatal(got, calls)
	}
	if first, second := shell("echo yes"), shell("echo yes"); first != "yes\n" || second != "" {
		t.Fatalf("expected one run, got %q and %q", first, second)
	}
	refuse = true
	c.receive(t, asked("per_7", "webfetch", "https://example.com", ""))
	if got := frames(); !strings.Contains(got, `"type":"ask"`) {
		t.Fatal("unanswered request hidden ", got)
	}
}

// OpenCode fragt nur nach erkannten Programmen und führt den Rest ohne Rückfrage aus.
func TestOpenCodeShell(t *testing.T) {
	o := chatOptions{root: filepath.Join(t.TempDir(), "it's a folder"), cwd: "/work"}
	file := filepath.Join(t.TempDir(), "file")
	run := func(command, want string) {
		t.Helper()
		out, _ := exec.Command(o.shell(), "-c", command).CombinedOutput()
		if !strings.HasPrefix(string(out), want) || want == "" && len(out) > 0 {
			t.Errorf("%q: %s", command, out)
		}
	}
	if err := o.writeShell(); err != nil {
		t.Fatal(err)
	}
	const refused = "LilChat was not asked"
	for _, command := range []string{"> " + file, "cd . > " + file, "echo one", ""} {
		run(command, refused)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("file created without approval")
	}
	command := "printf '%s\\n' \"two  words\" 'ä'\n"
	o.approve("per_1", command)
	o.approve("per_2", command)
	run(strings.TrimSpace(command), refused)
	run(command+"; echo more", refused)
	run(command, "two  words\nä\n")
	run(command, "two  words\nä\n")
	run(command, refused)
	o.approve("per_3", command)
	if err := o.writeShell(); err != nil {
		t.Fatal(err)
	}
	run(command, refused) // nach einem Neustart gilt keine alte Freigabe
}

func TestOpenCodeRules(t *testing.T) {
	o := chatOptions{root: t.TempDir(), cwd: "/work"}
	rule := func(permission, pattern, action string) string {
		return fmt.Sprintf(`{"permission":%q,"pattern":%q,"action":%q}`, permission, pattern, action)
	}
	all, ask := rule("*", "*", "allow"), rule("*", "*", "ask")
	for _, tc := range []struct {
		shell string
		rules []string
		want  error
	}{
		{o.shell(), []string{all, rule("read", "*", "allow"), ask, rule("question", "*", "allow"), rule("task", "*", "deny"), rule("external_directory", o.directory()+"/data/opencode/tool-output/*", "allow")}, nil},
		{o.shell(), []string{ask, rule("bash", "*", "allow")}, errRules}, // so aus ~/.opencode/opencode.json
		{o.shell(), []string{ask, rule("external_directory", "/etc/*", "allow")}, errRules},
		{o.shell(), []string{ask, all}, errRules},
		{o.shell(), nil, errRules},
		{"/bin/bash", []string{ask}, errRules},
	} {
		c, _ := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/config" {
				fmt.Fprintf(w, `{"shell":%q}`, tc.shell)
				return
			}
			fmt.Fprintf(w, `[{"name":"plan","permission":[%s]},{"name":"build","permission":[%s]}]`, ask, strings.Join(tc.rules, ","))
		})
		if err := c.api.checkRules(o); err != tc.want {
			t.Errorf("%v: %v", tc.rules, err)
		}
	}
}

func TestOpenCodeFolders(t *testing.T) {
	o := chatOptions{root: t.TempDir(), cwd: "/work"}
	config := filepath.Join(o.directory(), "config/opencode")
	mode := func() os.FileMode {
		if err := o.skipInstall(); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(config)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	if mode() != 0500 {
		t.Fatal("OpenCode would install packages and stop responding")
	}
	os.Chmod(config, 0700)
	os.WriteFile(filepath.Join(config, "package-lock.json"), []byte("{}"), 0600)
	if mode() != 0700 {
		t.Fatal("changed a finished installation")
	}

	// Erst warten, bis OpenCode die Modellliste erneuert hat.
	models := filepath.Join(o.directory(), "cache/opencode/models.json")
	os.MkdirAll(filepath.Dir(models), 0700)
	os.WriteFile(models, nil, 0600)
	start := time.Now()
	o.awaitModels(context.Background(), o.modelsLoaded())
	if time.Since(start) > time.Second {
		t.Fatal("waited for a fresh list")
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(models, old, old)
	time.AfterFunc(100*time.Millisecond, func() { os.WriteFile(models, nil, 0600) })
	o.awaitModels(context.Background(), o.modelsLoaded())
	if time.Since(o.modelsLoaded()) > time.Minute || time.Since(start) > 2*time.Second {
		t.Fatal("did not wait for the new list")
	}
}

// Die Texte stammen von OpenRouter, OpenCode Zen und OpenCode selbst.
func TestProviderReason(t *testing.T) {
	var words map[string]string
	if err := json.Unmarshal([]byte(asset("lang/en.json")), &words); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ raw, want string }{
		{`{"name":"APIError","data":{"statusCode":400,"message":"Upstream request failed: Model is unavailable.","responseBody":"{\"error\":{\"type\":\"server_error\"}}"}}`, "gone"},
		{`{"name":"APIError","data":{"statusCode":401,"message":"Model x is not supported","responseBody":"{\"error\":{\"type\":\"ModelError\"}}"}}`, "gone"},
		{`{"name":"APIError","data":{"statusCode":404,"message":"This model is unavailable for free. The paid version is available now"}}`, "gone"},
		{`{"name":"UnknownError","data":{"message":"Model not found: openrouter/x."}}`, "gone"},
		{`{"name":"APIError","data":{"statusCode":404,"message":"No endpoints found that support tool use."}}`, "noTools"},
		{`{"name":"APIError","data":{"statusCode":404,"message":"No endpoints found matching your data policy (Free model training)."}}`, "privacy"},
		{`{"name":"APIError","data":{"statusCode":404,"message":"0 endpoints out of 1 requested are available matching your guardrail restrictions and data policy. ZDR violation (account settings): 1 endpoint excluded"}}`, "privacy"},
		{`{"name":"APIError","data":{"statusCode":401,"message":"User not found."}}`, "access"},
		{`{"name":"APIError","data":{"statusCode":429,"message":"Rate limit exceeded: free-models-per-day. Add 10 credits to unlock 1000 free model requests per day"}}`, "limit"},
		{`{"name":"APIError","data":{"statusCode":429,"message":"Provider returned error"}}`, "limit"},
		{`{"name":"APIError","data":{"statusCode":402,"message":"This request requires more credits"}}`, "credit"},
		{`{"name":"APIError","data":{"statusCode":401,"message":"No payment method.","responseBody":"{\"error\":{\"type\":\"CreditsError\"}}"}}`, "credit"},
		{`{"name":"APIError","data":{"statusCode":403,"message":"Input requires moderation"}}`, "filtered"},
		{`{"name":"ContentFilterError","data":{"message":"The response was blocked"}}`, "filtered"},
		{`{"name":"ContextOverflowError","data":{"message":"maximum context length is 8192 tokens"}}`, "tooLong"},
		{`{"name":"APIError","data":{"statusCode":502,"message":"Bad Gateway"}}`, "down"},
		{`{"name":"UnknownError","data":{"message":"{\"code\":502,\"message\":\"Bad thing\"}"}}`, "down"},
		{`{"name":"UnknownError","data":{"message":"{\"code\":422,\"message\":\"Tool call was cut off at the output limit\"}"}}`, "refused"},
		{`{"name":"APIError","data":{"statusCode":400,"message":"Provider returned error"}}`, "down"},
		{`{"name":"APIError","data":{"statusCode":400,"message":"reasoning.effort: unsupported value"}}`, "refused"},
		{`{"name":"MessageAbortedError","data":{"message":"Aborted"}}`, ""},
		{`{"name":"UnknownError","data":{"message":"something else","statusCode":"odd"}}`, ""},
		{`{"name":"UnknownError"}`, ""},
	} {
		var e chatError
		if err := json.Unmarshal([]byte(tc.raw), &e); err != nil || e.Reason != tc.want {
			t.Errorf("%s: got %q, want %q (%v)", tc.raw, e.Reason, tc.want, err)
		}
		if tc.want != "" && words["chat."+tc.want] == "" {
			t.Errorf("no text for %s", tc.want)
		}
		if out, _ := json.Marshal(e); strings.Contains(string(out), "message") {
			t.Errorf("provider text in %s", out)
		}
	}
	c, frames := openCodeChat(t, http.NotFound)
	status := func(text string) {
		c.receive(t, `{"type":"session.status","properties":{"sessionID":"ses_1","status":`+text+`}}`)
	}
	status(`{"type":"busy"}`)
	status(`{"type":"retry","attempt":1,"message":"Free usage exceeded, subscribe to Go","next":1798848000000}`)
	status(`{"type":"busy"}`)
	status(`{"type":"busy"}`)
	status(`{"type":"retry","attempt":2,"message":"No allowed providers are available","next":1}`)
	c.receive(t, `{"type":"session.error","properties":{"sessionID":"ses_1","error":{"name":"APIError","data":{"statusCode":429,"message":"PRIVATE"}}}}`)
	want := `{"data":{"next":1798848000000,"reason":"limit"},"session":"ses_1","type":"retry"}
{"data":null,"session":"ses_1","type":"retry"}
{"data":{"next":1,"reason":"down"},"session":"ses_1","type":"retry"}
{"data":"limit","session":"ses_1","type":"error"}
`
	if got := frames(); got != want {
		t.Fatal(got)
	}
}

// Ein ungewöhnlicher Werkzeugaufruf sperrte die Session dauerhaft. Nach einem Fehler meldet
// OpenCode das Ende, bevor die Nachricht gespeichert ist.
func TestOpenCodeHistory(t *testing.T) {
	loads := 0
	c, frames := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" {
			io.WriteString(w, `[{"id":"ses_1"}]`)
			return
		}
		loads++
		last := `{"info":{"role":"assistant","time":{"created":1}},"parts":[{"type":"tool","tool":"bash","state":{"status":"running","input":{"command":"sleep"}}}]}`
		if loads > 1 {
			last = `{"info":{"role":"assistant","time":{"created":1,"completed":2},"error":{"name":"APIError","data":{"statusCode":404,"message":"PRIVATE"}}},"parts":[{"type":"tool","tool":"bash","state":{"status":"error","input":{"command":"sleep"},"error":"Tool execution aborted"}}]}`
		}
		fmt.Fprintf(w, `[{"info":{"role":"user"},"parts":[{"type":"text","text":"hello"}]},
			{"info":{"role":"assistant"},"parts":[{"type":"tool","tool":"bash","state":{"status":"error","input":{"command":["ls","-l"]},"error":"invalid"}},
				{"type":"tool","tool":"grep","state":{"status":"error","input":{"pattern":5},"error":"The user rejected permission to use this specific tool call."}}]},
			{"info":{"role":"user"},"parts":[{"type":"compaction"}]},%s]`, last)
	})
	c.receive(t, `{"type":"session.idle","properties":{"sessionID":"ses_1"}}`)
	got := frames()
	if len(c.jobs) != 0 || loads != 2 || strings.Count(got, `"role":"user"`) != 1 || strings.Count(got, `"role":"assistant"`) != 2 || strings.Contains(got, "PRIVATE") {
		t.Fatal(loads, got)
	}
	for _, want := range []string{`"time":{"created":1,"completed":2}`, `"error":"invalid"`, `"status":"rejected"`, `"reason":"gone"`, `"error":"Tool execution aborted"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

// OpenCode gibt einer Verzweigung kein Modell. LilChat übernimmt das letzte aus dem Verlauf.
func TestOpenCodeForkModel(t *testing.T) {
	c, frames := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /session/ses_1/fork":
			io.WriteString(w, `{"id":"ses_2"}`)
		case "GET /session":
			io.WriteString(w, `[{"id":"ses_1","model":{"id":"old","providerID":"opencode"}},{"id":"ses_2"}]`)
		default:
			io.WriteString(w, `[{"info":{"role":"user","model":{"modelID":"old","providerID":"opencode"}},"parts":[{"type":"text","text":"a"}]},
				{"info":{"role":"user","model":{"modelID":"new","providerID":"openrouter","variant":"high"}},"parts":[{"type":"text","text":"b"}]}]`)
		}
	})
	c.sessions = map[string]*chatSummary{"ses_1": {ID: "ses_1"}}
	if err := c.command(c.views[0], chatCommand{Action: "fork", ID: "ses_1"}); err != errBusy {
		t.Fatal("forked in the middle of an answer ", err)
	}
	c.end(c.jobs["ses_1"])
	if err := c.command(c.views[0], chatCommand{Action: "fork", ID: "ses_1"}); err != nil {
		t.Fatal(err)
	}
	if got := frames(); !strings.Contains(got, `{"data":{"id":"ses_2","model":{"id":"new","providerID":"openrouter","variant":"high"},"modelInfo":{"name":"New"}},"type":"sessionModel"}`) {
		t.Fatal(got)
	}
}

// Ein PDF von 7 MB steht als Base64 in einer einzigen Zeile des Ereignisstroms.
func TestOpenCodeLongEvent(t *testing.T) {
	c, _ := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "data: {\"type\":\"message.part.updated\",\"properties\":{\"part\":{\"attachments\":%q}}}\n\n", strings.Repeat("x", 10<<20))
		io.WriteString(w, "data: {\"type\":\"session.idle\",\"properties\":{\"sessionID\":5}}\n\n")
	})
	events, err := c.api.events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"message.part.updated", "session.idle"} {
		if e := <-events; e.Type != want {
			t.Fatalf("expected %s, got %q", want, e.Type)
		}
	}
}

// Nur nachweislich kostenlose Modelle stehen oben. OpenCode meldet fehlende Preise als 0.
func TestOpenCodeFreeModels(t *testing.T) {
	c, frames := openCodeChat(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/session" {
			io.WriteString(w, "[]")
			return
		}
		free, paid := `{"cost":{"input":0,"output":0}}`, `{"cost":{"input":1,"output":2}}`
		fmt.Fprintf(w, `{"providers":[{"id":"openrouter","models":{"a/paid":%[2]s,"google/lyria":%[1]s,"openrouter/auto":%[1]s,"openrouter/free":%[1]s,"z/model:free":%[1]s}},
			{"id":"zai-coding-plan","models":{"glm-5.3":%[1]s}},
			{"id":"opencode","models":{"a-paid":%[2]s,"big-pickle":%[1]s}}]}`, free, paid)
	})
	if err := c.init(); err != nil {
		t.Fatal(err)
	}
	frames()
	c.join(c.views[0])
	var ready struct {
		Data struct{ Providers []chatProvider }
	}
	line, _, _ := strings.Cut(frames(), "\n")
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		t.Fatal(err)
	}
	var got, freeIDs []string
	for _, p := range ready.Data.Providers {
		for _, m := range p.Models {
			got = append(got, m.ID)
			if m.Free {
				freeIDs = append(freeIDs, m.ID)
			}
		}
	}
	if want := "big-pickle a-paid glm-5.3 openrouter/free z/model:free a/paid google/lyria openrouter/auto"; strings.Join(got, " ") != want {
		t.Fatal(got)
	}
	if wantFree := "big-pickle openrouter/free z/model:free"; strings.Join(freeIDs, " ") != wantFree {
		t.Fatalf("unexpected free models: %v", freeIDs)
	}
}
