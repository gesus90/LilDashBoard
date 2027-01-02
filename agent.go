package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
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
	"time"
)

// Codex, Claude Code und agy laufen über ihre installierten CLIs, mit deren eigener
// Anmeldung. Jeder Auftrag geht an genau einen dieser Adapter oder an OpenCode. Je Session
// läuft höchstens einer, verschiedene Sessions arbeiten unabhängig voneinander.
type chatAgent interface {
	// history darf neben allen anderen Aufrufen laufen.
	history(id string) ([]chatMessage, error)
	// prompt beginnt einen Auftrag, ohne ID in einer neuen Session.
	prompt(cmd chatCommand) (string, error)
	fork(id string) (string, error)
	remove(id string) error
	reply(id string, cmd chatCommand) error
	abort(id string)
	stop()
}

// agentEvent ist eine Meldung zu einem laufenden Auftrag, schon in der Form für den Browser.
type agentEvent struct {
	Session, Kind string // part, delta, ask, cancel, retry, error, idle oder gone
	ID, Text      string
	Part          chatPart
	Ask           chatRequest
}

// agentQueue nimmt Meldungen an, ohne je zu warten. Während der Chat auf die Antwort einer CLI
// wartet, arbeiten Aufträge in anderen Sessions weiter. Müssten ihre Meldungen anstehen, käme
// auch die Antwort nicht mehr durch.
type agentQueue struct {
	mu    sync.Mutex
	list  []agentEvent
	ready chan struct{}
}

func newAgentQueue() *agentQueue { return &agentQueue{ready: make(chan struct{}, 1)} }

func (q *agentQueue) put(e agentEvent) {
	q.mu.Lock()
	q.list = append(q.list, e)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *agentQueue) take() []agentEvent {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.list
	q.list = nil
	return list
}

var (
	errAgent = errors.New("agent request failed")
	// Bei Codex verweist eine Verzweigung auf den Verlauf der ursprünglichen Session.
	errForked = errors.New("session still has forks")
	// Ein anderes Programm arbeitet gerade damit.
	errOpenSession = errors.New("session is open elsewhere")
)

// Länger ist keine Ausgabe im Browser, der vollständige Text bleibt bei der CLI.
const agentOutput = 64 << 10

func clip(s string) string {
	if len(s) <= agentOutput {
		return s
	}
	return strings.ToValidUTF8(s[:agentOutput], "") + "\n[…]"
}

// agentPart baut die Anzeige eines Werkzeugaufrufs.
func agentPart(id, tool, status, command, file, output string) chatPart {
	p := chatPart{ID: id, Type: "tool", Tool: tool, State: &chatToolState{Status: status, Output: clip(output)}}
	p.State.Input.Command, p.State.Input.File = command, file
	return p
}

// abgelehnt, abgebrochen oder fehlgeschlagen, ohne ungefilterte Fehlertexte.
func (m *chatMessage) fail(name string) {
	m.Info.Error = &chatError{Name: name}
}

// decode nimmt Nachrichten auch dann an, wenn ein einzelnes Feld anders aussieht
// als erwartet. Es bleibt dann leer.
func decode(raw []byte, out any) error {
	return lenient(json.Unmarshal(raw, out))
}

func lenient(err error) error {
	var kind *json.UnmarshalTypeError
	if errors.As(err, &kind) {
		return nil
	}
	return err
}

// without liefert list ohne x und lässt das Original unberührt.
func without[T comparable](list []T, x T) []T {
	return slices.DeleteFunc(slices.Clone(list), func(o T) bool { return o == x })
}

// inOrder vergleicht nach dem Platz in order, Unbekanntes steht alphabetisch dahinter.
func inOrder(order ...string) func(a, b string) int {
	rank := func(s string) int {
		if i := slices.Index(order, s); i >= 0 {
			return i
		}
		return len(order)
	}
	return func(a, b string) int { return cmp.Or(rank(a)-rank(b), strings.Compare(a, b)) }
}

var agentSession = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// ---------------------------------------------------------------- Prozesse

// Die Markierung in der Umgebung findet auch Prozesse wieder, die ein Werkzeug
// in einer eigenen Sitzung gestartet hat.
const agentMark = "LILDASHBOARD_CHAT_RUN"

type agentProcess struct {
	pid   int
	mark  string
	stdin *os.File
	done  <-chan struct{}
}

// startChild startet eine CLI und meldet ihr Ende. Pdeathsig gilt dem Thread, der
// sie gestartet hat, nicht dem Dienst. Andere Aufgaben beenden ihren Thread
// (filetypes.go), daher bleibt dieser bis zum Ende der CLI reserviert.
func startChild(cmd *exec.Cmd) (<-chan struct{}, error) {
	started, done := make(chan error, 1), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
		err := cmd.Start()
		started <- err
		if err == nil {
			cmd.Wait()
			close(done)
		}
	}()
	return done, <-started
}

// agentCommand sucht das Programm wie die Verbrauchsabfrage. Die Umgebung ist
// neu, damit keine Einstellungen oder Schlüssel des Dienstes mitgehen.
func agentCommand(ctx context.Context, o chatOptions, name string, env []string, args ...string) (*exec.Cmd, error) {
	cmd, err := toolCommand(ctx, name, args...)
	if err != nil {
		return nil, err
	}
	path := ""
	for _, v := range cmd.Env {
		if strings.HasPrefix(v, "PATH=") {
			path = v // der letzte Eintrag gilt
		}
	}
	cmd.Dir = o.cwd
	cmd.Env = append([]string{"HOME=" + o.home, "LANG=C.UTF-8", path}, env...)
	return cmd, nil
}

// startAgent liest JSON-Zeilen, bis das Programm endet, und ruft dann closed auf.
func startAgent(cmd *exec.Cmd, receive func([]byte), closed func()) (*agentProcess, error) {
	in, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdout, out, err := os.Pipe()
	if err != nil {
		in.Close()
		stdin.Close()
		return nil, err
	}
	p := &agentProcess{mark: agentMark + "=" + rand.Text(), stdin: stdin}
	cmd.Stdin, cmd.Stdout = in, out
	cmd.Env = append(cmd.Env, p.mark)
	p.done, err = startChild(cmd)
	in.Close()
	out.Close()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	p.pid = cmd.Process.Pid
	go func() {
		<-p.done
		// Ein Unterprozess kann die Ausgabe offen halten.
		stdout.SetReadDeadline(time.Now().Add(time.Second))
	}()
	go func() {
		defer closed()
		defer stdout.Close()
		lines := bufio.NewScanner(stdout)
		lines.Buffer(nil, 32<<20)
		for lines.Scan() {
			receive(lines.Bytes())
		}
	}()
	return p, nil
}

func (p *agentProcess) send(message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	p.stdin.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = p.stdin.Write(append(raw, '\n'))
	return err
}

// stop schließt die Eingabe, damit sich die CLI selbst beendet, und räumt danach
// alles auf, was sie gestartet hat.
func (p *agentProcess) stop() {
	p.stdin.Close()
	for _, sig := range []syscall.Signal{0, syscall.SIGTERM, syscall.SIGKILL} {
		if sig != 0 {
			syscall.Kill(-p.pid, sig)
		}
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			continue
		}
		break
	}
	syscall.Kill(-p.pid, syscall.SIGKILL)
	// Zweimal, falls beim ersten Durchgang gerade ein Prozess entstand.
	for range 2 {
		for _, pid := range markedProcesses(p.mark) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func markedProcesses(mark string) (pids []int) {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if slices.ContainsFunc(bytes.Split(env, []byte{0}), func(v []byte) bool { return string(v) == mark }) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// ---------------------------------------------------------------- Sessions

// chatStore nennt die Sessions, die LilChat selbst bei Codex, Claude und agy angelegt
// hat. Nur diese werden angezeigt, geändert oder gelöscht. Titel, Anheften und
// Archiv stehen nur hier, der Verlauf bleibt bei der CLI.
type chatStore struct {
	path string
	list []chatSummary
}

func openChatStore(path string) (*chatStore, error) {
	s := &chatStore{path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	} else if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &s.list); err != nil {
		return nil, err
	}
	for _, e := range s.list {
		if !agentSession.MatchString(e.ID) {
			return nil, errAgent
		}
	}
	return s, nil
}

func (s *chatStore) save() error {
	raw, err := json.Marshal(s.list)
	if err != nil {
		return err
	}
	return replaceFile(s.path, raw)
}

func (s *chatStore) all() []chatSummary {
	if s == nil {
		return nil
	}
	return s.list
}

func (s *chatStore) find(id string) *chatSummary {
	for i, e := range s.all() {
		if e.ID == id {
			return &s.list[i]
		}
	}
	return nil
}

func (s *chatStore) remove(id string) {
	s.list = slices.DeleteFunc(s.list, func(e chatSummary) bool { return e.ID == id })
}

// ---------------------------------------------------------------- Zugangsdaten

// loginSecrets liest die Token einer Anmeldedatei, nur um sie aus allem zu
// entfernen, was an den Browser geht.
func loginSecrets(path string) (secrets []string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var file any
	if json.Unmarshal(raw, &file) != nil {
		return nil
	}
	var walk func(name string, v any)
	walk = func(name string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				walk(strings.ToLower(k), e)
			}
		case []any:
			for _, e := range v {
				walk(name, e)
			}
		case string:
			if len(v) >= 16 && (strings.Contains(name, "token") || strings.Contains(name, "key") || strings.Contains(name, "secret")) {
				secrets = append(secrets, v)
			}
		}
	}
	walk("", file)
	return secrets
}
