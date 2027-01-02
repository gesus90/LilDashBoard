package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fileRequest(b *browser, status int, method, path, body string, headers map[string]string) (http.Header, string) {
	b.t.Helper()
	r, err := http.NewRequest(method, b.base+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status {
		b.t.Fatalf("%s %s: %d (want %d), %v", method, path, res.StatusCode, status, err)
	}
	return res.Header, string(raw)
}

func uploadTestFile(b *browser, name, data string) chatFile {
	b.t.Helper()
	_, raw := fileRequest(b, 201, "POST", chatFilePath, data, map[string]string{
		"Origin": b.base, "Content-Type": "application/octet-stream", "X-LilChat-Name": url.PathEscape(name),
	})
	var a chatFile
	if json.Unmarshal([]byte(raw), &a) != nil || !fileID.MatchString(a.ID) || a.Size != int64(len(data)) {
		b.t.Fatal("invalid upload response")
	}
	return a
}

func TestChatFileAccess(t *testing.T) {
	home := t.TempDir()
	d := newDashTest(t, home, true)
	guest := d.browser("guest")
	a, b := d.chatBrowser("desk"), d.chatBrowser("mobile")
	terminal := d.browser("terminal")
	_, terminal.cookie = enrolled(t, d.auth, false, "guest")
	file := uploadTestFile(a, "../../.hidden/ä\r\n\"; bad.html", "<script>alert(1)</script>")
	path := chatFilePath + "/" + file.ID
	if strings.ContainsAny(file.Name, "\r\n\";/") || !strings.HasSuffix(file.Name, ".html") {
		t.Fatal(file.Name)
	}
	for _, method := range []string{"POST", "DELETE", "GET"} {
		target := map[string]string{"POST": chatFilePath, "DELETE": path, "GET": path + "/download"}[method]
		guest.want(401, method, target, "")
		terminal.want(403, method, target, "")
		fileRequest(a, 403, method, target, "", map[string]string{"Origin": "https://other.invalid"})
		fileRequest(a, 403, method, target, "", map[string]string{"Origin": a.base, "Sec-Fetch-Site": "cross-site"})
		fileRequest(a, 403, method, target, "", map[string]string{"Origin": a.base, "Forwarded": "for=127.0.0.1"})
		if method != "GET" {
			fileRequest(a, 403, method, target, "", nil)
		}
	}
	b.want(404, "GET", path+"/preview", "")
	b.want(204, "DELETE", path, "")
	a.want(403, "GET", path+"/download?name=/etc/hosts", "")
	a.want(404, "GET", chatFilePath+"/..%2fetc%2fhosts/download", "")
	a.want(404, "GET", path+"/path", "")
	a.want(400, "POST", chatFilePath, "not raw")
	for _, f := range []chatFile{file, uploadTestFile(a, "x.SVG", "<svg onload='x()'/>"), uploadTestFile(a, "x.png", "<!DOCTYPE html><script>1</script>")} {
		for _, mode := range []string{"preview", "download"} {
			h, _ := fileRequest(a, 200, "GET", chatFilePath+"/"+f.ID+"/"+mode, "", nil)
			kind, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
			if err != nil || kind != "attachment" || params["filename"] != f.Name || h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Cache-Control") != "no-store" {
				t.Fatal(h)
			}
		}
	}
	f := d.chat.files
	draft := filepath.Join(f.dir, "draft", file.ID, file.Name)
	if fi, err := os.Stat(draft); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("executable or missing upload")
	}
	os.Remove(draft)
	if err := os.Symlink("/etc/hosts", draft); err != nil {
		t.Fatal(err)
	}
	a.want(404, "GET", path+"/download", "")
	a.want(204, "DELETE", path, "")
	if _, err := os.Lstat(draft); !os.IsNotExist(err) {
		t.Fatal("draft left behind")
	}
}

func TestChatFileLimits(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".config/lildashboard/settings.json")
	for _, invalid := range []string{`{"fileMiB":0}`, `{"sessionMiB":1}`, `{"perMessage":65}`, `{"fileMiB":1,"fileMiB":2}`, `{"fileMiB":1.5}`, `{"max":2}`} {
		putFile(t, path, `{"chatFiles":`+invalid+`}`)
		if _, _, err := readSettingsFile(path); err == nil {
			t.Fatal(invalid)
		}
	}
	putFile(t, path, `{"chatFiles":{"fileMiB":1,"sessionMiB":2,"perMessage":1}}`)
	d := newDashTest(t, home, true)
	b := d.chatBrowser("desk")
	f := d.chat.files
	if f.limits != (fileLimits{1, 2, 1}) {
		t.Fatal(f.limits)
	}
	b.want(400, "PUT", "/api/settings", `{"chatFiles":{"fileMiB":42}}`)
	if strings.Contains(b.want(200, "GET", "/api/settings", ""), "chatFiles") {
		t.Fatal("public limits")
	}
	b.want(200, "PUT", "/api/settings", `{"theme":"dark"}`)
	if !strings.Contains(readString(path), "fileMiB") {
		t.Fatal("settings lost")
	}
	headers := map[string]string{"Origin": b.base, "X-LilChat-Name": "big", "Content-Type": "application/octet-stream"}
	data := strings.Repeat("x", mib)
	fileRequest(b, 413, "POST", chatFilePath, data+"x", headers)
	one, two := uploadTestFile(b, "a.dat", data), uploadTestFile(b, "b.dat", data)
	fileRequest(b, 413, "POST", chatFilePath, "x", headers)
	cmd := chatCommand{Files: []string{one.ID, two.ID}}
	if f.prepare(&cmd, b.id(), chatModel{}) != errFileLimit {
		t.Fatal("count ignored")
	}
	f.mu.Lock()
	exp := f.drafts[one.ID]
	exp.until = time.Now().Add(-time.Hour)
	f.drafts[one.ID] = exp
	f.mu.Unlock()
	f.sweep()
	b.want(404, "GET", chatFilePath+"/"+one.ID+"/preview", "")
	b.want(204, "DELETE", chatFilePath+"/"+two.ID, "")
}

func TestChatFileHistory(t *testing.T) {
	home := t.TempDir()
	d := newDashTest(t, home, true)
	a, b := d.chatBrowser("desk"), d.chatBrowser("mobile")
	f := d.chat.files
	file := uploadTestFile(a, "hello.txt", "text example")
	cmd := chatCommand{Provider: "opencode", Files: []string{file.ID}}
	if f.prepare(&cmd, b.id(), chatModel{}) == nil {
		t.Fatal("foreign draft")
	}
	cmd.Files = append(cmd.Files, file.ID)
	if f.prepare(&cmd, a.id(), chatModel{}) == nil {
		t.Fatal("duplicate id")
	}
	cmd.Files = cmd.Files[:1]
	if err := f.prepare(&cmd, a.id(), chatModel{}); err != nil {
		t.Fatal(err)
	}
	f.rollback(&cmd, a.id())
	cmd = chatCommand{Files: []string{file.ID}}
	if err := f.prepare(&cmd, a.id(), chatModel{}); err != nil {
		t.Fatal(err)
	}
	if err := f.commit(&cmd, "ses_a"); err != nil {
		t.Fatal(err)
	}
	if err := f.prepare(&chatCommand{Files: cmd.Files}, a.id(), chatModel{}); err == nil {
		t.Fatal("replayed upload")
	}
	if cmd.Text != file.Name || !strings.Contains(cmd.promptText(), "text example") {
		t.Fatal("file-only message")
	}
	path := chatFilePath + "/" + file.ID
	h, body := fileRequest(b, 206, "GET", path+"/preview", "", map[string]string{"Range": "bytes=2-6"})
	if body != "xt ex" || !strings.HasPrefix(h.Get("Content-Type"), "text/plain") {
		t.Fatal(h, body)
	}
	b.want(204, "DELETE", path, "")
	a.want(200, "GET", path+"/download", "")
	msg := newMessage("user")
	msg.Parts = []chatPart{{Type: "text", Text: cmd.promptText()}}
	c := chatSession{files: f}
	list := []chatMessage{msg}
	c.attachments("ses_a", list)
	if list[0].Parts[0].Text != file.Name || len(list[0].Files) != 1 || list[0].Files[0].Mode != "native" {
		t.Fatal(list)
	}
	if err := f.fork("ses_a", "ses_b"); err != nil {
		t.Fatal(err)
	}
	if err := f.remove("ses_a"); err != nil {
		t.Fatal(err)
	}
	b.want(200, "GET", path+"/download", "")
	d.close()
	d = newDashTest(t, home, true)
	b.base = d.server.URL
	if body := b.want(200, "GET", path+"/download", ""); body != "text example" {
		t.Fatal(body)
	}
	if err := d.chat.files.remove("ses_b"); err != nil {
		t.Fatal(err)
	}
	b.want(404, "GET", path+"/download", "")
	if _, err := os.Stat(filepath.Join(f.dir, cmd.inputs[0].path())); !os.IsNotExist(err) {
		t.Fatal("session directory not cleaned")
	}
}

func TestChatWorkspace(t *testing.T) {
	cwd := t.TempDir()
	o := offline(t.TempDir())
	o.root, o.cwd = filepath.Join(o.home, "chat"), cwd
	o.router = filepath.Join(cwd, "provider.txt")
	files, err := openChatFiles(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := chatSession{options: o, files: files}
	for _, name := range []string{"dir/report space.pdf", "clip.mp4", "public.bin", "provider.txt", ".private/password.txt", "auth.json"} {
		putFile(t, filepath.Join(cwd, name), "original")
	}
	outside := filepath.Join(t.TempDir(), "other.txt")
	putFile(t, outside, "private")
	for name, target := range map[string]string{"link.txt": outside, "alias": filepath.Dir(outside), "sub": filepath.Join(cwd, ".private")} {
		if err := os.Symlink(target, filepath.Join(cwd, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(outside, filepath.Join(cwd, "hard.txt")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(cwd, "fifo.bin"), 0600); err != nil {
		t.Fatal(err)
	}
	load := func() []chatMessage {
		msg := newMessage("assistant")
		msg.Parts = []chatPart{{Type: "text", Text: "[report](dir/report%20space.pdf) " + cwd + "/clip.mp4 " + outside + " ../public.bin dir/../public.bin link.txt alias/other.txt sub/password.txt hard.txt fifo.bin .private/password.txt provider.txt auth.json https://example.test/public.bin"},
			agentPart("1", "write", "completed", "", "public.bin", ""), agentPart("2", "edit", "rejected", "", "denied.txt", "")}
		return []chatMessage{msg}
	}
	putFile(t, filepath.Join(cwd, "denied.txt"), "denied")
	list := load()
	c.attachments("ses_ok", list)
	if got := list[0].Files; len(got) != 3 || got[0].Name != "report space.pdf" || got[1].Name != "clip.mp4" || got[2].Name != "public.bin" {
		t.Fatal(got)
	}
	os.Remove(filepath.Join(cwd, "clip.mp4"))
	putFile(t, filepath.Join(cwd, "public.bin"), "changed")
	again := load()
	c.attachments("ses_ok", again)
	if len(again[0].Files) != 3 {
		t.Fatal("copy lost")
	}
	for _, a := range again[0].Files {
		if readString(filepath.Join(files.dir, files.lookup(a.ID, "").path())) != "original" {
			t.Fatal("not a snapshot")
		}
	}
	if err := files.remove("ses_ok"); err != nil {
		t.Fatal(err)
	}
	if readString(filepath.Join(cwd, "public.bin")) != "changed" {
		t.Fatal("original removed")
	}
}

func TestChatNativeOutput(t *testing.T) {
	o := offline(t.TempDir())
	o.root, o.cwd = filepath.Join(o.home, "chat"), t.TempDir()
	f, err := openChatFiles(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := chatSession{options: o, files: f}
	var m chatMessage
	raw := `{"info":{"role":"assistant"},"parts":[{"type":"file","filename":"../../file.txt","url":"data:text/plain;base64,SGVsbG8="},{"type":"tool","state":{"status":"completed","attachments":[{"filename":"other","url":"data:application/pdf;base64,JVBERi0="}]}},{"type":"file","url":"https://example.test/no"}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	list := []chatMessage{m}
	c.attachments("ses_a", list)
	out, _ := json.Marshal(list)
	if len(list[0].Files) != 2 || list[0].Files[0].Name != "file.txt" || list[0].Files[1].MIME != "application/pdf" || strings.Contains(string(out), "base64") || strings.Contains(string(out), "example.test") {
		t.Fatal(string(out))
	}
}

func TestChatAgentFiles(t *testing.T) {
	for _, provider := range []string{"codex", "claude", "agy"} {
		t.Run(provider, func(t *testing.T) {
			var a *agentTest
			if provider == "agy" {
				a = newAgyTest(t)
			} else {
				a = newAgentTest(t)
			}
			d := a.login()
			defer d.ws.Close()
			d.ws.SetReadDeadline(time.Now().Add(20 * time.Second))
			d.read("ready", "sessions", "session")
			png := "\x89PNG\r\n\x1a\nimage"
			img := uploadTestFile(d.browser, "image.png", png)
			pdf := uploadTestFile(d.browser, "paper.pdf", "%PDF-1.6 test")
			bin := uploadTestFile(d.browser, "data.bin", "\x00\x01\x02")
			wav := uploadTestFile(d.browser, "sound.wav", "RIFFabcdWAVEfmt ")
			cmd := chatCommand{Action: "send", Provider: provider, Model: map[string]string{"agy": "gem-test", "codex": "gpt-test", "claude": "claude-test"}[provider], Variant: "low", Text: "test", Files: []string{img.ID, pdf.ID, bin.ID, wav.ID}}
			d.send(cmd)
			start := d.read("sessions", "started")
			if strings.Contains(start, "base64") || !strings.Contains(start, `"mode":"native"`) || !strings.Contains(start, `"mode":"tools"`) || !strings.Contains(start, `"yolo":false`) {
				t.Fatal(start)
			}
			for {
				kind, _, err := d.next()
				if err != nil {
					t.Fatal(err)
				}
				if kind == "ask" {
					break
				}
			}
			log := filepath.Join(a.home, provider+".log")
			if provider == "agy" {
				log = filepath.Join(a.chat.options.agyHome(), "calls")
			}
			sent := readString(log)
			if strings.Contains(sent, `"type":"audio"`) != (provider != "claude") {
				t.Fatal("wrong audio block")
			}
			if !strings.Contains(sent, base64.StdEncoding.EncodeToString([]byte(png))) || !strings.Contains(sent, "/data.bin") || strings.Contains(sent, `"type":"document"`) != (provider == "claude") {
				t.Fatal("incorrect native or tool input")
			}
			d.send(chatCommand{Action: "abort"})
			d.read("sessions", "history")
			d.ws.Close()
			if provider != "agy" {
				a.gone(provider)
			}
		})
	}
}

func TestOpenCodeFiles(t *testing.T) {
	all := inputTypes{Image: true, Audio: true, Video: true, PDF: true}
	for _, sdk := range []string{"@ai-sdk/openai-compatible", "@ai-sdk/openai", "@openrouter/ai-sdk-provider", "unknown"} {
		caps := openCodeInput(sdk, all)
		if caps.Video != (sdk == "@openrouter/ai-sdk-provider") || caps.Image != (sdk != "unknown") {
			t.Fatal(sdk, caps)
		}
	}
	cmd := chatCommand{Text: "test", inputs: []chatInputFile{{savedFile: savedFile{chatFile: chatFile{Mode: "native", Name: "a.mp4", MIME: "video/mp4"}}, data: []byte("media")}}}
	blocks := cmd.blocks()
	if len(blocks) != 2 || blocks[1]["url"] != "data:video/mp4;base64,bWVkaWE=" || blocks[1]["type"] != "file" {
		t.Fatal(blocks)
	}
}

func TestChatFileFallback(t *testing.T) {
	home := t.TempDir()
	putFile(t, filepath.Join(home, ".config/lildashboard/settings.json"), `{"chatFiles":{"fileMiB":1,"sessionMiB":1}}`)
	d := newDashTest(t, home, true)
	b := d.chatBrowser("desk")
	f := d.chat.files
	one := uploadTestFile(b, "long.txt", strings.Repeat("a", mib))
	cmd := chatCommand{Files: []string{one.ID}}
	no := false
	if err := f.prepare(&cmd, b.id(), chatModel{tools: &no}); err != nil {
		t.Fatal(err)
	}
	if cmd.inputs[0].Mode != "unavailable" || len(cmd.promptText()) > 1024 {
		t.Fatal("large content sent inline")
	}
	if err := f.commit(&cmd, "ses_limit"); err != nil {
		t.Fatal(err)
	}
	another := uploadTestFile(b, "more.txt", "large")
	cmd = chatCommand{ID: "ses_limit", Files: []string{another.ID}}
	if f.prepare(&cmd, b.id(), chatModel{}) != errFileLimit {
		t.Fatal("session limit ignored")
	}
	if err := f.fork("ses_limit", "ses_copy"); err != nil {
		t.Fatal(err)
	}
	if fileFolder(f.sessions["ses_limit"]) == fileFolder(f.sessions["ses_copy"]) {
		t.Fatal("shared writable folder")
	}
	c := chatSession{options: d.chat.options, files: f}
	list := []chatMessage{newMessage("assistant")}
	list[0].Parts = []chatPart{mediaPart("x", "text/plain", "WA==")}
	c.attachments("ses_limit", list)
	if !list[0].FileError || len(list[0].Files) > 0 {
		t.Fatal("output limit ignored")
	}
}

func TestAgentResponseBlocks(t *testing.T) {
	const payload = "SGVsbG8="
	part, ok := (codexItem{Type: "imageGeneration", Result: payload}).part()
	if !ok || part.visible() || len(part.media) != 1 {
		t.Fatal("image should only be visible after saving")
	}
	var result claudeResult
	if json.Unmarshal([]byte(`[{"type":"image","source":{"media_type":"image/png","data":"SGVsbG8="}}]`), &result) != nil || len(result.files) != 1 {
		t.Fatal("missing tool media")
	}
	r := agyRun{id: "test"}
	if err := r.update([]byte(`{"sessionId":"test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"image","mimeType":"image/png","data":"SGVsbG8="}}}`)); err != nil {
		t.Fatal(err)
	}
	if len(r.messages) != 1 || len(r.messages[0].Parts) != 1 || len(r.messages[0].Parts[0].media) != 1 {
		t.Fatal("missing ACP media")
	}
	for _, a := range []agentMedia{part.media[0], result.files[0], r.messages[0].Parts[0].media[0]} {
		if a.URL != "data:image/png;base64,"+payload {
			t.Fatal(a)
		}
	}
}
