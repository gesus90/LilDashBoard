package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Claude Code über "claude -p" mit stream-json in beide Richtungen, dieselbe
// Schnittstelle wie im Agent SDK. Jeder Auftrag hat einen eigenen Prozess. Ein
// eigener Konfigurationsordner hält die Sessions von denen des Nutzers getrennt,
// nur die Anmeldung kommt aus dem normalen Ordner.
type claudeAgent struct {
	ctx      context.Context
	o        chatOptions
	events   *agentQueue
	provider chatProvider
	serial   int

	mu   sync.Mutex
	runs map[string]*claudeRun // laufende Aufträge je Session
}

type claudeRun struct {
	id      string
	process *agentProcess
	message string // gestreamte Antwort
	tools   map[string]chatPart
	asks    map[string]claudeAsk
	aborted bool
	failed  bool
	once    sync.Once
	done    chan struct{}
}

type claudeAsk struct {
	id    string
	input map[string]any
	// Fragen von AskUserQuestion, sonst eine Freigabe.
	questions []string
}

// Alles in dieser Liste fragt jedes Mal, auch Lesen und harmlose Befehle. Andere
// Werkzeuge, Unteragenten und MCP-Server gibt es nicht.
var claudeTools = []string{"Bash", "Read", "Edit", "Write", "Glob", "Grep", "WebFetch", "WebSearch"}

const claudeQuestion = "AskUserQuestion"

func (o chatOptions) claudeDir() string { return filepath.Join(o.directory(), "claude") }

func claudeEnv(o chatOptions) []string {
	return []string{"CLAUDE_CONFIG_DIR=" + o.claudeDir(), "CLAUDE_CODE_PROJECT_DIR_NAME=lilchat",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=" + filepath.Dir(o.claude),
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS=1", "DISABLE_AUTOUPDATER=1"}
}

// --safe-mode und --restricted lassen Einstellungen, Hooks, Plugins und
// Freigaberegeln von Nutzer und Projekt weg. Der Modus steht ausdrücklich da,
// weil die normale Konfiguration Freigaben abschalten kann.
func claudeArgs(extra ...string) []string {
	settings, _ := json.Marshal(chatFields{"cleanupPeriodDays": 36500, "permissions": chatFields{"ask": claudeTools}})
	return append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--safe-mode", "--restricted", "--strict-mcp-config", "--disable-slash-commands",
		"--permission-mode", "manual", "--permission-prompt-tool", "stdio",
		"--tools", strings.Join(append([]string{claudeQuestion}, claudeTools...), ","), "--settings", string(settings)}, extra...)
}

type claudeMessage struct {
	Timestamp       string
	Type, Subtype   string
	RequestID       string `json:"request_id"`
	ParentToolUseID string `json:"parent_tool_use_id"`
	PermissionMode  string
	IsError         bool `json:"is_error"`
	Error           json.RawMessage
	Message         claudeContent
	Request         struct {
		Subtype  string
		ToolName string `json:"tool_name"`
		Input    map[string]any
	}
	Response struct {
		Response struct {
			Models []struct {
				Value, ResolvedModel, DisplayName string
				SupportedEffortLevels             []string
				Disabled                          bool
			}
		}
	}
	Event struct {
		Type         string
		Index        int
		Message      struct{ ID string }
		ContentBlock struct{ Type string } `json:"content_block"`
		Delta        struct{ Type, Text string }
	}

	// Nur im gespeicherten Verlauf.
	UUID                                                     string
	IsSidechain, IsMeta, IsAPIErrorMessage, IsCompactSummary bool
}

// Der Inhalt ist ein Text oder eine Liste von Blöcken.
type claudeContent struct {
	ID, Role, Model string
	Content         claudeBlocks
}

// Solche Texte schreibt die CLI selbst, etwa beim Fortsetzen nach einem Abbruch.
func (c claudeContent) synthetic() bool { return c.Model == "<synthetic>" }

type claudeSource struct {
	MediaType string `json:"media_type"`
	Data      string
}

type claudeBlocks []struct {
	Type, Text, ID, Name string
	Source               claudeSource
	Input                map[string]any
	ToolUseID            string `json:"tool_use_id"`
	IsError              bool   `json:"is_error"`
	Content              claudeResult
}

func (b *claudeBlocks) UnmarshalJSON(raw []byte) error {
	type plain claudeBlocks
	if len(raw) > 0 && raw[0] == '"' {
		*b = make(claudeBlocks, 1)
		(*b)[0].Type = "text"
		return json.Unmarshal(raw, &(*b)[0].Text)
	}
	return json.Unmarshal(raw, (*plain)(b))
}

// Auch Werkzeuge können Text und eingebettete Dateien gemeinsam liefern.
type claudeResult struct {
	text  string
	files []agentMedia
}

func (t *claudeResult) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, &t.text)
	}
	var blocks []struct {
		Text, Name string
		Source     claudeSource
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return nil
	}
	for _, b := range blocks {
		t.text += b.Text
		if b.Source.Data != "" {
			t.files = append(t.files, agentMedia{b.Name, "data:" + b.Source.MediaType + ";base64," + b.Source.Data})
		}
	}
	return nil
}

func startClaude(ctx context.Context, o chatOptions, events *agentQueue) (*claudeAgent, string) {
	if o.claude == "off" {
		return nil, "providerOff"
	}
	if os.MkdirAll(o.claudeDir(), 0700) != nil {
		return nil, "nostart"
	}
	cmd, err := agentCommand(context.Background(), o, "claude", claudeEnv(o), "auth", "status")
	if err != nil {
		return nil, "nocli"
	}
	c := &claudeAgent{ctx: ctx, o: o, events: events, runs: map[string]*claudeRun{}, provider: chatProvider{ID: "claude", Models: []chatModel{}}}
	// Die Ausgabe nennt E-Mail und Organisation und wird verworfen. Ohne
	// Anmeldung ist der Exit-Code 1.
	p, err := startAgent(cmd, func([]byte) {}, func() {})
	if err != nil {
		return nil, "nostart"
	}
	select {
	case <-p.done:
	case <-ctx.Done():
	case <-time.After(15 * time.Second):
	}
	p.stop()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 0 {
		return nil, "nologin"
	}
	if !c.models() {
		return nil, "unavailable"
	}
	return c, ""
}

// models fragt die Liste ohne Modellaufruf ab.
func (c *claudeAgent) models() bool {
	cmd, err := agentCommand(context.Background(), c.o, "claude", claudeEnv(c.o), claudeArgs("--no-session-persistence")...)
	if err != nil {
		return false
	}
	answer := make(chan claudeMessage, 1)
	closed := make(chan struct{})
	p, err := startAgent(cmd, func(line []byte) {
		var m claudeMessage
		if decode(line, &m) == nil && m.Type == "control_response" {
			select {
			case answer <- m:
			default:
			}
		}
	}, func() { close(closed) })
	if err != nil {
		return false
	}
	defer p.stop()
	if p.send(claudeControl("init", "initialize")) != nil {
		return false
	}
	var m claudeMessage
	select {
	case m = <-answer:
	case <-closed:
	case <-c.ctx.Done():
	case <-time.After(15 * time.Second):
	}
	for _, v := range m.Response.Response.Models {
		id := v.ResolvedModel // "default" und "opus" meinen oft dasselbe Modell
		if id == "" {
			id = v.Value
		}
		if v.Disabled || id == "" || slices.ContainsFunc(c.provider.Models, func(m chatModel) bool { return m.ID == id }) {
			continue
		}
		c.provider.Models = append(c.provider.Models, chatModel{input: inputTypes{Image: true, PDF: true}, ID: id, Name: v.DisplayName, Free: isFreeModel("claude", id, nil), Variants: append([]string{}, v.SupportedEffortLevels...)})
	}
	return len(c.provider.Models) > 0
}

func claudeControl(id, subtype string) chatFields {
	return chatFields{"type": "control_request", "request_id": id, "request": chatFields{"subtype": subtype}}
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (c *claudeAgent) file(id string) string {
	return filepath.Join(c.o.claudeDir(), "projects", "lilchat", id+".jsonl")
}

func (c *claudeAgent) prompt(cmd chatCommand) (string, error) {
	run := &claudeRun{id: cmd.ID, tools: map[string]chatPart{}, asks: map[string]claudeAsk{}, done: make(chan struct{})}
	args := []string{"--model", cmd.Model}
	if run.id == "" {
		run.id = newUUID()
		args = append(args, "--session-id", run.id)
	} else if _, err := os.Stat(c.file(run.id)); err == nil {
		args = append(args, "--resume", run.id)
	} else {
		return "", errAgent // sonst begänne unbemerkt ein leerer Chat
	}
	if cmd.Variant != "" {
		args = append(args, "--effort", cmd.Variant)
	}
	command, err := agentCommand(context.Background(), c.o, "claude", claudeEnv(c.o), claudeArgs(args...)...)
	if err != nil {
		return "", err
	}
	ready := make(chan struct{})
	run.process, err = startAgent(command, func(line []byte) {
		<-ready
		c.receive(run, line)
	}, func() {
		<-ready
		c.finish(run)
	})
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.runs[run.id] = run
	c.mu.Unlock()
	close(ready)
	var content any = cmd.Text
	if len(cmd.inputs) > 0 {
		content = cmd.blocks()
	}
	err = errors.Join(run.process.send(claudeControl("init", "initialize")),
		run.process.send(chatFields{"type": "user", "message": chatFields{"role": "user", "content": content}, "parent_tool_use_id": nil, "session_id": ""}))
	if err != nil {
		go c.finish(run) // meldet das Ende wie einen Abbruch der CLI
	}
	return run.id, nil
}

// finish beendet den Prozess vor der Meldung, damit der Verlauf vollständig ist.
func (c *claudeAgent) finish(run *claudeRun) {
	run.once.Do(func() {
		run.process.stop()
		c.mu.Lock()
		if c.runs[run.id] == run {
			delete(c.runs, run.id)
		}
		failed := run.failed && !run.aborted
		c.mu.Unlock()
		close(run.done)
		if failed {
			c.events.put(agentEvent{Session: run.id, Kind: "error"})
		}
		c.events.put(agentEvent{Session: run.id, Kind: "idle"})
	})
}

func (c *claudeAgent) receive(run *claudeRun, line []byte) {
	var m claudeMessage
	if decode(line, &m) != nil || m.ParentToolUseID != "" {
		return
	}
	var send []agentEvent
	c.mu.Lock()
	switch m.Type {
	case "system":
		if m.Subtype == "init" && m.PermissionMode != "default" && m.PermissionMode != "manual" {
			run.failed = true // nie mit abgeschalteten Freigaben arbeiten
			go c.finish(run)
		}
		if m.Subtype == "api_retry" {
			send = append(send, agentEvent{Kind: "retry"})
		}
	case "stream_event":
		id := fmt.Sprintf("%s:%d", run.message, m.Event.Index)
		switch {
		case m.Event.Type == "message_start":
			run.message = m.Event.Message.ID
		case m.Event.Type == "content_block_start" && m.Event.ContentBlock.Type == "text":
			send = append(send, agentEvent{Kind: "part", Part: chatPart{ID: id, Type: "text"}})
		case m.Event.Type == "content_block_delta" && m.Event.Delta.Type == "text_delta":
			send = append(send, agentEvent{Kind: "delta", ID: id, Text: m.Event.Delta.Text})
		}
	case "assistant":
		if len(m.Error) > 0 && string(m.Error) != "null" {
			run.failed = true
			break
		}
		if m.Message.synthetic() {
			break
		}
		for i, b := range m.Message.Content {
			if b.Type == "tool_use" && b.Name != claudeQuestion {
				p := claudePart(b.ID, b.Name, b.Input)
				run.tools[b.ID] = p
				send = append(send, agentEvent{Kind: "part", Part: p})
			} else if b.Type == "text" && m.Message.ID != run.message { // nicht gestreamt
				send = append(send, agentEvent{Kind: "part", Part: chatPart{ID: fmt.Sprintf("%s:%d", m.Message.ID, i), Type: "text", Text: b.Text}})
			}
		}
	case "user":
		for _, b := range m.Message.Content {
			if p, ok := run.tools[b.ToolUseID]; ok && b.Type == "tool_result" {
				p = p.result(b.Content, b.IsError)
				send = append(send, agentEvent{Kind: "part", Part: p})
			}
		}
	case "control_request":
		ask := claudeAsk{id: m.RequestID, input: m.Request.Input}
		r, ok := claudeRequest(m.Request.ToolName, m.Request.Input)
		if m.Request.Subtype != "can_use_tool" || !ok {
			go run.process.send(chatFields{"type": "control_response", "response": chatFields{"subtype": "error", "request_id": m.RequestID, "error": "not supported"}})
			break
		}
		for _, q := range r.Questions {
			ask.questions = append(ask.questions, q.Question)
		}
		r.ID = "claude_" + rand.Text() // siehe chatRequest
		run.asks[r.ID] = ask
		send = append(send, agentEvent{Kind: "ask", Ask: r})
	case "control_cancel_request":
		for id, ask := range run.asks {
			if ask.id == m.RequestID {
				delete(run.asks, id)
				send = append(send, agentEvent{Kind: "cancel", ID: id})
			}
		}
	case "result":
		run.failed = run.failed || m.IsError
		go c.finish(run)
	}
	c.mu.Unlock()
	for _, e := range send {
		e.Session = run.id
		c.events.put(e)
	}
}

func claudePart(id, name string, input map[string]any) chatPart {
	text := func(key string) string { s, _ := input[key].(string); return s }
	file := text("file_path")
	for _, key := range []string{"pattern", "path", "url", "query"} {
		if v := text(key); v != "" {
			file = strings.TrimSpace(file + " " + v)
		}
	}
	return agentPart(id, name, "running", text("command"), file, "")
}

// Die Meldung kommt als Ergebnis zurück und macht die Ablehnung im Verlauf kenntlich.
const claudeRejected = "The user rejected this tool call."

// So meldet Claude Code ein Werkzeug, das beim Abbrechen noch auf Erlaubnis wartete.
const claudeStopped = "The user doesn't want to proceed with this tool use."

func (p chatPart) result(content claudeResult, failed bool) chatPart {
	output := content.text
	status := "completed"
	if failed {
		status = "error"
	}
	if failed && (output == claudeRejected || strings.HasPrefix(output, claudeStopped)) {
		status, output = "rejected", ""
	}
	part := agentPart(p.ID, p.Tool, status, p.State.Input.Command, p.State.Input.File, output)
	part.State.media = content.files
	return part
}

// claudeRequest zeigt alles, was erlaubt würde, nicht nur das erste Feld.
func claudeRequest(tool string, input map[string]any) (r chatRequest, ok bool) {
	if tool == claudeQuestion {
		var q struct {
			Questions []struct {
				Question    string
				MultiSelect bool
				Options     []chatOption
			}
		}
		raw, _ := json.Marshal(input)
		if json.Unmarshal(raw, &q) != nil || len(q.Questions) == 0 {
			return r, false
		}
		for _, v := range q.Questions {
			r.Questions = append(r.Questions, chatQuestion{Question: v.Question, Multiple: v.MultiSelect, Options: append([]chatOption{}, v.Options...)})
		}
		return r, true
	}
	if !slices.Contains(claudeTools, tool) || len(input) == 0 {
		return r, false
	}
	r.Permission = tool
	order := []string{"command", "file_path", "pattern", "path", "url", "query", "old_string", "new_string", "content"}
	for i, key := range slices.SortedFunc(maps.Keys(input), inOrder(order...)) {
		value, text := input[key].(string)
		if !text {
			raw, _ := json.Marshal(input[key])
			value = string(raw)
		}
		if i > 0 || !slices.Contains(order, key) {
			value = key + ": " + value
		}
		r.Patterns = append(r.Patterns, value)
	}
	return r, true
}

func (c *claudeAgent) reply(id string, cmd chatCommand) error {
	c.mu.Lock()
	run := c.runs[id]
	var ask claudeAsk
	ok := false
	if run != nil {
		ask, ok = run.asks[cmd.ID]
		delete(run.asks, cmd.ID)
	}
	c.mu.Unlock()
	if !ok {
		return errAgent
	}
	answer := chatFields{"behavior": "deny", "message": claudeRejected}
	switch {
	case cmd.Action == "allow" && ask.questions == nil:
		answer = chatFields{"behavior": "allow", "updatedInput": ask.input}
	case cmd.Action == "answer" && ask.questions != nil:
		answers := chatFields{}
		for i, q := range ask.questions {
			if i < len(cmd.Answers) {
				answers[q] = strings.Join(cmd.Answers[i], ", ")
			}
		}
		ask.input["answers"] = answers
		answer = chatFields{"behavior": "allow", "updatedInput": ask.input}
	}
	return run.process.send(chatFields{"type": "control_response", "response": chatFields{"subtype": "success", "request_id": ask.id, "response": answer}})
}

func (c *claudeAgent) abort(id string) {
	c.mu.Lock()
	run := c.runs[id]
	if run != nil {
		run.aborted = true
	}
	c.serial++
	request := fmt.Sprint("abort-", c.serial)
	c.mu.Unlock()
	if run == nil {
		return
	}
	run.process.send(claudeControl(request, "interrupt"))
	// Antwortet die CLI nicht, endet der Auftrag trotzdem.
	go func() {
		select {
		case <-run.done:
		case <-time.After(5 * time.Second):
			c.finish(run)
		}
	}()
}

func (c *claudeAgent) stop() {
	c.mu.Lock()
	runs := maps.Clone(c.runs)
	c.mu.Unlock()
	var wait sync.WaitGroup
	for id, run := range runs {
		wait.Go(func() {
			c.abort(id)
			select {
			case <-run.done:
			case <-time.After(2 * time.Second):
				c.finish(run)
			}
			<-run.done
		})
	}
	wait.Wait()
}

// history liest das Protokoll, das Claude Code je Session schreibt.
func (c *claudeAgent) history(id string) ([]chatMessage, error) {
	raw, err := os.ReadFile(c.file(id))
	if err != nil {
		return nil, err
	}
	return claudeHistory(raw), nil
}

func claudeHistory(raw []byte) []chatMessage {
	list := []chatMessage{}
	last := func() *chatMessage {
		if len(list) == 0 || list[len(list)-1].Info.Role != "assistant" {
			list = append(list, newMessage("assistant"))
		}
		return &list[len(list)-1]
	}
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		var m claudeMessage
		if decode(line, &m) != nil || m.IsSidechain || m.IsMeta || m.IsCompactSummary {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, m.Timestamp)
		switch {
		case m.Type == "assistant" && m.IsAPIErrorMessage:
			last().fail("APIError")
		case m.Type == "assistant" && !m.Message.synthetic():
			for i, b := range m.Message.Content {
				a := last()
				if a.Info.Time.Created == 0 && !at.IsZero() {
					a.Info.Time.Created = at.UnixMilli()
				}
				if b.Type == "text" {
					a.Parts = append(a.Parts, chatPart{ID: fmt.Sprintf("%s:%d", m.UUID, i), Type: "text", Text: b.Text})
				} else if (b.Type == "image" || b.Type == "document") && b.Source.Data != "" {
					a.Parts = append(a.Parts, mediaPart(b.Name, b.Source.MediaType, b.Source.Data))
				} else if b.Type == "tool_use" && b.Name != claudeQuestion {
					a.Parts = append(a.Parts, claudePart(b.ID, b.Name, b.Input))
				}
			}
		case m.Type == "user":
			user := newMessage("user")
			if !at.IsZero() {
				user.Info.Time.Created = at.UnixMilli()
			}
			for i, b := range m.Message.Content {
				switch {
				case b.Type == "tool_result":
					a := last()
					for j, p := range a.Parts {
						if p.ID == b.ToolUseID {
							a.Parts[j] = p.result(b.Content, b.IsError)
						}
					}
				case strings.HasPrefix(b.Text, "[Request interrupted by user"):
					last().fail("MessageAbortedError")
				case b.Type == "text":
					user.Parts = append(user.Parts, chatPart{ID: fmt.Sprintf("%s:%d", m.UUID, i), Type: "text", Text: b.Text})
				}
			}
			if len(user.Parts) > 0 {
				list = append(list, user)
			}
		}
	}
	// Nach einem Abbruch fehlt das Ergebnis.
	for _, m := range list {
		for _, p := range m.Parts {
			if p.State != nil && p.State.Status == "running" {
				p.State.Status = "error"
			}
		}
	}
	return list
}

// fork kopiert das Protokoll unter einer neuen ID, wie forkSession im Agent SDK.
// "--fork-session" legt die Kopie erst mit der nächsten Nachricht an.
func (c *claudeAgent) fork(id string) (string, error) {
	raw, err := os.ReadFile(c.file(id))
	if err != nil {
		return "", err
	}
	next := newUUID()
	return next, os.WriteFile(c.file(next), bytes.ReplaceAll(raw, []byte(id), []byte(next)), 0600)
}

func (c *claudeAgent) remove(id string) error {
	err := os.Remove(c.file(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return errors.Join(os.RemoveAll(strings.TrimSuffix(c.file(id), ".jsonl")),
		os.RemoveAll(filepath.Join(c.o.claudeDir(), "file-history", id)),
		os.RemoveAll(filepath.Join(c.o.claudeDir(), "session-env", id)))
}
