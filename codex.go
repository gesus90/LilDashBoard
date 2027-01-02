package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Codex über "codex app-server", JSON-Zeilen auf Standardein- und -ausgabe. Das
// Protokoll beschreibt "codex app-server generate-ts". Anmeldung und Verläufe
// liegen im normalen CODEX_HOME. Seine Einstellungen (Freigaben, Sandbox,
// MCP-Server) überschreibt jede Session nur für sich, config.toml bleibt gleich.
type codexAgent struct {
	ctx      context.Context
	cwd      string
	process  *agentProcess
	events   *agentQueue
	config   chatFields
	provider chatProvider
	efforts  map[string]string // Standard je Modell

	mu     sync.Mutex
	ready  bool
	serial int
	calls  map[int]chan codexMessage
	loaded map[string]bool
	turns  map[string]*codexTurn // laufende Aufträge je Thread
	asks   map[string]codexAsk
}

type codexTurn struct {
	id      string // leer, bis Codex sie nennt
	changes map[string][]codexChange
	idle    chan struct{}
}

type codexMessage struct {
	ID             json.RawMessage
	Method         string
	Params, Result json.RawMessage
	Error          *codexError
}

type codexError struct {
	Code    int
	Message string
}

// Der Text kann Pfade oder Antworten des Anbieters enthalten, daher nicht ausgeben.
func (e *codexError) Error() string { return fmt.Sprintf("codex error %d", e.Code) }

type codexAsk struct {
	thread    string
	id        json.RawMessage
	questions []string // IDs der Rückfragen, sonst eine Freigabe
}

type codexChange struct {
	Path string
	Kind struct{ Type string }
	Diff string
}

type codexItem struct {
	Type, ID, Text, Command, Status, Tool, Server string
	AggregatedOutput                              *string
	Result, SavedPath                             string
	Changes                                       []codexChange
	Content                                       json.RawMessage
}

// codexSource kennzeichnet eigene Threads auch bei Codex selbst.
const codexSource, codexProfile = "lildashboard", "lilchat"

// Eigene Erweiterungen des Nutzers und Unteragenten bleiben draußen, sie könnten
// ohne Rückfrage handeln. Unbekannte Namen lassen den Start fehlschlagen.
var codexOff = []string{"hooks", "apps", "plugins", "multi_agent"}

func startCodex(ctx context.Context, o chatOptions, events *agentQueue) (*codexAgent, string) {
	if o.codex == "off" {
		return nil, "providerOff"
	}
	if codexRules(o.codexHome()) {
		return nil, "rules"
	}
	c, why := spawnCodex(ctx, o, events)
	if why != "" {
		return nil, why
	}
	if why := c.init(o); why != "" {
		c.process.stop()
		return nil, why
	}
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
	return c, ""
}

// spawnCodex startet nur den Prozess. Ohne Anmeldung und ohne Aufträge genügt er, um Threads
// aufzulisten, zu lesen und zu löschen.
func spawnCodex(ctx context.Context, o chatOptions, events *agentQueue) (*codexAgent, string) {
	args := []string{"app-server"}
	for _, name := range codexOff {
		args = append(args, "--disable", name)
	}
	cmd, err := agentCommand(context.Background(), o, o.codex, []string{"CODEX_HOME=" + o.codexHome()}, args...)
	if err != nil {
		return nil, "nocli"
	}
	c := &codexAgent{ctx: ctx, cwd: o.cwd, events: events, efforts: map[string]string{},
		calls: map[int]chan codexMessage{}, loaded: map[string]bool{}, turns: map[string]*codexTurn{}, asks: map[string]codexAsk{}}
	c.provider = chatProvider{ID: "codex", Models: []chatModel{}}
	if c.process, err = startAgent(cmd, c.receive, c.closed); err != nil {
		return nil, "nostart"
	}
	client := chatFields{"clientInfo": chatFields{"name": "lildashboard", "title": "LilChat", "version": version}}
	if c.call("initialize", client, nil) != nil || c.process.send(chatFields{"method": "initialized"}) != nil {
		c.process.stop()
		return nil, "nostart"
	}
	return c, ""
}

// closed meldet nur das Ende eines nutzbaren Codex. Ohne Anmeldung endet der
// Prozess schon beim Start, und die anderen Agenten laufen weiter.
func (c *codexAgent) closed() {
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if ready {
		c.events.put(agentEvent{Kind: "gone"})
	}
}

// codexRules meldet eigene Freigaberegeln. Codex wendet sie ohne Rückfrage und
// außerhalb der Sandbox an, und app-server kann sie nicht abschalten.
func codexRules(home string) bool {
	files, _ := filepath.Glob(filepath.Join(home, "rules", "*.rules"))
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return true
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				return true
			}
		}
	}
	return false
}

func (c *codexAgent) init(o chatOptions) string {
	var account struct {
		Account            *struct{}
		RequiresOpenaiAuth bool
	}
	if c.call("account/read", chatFields{}, &account) != nil {
		return "nostart"
	}
	if account.Account == nil && account.RequiresOpenaiAuth {
		return "nologin"
	}
	var user struct {
		Config struct {
			Servers map[string]json.RawMessage `json:"mcp_servers"`
		}
	}
	if c.call("config/read", chatFields{}, &user) != nil {
		return "nostart"
	}
	c.config = codexConfig(o, user.Config.Servers)
	for cursor := ""; ; {
		var page struct {
			Data []struct {
				ID, DisplayName           string
				Hidden                    bool
				DefaultReasoningEffort    string
				InputModalities           []string
				SupportedReasoningEfforts []struct{ ReasoningEffort string }
			}
			NextCursor string
		}
		params := chatFields{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if c.call("model/list", params, &page) != nil {
			return "unavailable"
		}
		for _, m := range page.Data {
			if m.Hidden {
				continue
			}
			model := chatModel{ID: m.ID, Name: m.DisplayName, Free: isFreeModel("codex", m.ID, nil), Variants: []string{}}
			model.input = inputTypes{Image: slices.Contains(m.InputModalities, "image"), Audio: slices.Contains(m.InputModalities, "audio")}
			for _, e := range m.SupportedReasoningEfforts {
				model.Variants = append(model.Variants, e.ReasoningEffort)
			}
			c.efforts[m.ID] = m.DefaultReasoningEffort
			c.provider.Models = append(c.provider.Models, model)
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			break
		}
		cursor = page.NextCursor
	}
	if len(c.provider.Models) == 0 {
		return "unavailable"
	}
	return ""
}

// codexConfig gilt nur für eigene Threads. Erlaubte Befehle dürfen im
// Arbeitsordner schreiben, aber weder ins Netz noch an Anmeldedaten.
func codexConfig(o chatOptions, servers map[string]json.RawMessage) chatFields {
	files := chatFields{}
	for _, path := range o.private() {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			files[path], files[real] = "deny", "deny"
		}
	}
	// Sonst trägt Codex den Ordner als vertrauenswürdig in config.toml ein und
	// lädt Einstellungen aus dem Projekt.
	trust := chatFields{}
	for dir := o.cwd; ; dir = filepath.Dir(dir) {
		trust[dir] = chatFields{"trust_level": "untrusted"}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	mcp := chatFields{}
	for name := range servers {
		mcp[name] = chatFields{"enabled": false}
	}
	return chatFields{
		"default_permissions":   codexProfile,
		"permissions":           chatFields{codexProfile: chatFields{"extends": ":workspace", "filesystem": files}},
		"projects":              trust,
		"mcp_servers":           mcp,
		"project_doc_max_bytes": 0,
		"web_search":            "disabled", // liefe ohne Rückfrage
	}
}

// open startet, öffnet oder verzweigt. Weicht Codex von den Freigaben ab, gibt
// es keinen Auftrag.
func (c *codexAgent) open(method string, params chatFields) (string, error) {
	params["cwd"], params["config"] = c.cwd, c.config
	params["approvalPolicy"], params["approvalsReviewer"] = "untrusted", "user"
	var r struct {
		Thread                  struct{ ID string }
		ApprovalPolicy          any
		ApprovalsReviewer       string
		Sandbox                 struct{ Type string }
		ActivePermissionProfile struct{ ID string }
	}
	if err := c.call(method, params, &r); err != nil {
		return "", err
	}
	if !agentSession.MatchString(r.Thread.ID) || r.ApprovalPolicy != "untrusted" || r.ApprovalsReviewer != "user" ||
		r.Sandbox.Type != "workspaceWrite" || r.ActivePermissionProfile.ID != codexProfile {
		return "", errAgent
	}
	c.mu.Lock()
	c.loaded[r.Thread.ID] = true
	c.mu.Unlock()
	return r.Thread.ID, nil
}

func (c *codexAgent) prompt(cmd chatCommand) (string, error) {
	id := cmd.ID
	c.mu.Lock()
	loaded := c.loaded[id]
	c.mu.Unlock()
	var err error
	if id == "" {
		id, err = c.open("thread/start", chatFields{"model": cmd.Model, "threadSource": codexSource})
	} else if !loaded {
		_, err = c.open("thread/resume", chatFields{"threadId": id, "model": cmd.Model, "excludeTurns": true})
	}
	if err != nil {
		return "", err
	}
	effort := cmd.Variant
	if effort == "" {
		effort = c.efforts[cmd.Model] // sonst gälte die Stufe der letzten Nachricht weiter
	}
	turn := &codexTurn{changes: map[string][]codexChange{}, idle: make(chan struct{})}
	c.mu.Lock()
	c.turns[id] = turn
	c.mu.Unlock()
	params := chatFields{"threadId": id, "model": cmd.Model, "approvalPolicy": "untrusted", "approvalsReviewer": "user",
		"input": cmd.blocks()}
	if effort != "" {
		params["effort"] = effort
	}
	var r struct{ Turn struct{ ID string } }
	err = c.call("turn/start", params, &r)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		delete(c.turns, id)
		return "", err
	}
	turn.id = r.Turn.ID
	return id, nil
}

func (c *codexAgent) history(id string) ([]chatMessage, error) {
	list := []chatMessage{}
	for cursor := ""; ; {
		var page struct {
			Data []struct {
				Items                  []codexItem
				Status                 string
				StartedAt, CompletedAt int64
			}
			NextCursor string
		}
		params := chatFields{"threadId": id, "itemsView": "full", "sortDirection": "asc"}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.call("thread/turns/list", params, &page); err != nil {
			return nil, err
		}
		for _, turn := range page.Data {
			var reply *chatMessage
			answer := func() *chatMessage {
				if reply == nil {
					list = append(list, newMessage("assistant"))
					reply = &list[len(list)-1]
					reply.Info.Time.Completed = turn.CompletedAt * 1000
				}
				return reply
			}
			for _, item := range turn.Items {
				if item.Type == "userMessage" {
					user := item.user()
					user.Info.Time.Created = turn.StartedAt * 1000
					list = append(list, user)
					reply = nil
				} else if p, ok := item.part(); ok {
					m := answer()
					m.Parts = append(m.Parts, p)
				}
			}
			switch turn.Status {
			case "interrupted":
				answer().fail("MessageAbortedError")
			case "failed":
				answer().fail("APIError")
			}
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return list, nil
		}
		cursor = page.NextCursor
	}
}

func (i codexItem) user() chatMessage {
	m := newMessage("user")
	var content []struct{ Type, Text string }
	json.Unmarshal(i.Content, &content)
	for _, c := range content {
		if c.Type == "text" {
			m.Parts = append(m.Parts, chatPart{ID: i.ID, Type: "text", Text: c.Text})
		}
	}
	return m
}

func (i codexItem) part() (chatPart, bool) {
	status := map[string]string{"completed": "completed", "failed": "error", "declined": "rejected"}[i.Status]
	if status == "" {
		status = "running"
	}
	switch i.Type {
	case "imageGeneration":
		if i.Result != "" {
			return mediaPart("image.png", "image/png", i.Result), true
		}
		if i.SavedPath != "" {
			return chatPart{Type: "file", media: []agentMedia{{URL: "file://" + i.SavedPath}}}, true
		}
	case "agentMessage":
		return chatPart{ID: i.ID, Type: "text", Text: i.Text}, true
	case "commandExecution":
		output := ""
		if i.AggregatedOutput != nil {
			output = *i.AggregatedOutput
		}
		return agentPart(i.ID, "bash", status, i.Command, "", output), true
	case "fileChange":
		var paths, diffs []string
		for _, ch := range i.Changes {
			paths = append(paths, ch.Path)
			diffs = append(diffs, ch.Diff)
		}
		return agentPart(i.ID, "edit", status, "", strings.Join(paths, ", "), strings.Join(diffs, "\n")), true
	case "mcpToolCall", "dynamicToolCall":
		return agentPart(i.ID, strings.TrimSpace(i.Server+" "+i.Tool), status, "", "", ""), true
	}
	return chatPart{}, false
}

func (c *codexAgent) fork(id string) (string, error) {
	return c.open("thread/fork", chatFields{"threadId": id, "threadSource": codexSource, "excludeTurns": true})
}

// remove löscht nur, was auch Codex als eigenen Thread führt. Fehlt der Verlauf
// dort schon, genügt das Entfernen aus der Liste.
func (c *codexAgent) remove(id string) error {
	var r struct{ Thread struct{ ThreadSource string } }
	err := c.call("thread/read", chatFields{"threadId": id}, &r)
	if e, ok := err.(*codexError); ok && e.Code == -32600 {
		return nil
	} else if err != nil {
		return err
	}
	if r.Thread.ThreadSource != codexSource {
		return errAgent
	}
	return c.delete(id)
}

// delete löscht jeden Thread samt seinen Unteragenten. Was nicht mehr da ist, gilt als gelöscht.
func (c *codexAgent) delete(id string) error {
	err := c.call("thread/delete", chatFields{"threadId": id}, nil)
	if e, ok := err.(*codexError); ok {
		switch {
		case strings.Contains(e.Message, "forked history"):
			return errForked
		case strings.Contains(e.Message, "active writer"):
			return errOpenSession
		case !strings.Contains(e.Message, "no rollout found"):
			return err
		}
	} else if err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.loaded, id)
	c.mu.Unlock()
	return nil
}

func (c *codexAgent) reply(id string, cmd chatCommand) error {
	c.mu.Lock()
	ask, ok := c.asks[cmd.ID]
	if ok = ok && ask.thread == id; ok {
		delete(c.asks, cmd.ID)
	}
	c.mu.Unlock()
	if !ok {
		return errAgent
	}
	var result chatFields
	if ask.questions == nil {
		decision := "decline"
		if cmd.Action == "allow" {
			decision = "accept" // gilt einmal, nie acceptForSession
		}
		result = chatFields{"decision": decision}
	} else {
		answers := chatFields{}
		for i, id := range ask.questions {
			if cmd.Action == "answer" && i < len(cmd.Answers) {
				answers[id] = chatFields{"answers": cmd.Answers[i]}
			}
		}
		result = chatFields{"answers": answers}
	}
	return c.process.send(chatFields{"id": ask.id, "result": result})
}

func (c *codexAgent) abort(id string) {
	c.mu.Lock()
	turn := ""
	if t := c.turns[id]; t != nil {
		turn = t.id
	}
	c.serial++
	serial := c.serial
	c.mu.Unlock()
	if turn != "" {
		c.process.send(chatFields{"id": serial, "method": "turn/interrupt", "params": chatFields{"threadId": id, "turnId": turn}})
	}
}

func (c *codexAgent) stop() {
	c.mu.Lock()
	turns := maps.Clone(c.turns)
	c.mu.Unlock()
	patience := time.After(2 * time.Second)
	for id := range turns {
		c.abort(id)
	}
	for _, turn := range turns {
		select {
		case <-turn.idle:
			continue
		case <-c.process.done:
		case <-patience:
		}
		break
	}
	c.process.stop()
}

// call wartet auf die Antwort. Meldungen laufender Aufträge sammelt inzwischen agentQueue.
func (c *codexAgent) call(method string, params, out any) error {
	answer := make(chan codexMessage, 1)
	c.mu.Lock()
	c.serial++
	id := c.serial
	c.calls[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
	}()
	if err := c.process.send(chatFields{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case m := <-answer:
		if m.Error != nil {
			return m.Error
		}
		if out != nil {
			return decode(m.Result, out)
		}
		return nil
	case <-c.process.done:
	case <-c.ctx.Done():
	case <-time.After(25 * time.Second):
	}
	return errAgent
}

func (c *codexAgent) receive(line []byte) {
	var m codexMessage
	if json.Unmarshal(line, &m) != nil {
		return
	}
	switch {
	case m.Method == "":
		var id int
		if json.Unmarshal(m.ID, &id) != nil {
			return
		}
		c.mu.Lock()
		answer := c.calls[id]
		delete(c.calls, id)
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		}
	case m.ID != nil:
		if r, ok := c.ask(m); ok {
			c.events.put(agentEvent{Session: r.SessionID, Kind: "ask", Ask: r})
		}
	default:
		c.notice(m)
	}
}

// ask prüft eine Rückfrage. Alles Unbekannte oder Unvollständige wird abgelehnt.
func (c *codexAgent) ask(m codexMessage) (r chatRequest, ok bool) {
	var p struct {
		ThreadID, ItemID, Kind string
		Command, Reason, Cwd   string
		GrantRoot              string
		NetworkApprovalContext json.RawMessage
		AdditionalPermissions  json.RawMessage
		Questions              []struct {
			ID, Question      string
			IsOther, IsSecret bool
			Options           []chatOption
		}
	}
	valid := json.Unmarshal(m.Params, &p) == nil
	ask := codexAsk{thread: p.ThreadID, id: append(json.RawMessage(nil), m.ID...)}
	r.SessionID = p.ThreadID
	var changes []codexChange
	c.mu.Lock()
	turn := c.turns[p.ThreadID]
	if valid = valid && turn != nil; valid {
		changes = turn.changes[p.ItemID]
	}
	c.mu.Unlock()
	var refuse any = chatFields{"decision": "decline"}
	switch m.Method {
	case "item/commandExecution/requestApproval":
		valid = valid && p.Command != "" && (p.Kind == "" || p.Kind == "command")
		r.Permission, r.Patterns = "bash", []string{p.Command}
		if p.Cwd != c.cwd {
			r.Patterns = append(r.Patterns, "cwd: "+p.Cwd)
		}
		if p.Reason != "" {
			r.Patterns = append(r.Patterns, p.Reason)
		}
		for _, extra := range []json.RawMessage{p.NetworkApprovalContext, p.AdditionalPermissions} {
			if len(extra) > 0 && string(extra) != "null" {
				r.Patterns = append(r.Patterns, string(extra))
			}
		}
	case "item/fileChange/requestApproval":
		// grantRoot gälte über diese eine Änderung hinaus.
		valid = valid && len(changes) > 0 && p.GrantRoot == ""
		r.Permission = "edit"
		for _, ch := range changes {
			r.Patterns = append(r.Patterns, ch.Kind.Type+" "+ch.Path, clip(ch.Diff))
		}
	case "item/tool/requestUserInput":
		refuse = chatFields{"answers": chatFields{}}
		valid = valid && len(p.Questions) > 0
		ask.questions = []string{}
		for _, q := range p.Questions {
			valid = valid && !q.IsSecret // Geheimnisse gehören nicht in den Chat
			custom := q.IsOther || len(q.Options) == 0
			ask.questions = append(ask.questions, q.ID)
			r.Questions = append(r.Questions, chatQuestion{Question: q.Question, Custom: &custom, Options: append([]chatOption{}, q.Options...)})
		}
	default:
		c.process.send(chatFields{"id": ask.id, "error": chatFields{"code": -32601, "message": "not supported"}})
		return r, false
	}
	if !valid {
		c.process.send(chatFields{"id": ask.id, "result": refuse})
		return r, false
	}
	r.ID = "codex_" + rand.Text() // siehe chatRequest
	c.mu.Lock()
	c.asks[r.ID] = ask
	c.mu.Unlock()
	return r, true
}

func (c *codexAgent) notice(m codexMessage) {
	var p struct {
		ThreadID, TurnID, ItemID, Delta string
		WillRetry                       bool
		RequestID                       json.RawMessage
		Item                            codexItem
		Turn                            struct{ ID, Status string }
	}
	if decode(m.Params, &p) != nil {
		return
	}
	c.mu.Lock()
	turn := c.turns[p.ThreadID]
	if turn == nil {
		c.mu.Unlock()
		return
	}
	var send []agentEvent
	switch m.Method {
	case "turn/started":
		turn.id = p.Turn.ID
	case "item/started", "item/completed":
		if p.Item.Type == "fileChange" {
			turn.changes[p.Item.ID] = p.Item.Changes
		}
		if part, ok := p.Item.part(); ok && part.visible() {
			send = append(send, agentEvent{Kind: "part", Part: part})
		}
	case "item/agentMessage/delta":
		send = append(send, agentEvent{Kind: "delta", ID: p.ItemID, Text: p.Delta})
	case "serverRequest/resolved":
		// Auch wenn Codex eine offene Rückfrage selbst zurückzieht.
		for id, ask := range c.asks {
			if ask.thread == p.ThreadID && bytes.Equal(ask.id, p.RequestID) {
				delete(c.asks, id)
				send = append(send, agentEvent{Kind: "cancel", ID: id})
			}
		}
	case "error":
		if p.WillRetry {
			send = append(send, agentEvent{Kind: "retry"})
		}
	case "turn/completed":
		if p.Turn.Status == "failed" {
			send = append(send, agentEvent{Kind: "error"})
		}
		send = append(send, agentEvent{Kind: "idle"})
		close(turn.idle)
		delete(c.turns, p.ThreadID)
		maps.DeleteFunc(c.asks, func(_ string, ask codexAsk) bool { return ask.thread == p.ThreadID })
	}
	c.mu.Unlock()
	for _, e := range send {
		e.Session = p.ThreadID
		c.events.put(e)
	}
}
