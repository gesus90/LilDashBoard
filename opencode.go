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
 "share":"disabled","snapshot":false,
 "agent":{"title":{"disable":true},"summary":{"disable":true}}
}`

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

func (oc *openCode) environment(o chatOptions) []string {
	dir := o.directory()
	env := []string{"HOME=" + o.home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8",
		"OPENCODE_SERVER_PASSWORD=" + oc.password, "OPENCODE_SERVER_USERNAME=opencode",
		"OPENCODE_DISABLE_PROJECT_CONFIG=true", "OPENCODE_DISABLE_CLAUDE_CODE=true",
		"OPENCODE_DISABLE_EXTERNAL_SKILLS=true", "OPENCODE_DISABLE_AUTOUPDATE=true",
		"OPENCODE_CONFIG_CONTENT=" + chatConfig}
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

func startOpenCode(ctx context.Context, o chatOptions) (*openCode, error) {
	if err := o.discardLog(); err != nil {
		return nil, err
	}
	oc := &openCode{ctx: ctx, password: rand.Text() + rand.Text()}
	// Kein Proxy aus der Umgebung, keine Weiterleitungen mit Basic Auth.
	oc.client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 15 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
	select {
	case <-ctx.Done():
	case <-time.After(15 * time.Second):
	case oc.url = <-address:
		if oc.url != "" && oc.protected() {
			return oc, nil
		}
	}
	oc.stop()
	return nil, errOpenCode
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
		return nil, errOpenCode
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
	limited := io.LimitReader(r, 32<<20)
	if out == nil {
		_, err = io.Copy(io.Discard, limited)
		return err
	}
	return json.NewDecoder(limited).Decode(out)
}

// /event ist ein SSE-Strom. Seine Rohdaten verlassen den Server nie.
type chatEvent struct {
	Type       string
	Properties struct {
		SessionID, MessageID, PartID, Field, Delta string
		Part                                       chatPart
		Info                                       struct {
			ID, Role, SessionID string
			Model               chatSelection
		}
		Status struct{ Type string }
		Error  struct{ Name string }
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
		scan.Buffer(nil, 8<<20)
		for scan.Scan() {
			line, ok := bytes.CutPrefix(scan.Bytes(), []byte("data:"))
			if !ok {
				continue
			}
			var event chatEvent
			if json.Unmarshal(line, &event) != nil {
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
