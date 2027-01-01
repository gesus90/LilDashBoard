package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ein eigener ACP-Prozess pro Auftrag. session/load spielt nur den Verlauf
// einer vom chatStore geprüften Session ab. Keine globale session/list.
// https://antigravity.google/docs/ide/extensions/acp/
type agyRun struct {
	ctx, parent context.Context
	cancel      context.CancelFunc
	events      chan<- agentEvent
	process     *agentProcess
	lines       chan []byte
	done        chan struct{}
	id          string
	seq         int
	live        bool
	messages    []chatMessage
	tools       map[string]agyPosition
	serial      int

	mu        sync.Mutex
	cancelled bool
	asks      map[string]agyAsk
	rejected  map[string]bool
}

type acpResult struct {
	ProtocolVersion       int
	SessionID, StopReason string
	Modes                 struct{ CurrentModeID string }
	ConfigOptions         []struct{ ID, CurrentValue string }
}

func (v acpResult) option(id string) string {
	for _, opt := range v.ConfigOptions {
		if opt.ID == id {
			return opt.CurrentValue
		}
	}
	return ""
}

func (a *agyAgent) open(method, id string) (*agyRun, error) {
	if id != "" && !agentSession.MatchString(id) || !a.o.agySafe() || a.o.prepareAgy() != nil {
		return nil, errAgent
	}
	cmd, err := a.o.agyCommand(context.Background(), "acp", "--stdio", "--disable-telemetry", "--include-default-customizations=false", "--log-file", os.DevNull)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(a.ctx)
	r := &agyRun{parent: a.ctx, ctx: ctx, cancel: cancel, id: id, events: a.events, lines: make(chan []byte, 16), done: make(chan struct{}),
		messages: []chatMessage{}, tools: map[string]agyPosition{}, asks: map[string]agyAsk{}, rejected: map[string]bool{}}
	r.process, err = startAgent(cmd, func(b []byte) {
		select {
		case r.lines <- bytes.Clone(b):
		case <-ctx.Done():
		}
	}, func() { close(r.lines) })
	if err != nil {
		cancel()
		return nil, err
	}
	init, err := r.call("initialize", chatFields{"protocolVersion": 1, "clientCapabilities": chatFields{}, "clientInfo": chatFields{"name": "LilChat", "version": version}})
	if err != nil || init.ProtocolVersion != 1 {
		r.close()
		return nil, errAgent
	}
	params := chatFields{"cwd": a.o.cwd, "mcpServers": []any{}}
	if id != "" {
		params["sessionId"] = id
	}
	result, err := r.call(method, params)
	if err != nil {
		r.close()
		return nil, err
	}
	if method != "session/load" {
		if !agentSession.MatchString(result.SessionID) || result.SessionID == id {
			r.close()
			return nil, errAgent
		}
		r.id = result.SessionID
	} else if result.SessionID != "" && result.SessionID != id {
		r.close()
		return nil, errAgent
	}
	if result.Modes.CurrentModeID != "default" || result.option("mode") != "default" {
		r.close()
		if method != "session/load" {
			a.remove(r.id)
		}
		return nil, errAgent
	}
	return r, nil
}

func (r *agyRun) close() {
	r.cancel()
	r.process.stop()
	close(r.done)
}

func (a *agyAgent) fork(id string) (string, error) {
	r, err := a.open("session/fork", id)
	if err != nil {
		return "", err
	}
	r.close()
	return r.id, nil
}

func (a *agyAgent) history(id string) ([]chatMessage, error) {
	// Direkt nach dem Auftrag stehen auch Abbruch und Ablehnung noch fest.
	if r := a.run; r != nil && r.id == id {
		<-r.done
		return r.messages, nil
	}
	r, err := a.open("session/load", id)
	if err != nil {
		return nil, err
	}
	r.close()
	return r.messages, nil
}

func (a *agyAgent) prompt(cmd chatCommand) (string, error) {
	// Keine ACP-Befehle wie /model, /permissions oder /logout ausführen.
	if strings.HasPrefix(strings.TrimSpace(cmd.Text), "/") {
		return "", errAgySlash
	}
	method := "session/load"
	if cmd.ID == "" {
		method = "session/new"
	}
	r, err := a.open(method, cmd.ID)
	if err != nil {
		return "", err
	}
	model := cmd.Model
	if cmd.Variant != "" {
		model += "-" + cmd.Variant
	}
	cfg, err := r.call("session/set_config_option", chatFields{"sessionId": r.id, "configId": "model", "value": model})
	if err != nil || cfg.option("mode") != "default" || cfg.option("model") != cmd.Model || cfg.option("thought_level") != cmd.Variant || !a.o.agyReady() {
		r.close()
		if cmd.ID == "" {
			a.remove(r.id)
		}
		return "", errAgent
	}
	r.text("user", cmd.Text)
	r.live = true
	a.run = r
	go r.turn(cmd.Text)
	return r.id, nil
}

func (r *agyRun) turn(text string) {
	result, err := r.call("session/prompt", chatFields{"sessionId": r.id, "prompt": []chatFields{{"type": "text", "text": text}}})
	r.mu.Lock()
	aborted := r.cancelled || result.StopReason == "cancelled"
	r.asks = nil
	r.mu.Unlock()
	if aborted {
		r.message("assistant").fail("MessageAbortedError")
	} else if err != nil || result.StopReason != "end_turn" {
		r.message("assistant").fail("APIError")
	}
	for id, pos := range r.tools {
		p := &r.messages[pos.message].Parts[pos.part]
		if r.denied(id) {
			p.State.Status = "rejected"
		} else if p.State.Status == "running" || p.State.Status == "pending" {
			p.State.Status = "error"
		}
	}
	r.close()
	// Nach close ist der Prozesskontext beendet, nicht unbedingt der Chat.
	select {
	case r.events <- agentEvent{Session: r.id, Kind: "idle"}:
	case <-r.parent.Done():
	}
}

func (r *agyRun) emit(e agentEvent) {
	e.Session = r.id
	select {
	case r.events <- e:
	case <-r.ctx.Done():
	}
}

// Nur ein ausgehender RPC gleichzeitig. Auch beim Laden eines Verlaufs
// verschickt agy Meldungen. Anfragen aus dieser Phase nie freigeben.
func (r *agyRun) call(method string, params chatFields) (acpResult, error) {
	var result acpResult
	if r.ctx.Err() != nil {
		return result, errAgent
	}
	if !r.live {
		timer := time.AfterFunc(20*time.Second, r.cancel)
		defer timer.Stop()
	}
	r.seq++
	if err := r.process.send(chatFields{"jsonrpc": "2.0", "id": r.seq, "method": method, "params": params}); err != nil {
		return result, err
	}
	for {
		var line []byte
		select {
		case <-r.ctx.Done():
			return result, errAgent
		case line = <-r.lines:
		}
		var msg struct {
			JSONRPC, Method           string
			ID, Params, Result, Error json.RawMessage
		}
		if json.Unmarshal(line, &msg) != nil || msg.JSONRPC != "2.0" {
			return result, errAgent
		}
		if msg.Method == "" {
			if string(msg.ID) != strconv.Itoa(r.seq) || len(msg.Error) > 0 || json.Unmarshal(msg.Result, &result) != nil {
				return result, errAgent
			}
			return result, nil
		}
		if len(msg.ID) > 0 {
			if msg.Method == "session/request_permission" {
				if err := r.permission(msg.ID, msg.Params); err != nil {
					return result, err
				}
			} else if err := r.process.send(chatFields{"jsonrpc": "2.0", "id": msg.ID, "error": chatFields{"code": -32601, "message": "Unsupported request"}}); err != nil {
				return result, err
			}
		} else if msg.Method == "session/update" {
			if err := r.update(msg.Params); err != nil {
				return result, err
			}
		}
	}
}

func (a *agyAgent) abort() {
	r := a.run
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancelled || r.asks == nil {
		return
	}
	r.cancelled = true
	time.AfterFunc(3*time.Second, r.cancel)
	r.process.send(chatFields{"jsonrpc": "2.0", "method": "session/cancel", "params": chatFields{"sessionId": r.id}})
	for key, q := range r.asks {
		r.decision(q.id, "")
		delete(r.asks, key)
	}
}

func (a *agyAgent) stop() {
	if a.run != nil {
		a.abort()
		<-a.run.done
	}
}

type agyAsk struct {
	id                  json.RawMessage // ursprüngliche RPC-ID, kann auch eine Zeichenkette sein
	tool, allow, reject string
}

type acpTool struct {
	ToolCallID, Title, Kind, Status string
	RawInput                        json.RawMessage
	Locations                       []struct{ Path string }
	Content                         json.RawMessage
}

// Für den Browser nur einmalige Optionen. Bei unklarer Zuordnung, fehlender
// Beschreibung oder fremder Session auch im YOLO-Modus nichts erlauben.
func (r *agyRun) permission(id, raw json.RawMessage) error {
	var q struct {
		SessionID string
		ToolCall  acpTool
		Options   []struct{ OptionID, Kind string }
	}
	if json.Unmarshal(raw, &q) != nil || !r.live || q.SessionID != r.id || q.ToolCall.ToolCallID == "" {
		return r.decision(id, "")
	}
	ask := agyAsk{id: id, tool: q.ToolCall.ToolCallID}
	seen := map[string]bool{}
	for _, o := range q.Options {
		if o.OptionID == "" || seen[o.OptionID] {
			return r.decision(id, "")
		}
		seen[o.OptionID] = true
		switch o.Kind {
		case "allow_once":
			if ask.allow != "" {
				return r.decision(id, "")
			}
			ask.allow = o.OptionID
		case "reject_once":
			ask.reject = o.OptionID
		}
	}
	details := q.ToolCall.details()
	if ask.allow == "" || details == "" || len(details) > agentOutput {
		r.mu.Lock()
		r.rejected[ask.tool] = true
		r.mu.Unlock()
		r.tool(q.ToolCall)
		return r.decision(id, ask.reject)
	}
	key := "agy_" + rand.Text()
	r.mu.Lock()
	if r.cancelled {
		r.mu.Unlock()
		return r.decision(id, "")
	}
	r.asks[key] = ask
	r.mu.Unlock()
	r.emit(agentEvent{Kind: "ask", Ask: chatRequest{ID: key, SessionID: r.id, Permission: q.ToolCall.Kind, Patterns: []string{details}}})
	return nil
}

func (t acpTool) details() string {
	// Der Titel kann abgekürzt sein. Alle Argumente zeigen, insbesondere den
	// vollständigen Befehl und das Arbeitsverzeichnis.
	switch t.Kind {
	case "read", "edit", "delete", "move", "search", "execute", "fetch":
	default:
		return "" // insbesondere kein Wechsel des Freigabemodus
	}
	var args map[string]json.RawMessage
	if t.Title == "" || json.Unmarshal(t.RawInput, &args) != nil || len(args) == 0 {
		return ""
	}
	lines := []string{t.Title}
	var path string
	json.Unmarshal(args["Path"], &path)
	for _, l := range t.Locations {
		if l.Path != "" && l.Path != t.Title && l.Path != path {
			lines = append(lines, l.Path)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(args)) {
		value := string(args[key])
		var text string
		if json.Unmarshal(args[key], &text) == nil && value != "null" {
			if key == "CommandLine" && text == t.Title {
				continue
			}
			value = text
		}
		lines = append(lines, key+": "+value)
	}
	return strings.Join(lines, "\n")
}

func (r *agyRun) decision(id json.RawMessage, option string) error {
	outcome := chatFields{"outcome": "cancelled"}
	if option != "" {
		outcome = chatFields{"outcome": "selected", "optionId": option}
	}
	return r.process.send(chatFields{"jsonrpc": "2.0", "id": id, "result": chatFields{"outcome": outcome}})
}

func (a *agyAgent) reply(cmd chatCommand) error {
	r := a.run
	if r == nil {
		return errAgent
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	q, ok := r.asks[cmd.ID]
	if !ok || r.cancelled {
		return errAgent
	}
	choice := q.reject
	if cmd.Action == "allow" {
		choice = q.allow
	} else if cmd.Action == "reject" {
		r.rejected[q.tool] = true
	} else {
		return errAgent
	}
	delete(r.asks, cmd.ID)
	return r.decision(q.id, choice)
}

func (r *agyRun) denied(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rejected[id]
}

type agyPosition struct{ message, part int }

func (r *agyRun) message(role string) *chatMessage {
	if len(r.messages) == 0 || r.messages[len(r.messages)-1].Info.Role != role {
		m := chatMessage{Parts: []chatPart{}}
		m.Info.Role = role
		r.messages = append(r.messages, m)
	}
	return &r.messages[len(r.messages)-1]
}

func (r *agyRun) nextID() string {
	r.serial++
	return "agy_" + strconv.Itoa(r.serial)
}

func (r *agyRun) text(role, text string) {
	if text == "" {
		return
	}
	m := r.message(role)
	if n := len(m.Parts); n > 0 && m.Parts[n-1].Type == "text" {
		p := &m.Parts[n-1]
		p.Text += text
		if r.live {
			r.emit(agentEvent{Kind: "delta", ID: p.ID, Text: text})
		}
		return
	}
	p := chatPart{ID: r.nextID(), Type: "text", Text: text}
	m.Parts = append(m.Parts, p)
	if r.live {
		r.emit(agentEvent{Kind: "part", Part: p})
	}
}

func (r *agyRun) update(raw json.RawMessage) error {
	var p struct {
		SessionID string
		Update    struct {
			SessionUpdate, CurrentModeID string
			acpTool
			ConfigOptions []struct{ ID, CurrentValue string }
		}
	}
	if json.Unmarshal(raw, &p) != nil {
		return errAgent
	}
	if p.SessionID != r.id || r.id == "" {
		return nil
	}
	u := p.Update
	switch u.SessionUpdate {
	case "current_mode_update":
		if u.CurrentModeID != "default" {
			return errAgent
		}
	case "config_option_update":
		for _, opt := range u.ConfigOptions {
			if opt.ID == "mode" && opt.CurrentValue != "default" {
				return errAgent
			}
		}
	case "user_message_chunk", "agent_message_chunk":
		var c struct{ Type, Text string }
		if json.Unmarshal(u.Content, &c) != nil || c.Type != "text" {
			break
		}
		if u.SessionUpdate == "agent_message_chunk" {
			r.text("assistant", c.Text)
		} else if !r.live {
			r.text("user", c.Text)
		}
	case "tool_call", "tool_call_update":
		r.tool(u.acpTool)
	}
	return nil
}

func (r *agyRun) tool(t acpTool) {
	id := t.ToolCallID
	if id == "" {
		return
	}
	pos, ok := r.tools[id]
	if !ok {
		m := r.message("assistant")
		pos = agyPosition{len(r.messages) - 1, len(m.Parts)}
		r.tools[id] = pos
		m.Parts = append(m.Parts, agentPart(r.nextID(), t.Kind, "running", "", "", ""))
	}
	p := &r.messages[pos.message].Parts[pos.part]
	state := p.State
	if t.Kind != "" {
		p.Tool = t.Kind
	}
	if t.Title != "" {
		state.Title = clip(t.Title)
	}
	var args struct{ CommandLine, Path string }
	if json.Unmarshal(t.RawInput, &args) == nil {
		if t.Kind == "execute" && args.CommandLine != "" {
			state.Input.Command = clip(args.CommandLine)
		}
		if args.Path != "" {
			state.Input.File = clip(args.Path)
		}
	}
	switch t.Status {
	case "pending":
		state.Status = "pending"
	case "in_progress":
		state.Status = "running"
	case "completed":
		state.Status = "completed"
	case "failed":
		state.Status = "error"
	}
	if r.denied(id) {
		state.Status = "rejected"
	}
	var blocks []struct {
		Type, Path, NewText string
		Content             struct{ Type, Text string }
	}
	if json.Unmarshal(t.Content, &blocks) == nil && len(blocks) > 0 {
		var out []string
		for _, b := range blocks {
			if b.Type == "content" && b.Content.Type == "text" {
				out = append(out, b.Content.Text)
			}
			if b.Type == "diff" {
				out = append(out, b.Path, b.NewText)
			}
		}
		state.Output = clip(strings.Join(out, "\n"))
	}
	// Beim erneuten Laden kennzeichnet agy 1.6.7 eine abgelehnte Freigabe
	// als failed mit diesem Präfix. Den internen Hinweis an das Modell ausblenden.
	if state.Status == "rejected" || (state.Status == "error" && strings.HasPrefix(state.Output, "permission check failed for ") && strings.Contains(state.Output, ": user denied permission")) {
		state.Status, state.Output = "rejected", ""
	}
	if r.live {
		// Nachfolgende Updates und der Abschluss ändern den Verlauf, während
		// der Chat noch ein früheres Ereignis für den Browser kodieren kann.
		event, snapshot := *p, *state
		event.State = &snapshot
		r.emit(agentEvent{Kind: "part", Part: event})
	}
}
