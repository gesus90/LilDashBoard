package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestChatPage(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var chat *chatServer
		if enabled {
			chat = &chatServer{}
		}
		h := newHandler(&collector{}, nil, nil, nil, chat, "")
		for _, proxy := range []bool{false, true} {
			r := terminalRequest("/")
			if proxy {
				r.Header.Set("Via", "")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			page := w.Body.String()
			if !strings.Contains(page, `href="#chat"`) || !strings.Contains(page, `id="chat"`) || strings.Contains(w.Header().Get("Content-Security-Policy"), "unsafe-inline") {
				t.Fatal("missing chat navigation or unsafe page")
			}
			if strings.Contains(page, "/api/chat") != (enabled && !proxy) || strings.Contains(page, `data-t="chat.disabled"`) == enabled || strings.Contains(page, `data-t="chat.blocked"`) != (enabled && proxy) {
				t.Errorf("unexpected chat availability enabled=%v proxy=%v", enabled, proxy)
			}
		}
		for _, path := range []string{"/api/chat", "/api/chat/event", "/api/chat/session"} {
			w := httptest.NewRecorder()
			r := terminalRequest(path)
			r.Header.Del("Origin")
			h.ServeHTTP(w, r)
			want := 404
			if enabled && path == "/api/chat" {
				want = 403
			}
			if w.Code != want {
				t.Errorf("%s status %d, want %d", path, w.Code, want)
			}
		}
	}
	demo, csp := demoPage()
	if !strings.Contains(csp, "connect-src 'none'") || !bytes.Contains(demo, []byte(`id="chat-panel"`)) {
		t.Fatal("missing offline demo")
	}
	for _, bad := range []string{"new WebSocket", "/api/chat", "chat/login", "OPENCODE_SERVER_PASSWORD", "OPENROUTER_API_KEY", "ZHIPU_API_KEY"} {
		if bytes.Contains(demo, []byte(bad)) {
			t.Errorf("found %s in demo", bad)
		}
	}
}

func TestChatGate(t *testing.T) {
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Origin", "https://localhost:8080") },
		func(r *http.Request) { r.Header.Add("Origin", "http://localhost:8080") },
		func(r *http.Request) { r.Host = "alien.test:8080"; r.Header.Set("Origin", "http://"+r.Host) },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Set("X-Forwarded-For", "") },
		func(r *http.Request) { r.RemoteAddr = "203.0.113.1:1234" },
		func(r *http.Request) { r.URL.RawQuery = "code=bad" },
		func(r *http.Request) { *r = *r.WithContext(context.Background()) },
	} {
		r := terminalRequest("/api/chat")
		change(r)
		w := httptest.NewRecorder()
		new(chatServer).ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("expected 403, got %d", w.Code)
		}
	}
}

func TestChatLogin(t *testing.T) {
	dir := t.TempDir()
	s, err := newChat("", dir, "off", "off", "off", "off", "off", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if second, err := newChat("", dir, "off", "off", "off", "off", "off", nil); err == nil {
		second.close()
		t.Fatal("second server overwrote login")
	}
	file := filepath.Join(s.dir.Name(), "login")
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("login file must be private")
	}
	code := readString(file)
	if len(code) < 26 || s.login("wrong") || !s.login(code) || s.login(code) || readString(file) != "" {
		t.Fatal("invalid one-time code lifecycle")
	}
	if err = s.issue(); err != nil || readString(file) == code || s.login(code) {
		t.Fatal("code replay")
	}
}

const testRouter = "router-dummy-secret-128"
const testZai = "zai-dummy-secret-256"

// Kleines OpenCode-Testprogramm im Kindprozess. Ohne installierte CLI,
// echte Schlüssel, externe Verbindungen oder Befehle des Nutzers.
func TestChatProcess(t *testing.T) {
	at := slices.Index(os.Args, "--")
	if at < 0 || !slices.Contains(os.Args[at+1:], "serve") {
		return
	}
	args := strings.Join(os.Args[at+1:], " ")
	password := os.Getenv("OPENCODE_SERVER_PASSWORD")
	if !strings.Contains(args, "--hostname 127.0.0.1 --port 0") || len(password) < 32 ||
		strings.Contains(args, password) || strings.Contains(args, testRouter) || strings.Contains(args, testZai) ||
		os.Getenv("OPENROUTER_API_KEY") != testRouter || os.Getenv("ZHIPU_API_KEY") != testZai ||
		os.Getenv("OPENCODE_CONFIG") != "" || os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG") != "true" ||
		!strings.Contains(os.Getenv("OPENCODE_CONFIG_CONTENT"), `"*":"ask"`) {
		os.Exit(1)
	}
	var config struct{ Shell string }
	private := filepath.Dir(os.Getenv("XDG_CONFIG_HOME"))
	fi, err := os.Stat(filepath.Join(private, "config/opencode"))
	if json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &config) != nil || os.Getenv("OPENCODE_TEST_HOME") != private ||
		!strings.HasPrefix(config.Shell, private+"/") || err != nil || fi.Mode().Perm() != 0500 {
		os.Exit(1)
	}
	models := filepath.Join(private, "cache/opencode/models.json")
	os.MkdirAll(filepath.Dir(models), 0700)
	os.WriteFile(models, nil, 0600)
	os.WriteFile(filepath.Join(os.Getenv("HOME"), "pid"), []byte(strconv.Itoa(os.Getpid())), 0600)
	fmt.Fprintln(os.Stderr, testRouter)
	events := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "opencode" || p != password {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/event":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case event := <-events:
					fmt.Fprintf(w, "data: %s\n\n", event)
					w.(http.Flusher).Flush()
				}
			}
		case "/config":
			fmt.Fprintf(w, `{"shell":%q}`, config.Shell)
		case "/agent":
			io.WriteString(w, `[{"name":"build","permission":[{"permission":"*","pattern":"*","action":"ask"}]}]`)
		case "/config/providers":
			fmt.Fprintf(w, `{"providers":[{"id":"openrouter","key":%q,"models":{"from-api":{"name":"Test","variants":{"high":{}}}}},{"id":"untrusted","models":{"wrong":{}}}]}`, testRouter)
		case "/session":
			fmt.Fprintf(w, `[{"id":"ses_1","title":%q,"metadata":{"secret":"PRIVATE"}}]`, password)
		case "/session/ses_1/prompt_async":
			w.WriteHeader(204)
			events <- `{"type":"message.part.updated","properties":{"part":{"id":"prt_1","messageID":"msg_2","sessionID":"ses_1","type":"text","text":"Hello "}}}`
			for _, d := range []string{"router-dummy-", "secret-128!"} {
				events <- fmt.Sprintf(`{"type":"message.part.delta","properties":{"sessionID":"ses_1","field":"text","partID":"prt_1","delta":%q}}`, d)
			}
			events <- `{"type":"permission.asked","properties":{"id":"per_1","sessionID":"ses_1","permission":"bash","patterns":["pwd"],"metadata":{"command":"cd / && pwd","key":"PRIVATE"}}}`
		case "/permission/per_1/reply":
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != `{"reply":"once"}` {
				w.WriteHeader(400)
				return
			}
			events <- `{"type":"session.idle","properties":{"sessionID":"ses_1"}}`
			io.WriteString(w, "true")
		case "/session/ses_1/abort":
			os.WriteFile(filepath.Join(os.Getenv("HOME"), "aborted"), []byte("yes"), 0600)
			io.WriteString(w, "true")
		case "/session/ses_1/message":
			fmt.Fprintf(w, `[{"info":{"role":"assistant","error":{"name":"APIError","data":{"key":"PRIVATE"}}},"parts":[{"type":"tool","state":{"status":"completed","output":%q}},{"type":"reasoning","text":"PRIVATE"}]}]`, testZai)
		default:
			http.Error(w, testZai, 400)
		}
	}))
	fmt.Println("opencode server listening on " + server.URL)
	select {}
}

func TestChatSocket(t *testing.T) {
	home := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"router": testRouter, "zai": testZai, "opencode": fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestChatProcess$ -- \"$@\"\n", binary)}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", home)
	t.Setenv("OPENCODE_CONFIG", "not inherited")
	s, err := newChat("", home, filepath.Join(home, "router"), filepath.Join(home, "zai"), "off", "off", "off", nil)
	if err != nil {
		t.Fatal(err)
	}
	s.linger = [2]time.Duration{}
	server := httptest.NewServer(newHandler(&collector{}, nil, nil, nil, s, ""))
	defer server.Close()
	defer s.close()
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	file := filepath.Join(s.dir.Name(), "login")
	code := readString(file)
	pidFile := filepath.Join(home, "pid")
	// Unauthenticated WebSocket dial must be rejected before starting any child process.
	if _, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/chat", http.Header{"Origin": {server.URL}}); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized || readString(pidFile) != "" {
		t.Fatal("child started before authentication")
	}
	postLogin := func(c string) (*http.Response, *http.Cookie) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/chat/login", strings.NewReader(fmt.Sprintf(`{"code":%q}`, c)))
		req.Header.Set("Origin", server.URL)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var ck *http.Cookie
		for _, item := range resp.Cookies() {
			if item.Name == sessionCookieName {
				ck = item
			}
		}
		return resp, ck
	}
	badResp, badCookie := postLogin(`{"action":"send","text":"hello"}`)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized || badCookie != nil || readString(pidFile) != "" {
		t.Fatal("accepted invalid login code")
	}
	okResp, cookie := postLogin(code)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK || cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("expected HttpOnly SameSite=Strict session cookie")
	}
	// One-time code cannot be reused.
	reuseResp, _ := postLogin(code)
	reuseResp.Body.Close()
	if reuseResp.StatusCode != http.StatusUnauthorized {
		t.Fatal("one-time code was reused")
	}
	dial := func(ck *http.Cookie) *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/chat", http.Header{"Origin": {server.URL}, "Cookie": {ck.Name + "=" + ck.Value}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(10 * time.Second))
		return ws
	}
	ws := dial(cookie)
	var frames bytes.Buffer
	read := func(kind string) string {
		t.Helper()
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			frames.Write(raw)
			var msg struct{ Type string }
			if json.Unmarshal(raw, &msg) == nil && msg.Type == "state" {
				continue
			} else if msg.Type != kind {
				t.Fatalf("expected %s, got %s", kind, msg.Type)
			}
			return string(raw)
		}
	}
	if ready := read("ready"); !strings.Contains(ready, "from-api") || !strings.Contains(ready, "high") || strings.Contains(ready, "wrong") {
		t.Fatal("provider filter")
	}
	read("sessions")
	read("session")
	if readString(file) != "" {
		t.Fatal("code still available")
	}
	for _, cmd := range []chatCommand{{Action: "open", ID: "../config"}, {Action: "send", ID: "ses_1", Text: "test", Model: "unknown", Provider: "openrouter"}, {Action: "delete", ID: "ses_1"}} {
		ws.WriteJSON(cmd)
		read("error")
	}
	for _, auto := range []bool{false, true} {
		ws.WriteJSON(chatCommand{Action: "send", ID: "ses_1", Text: "test", Model: "from-api", Provider: "openrouter", Variant: "high", Yolo: auto})
		read("started")
		read("part")
		read("delta")
		read("delta")
		if !auto {
			if ask := read("ask"); !strings.Contains(ask, `"patterns":["cd / \u0026\u0026 pwd"]`) {
				t.Fatal("approval hides part of the command ", ask)
			}
			ws.WriteJSON(chatCommand{Action: "allow", ID: "per_1", Session: "ses_1"})
		}
		read("resolved")
		read("sessions")
		read("history")
	}
	// Der Browser geht mitten in einer Freigabe. Erst abbrechen, dann
	// den Prozess einsammeln, erst danach darf das nächste Login gelten.
	ws.WriteJSON(chatCommand{Action: "send", ID: "ses_1", Text: "test", Model: "from-api", Provider: "openrouter"})
	for _, kind := range []string{"started", "part", "delta", "delta", "ask"} {
		read(kind)
	}
	ws.Close()
	for deadline := time.Now().Add(5 * time.Second); readString(file) == "" && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if readString(filepath.Join(home, "aborted")) != "yes" {
		t.Fatal("child was not asked to abort")
	}
	if target, err := os.Readlink(filepath.Join(s.options.directory(), "data/opencode/log/opencode.log")); err != nil || target != os.DevNull {
		t.Fatal("OpenCode's private error log not disabled")
	}
	pid, err := strconv.Atoi(readString(pidFile))
	if err != nil || pid <= 0 || syscall.Kill(pid, 0) != syscall.ESRCH || readString(file) == "" || readString(file) == code {
		t.Fatal("child not reaped or code not rotated")
	}
	for _, secret := range []string{testRouter, testZai, code, cookie.Value, "router-dummy-", "secret-128", "PRIVATE"} {
		if strings.Contains(frames.String()+logs.String(), secret) {
			t.Fatal("secret in browser data or logs")
		}
	}
}

// viewer ist ein Browser, der nur mitschreibt.
func viewer(frames *[]string) *chatView {
	return &chatView{write: func(raw []byte) { *frames = append(*frames, string(raw)) }}
}

func only(frames []string, kind string) (list []string) {
	for _, f := range frames {
		if strings.Contains(f, `"type":"`+kind+`"`) {
			list = append(list, f)
		}
	}
	return list
}

func TestChatEvents(t *testing.T) {
	var received, elsewhere []string
	here, other := viewer(&received), viewer(&elsewhere)
	here.current, other.current = "ses_current", "ses_other"
	chat := chatSession{api: &openCode{secrets: []string{testRouter}}, views: []*chatView{here, other}}
	job := chat.begin("ses_current", "question", false, nil)
	for _, raw := range []string{
		`{"type":"session.idle","properties":{"sessionID":"ses_other"}}`,
		`{"type":"message.updated","properties":{"info":{"id":"mine","role":"user","sessionID":"ses_current"}}}`,
		`{"type":"message.part.updated","properties":{"part":{"id":"u","sessionID":"ses_current","messageID":"mine","type":"text","text":"private"}}}`,
		`{"type":"message.part.updated","properties":{"part":{"id":"a","sessionID":"ses_current","messageID":"m","type":"reasoning","text":"private"}}}`,
		`{"type":"message.part.delta","properties":{"sessionID":"ses_current","partID":"a","field":"text","delta":"private"}}`,
		`{"type":"message.part.updated","properties":{"part":{"id":"b","sessionID":"ses_current","messageID":"m","type":"text","text":"visible"}}}`,
		`{"type":"message.part.delta","properties":{"sessionID":"ses_other","partID":"b","field":"text","delta":"private"}}`,
		`{"type":"message.part.delta","properties":{"sessionID":"ses_current","partID":"b","field":"text","delta":"!"}}`,
	} {
		var event chatEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		if err := chat.event(event); err != nil {
			t.Fatal(err)
		}
	}
	if chat.jobs["ses_current"] != job || len(received) != 2 || !strings.Contains(received[0], "visible") || !strings.Contains(received[1], "!") || strings.Contains(strings.Join(received, ""), "private") {
		t.Fatal("unexpected streamed content")
	}
	if len(elsewhere) != 0 {
		t.Fatal("another chat got ", elsewhere)
	}
	// Wer später dazukommt, sieht dasselbe.
	if raw, _ := json.Marshal(job.snapshot()); !strings.Contains(string(raw), `"text":"question"`) || !strings.Contains(string(raw), `"text":"visible!"`) || strings.Contains(string(raw), "private") {
		t.Fatal(string(raw))
	}
}

// historyAgent kennt nur Verläufe.
type historyAgent struct {
	chatAgent
	loads []string
}

func (a *historyAgent) history(id string) ([]chatMessage, error) {
	a.loads = append(a.loads, id)
	return nil, nil
}

// Wer schnell durch die Liste klickt, lädt höchstens einen Verlauf zur Zeit und am Ende den letzten.
// agy startet für jeden einen Prozess.
func TestChatOneLoadPerView(t *testing.T) {
	var frames []string
	var work []func()
	v, agent, store := viewer(&frames), &historyAgent{}, &chatStore{}
	for _, id := range []string{"a", "b", "c"} {
		store.list = append(store.list, chatSummary{ID: id, Model: chatSelection{Provider: "agy"}})
	}
	c := chatSession{store: store, agents: map[string]chatAgent{"agy": agent}, views: []*chatView{v},
		later: func(load, finish func()) { work = append(work, func() { load(); finish() }) }}
	c.publish()
	for _, id := range []string{"a", "b", "a", "b", "c"} {
		if err := c.command(v, chatCommand{Action: "open", ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if len(work) != 1 {
		t.Fatalf("%d loads at once", len(work))
	}
	for len(work) > 0 {
		next := work[0]
		work = work[1:]
		next()
	}
	if !slices.Equal(agent.loads, []string{"a", "c"}) || v.current != "c" || len(only(frames, "history")) != 1 || len(only(frames, "error")) != 0 {
		t.Fatal(agent.loads, v.current, frames)
	}
	// Inzwischen verlassen: Es folgt nichts mehr.
	c.command(v, chatCommand{Action: "open", ID: "a"})
	c.command(v, chatCommand{Action: "open", ID: "b"})
	c.command(v, chatCommand{Action: "close"})
	work[0]()
	if len(work) != 1 || v.current != "" || len(only(frames, "history")) != 1 {
		t.Fatal(len(work), v.current)
	}
}

func TestChatSessionModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /session":
			var body chatSummary
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != (chatSelection{ID: "shared", Provider: "openrouter", Variant: "high"}) {
				t.Error("new session missing selected provider, model or variant")
			}
			io.WriteString(w, `{"id":"ses_new"}`)
		case "GET /session":
			io.WriteString(w, `[{"id":"ses_new","model":{"id":"shared","providerID":"openrouter","variant":"high"}},
				{"id":"ses_old","model":{"id":"shared","providerID":"opencode"},"time":{"archived":1}},
				{"id":"ses_unknown"}]`)
		case "GET /session/ses_old/message":
			io.WriteString(w, "[]")
		case "POST /session/ses_new/prompt_async":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	var frames []string
	v := viewer(&frames)
	c := chatSession{
		api:       &openCode{ctx: context.Background(), client: server.Client(), url: server.URL},
		providers: []chatProvider{{ID: "openrouter", Models: []chatModel{{ID: "shared", Variants: []string{"high"}}}}},
		views:     []*chatView{v},
	}
	cmd := chatCommand{Action: "send", Text: "test", Provider: "openrouter", Model: "shared", Variant: "high"}
	if err := c.command(v, cmd); err != nil {
		t.Fatal(err)
	}
	var list struct{ Data []chatSummary }
	if len(only(frames, "started")) != 1 || json.Unmarshal([]byte(only(frames, "sessions")[0]), &list) != nil || len(list.Data) != 3 ||
		list.Data[0].Model.Provider != "openrouter" || list.Data[1].Model.Provider != "opencode" || list.Data[2].Model.Provider != "" {
		t.Fatal("expected per-session providers and no fallback for missing data")
	}
	for _, raw := range []string{
		`{"type":"session.updated","properties":{"sessionID":"ses_old","info":{"id":"ses_old","model":{"providerID":"private"}}}}`,
		`{"type":"session.updated","properties":{"sessionID":"ses_new","info":{"id":"ses_old","model":{"providerID":"private"}}}}`,
		`{"type":"session.updated","properties":{"sessionID":"ses_new","info":{"id":"ses_new","model":{"providerID":"zai-coding-plan","id":"shared","key":"private"}}}}`,
	} {
		var event chatEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		if err := c.event(event); err != nil {
			t.Fatal(err)
		}
	}
	if got := only(frames, "sessionModel"); len(got) != 1 || !strings.Contains(got[0], "zai-coding-plan") || strings.Contains(strings.Join(frames, ""), "private") {
		t.Fatal("expected only the running session's filtered model change")
	}
	cmd.ID = "ses_old"
	if c.command(v, cmd) == nil {
		t.Fatal("accepted send to archived session")
	}
	cmd.ID = "ses_new"
	if c.command(v, cmd) != errBusy {
		t.Fatal("accepted a second request in a busy session")
	}
}

// Ohne Node entfällt die Prüfung, das Dashboard selbst braucht es nicht.
func TestChatClient(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	_, script := chatPage(chatLive, false)
	script = pageSection(t, "// Ein Punktzeichen", "function dec(") + pageSection(t, "// ---- Sitzungsdauer", "// ---- Angemeldete") + script
	file := filepath.Join(t.TempDir(), "chat.js")
	if err := os.WriteFile(file, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "testdata/chat.js", file).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestChatMissingKeysAndAuth(t *testing.T) {
	var oc openCode
	oc.environment(chatOptions{router: "off", zai: filepath.Join(t.TempDir(), "missing")})
	if oc.missing["openrouter"] != "providerOff" || oc.missing["zai-coding-plan"] != "nokey" {
		t.Fatal("missing providers need a reason")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer server.Close()
	oc.ctx = context.Background()
	oc.client = server.Client()
	oc.url = server.URL
	if oc.protected() {
		t.Fatal("accepted server with unauthenticated sessions")
	}
}

func TestChatReplies(t *testing.T) {
	got := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got <- r.Method + " " + r.URL.Path + " " + string(raw)
		io.WriteString(w, "true")
	}))
	defer server.Close()
	v := &chatView{write: func([]byte) {}, current: "ses_1"}
	c := chatSession{api: &openCode{ctx: context.Background(), client: server.Client(), url: server.URL}, views: []*chatView{v}}
	c.begin("ses_1", "", false, nil).pending = map[string]string{"per_1": "permission", "que_2": "question", "que_3": "question"}
	c.begin("ses_2", "", false, nil).pending = map[string]string{"per_2": "permission"}
	for _, tc := range []struct {
		cmd  chatCommand
		want string
	}{
		{chatCommand{Action: "allow", ID: "per_unknown"}, ""},
		{chatCommand{Action: "allow", ID: "per_2"}, ""},
		{chatCommand{Action: "allow", ID: "per_2", Session: "ses_2"}, ""}, // zeigt dieser Browser nicht
		{chatCommand{Action: "allow", ID: "que_2"}, ""},
		{chatCommand{Action: "reject", ID: "per_1"}, `POST /permission/per_1/reply {"reply":"reject"}`},
		{chatCommand{Action: "allow", ID: "per_1"}, ""},
		{chatCommand{Action: "answer", ID: "que_2", Answers: [][]string{{"one", "two"}}}, `POST /question/que_2/reply {"answers":[["one","two"]]}`},
		{chatCommand{Action: "reject", ID: "que_3"}, "POST /question/que_3/reject "},
		{chatCommand{Action: "abort", ID: "ses_other"}, "POST /session/ses_1/abort "},
	} {
		if tc.cmd.Session == "" {
			tc.cmd.Session = "ses_1"
		}
		err := c.command(v, tc.cmd)
		if tc.want == "" {
			if err == nil || len(got) != 0 {
				t.Fatal("accepted stale or wrong request")
			}
		} else if err != nil || len(got) != 1 || <-got != tc.want {
			t.Fatalf("incorrect %s request", tc.cmd.Action)
		}
	}
}
