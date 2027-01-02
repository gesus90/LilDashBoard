package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

type chatOptions struct {
	cwd, home, root, router, zai string
	agy, codex, claude           string // Programm und Anmeldedatei wie bei der Verbrauchsabfrage
}

type openCode struct {
	ctx           context.Context
	url, password string
	client        *http.Client
	secrets       []string
	missing       map[string]string
	stop          func()
}

// Die interaktive OpenCode-Installation (Anmeldungen, Plugins, Datenbank)
// bleibt getrennt. Auch Verzeichnisse ohne Git bekommen getrennte Sessions.
const chatConfig = `{
 "enabled_providers":["opencode","openrouter","zai-coding-plan"],
 "permission":{"*":"ask","question":"allow","task":"deny"},
 "shell":%s,"share":"disabled","snapshot":false,
 "agent":{"title":{"disable":true},"summary":{"disable":true}}
}`

// Befehle ohne erkanntes Programm führt OpenCode 1.19.5 ohne Rückfrage aus, auch
// "> datei" oder "cd . > datei". Diese Shell nimmt nur an, was approve freigegeben hat.
const chatShell = `#!/bin/sh
for ok in "${0%/*}/$(printf %s "$2" | sha256sum | cut -c 1-64)".*; do
	[ "$1" = -c ] && rm "$ok" 2>/dev/null && exec "$(command -v bash || echo sh)" -c "$2"
done
echo "LilChat was not asked about this command, so it did not run. Use a program, for example touch or tee." >&2
exit 126
`

func (o chatOptions) directory() string {
	return filepath.Join(o.root, fmt.Sprintf("%x", sha256.Sum256([]byte(o.cwd))))
}

func (o chatOptions) folder() string {
	if o.cwd == o.home || strings.HasPrefix(o.cwd, o.home+"/") {
		return "~" + strings.TrimPrefix(o.cwd, o.home)
	}
	return o.cwd
}

func (o chatOptions) codexHome() string {
	if dir := os.Getenv("CODEX_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(o.home, ".codex")
}

// logins sind die Anmeldungen der CLIs, private alles, was Werkzeuge in der
// Sandbox von Codex auch nach einer Freigabe nicht lesen dürfen.
func (o chatOptions) logins() []string {
	return []string{filepath.Join(o.codexHome(), "auth.json"), o.claude, o.agyLogin()}
}

func (o chatOptions) private() []string {
	return append(o.logins(), o.router, o.zai, o.root)
}

// inputs ändert sich, sobald eine CLI, ihre Anmeldung, ihre Regeln oder ein Schlüssel dazukommt,
// wegfällt oder anders aussieht.
func (o chatOptions) inputs() string {
	rules, _ := filepath.Glob(filepath.Join(o.codexHome(), "rules", "*.rules"))
	files := append(o.logins(), o.router, o.zai)
	for _, name := range []string{"opencode", o.codex, "claude", o.agy} {
		if cmd, err := toolCommand(context.Background(), name); err == nil {
			files = append(files, cmd.Path)
		}
	}
	var out strings.Builder
	for _, file := range append(files, rules...) {
		if fi, err := os.Stat(file); err == nil {
			fmt.Fprintln(&out, file, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return out.String()
}

// 1.19.5 schreibt Fehler auch mit --print-logs in opencode.log. In der
// privaten Instanz keine unkontrollierten Provider-Fehler aufbewahren.
func (o chatOptions) discardLog() error {
	dir := filepath.Join(o.directory(), "data", "opencode", "log")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "opencode.log")
	if target, err := os.Readlink(path); err == nil && target == os.DevNull {
		return nil
	}
	return os.Symlink(os.DevNull, path)
}

// Beim ersten Start installiert OpenCode npm-Pakete für Plugins, die LilChat nie lädt,
// und antwortet dabei fast eine Minute nicht. Schreibgeschützt bleibt der Ordner leer.
func (o chatOptions) skipInstall() error {
	dir := filepath.Join(o.directory(), "config", "opencode")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "package-lock.json")); err == nil {
		return nil // schon installiert
	}
	return os.Chmod(dir, 0500)
}

func (o chatOptions) shell() string {
	return filepath.Join(o.directory(), "shell", "bash")
}

func (o chatOptions) writeShell() error {
	dir := filepath.Dir(o.shell())
	// Auch nicht eingelöste Freigaben entfernen.
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0700)); err != nil {
		return err
	}
	return os.WriteFile(o.shell(), []byte(chatShell), 0700)
}

// approve lässt die Shell diesen Befehl genau einmal ausführen.
func (o chatOptions) approve(id, command string) error {
	name := fmt.Sprintf("%x.%s", sha256.Sum256([]byte(command)), id)
	return os.WriteFile(filepath.Join(filepath.Dir(o.shell()), name), nil, 0600)
}

func (o chatOptions) modelsLoaded() time.Time {
	fi, err := os.Stat(filepath.Join(o.directory(), "cache", "opencode", "models.json"))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// OpenCode beginnt mit der Modellliste vom letzten Start und lädt die aktuelle erst im
// Hintergrund. Gerade kostenlose Modelle wechseln oft, daher kurz darauf warten.
func (o chatOptions) awaitModels(ctx context.Context, old time.Time) {
	if time.Since(old) < 5*time.Minute { // so lange lädt auch OpenCode nicht neu
		return
	}
	for end := time.Now().Add(3 * time.Second); ctx.Err() == nil && time.Now().Before(end) && o.modelsLoaded().Equal(old); {
		time.Sleep(20 * time.Millisecond)
	}
}

func (oc *openCode) environment(o chatOptions) []string {
	dir := o.directory()
	shell, _ := json.Marshal(o.shell())
	// OPENCODE_TEST_HOME ist der Ort von ".opencode". Regeln aus dem des Benutzers
	// könnten Rückfragen abschalten. HOME der Werkzeuge bleibt unverändert.
	env := []string{"HOME=" + o.home, "OPENCODE_TEST_HOME=" + dir, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8",
		"OPENCODE_SERVER_PASSWORD=" + oc.password, "OPENCODE_SERVER_USERNAME=opencode",
		"OPENCODE_DISABLE_PROJECT_CONFIG=true", "OPENCODE_DISABLE_CLAUDE_CODE=true",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS=true", "OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_CONFIG_CONTENT=" + fmt.Sprintf(chatConfig, shell)}
	for _, xdg := range []string{"DATA", "CACHE", "CONFIG", "STATE"} {
		env = append(env, "XDG_"+xdg+"_HOME="+filepath.Join(dir, strings.ToLower(xdg)))
	}
	oc.secrets = []string{oc.password}
	oc.missing = map[string]string{}
	add := func(id, name, path string) {
		if path == "off" {
			oc.missing[id] = "providerOff"
			return
		}
		value := readString(path)
		if value == "" || strings.ContainsAny(value, "\x00\r\n") {
			oc.missing[id] = "nokey"
			return
		}
		env = append(env, name+"="+value)
		oc.secrets = append(oc.secrets, value)
	}
	add("openrouter", "OPENROUTER_API_KEY", o.router)
	add("zai-coding-plan", "ZHIPU_API_KEY", o.zai)
	return env
}

var serverAddress = regexp.MustCompile(`^opencode server listening on (http://127\.0\.0\.1:[0-9]{1,5})$`)
var errOpenCode = errors.New("OpenCode request failed")
var errOpenCodeGone = errors.New("OpenCode stopped")
var errRules = errors.New("OpenCode would skip approvals")

func startOpenCode(ctx context.Context, o chatOptions) (*openCode, error) {
	if err := errors.Join(o.discardLog(), o.skipInstall(), o.writeShell()); err != nil {
		return nil, err
	}
	models := o.modelsLoaded()
	oc := &openCode{ctx: ctx, password: rand.Text() + rand.Text()}
	// Kein Proxy aus der Umgebung, keine Weiterleitungen mit Basic Auth.
	oc.client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 15 * time.Second}, CheckRedirect: noRedirect}
	cmd := exec.Command("opencode", "serve", "--pure", "--print-logs", "--log-level", "ERROR", "--hostname", "127.0.0.1", "--port", "0")
	cmd.Dir = o.cwd
	cmd.Env = oc.environment(o)
	stdout, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = writer
	done, err := startChild(cmd)
	writer.Close()
	if err != nil {
		stdout.Close()
		return nil, err
	}
	address := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stdout)
		line, partial, _ := r.ReadLine()
		if match := serverAddress.FindSubmatch(line); match != nil && !partial {
			address <- string(match[1])
		}
		close(address)
		io.Copy(io.Discard, r)
	}()
	go func() {
		<-done
		stdout.Close()
	}()
	oc.stop = func() {
		oc.client.CloseIdleConnections()
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
	err = errOpenCode
	select {
	case <-ctx.Done():
	case <-time.After(15 * time.Second):
	case oc.url = <-address:
		if oc.url != "" && oc.protected() {
			o.awaitModels(ctx, models)
			if err = oc.checkRules(o); err == nil {
				return oc, nil
			}
		}
	}
	oc.stop()
	return nil, err
}

// Auch mit einer inkompatiblen OpenCode-Version nie ungeschützt weiterarbeiten.
func (oc *openCode) protected() bool {
	req, err := http.NewRequestWithContext(oc.ctx, "GET", oc.url+"/session", nil)
	if err != nil {
		return false
	}
	res, err := oc.client.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusUnauthorized
}

// checkRules liest die wirksamen Regeln zurück. Andere Vorgaben, etwa aus /etc/opencode,
// dürfen weder eine Rückfrage abschalten noch die Shell ersetzen.
func (oc *openCode) checkRules(o chatOptions) error {
	var config struct{ Shell string }
	var agents []struct {
		Name       string
		Permission []struct{ Permission, Pattern, Action string }
	}
	if err := errors.Join(oc.call("GET", "/config", nil, &config), oc.call("GET", "/agent", nil, &agents)); err != nil {
		return err
	}
	ask := false
	for _, a := range agents {
		if a.Name != "build" {
			continue
		}
		for _, r := range a.Permission { // die letzte passende Regel gilt
			switch {
			case r.Permission == "*" && r.Pattern == "*":
				ask = r.Action == "ask"
			case r.Action != "allow" || r.Permission == "question":
			case r.Permission == "external_directory" && strings.HasPrefix(r.Pattern, o.directory()+"/"):
				// eigene Ablage für gekürzte Ausgaben
			default:
				ask = false
			}
		}
	}
	if !ask || config.Shell != o.shell() {
		return errRules
	}
	return nil
}

func (oc *openCode) request(ctx context.Context, method, path string, body any) (io.ReadCloser, error) {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, oc.url+path, input)
	if err != nil {
		return nil, err
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.SetBasicAuth("opencode", oc.password)
	resp, err := oc.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: %s %s: status %d", errOpenCode, method, path, resp.StatusCode)
	}
	return resp.Body, nil
}

func (oc *openCode) call(method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(oc.ctx, 25*time.Second)
	defer cancel()
	r, err := oc.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer r.Close()
	limited := io.LimitReader(r, openCodeLimit)
	if out == nil {
		_, err = io.Copy(io.Discard, limited)
		return err
	}
	return lenient(json.NewDecoder(limited).Decode(out))
}

// Ein gelesenes PDF steckt samt Inhalt in der Meldung und im Verlauf.
const openCodeLimit = 128 << 20

// /event ist ein SSE-Strom. Seine Rohdaten verlassen den Server nie.
type chatEvent struct {
	Type       string
	Properties struct {
		chatRequest                                // permission.asked und question.asked
		RequestID, MessageID, PartID, Field, Delta string
		Metadata                                   struct{ Command, Diff string }
		Part                                       chatPart
		Info                                       struct {
			ID, Role, SessionID string
			Model               chatSelection
		}
		Status struct {
			Type, Message string
			Next          int64
		}
		Error chatError
	}
}

func (oc *openCode) events(ctx context.Context) (<-chan chatEvent, error) {
	r, err := oc.request(ctx, "GET", "/event", nil)
	if err != nil {
		return nil, err
	}
	ch := make(chan chatEvent, 32)
	go func() {
		defer close(ch)
		defer r.Close()
		scan := bufio.NewScanner(r)
		scan.Buffer(nil, openCodeLimit)
		for scan.Scan() {
			line, ok := bytes.CutPrefix(scan.Bytes(), []byte("data:"))
			if !ok {
				continue
			}
			var event chatEvent
			if decode(line, &event) != nil {
				continue
			}
			select {
			case ch <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// Bei längeren Chats können allein die eingebetteten Medien größer als
// openCodeLimit werden. Nachrichten einzeln lesen, die Kopien der Eingaben
// sofort freigeben. Dateikennungen vergibt ausschließlich LilChat.
func (c *chatSession) messages(id string) ([]chatMessage, error) {
	ctx, cancel := context.WithTimeout(c.api.ctx, 25*time.Second)
	defer cancel()
	r, err := c.api.request(ctx, "GET", "/session/"+id+"/message", nil)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	limit := int64(openCodeLimit)
	if c.files != nil {
		limit += 2 * c.files.limits.Session * mib
	}
	dec := json.NewDecoder(io.LimitReader(r, limit))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, errOpenCode
	}
	list := []chatMessage{}
	for dec.More() {
		var m chatMessage
		if err := lenient(dec.Decode(&m)); err != nil {
			return nil, err
		}
		m.Files, m.FileError = nil, false
		if m.Info.Role == "user" {
			m.Parts = slices.DeleteFunc(m.Parts, func(p chatPart) bool { return !p.visible() })
		}
		list = append(list, m)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return nil, errOpenCode
	}
	return list, nil
}
