package main

import (
	"bytes"
	"cmp"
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
	IDs                                        []string
	Yolo                                       bool
	Answers                                    [][]string
}

type chatSession struct {
	options     chatOptions
	api         *openCode // nil, wenn OpenCode fehlt
	offline     string    // Grund dafür
	agents      map[string]chatAgent
	store       *chatStore
	logins      []string // Token der CLIs
	write       func([]byte) error
	providers   []chatProvider
	sessions    map[string]*chatSummary
	listed      []chatSummary // zuletzt von OpenCode gemeldet
	current     string
	busy, yolo  bool
	retrying    bool
	userMessage string
	pending     map[string]string
	commands    map[string]string // zu offenen Rückfragen der Shell von OpenCode
	// Noch nicht versendete mögliche Schlüsselanfänge je Textteil.
	tails map[string]string
}

type chatProvider struct {
	ID     string      `json:"id"`
	Reason string      `json:"reason,omitempty"`
	Models []chatModel `json:"models"`
}

type chatModel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Variants []string `json:"variants"`
	Free     bool     `json:"-"`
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
	if err := decode(raw, (*plain)(s)); err != nil {
		return err
	}
	if s.Status == "error" && strings.HasPrefix(s.Error, "The user rejected permission to use this") {
		s.Status, s.Error = "rejected", ""
	}
	return nil
}

func (p chatPart) visible() bool {
	return (p.Type == "text" && !p.Synthetic) || (p.Type == "tool" && p.State != nil)
}

type chatMessage struct {
	Info struct {
		ID    string     `json:"id"`
		Role  string     `json:"role"`
		Error *chatError `json:"error,omitempty"`
		Time  struct {
			Completed int64 `json:"completed"`
		} `json:"time,omitzero"`
		Model struct {
			ID       string `json:"modelID"`
			Provider string `json:"providerID"`
			Variant  string `json:"variant"`
		} `json:"model,omitzero"` // nur in Nachrichten des Benutzers
	} `json:"info"`
	Parts []chatPart `json:"parts"`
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

func (c *chatSession) send(kind string, data any) error {
	msg, err := json.Marshal(chatFields{"type": kind, "data": data})
	if err != nil {
		return err
	}
	// Auch in Werkzeugausgaben oder im Verlauf können Zugangsdaten auftauchen.
	for _, secret := range c.secrets() {
		quoted, _ := json.Marshal(secret)
		msg = bytes.ReplaceAll(msg, quoted[1:len(quoted)-1], []byte("[…]"))
	}
	return c.write(msg)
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

// init meldet die Modelle. Die Gründe für fehlende Agenten stehen schon in providers.
func (c *chatSession) init() error {
	ready := c.providers
	c.providers = nil
	var result struct {
		Providers []struct {
			ID     string
			Models map[string]struct {
				Name, Status string
				Variants     map[string]json.RawMessage
				Cost         struct{ Input, Output *float64 }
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
					model := chatModel{ID: key, Name: m.Name, Variants: []string{},
						Free: m.Cost.Input != nil && m.Cost.Output != nil && *m.Cost.Input == 0 && *m.Cost.Output == 0}
					// OpenCode meldet auch fehlende Preise und Preise je Anfrage als 0.
					if id == "openrouter" && !strings.HasSuffix(key, ":free") && key != "openrouter/free" {
						model.Free = false
					}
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
				if a.Free != b.Free {
					if a.Free {
						return -1
					}
					return 1
				}
				return strings.Compare(a.ID, b.ID)
			})
		}
		c.providers = append(c.providers, p)
	}
	c.providers = append(c.providers, ready...)
	if err := c.send("ready", chatFields{"providers": c.providers, "folder": c.options.folder()}); err != nil {
		return err
	}
	return c.list()
}

func compareVariants(a, b string) int {
	order := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	rank := func(s string) int {
		if i := slices.Index(order, s); i >= 0 {
			return i
		}
		return len(order)
	}
	if d := rank(a) - rank(b); d != 0 {
		return d
	}
	return strings.Compare(a, b)
}

func (c *chatSession) validModel(cmd chatCommand) bool {
	for _, p := range c.providers {
		if p.ID != cmd.Provider {
			continue
		}
		for _, m := range p.Models {
			if m.ID != cmd.Model {
				continue
			}
			if p.ID == "agy" && len(m.Variants) > 0 {
				return slices.Contains(m.Variants, cmd.Variant)
			}
			if cmd.Variant == "" || slices.Contains(m.Variants, cmd.Variant) {
				return true
			}
		}
	}
	return false
}

var chatID = regexp.MustCompile(`^(ses|per|que)_[a-zA-Z0-9_-]{1,128}$`)

func (c *chatSession) list() error {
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
	return c.publish()
}

// publish genügt, wenn sich nur Sessions von Codex, Claude oder agy geändert haben.
// Ihre Aufträge hängen so nicht von OpenCode ab.
func (c *chatSession) publish() error {
	list := append([]chatSummary{}, c.listed...)
	c.sessions = make(map[string]*chatSummary, len(list))
	for i := range list {
		c.sessions[list[i].ID] = &list[i]
	}
	if c.store != nil {
		for i := range c.store.list {
			c.sessions[c.store.list[i].ID] = &c.store.list[i]
		}
		list = append(list, c.store.list...)
	}
	return c.send("sessions", list)
}

func (c *chatSession) history() error {
	agent, s := c.agent(c.current)
	if s == nil {
		list, err := c.messages()
		if err != nil {
			return err
		}
		return c.show(list)
	}
	if agent == nil {
		return errAgent
	}
	list, err := agent.history(c.current)
	if err != nil {
		return err
	}
	return c.show(list)
}

func (c *chatSession) show(list []chatMessage) error {
	s, model := c.sessions[c.current], chatSelection{}
	for i, m := range list {
		list[i].Parts = slices.DeleteFunc(m.Parts, func(p chatPart) bool { return !p.visible() })
		if m.Info.Model.Provider != "" {
			model = chatSelection(m.Info.Model)
		}
	}
	// Eine Verzweigung kennt ihr Modell in OpenCode erst nach der nächsten Nachricht.
	if s != nil && s.Model.Provider == "" && model.Provider != "" {
		s.Model = model
		if err := c.send("sessionModel", chatFields{"id": s.ID, "model": model}); err != nil {
			return err
		}
	}
	// OpenCode fasst lange Verläufe mit eigenen Nachrichten ohne sichtbaren Text zusammen.
	list = slices.DeleteFunc(list, func(m chatMessage) bool { return m.Info.Role == "user" && len(m.Parts) == 0 })
	return c.send("history", chatFields{"id": c.current, "messages": list})
}

func (c *chatSession) messages() (list []chatMessage, err error) {
	err = c.api.call("GET", "/session/"+c.current+"/message", nil, &list)
	return list, err
}

// settle wartet bis zu einer Sekunde auf die abgeschlossene Nachricht. Nach einem Fehler
// meldet OpenCode das Ende, bevor es ihn und den Stand offener Werkzeuge gespeichert hat.
func (c *chatSession) settle() error {
	list, err := c.messages()
	for tries := 0; err == nil && tries < 10 && len(list) > 0; tries++ {
		if last := list[len(list)-1].Info; last.Role != "assistant" || last.Time.Completed > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
		list, err = c.messages()
	}
	if err != nil {
		return err
	}
	return c.show(list)
}

func (c *chatSession) command(cmd chatCommand) error {
	if c.busy {
		switch cmd.Action {
		case "abort":
			c.yolo = false
			if agent, _ := c.agent(c.current); agent != nil {
				agent.abort()
				return nil
			}
			return c.api.call("POST", "/session/"+c.current+"/abort", nil, nil)
		case "allow", "reject", "answer":
			return c.reply(cmd)
		}
		return errOpenCode
	}
	if cmd.Action == "send" {
		return c.prompt(cmd)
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
		c.current = cmd.ID
		return c.history()
	}
	if cmd.Action == "fork" {
		if agent, s := c.agent(cmd.ID); s != nil {
			return c.forkAgent(agent, *s)
		}
		var fork chatSummary
		if err := c.api.call("POST", "/session/"+cmd.ID+"/fork", chatFields{}, &fork); err != nil {
			return err
		}
		if err := c.list(); err != nil {
			return err
		}
		return c.command(chatCommand{Action: "open", ID: fork.ID})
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
		if err != nil {
			if len(ids) > 1 {
				c.list()
			}
			return err
		}
	}
	if !foreign {
		return c.publish()
	}
	return c.list()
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

func (c *chatSession) forkAgent(agent chatAgent, s chatSummary) error {
	if agent == nil {
		return errAgent
	}
	var err error
	if s.ID, err = agent.fork(s.ID); err != nil {
		return err
	}
	s.Title = strings.TrimSuffix(s.Title, " (2)") + " (2)"
	s.Time.Updated, s.Time.Archived, s.Metadata.Pinned = time.Now().UnixMilli(), 0, false
	c.store.list = append(c.store.list, s)
	if err = errors.Join(c.store.save(), c.publish()); err != nil {
		return err
	}
	return c.command(chatCommand{Action: "open", ID: s.ID})
}

func (c *chatSession) title(text string) string {
	for _, secret := range c.secrets() {
		text = strings.ReplaceAll(text, secret, "[…]")
	}
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(64, len(title))])
}

func (c *chatSession) promptAgent(cmd chatCommand) error {
	agent, s := c.agent(cmd.ID)
	if cmd.ID == "" {
		agent = c.agents[cmd.Provider]
	} else if s == nil || s.Time.Archived > 0 || s.Model.Provider != cmd.Provider {
		return errAgent
	}
	if agent == nil {
		return errAgent
	}
	id, err := agent.prompt(cmd)
	if err != nil {
		return err
	}
	// Ab hier läuft der Auftrag. Das Trennen bricht ihn auch nach einem Fehler ab.
	c.begin(id, cmd.Yolo)
	if s == nil {
		c.store.list = append(c.store.list, chatSummary{ID: id, Title: c.title(cmd.Text)})
		s = &c.store.list[len(c.store.list)-1]
	}
	s.Time.Updated = time.Now().UnixMilli()
	s.Model = chatSelection{ID: cmd.Model, Provider: cmd.Provider, Variant: cmd.Variant}
	if err := errors.Join(c.store.save(), c.publish()); err != nil {
		agent.abort()
		return err
	}
	return c.send("started", id)
}

func (c *chatSession) begin(id string, yolo bool) {
	c.current = id
	c.busy, c.yolo = true, yolo
	c.userMessage = ""
	c.tails = map[string]string{}
	c.pending = map[string]string{}
	c.commands = map[string]string{}
}

func (c *chatSession) prompt(cmd chatCommand) error {
	if strings.TrimSpace(cmd.Text) == "" || !c.validModel(cmd) {
		return errOpenCode
	}
	c.readLogins()
	if isAgent(cmd.Provider) {
		return c.promptAgent(cmd)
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
		if err := c.list(); err != nil {
			return err
		}
		cmd.ID = s.ID
	}
	if s := c.sessions[cmd.ID]; s == nil || s.Time.Archived > 0 || c.store.find(cmd.ID) != nil {
		return errOpenCode
	}
	c.current = cmd.ID
	model := chatFields{"modelID": cmd.Model, "providerID": cmd.Provider}
	body := chatFields{"agent": "build", "model": model, "parts": []chatFields{{"type": "text", "text": cmd.Text}}}
	if cmd.Variant != "" {
		body["variant"] = cmd.Variant
	}
	if err := c.api.call("POST", "/session/"+cmd.ID+"/prompt_async", body, nil); err != nil {
		return err
	}
	c.begin(cmd.ID, cmd.Yolo)
	return c.send("started", cmd.ID)
}

func (c *chatSession) reply(cmd chatCommand) error {
	kind := c.pending[cmd.ID]
	if kind == "" {
		return errOpenCode
	}
	path := "/" + kind + "/" + cmd.ID
	var body any
	switch {
	case kind == "permission" && (cmd.Action == "allow" || cmd.Action == "reject"):
		reply := "once"
		if cmd.Action == "reject" {
			reply = "reject"
		} else if command := c.commands[cmd.ID]; command != "" {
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
	if agent, _ := c.agent(c.current); agent != nil {
		if err := agent.reply(cmd); err != nil {
			return err
		}
	} else if err := c.api.call("POST", path, body, nil); err != nil {
		return err
	}
	delete(c.pending, cmd.ID)
	return c.send("resolved", cmd.ID)
}

// ask zeigt eine Rückfrage aus dem Ereignis von OpenCode. Die Liste offener Rückfragen
// scheitert in 1.19.5, sobald ein Werkzeug eine Angabe weglässt, und enthält auch die
// Rückfragen abgebrochener Aufträge.
func (c *chatSession) ask(kind string, e chatEvent) error {
	r, details := e.Properties.chatRequest, e.Properties.Metadata
	if !chatID.MatchString(r.ID) || c.pending[r.ID] != "" {
		return nil
	}
	c.pending[r.ID] = kind
	// Die Muster lassen bei Befehlen cd weg und nennen bei Änderungen nur die Datei.
	switch {
	case details.Command != "" && r.Permission == "bash":
		r.Patterns, c.commands[r.ID] = []string{details.Command}, details.Command
	case details.Command != "":
		r.Patterns = append(r.Patterns, details.Command)
	case details.Diff != "":
		// Der Kopf wiederholt nur den Pfad.
		r.Patterns = append(r.Patterns, clip(details.Diff[max(0, strings.Index(details.Diff, "@@")):]))
	}
	// YOLO gilt ausschließlich für diesen Auftrag, nie "always" speichern.
	if c.yolo && kind == "permission" && c.reply(chatCommand{Action: "allow", ID: r.ID}) == nil {
		return nil
	}
	return c.send("ask", r)
}

// Ein Schlüssel kann über mehrere SSE-Nachrichten verteilt sein. Erst senden,
// wenn der Rest kein Präfix eines Geheimnisses mehr sein kann.
func (c *chatSession) stream(id, text string) string {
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
	c.tails[id] = text[len(text)-n:]
	return text[:len(text)-n]
}

func (c *chatSession) event(e chatEvent) error {
	p := e.Properties
	if !c.busy {
		return nil
	}
	if e.Type == "message.updated" && p.Info.SessionID == c.current && p.Info.Role == "user" {
		c.userMessage = p.Info.ID
	}
	if e.Type == "message.part.updated" {
		part := p.Part
		if part.SessionID == c.current && part.MessageID != c.userMessage && part.visible() {
			if part.Type == "text" {
				part.Text = c.stream(part.ID, part.Text)
			}
			return c.send("part", part)
		}
		return nil
	}
	if p.SessionID != c.current {
		return nil
	}
	switch e.Type {
	case "session.updated":
		// In der Liste erst nach Bestätigung durch OpenCode umschalten.
		s := c.sessions[c.current]
		if s != nil && p.Info.ID == c.current && s.Model != p.Info.Model {
			s.Model = p.Info.Model
			return c.send("sessionModel", chatFields{"id": s.ID, "model": s.Model})
		}
		return nil
	case "message.part.delta":
		if tail, ok := c.tails[p.PartID]; ok && p.Field == "text" {
			return c.send("delta", chatFields{"id": p.PartID, "text": c.stream(p.PartID, tail+p.Delta)})
		}
		return nil
	case "permission.asked":
		return c.ask("permission", e)
	case "question.asked":
		return c.ask("question", e)
	case "permission.replied", "question.replied", "question.rejected":
		// Eine Ablehnung beendet auch die übrigen Rückfragen der Session.
		if c.pending[p.RequestID] == "" {
			return nil
		}
		delete(c.pending, p.RequestID)
		return c.send("resolved", p.RequestID)
	case "session.status":
		switch p.Status.Type {
		case "retry":
			c.retrying = true
			// OpenCode wiederholt nur, was es für eine vorübergehende Störung hält.
			reason := cmp.Or(providerReason("", 0, p.Status.Message), "down")
			return c.send("retry", chatFields{"reason": reason, "next": p.Status.Next})
		case "busy":
			if !c.retrying {
				return nil
			}
			c.retrying = false
			return c.send("retry", nil)
		case "idle":
		default:
			return nil
		}
	case "session.error":
		if p.Error.Name != "MessageAbortedError" {
			return c.send("error", cmp.Or(p.Error.Reason, "model"))
		}
		return nil
	case "session.idle":
	default:
		return nil
	}

	c.reset()
	if err := c.list(); err != nil {
		return err
	}
	return c.settle()
}

// agentEvent verarbeitet die Meldungen der CLI-Adapter.
func (c *chatSession) agentEvent(e agentEvent) error {
	if e.Kind == "gone" {
		return errAgent
	}
	if !c.busy || e.Session != c.current {
		return nil
	}
	switch e.Kind {
	case "part":
		if e.Part.Type == "text" {
			e.Part.Text = c.stream(e.Part.ID, e.Part.Text)
		}
		return c.send("part", e.Part)
	case "delta":
		if tail, ok := c.tails[e.ID]; ok {
			return c.send("delta", chatFields{"id": e.ID, "text": c.stream(e.ID, tail+e.Text)})
		}
	case "ask":
		kind := "permission"
		if len(e.Ask.Questions) > 0 {
			kind = "question"
		}
		c.pending[e.Ask.ID] = kind
		if c.yolo && kind == "permission" {
			// Schlägt fehl, wenn die CLI die Rückfrage gerade zurückgezogen hat.
			c.reply(chatCommand{Action: "allow", ID: e.Ask.ID})
			return nil
		}
		return c.send("ask", e.Ask)
	case "cancel":
		delete(c.pending, e.ID)
		return c.send("resolved", e.ID)
	case "retry":
		return c.send("retry", chatFields{})
	case "error":
		return c.send("error", "model")
	case "idle":
		if s := c.store.find(c.current); s != nil {
			s.Time.Updated = time.Now().UnixMilli()
			if err := c.store.save(); err != nil {
				return err
			}
		}
		c.readLogins()
		c.reset()
		if err := c.publish(); err != nil {
			return err
		}
		return c.history()
	}
	return nil
}

func (c *chatSession) reset() {
	c.busy, c.yolo, c.retrying = false, false, false
	c.pending, c.commands = nil, nil
	c.tails = nil
}
