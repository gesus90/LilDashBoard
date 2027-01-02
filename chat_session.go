package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Nur diese Befehle erreichen den Adapter. Der Client kann weder URL, Agent,
// Arbeitsverzeichnis noch die OpenCode-Konfiguration vorgeben.
type chatCommand struct {
	Action, ID, Text, Provider, Model, Variant string
	Session                                    string // zu welchem Chat eine Antwort auf eine Rückfrage gehört
	IDs, Files                                 []string
	inputs                                     []chatInputFile
	tools                                      *bool
	committed                                  bool
	Yolo                                       bool
	Answers                                    [][]string
}

// chatSession ist der gemeinsame Chat aller verbundenen Browser. Jeder hat seine eigene Ansicht
// und öffnet darin eine Session. In verschiedenen Sessions können Aufträge gleichzeitig laufen.
// Nur eine Goroutine arbeitet mit diesen Werten (chatHub.run), deshalb gilt von mehreren Antworten
// auf eine Rückfrage immer genau die erste.
type chatSession struct {
	options   chatOptions
	files     *chatFiles
	api       *openCode // nil, wenn OpenCode fehlt
	offline   string    // Grund dafür
	agents    map[string]chatAgent
	store     *chatStore
	logins    []string // Token der CLIs
	providers []chatProvider
	sessions  map[string]*chatSummary
	listed    []chatSummary // zuletzt von OpenCode gemeldet
	views     []*chatView
	jobs      map[string]*chatJob      // laufende Aufträge je Session
	shown     map[string][]chatMessage // Verläufe der gerade geöffneten Sessions
	changes   map[string]int           // zählt Beginn und Ende der Aufträge je Session
	// later erledigt work nebenher und finish danach wieder in der Goroutine des Chats.
	later func(work, finish func())

	// Ansicht "Alle auf dem System", siehe chat_system.go.
	ctx      context.Context
	audit    func(deleted map[string]string)
	system   map[string]*systemSession // zuletzt aufgelistet, nach Kennung
	removing map[string]bool           // werden gerade gelöscht
	cleaned  func()                    // Abschluss eines laufenden Löschens
}

func (c *chatSession) busy() bool { return len(c.jobs) > 0 || c.cleaned != nil }

// chatView ist ein verbundener Browser.
type chatView struct {
	device  string
	write   func([]byte)
	allowed func() bool // das Gerät ist noch angemeldet
	current string      // angezeigte Session, leer bei einem neuen Chat
	opening string      // soll als Nächstes erscheinen
	loading bool        // ein Verlauf wird gelesen, höchstens einer je Browser
	ticket  int
	listing bool // die Sessions des Systems werden gelesen
}

// chatJob ist ein laufender Auftrag mit allem, was ein später dazukommendes Gerät braucht.
type chatJob struct {
	startedAt   int64  // Beginn der Nachricht in ms
	repliedAt   int64  // erster Teil der Antwort in ms
	id          string // Session
	yolo        bool
	before      []chatMessage // Verlauf vor der Nachricht
	text        string        // die Nachricht
	model       chatSelection // auch beim Einstieg in eine laufende Antwort
	files       []chatFile
	parts       []*livePart   // bisherige Antwort, so wie sie im Browser steht
	asks        []chatRequest // offene Rückfragen
	retry       chatFields
	userMessage string
	pending     map[string]string
	commands    map[string]string // zu offenen Rückfragen der Shell von OpenCode
	// Noch nicht versendete mögliche Schlüsselanfänge je Textteil.
	tails map[string]string
}

type livePart struct {
	part chatPart
	text []byte
}

const maxChatJobs = 4

var (
	errBusy    = errors.New("session is busy")
	errJobs    = errors.New("too many running requests")
	errStale   = errors.New("request is no longer open")
	errRefresh = errors.New("restart requested")
)

type chatProvider struct {
	ID     string      `json:"id"`
	Reason string      `json:"reason,omitempty"`
	Models []chatModel `json:"models"`
}

type chatModel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Maker    string   `json:"maker,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Free     bool     `json:"free,omitempty"`
	Variants []string `json:"variants"`
	input    inputTypes
	tools    *bool
}

type chatSummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Time  struct {
		Updated  int64 `json:"updated"`
		Archived int64 `json:"archived"`
	} `json:"time"`
	Metadata struct {
		Pinned bool `json:"pinned"`
	} `json:"metadata"`
	Model chatSelection `json:"model"`
}

type chatSelection struct {
	ID       string `json:"id"`
	Provider string `json:"providerID"`
	Variant  string `json:"variant,omitempty"`
}

type chatPart struct {
	media     []agentMedia
	ID        string         `json:"id"`
	SessionID string         `json:"sessionID"`
	MessageID string         `json:"messageID"`
	Type      string         `json:"type"`
	Text      string         `json:"text,omitempty"`
	Synthetic bool           `json:"synthetic,omitempty"`
	Tool      string         `json:"tool,omitempty"`
	State     *chatToolState `json:"state,omitempty"`
}

type chatToolState struct {
	media  []agentMedia
	Status string `json:"status"`
	Title  string `json:"title"`
	Input  struct {
		Command string `json:"command"`
		File    string `json:"filePath"`
		Pattern string `json:"pattern"`
	} `json:"input"`
	Output string `json:"output"`
	Error  string `json:"error"`
}

// Ein einzelnes unerwartetes Feld, etwa eine Liste als Befehl, darf nicht den ganzen
// Verlauf sperren. Eine Ablehnung meldet OpenCode als Fehler des Werkzeugs.
func (s *chatToolState) UnmarshalJSON(raw []byte) error {
	type plain chatToolState
	v := struct {
		*plain
		Attachments []agentMedia
	}{plain: (*plain)(s)}
	if err := decode(raw, &v); err != nil {
		return err
	}
	s.media = v.Attachments
	if s.Status == "error" && strings.HasPrefix(s.Error, "The user rejected permission to use this") {
		s.Status, s.Error = "rejected", ""
	}
	return nil
}

func (p chatPart) visible() bool {
	return (p.Type == "text" && !p.Synthetic) || (p.Type == "tool" && p.State != nil)
}

// Im Verlauf von OpenCode heißt die Kennung modelID, in der Session id.
type chatMessageModel struct {
	ID       string `json:"modelID"`
	Provider string `json:"providerID"`
	Variant  string `json:"variant"`
}

type chatMessage struct {
	Files     []chatFile `json:"files,omitempty"`
	FileError bool       `json:"fileError,omitempty"`
	Info      struct {
		ID    string     `json:"id"`
		Role  string     `json:"role"`
		Error *chatError `json:"error,omitempty"`
		Time  struct {
			Created   int64 `json:"created,omitempty"`
			Completed int64 `json:"completed,omitempty"`
		} `json:"time,omitzero"`
		Model chatMessageModel `json:"model,omitzero"` // nur in Nachrichten des Benutzers
	} `json:"info"`
	Parts []chatPart `json:"parts"`
}

// Auch ohne Inhalt ist Parts eine leere Liste. Mit null käme die Seite nicht zurecht.
func newMessage(role string) chatMessage {
	m := chatMessage{Parts: []chatPart{}}
	m.Info.Role = role
	return m
}

type chatError struct {
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty"`
}

// Der Text des Anbieters kann Angaben zum Konto oder zur Anfrage enthalten und bleibt
// auf dem Server. Der Browser bekommt nur den Namen eines Hinweises.
func (e *chatError) UnmarshalJSON(raw []byte) error {
	var in struct {
		Name string
		Data struct {
			Message, ResponseBody string
			StatusCode            int
		}
	}
	if err := decode(raw, &in); err != nil {
		return err
	}
	e.Name, e.Reason = in.Name, providerReason(in.Name, in.Data.StatusCode, in.Data.Message+" "+in.Data.ResponseBody)
	return nil
}

var providerCode = regexp.MustCompile(`"code":\s*([0-9]{3})\b`)

// providerReason deutet Fehler von OpenRouter, OpenCode Zen und Z.AI. Der Status allein
// genügt nicht, Zen meldet etwa ein entferntes Modell mit 400 oder 401.
func providerReason(name string, status int, text string) string {
	// Bricht der Anbieter mitten in der Antwort ab, steht der Status nur im Text.
	if code := providerCode.FindStringSubmatch(text); code != nil && status == 0 {
		status, _ = strconv.Atoi(code[1])
	}
	text = strings.ToLower(text)
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(text, w) })
	}
	switch {
	case name == "MessageAbortedError":
		return ""
	case name == "ContextOverflowError" || name == "MessageOutputLengthError":
		return "tooLong"
	case name == "ContentFilterError" || has("moderation", "content filter", "content_filter"):
		return "filtered"
	case has("file part media type", "unsupported media", "unsupported image", "unsupported audio format"):
		return "fileError"
	case has("support tool use"):
		return "noTools"
	case status == 402 || has("creditserror", "insufficient credit", "insufficient balance", "insufficient_quota"):
		return "credit"
	case status == 429 || has("rate limit", "rate-limit", "usagelimit", "usage limit", "usage exceeded", "monthlylimit", "userlimit", "too many requests"):
		return "limit"
	case has("data policy", "guardrail"):
		return "privacy"
	case status == 404 || has("modelerror", "model is unavailable", "model not found", "not a valid model", "no endpoints found"):
		return "gone"
	case status == 401 || status == 403 || name == "ProviderAuthError":
		return "access"
	case status >= 500 || has("overloaded", "provider returned error", "disconnected", "connection", "socket", "fetch failed", "timed out", "server error"):
		return "down"
	case status >= 400:
		return "refused"
	}
	return ""
}

// chatRequest ist eine Rückfrage. Ihre Kennung gibt es nur einmal. Codex zählt in jedem Prozess von
// vorn, und nach einem Neustart der Agenten könnte die alte Rückfrage auf einem anderen Gerät sonst
// einen neuen Befehl erlauben, den dort niemand gesehen hat.
type chatRequest struct {
	ID         string         `json:"id"`
	SessionID  string         `json:"sessionID"`
	Permission string         `json:"permission,omitempty"`
	Patterns   []string       `json:"patterns,omitempty"`
	Questions  []chatQuestion `json:"questions,omitempty"`
}

type chatQuestion struct {
	Question string       `json:"question"`
	Multiple bool         `json:"multiple"`
	Custom   *bool        `json:"custom"`
	Options  []chatOption `json:"options"`
}

type chatOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type chatFields map[string]any

// send verschickt eine Nachricht an diese Browser. session nennt den Chat, zu dem sie gehört,
// ein Browser mit einer anderen Ansicht verwirft sie dann.
func (c *chatSession) send(to []*chatView, kind, session string, data any) {
	if len(to) == 0 {
		return
	}
	fields := chatFields{"type": kind, "data": data}
	if session != "" {
		fields["session"] = session
	}
	msg, err := json.Marshal(fields)
	if err != nil {
		return // nur eigene Typen, das kann nicht scheitern
	}
	// Auch in Werkzeugausgaben oder im Verlauf können Zugangsdaten auftauchen.
	for _, secret := range c.secrets() {
		quoted, _ := json.Marshal(secret)
		msg = bytes.ReplaceAll(msg, quoted[1:len(quoted)-1], []byte("[…]"))
	}
	for _, v := range to {
		v.write(msg)
	}
}

// watching sind die Browser, die diese Session gerade zeigen.
func (c *chatSession) watching(id string) (list []*chatView) {
	for _, v := range c.views {
		if id != "" && v.current == id {
			list = append(list, v)
		}
	}
	return list
}

func (c *chatSession) fail(v *chatView, err error) {
	why := "request"
	for code, known := range map[string]error{"fileError": errChatFile, "fileLimit": errFileLimit, "agySlash": errAgySlash, "forked": errForked, "open": errOpenSession, "busy": errBusy, "jobs": errJobs, "stale": errStale} {
		if errors.Is(err, known) {
			why = code
		}
	}
	c.send([]*chatView{v}, "error", "", why)
}

// join begrüßt einen Browser. Seine Session öffnet er selbst.
func (c *chatSession) join(v *chatView) {
	c.views = append(c.views, v)
	data := chatFields{"providers": c.providers, "folder": c.options.folder()}
	if c.files != nil {
		data["limits"] = c.files.limits
	}
	c.send([]*chatView{v}, "ready", "", data)
	c.send([]*chatView{v}, "sessions", "", c.list())
}

func (c *chatSession) leave(v *chatView) {
	c.views = without(c.views, v)
	v.ticket++
	v.opening = ""
	c.forget()
}

// forget behält nur Verläufe, die jemand zeigt.
func (c *chatSession) forget() {
	for id := range c.shown {
		if c.jobs[id] == nil && len(c.watching(id)) == 0 {
			delete(c.shown, id)
		}
	}
}

func (c *chatSession) secrets() []string {
	if c.api == nil {
		return c.logins
	}
	return append(c.api.secrets[:len(c.api.secrets):len(c.api.secrets)], c.logins...)
}

// readLogins folgt den Token, die eine CLI zwischendurch erneuert.
func (c *chatSession) readLogins() {
	for _, path := range c.options.logins() {
		for _, secret := range loginSecrets(path) {
			if !slices.Contains(c.logins, secret) {
				c.logins = append(c.logins, secret)
			}
		}
	}
}

// agent ist der Adapter einer eigenen Session von Codex, Claude oder agy. Ohne
// Eintrag in der Liste gehört sie OpenCode.
func (c *chatSession) agent(id string) (agent chatAgent, s *chatSummary) {
	if s = c.store.find(id); s != nil {
		agent = c.agents[s.Model.Provider]
	}
	return agent, s
}

func isAgent(provider string) bool {
	return provider == "codex" || provider == "claude" || provider == "agy"
}

// init liest Modelle und Sessions. Die Gründe für fehlende Agenten stehen schon in providers.
func (c *chatSession) init() error {
	ready := c.providers
	c.providers = nil
	var result struct {
		Providers []struct {
			ID     string
			Models map[string]struct {
				Name, Status string
				API          struct{ NPM string }
				Capabilities struct {
					Attachment bool
					Input      inputTypes
					Toolcall   *bool
				}
				Variants map[string]json.RawMessage
				Cost     modelCost
			}
		}
	}
	if c.api != nil {
		if err := c.api.call("GET", "/config/providers", nil, &result); err != nil {
			return err
		}
	}
	for _, id := range []string{"opencode", "zai-coding-plan", "openrouter"} {
		p := chatProvider{ID: id, Reason: c.offline, Models: []chatModel{}}
		if c.api != nil {
			p.Reason = c.api.missing[id]
		}
		if p.Reason == "" {
			for _, provider := range result.Providers {
				if provider.ID != id {
					continue
				}
				for key, m := range provider.Models {
					if m.Status == "deprecated" {
						continue
					}
					cost := m.Cost
					model := chatModel{ID: key, Name: m.Name, Variants: []string{},
						Free: isFreeModel(id, key, &cost)}
					if m.Capabilities.Attachment {
						model.input = openCodeInput(m.API.NPM, m.Capabilities.Input)
					}
					model.tools = m.Capabilities.Toolcall
					for v := range m.Variants {
						model.Variants = append(model.Variants, v)
					}
					// Ordnung nur für bekannte Stufen. Die Auswahl selbst kommt
					// wie die Modell-IDs vollständig aus /config/providers.
					slices.SortFunc(model.Variants, compareVariants)
					p.Models = append(p.Models, model)
				}
			}
			if len(p.Models) == 0 {
				p.Reason = "unavailable"
			}
			slices.SortFunc(p.Models, func(a, b chatModel) int {
				if a.Free != b.Free { // kostenlose zuerst
					return map[bool]int{true: -1, false: 1}[a.Free]
				}
				return strings.Compare(a.ID, b.ID)
			})
		}
		c.providers = append(c.providers, p)
	}
	c.providers = append(c.providers, ready...)
	for i := range c.providers {
		formatProviderModels(c.providers[i].ID, c.providers[i].Models)
	}
	return c.reload()
}

var compareVariants = inOrder("none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra")

func (c *chatSession) modelFor(cmd chatCommand) (chatModel, bool) {
	for _, p := range c.providers {
		if p.ID != cmd.Provider {
			continue
		}
		for _, m := range p.Models {
			if m.ID != cmd.Model {
				continue
			}
			if p.ID == "agy" && len(m.Variants) > 0 {
				return m, slices.Contains(m.Variants, cmd.Variant)
			}
			if cmd.Variant == "" || slices.Contains(m.Variants, cmd.Variant) {
				return m, true
			}
		}
	}
	return chatModel{}, false
}

var chatID = regexp.MustCompile(`^(ses|per|que)_[a-zA-Z0-9_-]{1,128}$`)

// reload liest die Liste von OpenCode neu.
func (c *chatSession) reload() error {
	list := []chatSummary{}
	if c.api != nil {
		if err := c.api.call("GET", "/session?roots=true&limit=1000", nil, &list); err != nil {
			return err
		}
	}
	for _, s := range list {
		if !chatID.MatchString(s.ID) || !strings.HasPrefix(s.ID, "ses_") {
			return errOpenCode
		}
	}
	c.listed = list
	c.publish()
	return nil
}

// publish genügt, wenn sich nur Sessions von Codex, Claude oder agy geändert haben.
// Ihre Aufträge hängen so nicht von OpenCode ab.
func (c *chatSession) publish() {
	c.sessions = make(map[string]*chatSummary, len(c.listed))
	for i := range c.listed {
		c.sessions[c.listed[i].ID] = &c.listed[i]
	}
	for i := range c.store.all() {
		c.sessions[c.store.list[i].ID] = &c.store.list[i]
	}
	for _, v := range c.views { // auf einem anderen Gerät gelöscht
		if c.sessions[v.current] == nil {
			v.current = ""
		}
	}
	c.forget()
	c.send(c.views, "sessions", "", c.list())
}

type chatListed struct {
	chatSummary
	State     string         `json:"state,omitempty"`
	ModelInfo *chatModelInfo `json:"modelInfo,omitempty"`
}

func (c *chatSession) list() []chatListed {
	list := []chatListed{}
	for _, s := range slices.Concat(c.listed, c.store.all()) {
		list = append(list, chatListed{s, c.state(s.ID), c.modelInfoFor(s.Model)})
	}
	return list
}

// state zeigt allen Geräten, wo gerade gearbeitet oder auf eine Antwort gewartet wird.
func (c *chatSession) state(id string) string {
	if job := c.jobs[id]; job == nil {
		return ""
	} else if len(job.asks) > 0 {
		return "waiting"
	}
	return "running"
}

func (c *chatSession) announce(id string) {
	c.send(c.views, "state", "", chatFields{"id": id, "state": c.state(id)})
}

// loader liefert den Aufruf, der den Verlauf einer Session liest. Er darf nebenher laufen.
func (c *chatSession) loader(id string) (func() ([]chatMessage, error), error) {
	agent, s := c.agent(id)
	if s == nil {
		if c.api == nil {
			return nil, errOpenCode
		}
		return func() ([]chatMessage, error) { return c.messages(id) }, nil
	}
	if agent == nil {
		return nil, errAgent
	}
	return func() ([]chatMessage, error) { return agent.history(id) }, nil
}

// open zeigt einem Browser eine Session. Läuft dort ein Auftrag, kennt ihn der Chat schon
// vollständig, sonst wird der Verlauf nebenher geladen. Bis dahin bleibt die alte Ansicht.
func (c *chatSession) open(v *chatView, id string) error {
	v.ticket++
	v.opening = ""
	if job := c.jobs[id]; job != nil {
		v.current = id
		c.forget()
		c.send([]*chatView{v}, "history", "", job.snapshot())
		return nil
	}
	load, err := c.loader(id)
	if err != nil {
		return err
	}
	if v.opening = id; v.loading {
		return nil // danach ist diese Session an der Reihe
	}
	v.loading = true
	ticket, seen := v.ticket, c.changes[id]
	var list []chatMessage
	c.background(func() { list, err = load() }, func() {
		v.loading = false
		if v.ticket != ticket { // inzwischen etwas anderes geöffnet oder getrennt
			if next := v.opening; next != "" && c.sessions[next] != nil {
				if err := c.open(v, next); err != nil {
					c.fail(v, err)
				}
			}
			return
		}
		if v.opening = ""; c.sessions[id] == nil {
			err = errOpenCode
		}
		if err == nil && c.changes[id] != seen {
			err = c.open(v, id) // währenddessen kam eine Antwort dazu
		} else if err == nil {
			v.current = id
			c.forget()
			c.show(id, list, []*chatView{v})
		}
		if err != nil {
			c.fail(v, err)
		}
	})
	return nil
}

func (c *chatSession) background(work, finish func()) {
	if c.later != nil {
		c.later(work, finish)
		return
	}
	work()
	finish()
}

func (c *chatSession) show(id string, list []chatMessage, to []*chatView) {
	s, model := c.sessions[id], chatSelection{}
	c.attachments(id, list)
	for i, m := range list {
		list[i].Parts = slices.DeleteFunc(m.Parts, func(p chatPart) bool { return !p.visible() })
		if m.Info.Model.Provider != "" {
			model = chatSelection(m.Info.Model)
		}
	}
	// Eine Verzweigung kennt ihr Modell in OpenCode erst nach der nächsten Nachricht.
	if s != nil && s.Model.Provider == "" && model.Provider != "" {
		s.Model = model
		payload := chatFields{"id": s.ID, "model": model}
		if info := c.modelInfoFor(model); info != nil {
			payload["modelInfo"] = info
		}
		c.send(c.views, "sessionModel", "", payload)
	}
	// OpenCode fasst lange Verläufe mit eigenen Nachrichten ohne sichtbaren Text zusammen.
	list = slices.DeleteFunc(list, func(m chatMessage) bool { return m.Info.Role == "user" && len(m.Parts) == 0 && len(m.Files) == 0 })
	if len(to) == 0 {
		return
	}
	if c.shown == nil {
		c.shown = map[string][]chatMessage{}
	}
	c.shown[id] = list
	c.send(to, "history", "", chatFields{"id": id, "messages": list})
}

// settle wartet bis zu einer Sekunde auf die abgeschlossene Nachricht. Nach einem Fehler
// meldet OpenCode das Ende, bevor es ihn und den Stand offener Werkzeuge gespeichert hat.
func (c *chatSession) settle(id string) ([]chatMessage, error) {
	list, err := c.messages(id)
	for tries := 0; err == nil && tries < 10 && len(list) > 0; tries++ {
		if last := list[len(list)-1].Info; last.Role != "assistant" || last.Time.Completed > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
		list, err = c.messages(id)
	}
	return list, err
}

func (c *chatSession) command(v *chatView, cmd chatCommand) error {
	if v.allowed != nil && !v.allowed() {
		return nil // gerade abgemeldet, die Verbindung endet gleich
	}
	switch cmd.Action {
	case "abort":
		job := c.jobs[v.current]
		if job == nil {
			return nil
		}
		job.yolo = false
		if agent, _ := c.agent(job.id); agent != nil {
			agent.abort(job.id)
			return nil
		}
		return c.api.call("POST", "/session/"+job.id+"/abort", nil, nil)
	case "allow", "reject", "answer":
		// Nur für den Chat, den dieser Browser gerade zeigt.
		job := c.jobs[v.current]
		if job == nil || cmd.Session != job.id {
			return errStale
		}
		return c.reply(job, cmd)
	case "send":
		return c.prompt(v, cmd)
	case "close":
		v.ticket++
		v.current, v.opening = "", ""
		c.forget()
		return nil
	case "refresh":
		if c.busy() {
			return errJobs
		}
		return errRefresh
	case "system":
		c.listSystem(v)
		return nil
	case "systemOpen":
		c.openSystem(v, cmd.ID)
		return nil
	case "systemDelete":
		return c.deleteSystem(v, cmd.IDs)
	}
	ids := cmd.IDs
	if len(ids) == 0 {
		ids = []string{cmd.ID}
	} else if cmd.Action != "delete" && cmd.Action != "archive" && cmd.Action != "restore" {
		return errOpenCode
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if _, ok := c.sessions[id]; !ok || seen[id] {
			return errOpenCode
		}
		seen[id] = true
	}
	if cmd.Action == "open" {
		return c.open(v, cmd.ID)
	}
	if slices.ContainsFunc(ids, func(id string) bool { return c.jobs[id] != nil || c.removing[id] }) {
		return errBusy
	}
	if cmd.Action == "fork" {
		if agent, s := c.agent(cmd.ID); s != nil {
			return c.forkAgent(v, agent, *s)
		}
		var fork chatSummary
		if err := c.api.call("POST", "/session/"+cmd.ID+"/fork", chatFields{}, &fork); err != nil {
			return err
		}
		if err := c.reload(); err != nil {
			return err
		}
		if err := c.files.fork(cmd.ID, fork.ID); err != nil {
			return err
		}
		return c.command(v, chatCommand{Action: "open", ID: fork.ID})
	}
	method := "PATCH"
	var patch any
	switch cmd.Action {
	case "rename":
		title := strings.TrimSpace(cmd.Text)
		if title == "" || len([]rune(title)) > 160 {
			return errOpenCode
		}
		cmd.Text = title
		patch = chatFields{"title": title}
	case "pin", "unpin":
		patch = chatFields{"metadata": chatFields{"pinned": cmd.Action == "pin"}}
	case "archive", "restore":
		var at int64
		if cmd.Action == "archive" {
			at = time.Now().UnixMilli()
		}
		patch = chatFields{"time": chatFields{"archived": at}}
	case "delete":
		method = "DELETE"
	default:
		return errOpenCode
	}
	if cmd.Action == "delete" {
		// Verzweigungen stehen in der Liste hinter ihrem Ursprung und gehen zuerst.
		place := func(id string) int {
			return slices.IndexFunc(c.store.all(), func(s chatSummary) bool { return s.ID == id })
		}
		slices.SortStableFunc(ids, func(a, b string) int { return place(b) - place(a) })
	}
	foreign := false // auch Sessions von OpenCode
	for _, id := range ids {
		var err error
		if agent, s := c.agent(id); s != nil {
			err = c.manageAgent(agent, s, cmd)
		} else {
			foreign = true
			err = c.api.call(method, "/session/"+id, patch, nil)
		}
		if err == nil && cmd.Action == "delete" {
			err = c.files.remove(id)
		}
		if err != nil {
			if len(ids) > 1 {
				c.reload()
			}
			return err
		}
	}
	if !foreign {
		c.publish()
		return nil
	}
	return c.reload()
}

// manageAgent ändert die eigene Liste. Nur Löschen erreicht auch die CLI.
func (c *chatSession) manageAgent(agent chatAgent, s *chatSummary, cmd chatCommand) error {
	switch cmd.Action {
	case "rename":
		s.Title = cmd.Text
	case "pin", "unpin":
		s.Metadata.Pinned = cmd.Action == "pin"
	case "archive":
		s.Time.Archived = time.Now().UnixMilli()
	case "restore":
		s.Time.Archived = 0
	case "delete":
		if agent == nil {
			return errAgent // ohne CLI bliebe der Verlauf liegen
		}
		if err := agent.remove(s.ID); err != nil {
			return err
		}
		c.store.remove(s.ID)
	default:
		return errAgent
	}
	return c.store.save()
}

func (c *chatSession) forkAgent(v *chatView, agent chatAgent, s chatSummary) error {
	if agent == nil {
		return errAgent
	}
	var err error
	from := s.ID
	if s.ID, err = agent.fork(s.ID); err != nil {
		return err
	}
	if err := c.files.fork(from, s.ID); err != nil {
		return err
	}
	s.Title = strings.TrimSuffix(s.Title, " (2)") + " (2)"
	s.Time.Updated, s.Time.Archived, s.Metadata.Pinned = time.Now().UnixMilli(), 0, false
	c.store.list = append(c.store.list, s)
	err = c.store.save()
	c.publish()
	if err != nil {
		return err
	}
	return c.command(v, chatCommand{Action: "open", ID: s.ID})
}

func (c *chatSession) title(text string) string {
	for _, secret := range c.secrets() {
		text = strings.ReplaceAll(text, secret, "[…]")
	}
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(64, len(title))])
}

func (c *chatSession) promptAgent(v *chatView, cmd *chatCommand, before []chatMessage) error {
	agent, s := c.agent(cmd.ID)
	if cmd.ID == "" {
		agent = c.agents[cmd.Provider]
	} else if s == nil || s.Time.Archived > 0 || s.Model.Provider != cmd.Provider {
		return errAgent
	}
	if agent == nil {
		return errAgent
	}
	id, err := agent.prompt(*cmd)
	if err != nil {
		return err
	}
	// Ab hier läuft der Auftrag. Das Trennen bricht ihn auch nach einem Fehler ab.
	job := c.begin(id, cmd.Text, cmd.Yolo, before)
	if s == nil {
		c.store.list = append(c.store.list, chatSummary{ID: id, Title: c.title(cmd.Text)})
		s = &c.store.list[len(c.store.list)-1]
	}
	s.Time.Updated = time.Now().UnixMilli()
	s.Model = chatSelection{ID: cmd.Model, Provider: cmd.Provider, Variant: cmd.Variant}
	job.model = s.Model
	job.files = cmd.fileList()
	err = errors.Join(c.store.save(), c.files.commit(cmd, id))
	c.publish()
	if err != nil {
		agent.abort(id)
		return err
	}
	c.started(v, job)
	return nil
}

func (c *chatSession) begin(id, text string, yolo bool, before []chatMessage) *chatJob {
	job := &chatJob{startedAt: time.Now().UnixMilli(), id: id, text: text, yolo: yolo, before: before, tails: map[string]string{}, pending: map[string]string{}, commands: map[string]string{}}
	if c.jobs == nil {
		c.jobs, c.changes = map[string]*chatJob{}, map[string]int{}
	}
	c.jobs[id] = job
	c.changes[id]++
	return job
}

// started meldet den Beginn. Wer die Session auch gerade zeigt, sieht die Nachricht des anderen
// Geräts und behält seinen eigenen Entwurf.
func (c *chatSession) started(v *chatView, job *chatJob) {
	data := chatFields{"id": job.id, "created": job.startedAt, "text": job.text, "model": job.model, "yolo": job.yolo, "files": job.files}
	c.send(without(c.watching(job.id), v), "started", "", data)
	v.ticket++
	v.current, v.opening = job.id, ""
	data["own"] = true
	c.send([]*chatView{v}, "started", "", data)
	for _, o := range c.views { // sie warten noch auf den Verlauf, der sich gerade ändert
		if o.opening == job.id {
			c.open(o, job.id)
		}
	}
	c.forget()
}

func (c *chatSession) prompt(v *chatView, cmd chatCommand) error {
	modelInfo, ok := c.modelFor(cmd)
	if (strings.TrimSpace(cmd.Text) == "" && len(cmd.Files) == 0) || !ok {
		return errOpenCode
	}
	if cmd.ID != "" && c.sessions[cmd.ID] == nil {
		return errOpenCode
	}
	if c.jobs[cmd.ID] != nil || c.removing[cmd.ID] {
		return errBusy
	}
	if len(c.jobs) >= maxChatJobs {
		return errJobs
	}
	c.readLogins()
	before, known := c.shown[cmd.ID]
	if cmd.ID != "" && !known {
		load, err := c.loader(cmd.ID)
		if err == nil {
			before, err = load()
			if err == nil {
				c.attachments(cmd.ID, before)
			}
		}
		if err != nil {
			return err
		}
	}
	defer c.files.rollback(&cmd, v.device)
	if err := c.files.prepare(&cmd, v.device, modelInfo); err != nil {
		return err
	}
	if isAgent(cmd.Provider) {
		return c.promptAgent(v, &cmd, before)
	}
	if cmd.ID == "" {
		var s chatSummary
		create := chatFields{
			"title": c.title(cmd.Text),
			"model": chatSelection{ID: cmd.Model, Provider: cmd.Provider, Variant: cmd.Variant},
		}
		if err := c.api.call("POST", "/session", create, &s); err != nil {
			return err
		}
		if err := c.reload(); err != nil {
			return err
		}
		cmd.ID = s.ID
	}
	if s := c.sessions[cmd.ID]; s == nil || s.Time.Archived > 0 || c.store.find(cmd.ID) != nil {
		return errOpenCode
	}
	model := chatFields{"modelID": cmd.Model, "providerID": cmd.Provider}
	body := chatFields{"agent": "build", "model": model, "parts": cmd.blocks()}
	if cmd.Variant != "" {
		body["variant"] = cmd.Variant
	}
	if err := c.api.call("POST", "/session/"+cmd.ID+"/prompt_async", body, nil); err != nil {
		return err
	}
	job := c.begin(cmd.ID, cmd.Text, cmd.Yolo, before)
	job.model = chatSelection{ID: cmd.Model, Provider: cmd.Provider, Variant: cmd.Variant}
	job.files = cmd.fileList()
	if err := c.files.commit(&cmd, job.id); err != nil {
		job.yolo = false
		c.api.call("POST", "/session/"+job.id+"/abort", nil, nil)
		return err
	}
	c.announce(job.id)
	c.started(v, job)
	return nil
}

func (c *chatSession) reply(job *chatJob, cmd chatCommand) error {
	kind := job.pending[cmd.ID]
	if kind == "" {
		return errStale // schon auf einem anderen Gerät beantwortet oder zurückgezogen
	}
	path := "/" + kind + "/" + cmd.ID
	var body any
	switch {
	case kind == "permission" && (cmd.Action == "allow" || cmd.Action == "reject"):
		reply := "once"
		if cmd.Action == "reject" {
			reply = "reject"
		} else if command := job.commands[cmd.ID]; command != "" {
			if err := c.options.approve(cmd.ID, command); err != nil {
				return err
			}
		}
		body = chatFields{"reply": reply}
		path += "/reply"
	case kind == "question" && cmd.Action == "answer":
		body = chatFields{"answers": cmd.Answers}
		path += "/reply"
	case kind == "question" && cmd.Action == "reject":
		path += "/reject"
	default:
		return errOpenCode
	}
	if agent, _ := c.agent(job.id); agent != nil {
		if err := agent.reply(job.id, cmd); err != nil {
			return err
		}
	} else if err := c.api.call("POST", path, body, nil); err != nil {
		return err
	}
	c.resolve(job, cmd.ID)
	return nil
}

func (c *chatSession) resolve(job *chatJob, id string) {
	delete(job.pending, id)
	open := len(job.asks)
	job.asks = slices.DeleteFunc(job.asks, func(r chatRequest) bool { return r.ID == id })
	c.send(c.watching(job.id), "resolved", job.id, id)
	if open > 0 && len(job.asks) == 0 {
		c.announce(job.id)
	}
}

func (c *chatSession) request(job *chatJob, r chatRequest) {
	job.asks = append(job.asks, r)
	c.send(c.watching(job.id), "ask", job.id, r)
	if len(job.asks) == 1 {
		c.announce(job.id)
	}
}

// ask zeigt eine Rückfrage aus dem Ereignis von OpenCode. Die Liste offener Rückfragen
// scheitert in 1.19.5, sobald ein Werkzeug eine Angabe weglässt, und enthält auch die
// Rückfragen abgebrochener Aufträge.
func (c *chatSession) ask(job *chatJob, kind string, e chatEvent) {
	r, details := e.Properties.chatRequest, e.Properties.Metadata
	if !chatID.MatchString(r.ID) || job.pending[r.ID] != "" {
		return
	}
	job.pending[r.ID] = kind
	// Die Muster lassen bei Befehlen cd weg und nennen bei Änderungen nur die Datei.
	switch {
	case details.Command != "" && r.Permission == "bash":
		r.Patterns, job.commands[r.ID] = []string{details.Command}, details.Command
	case details.Command != "":
		r.Patterns = append(r.Patterns, details.Command)
	case details.Diff != "":
		// Der Kopf wiederholt nur den Pfad.
		r.Patterns = append(r.Patterns, clip(details.Diff[max(0, strings.Index(details.Diff, "@@")):]))
	}
	// YOLO gilt ausschließlich für diesen Auftrag, nie "always" speichern.
	if job.yolo && kind == "permission" && c.reply(job, chatCommand{Action: "allow", ID: r.ID}) == nil {
		return
	}
	c.request(job, r)
}

// part ergänzt die Antwort und zeigt sie allen, die zusehen.
func (c *chatSession) part(job *chatJob, p chatPart) {
	if job.repliedAt == 0 {
		job.repliedAt = time.Now().UnixMilli()
	}
	if p.Type == "text" {
		p.Text = c.stream(job, p.ID, p.Text)
	}
	live := &livePart{part: p, text: []byte(p.Text)}
	if i := slices.IndexFunc(job.parts, func(l *livePart) bool { return l.part.ID == p.ID }); i >= 0 {
		job.parts[i] = live
	} else {
		job.parts = append(job.parts, live)
	}
	job.retry = nil
	c.send(c.watching(job.id), "part", job.id, p)
}

func (c *chatSession) delta(job *chatJob, id, text string) {
	tail, ok := job.tails[id]
	if !ok {
		return
	}
	text = c.stream(job, id, tail+text)
	if i := slices.IndexFunc(job.parts, func(l *livePart) bool { return l.part.ID == id }); i >= 0 {
		job.parts[i].text = append(job.parts[i].text, text...)
	}
	c.send(c.watching(job.id), "delta", job.id, chatFields{"id": id, "text": text})
}

func (c *chatSession) retry(job *chatJob, retry chatFields) {
	job.retry = retry
	c.send(c.watching(job.id), "retry", job.id, retry)
}

// messages ist der Verlauf samt der laufenden Antwort.
func (j *chatJob) messages() []chatMessage {
	list := slices.Clone(j.before)
	user, reply := newMessage("user"), newMessage("assistant")
	user.Info.Time.Created, reply.Info.Time.Created = j.startedAt, j.repliedAt
	user.Info.Model = chatMessageModel(j.model)
	user.Files = j.files
	user.Parts = []chatPart{{Type: "text", Text: j.text}}
	for _, l := range j.parts {
		p := l.part
		if p.Type == "text" {
			p.Text = string(l.text)
		}
		reply.Parts = append(reply.Parts, p)
	}
	if list = append(list, user); len(reply.Parts) > 0 {
		list = append(list, reply)
	}
	return list
}

func (j *chatJob) snapshot() chatFields {
	live := chatFields{"yolo": j.yolo, "asks": append([]chatRequest{}, j.asks...)}
	if j.retry != nil {
		live["retry"] = j.retry
	}
	return chatFields{"id": j.id, "messages": j.messages(), "live": live}
}

// Ein Schlüssel kann über mehrere SSE-Nachrichten verteilt sein. Erst senden,
// wenn der Rest kein Präfix eines Geheimnisses mehr sein kann.
func (c *chatSession) stream(job *chatJob, id, text string) string {
	secrets := c.secrets()
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, "[…]")
	}
	n := 0
	for _, secret := range secrets {
		for i := min(len(text), len(secret)-1); i > n; i-- {
			if strings.HasSuffix(text, secret[:i]) {
				n = i
				break
			}
		}
	}
	job.tails[id] = text[len(text)-n:]
	return text[:len(text)-n]
}

// event verarbeitet eine Meldung von OpenCode. Zu Sessions ohne laufenden Auftrag ist sie egal.
func (c *chatSession) event(e chatEvent) error {
	p := e.Properties
	id := p.SessionID
	switch e.Type {
	case "message.updated":
		id = p.Info.SessionID
	case "message.part.updated":
		id = p.Part.SessionID
	}
	job := c.jobs[id]
	if job == nil || c.store.find(id) != nil {
		return nil
	}
	switch e.Type {
	case "message.updated":
		if p.Info.Role == "user" {
			job.userMessage = p.Info.ID
		}
	case "message.part.updated":
		if p.Part.MessageID != job.userMessage && p.Part.visible() {
			c.part(job, p.Part)
		}
	case "session.updated":
		// In der Liste erst nach Bestätigung durch OpenCode umschalten.
		if s := c.sessions[id]; s != nil && p.Info.ID == id && s.Model != p.Info.Model {
			s.Model = p.Info.Model
			payload := chatFields{"id": s.ID, "model": s.Model}
			if info := c.modelInfoFor(s.Model); info != nil {
				payload["modelInfo"] = info
			}
			c.send(c.views, "sessionModel", "", payload)
		}
	case "message.part.delta":
		if p.Field == "text" {
			c.delta(job, p.PartID, p.Delta)
		}
	case "permission.asked":
		c.ask(job, "permission", e)
	case "question.asked":
		c.ask(job, "question", e)
	case "permission.replied", "question.replied", "question.rejected":
		// Eine Ablehnung beendet auch die übrigen Rückfragen der Session.
		if job.pending[p.RequestID] != "" {
			c.resolve(job, p.RequestID)
		}
	case "session.status":
		switch p.Status.Type {
		case "retry":
			// OpenCode wiederholt nur, was es für eine vorübergehende Störung hält.
			reason := cmp.Or(providerReason("", 0, p.Status.Message), "down")
			c.retry(job, chatFields{"reason": reason, "next": p.Status.Next})
		case "busy":
			if job.retry != nil {
				c.retry(job, nil)
			}
		case "idle":
			return c.idle(job)
		}
	case "session.error":
		if p.Error.Name != "MessageAbortedError" {
			c.send(c.watching(id), "error", id, cmp.Or(p.Error.Reason, "model"))
		}
	case "session.idle":
		return c.idle(job)
	}
	return nil
}

func (c *chatSession) idle(job *chatJob) error {
	c.end(job)
	if err := c.reload(); err != nil {
		return err
	}
	list, err := c.settle(job.id)
	c.final(job, list, err)
	return nil
}

func (c *chatSession) end(job *chatJob) {
	delete(c.jobs, job.id)
	c.changes[job.id]++
}

// final zeigt nach dem Auftrag den gespeicherten Verlauf, notfalls den mitgelesenen.
func (c *chatSession) final(job *chatJob, list []chatMessage, err error) {
	if err != nil {
		list = job.messages()
	}
	c.show(job.id, list, c.watching(job.id))
}

// agentEvent verarbeitet die Meldungen der CLI-Adapter.
func (c *chatSession) agentEvent(e agentEvent) error {
	if e.Kind == "gone" {
		return errAgent
	}
	job := c.jobs[e.Session]
	if job == nil {
		return nil
	}
	switch e.Kind {
	case "part":
		c.part(job, e.Part)
	case "delta":
		c.delta(job, e.ID, e.Text)
	case "ask":
		kind := "permission"
		if len(e.Ask.Questions) > 0 {
			kind = "question"
		}
		job.pending[e.Ask.ID] = kind
		if job.yolo && kind == "permission" {
			// Schlägt fehl, wenn die CLI die Rückfrage gerade zurückgezogen hat.
			c.reply(job, chatCommand{Action: "allow", ID: e.Ask.ID})
			return nil
		}
		c.request(job, e.Ask)
	case "cancel":
		c.resolve(job, e.ID)
	case "retry":
		c.retry(job, chatFields{})
	case "error":
		c.send(c.watching(job.id), "error", job.id, "model")
	case "idle":
		agent, s := c.agent(job.id)
		if s != nil {
			s.Time.Updated = time.Now().UnixMilli()
			if err := c.store.save(); err != nil {
				return err
			}
		}
		c.readLogins()
		c.end(job)
		c.publish()
		if agent != nil {
			list, err := agent.history(job.id)
			c.final(job, list, err)
		}
	}
	return nil
}
