package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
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
	api         *openCode
	write       func([]byte) error
	providers   []chatProvider
	sessions    map[string]*chatSummary
	current     string
	busy, yolo  bool
	userMessage string
	pending     map[string]string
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
	ID        string `json:"id"`
	SessionID string `json:"sessionID"`
	MessageID string `json:"messageID"`
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Synthetic bool   `json:"synthetic,omitempty"`
	Tool      string `json:"tool,omitempty"`
	State     *struct {
		Status string `json:"status"`
		Title  string `json:"title"`
		Input  struct {
			Command string `json:"command"`
			File    string `json:"filePath"`
			Pattern string `json:"pattern"`
		} `json:"input"`
		Output string `json:"output"`
		Error  string `json:"error"`
	} `json:"state,omitempty"`
}

func (p chatPart) visible() bool {
	return (p.Type == "text" && !p.Synthetic) || (p.Type == "tool" && p.State != nil)
}

type chatMessage struct {
	Info struct {
		ID    string `json:"id"`
		Role  string `json:"role"`
		Error *struct {
			Name string `json:"name"`
		} `json:"error,omitempty"`
	} `json:"info"`
	Parts []chatPart `json:"parts"`
}

type chatRequest struct {
	ID         string   `json:"id"`
	SessionID  string   `json:"sessionID"`
	Permission string   `json:"permission,omitempty"`
	Patterns   []string `json:"patterns,omitempty"`
	Questions  []struct {
		Question string `json:"question"`
		Multiple bool   `json:"multiple"`
		Custom   *bool  `json:"custom"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
	} `json:"questions,omitempty"`
}

type chatFields map[string]any

func (c *chatSession) send(kind string, data any) error {
	msg, err := json.Marshal(chatFields{"type": kind, "data": data})
	if err != nil {
		return err
	}
	// Auch in Werkzeugausgaben oder im Verlauf können Zugangsdaten auftauchen.
	for _, secret := range c.api.secrets {
		quoted, _ := json.Marshal(secret)
		msg = bytes.ReplaceAll(msg, quoted[1:len(quoted)-1], []byte("[…]"))
	}
	return c.write(msg)
}

func (c *chatSession) init() error {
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
	if err := c.api.call("GET", "/config/providers", nil, &result); err != nil {
		return err
	}
	for _, id := range []string{"opencode", "zai-coding-plan", "openrouter"} {
		p := chatProvider{ID: id, Reason: c.api.missing[id], Models: []chatModel{}}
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
	if err := c.send("ready", chatFields{"providers": c.providers, "folder": c.api.folder}); err != nil {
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
			if m.ID == cmd.Model && (cmd.Variant == "" || slices.Contains(m.Variants, cmd.Variant)) {
				return true
			}
		}
	}
	return false
}

var chatID = regexp.MustCompile(`^(ses|per|que)_[a-zA-Z0-9_-]{1,128}$`)

func (c *chatSession) list() error {
	var list []chatSummary
	if err := c.api.call("GET", "/session?roots=true&limit=1000", nil, &list); err != nil {
		return err
	}
	c.sessions = make(map[string]*chatSummary, len(list))
	for i := range list {
		s := &list[i]
		if !chatID.MatchString(s.ID) || !strings.HasPrefix(s.ID, "ses_") {
			return errOpenCode
		}
		c.sessions[s.ID] = s
	}
	return c.send("sessions", list)
}

func (c *chatSession) history() error {
	var list []chatMessage
	if err := c.api.call("GET", "/session/"+c.current+"/message", nil, &list); err != nil {
		return err
	}
	for i, m := range list {
		list[i].Parts = slices.DeleteFunc(m.Parts, func(p chatPart) bool { return !p.visible() })
	}
	return c.send("history", chatFields{"id": c.current, "messages": list})
}

func (c *chatSession) command(cmd chatCommand) error {
	if c.busy {
		switch cmd.Action {
		case "abort":
			c.yolo = false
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
	for _, id := range ids {
		if err := c.api.call(method, "/session/"+id, patch, nil); err != nil {
			if len(ids) > 1 {
				c.list()
			}
			return err
		}
	}
	return c.list()
}

func (c *chatSession) prompt(cmd chatCommand) error {
	if strings.TrimSpace(cmd.Text) == "" || !c.validModel(cmd) {
		return errOpenCode
	}
	if cmd.ID == "" {
		text := cmd.Text
		for _, secret := range c.api.secrets {
			text = strings.ReplaceAll(text, secret, "[…]")
		}
		title := []rune(strings.Join(strings.Fields(text), " "))
		var s chatSummary
		create := chatFields{
			"title": string(title[:min(64, len(title))]),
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
	if s := c.sessions[cmd.ID]; s == nil || s.Time.Archived > 0 {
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
	c.busy, c.yolo = true, cmd.Yolo
	c.userMessage = ""
	c.tails = map[string]string{}
	c.pending = map[string]string{}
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
	if err := c.api.call("POST", path, body, nil); err != nil {
		return err
	}
	delete(c.pending, cmd.ID)
	return c.send("resolved", cmd.ID)
}

func (c *chatSession) requests(kind string) error {
	var list []chatRequest
	if err := c.api.call("GET", "/"+kind, nil, &list); err != nil {
		return err
	}
	for _, r := range list {
		if r.SessionID != c.current || !chatID.MatchString(r.ID) || c.pending[r.ID] != "" {
			continue
		}
		c.pending[r.ID] = kind
		// YOLO gilt ausschließlich für diesen Auftrag, nie "always" speichern.
		if c.yolo && kind == "permission" {
			if err := c.reply(chatCommand{Action: "allow", ID: r.ID}); err != nil {
				return err
			}
		} else if err := c.send("ask", r); err != nil {
			return err
		}
	}
	return nil
}

// Ein Schlüssel kann über mehrere SSE-Nachrichten verteilt sein. Erst senden,
// wenn der Rest kein Präfix eines Geheimnisses mehr sein kann.
func (c *chatSession) stream(id, text string) string {
	for _, secret := range c.api.secrets {
		text = strings.ReplaceAll(text, secret, "[…]")
	}
	n := 0
	for _, secret := range c.api.secrets {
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
		return c.requests("permission")
	case "question.asked":
		return c.requests("question")
	case "session.status":
		if p.Status.Type == "retry" {
			return c.send("retry", nil)
		}
		if p.Status.Type != "idle" {
			return nil
		}
	case "session.error":
		if p.Error.Name != "MessageAbortedError" {
			return c.send("error", "model")
		}
		return nil
	case "session.idle":
	default:
		return nil
	}

	c.busy, c.yolo = false, false
	c.pending = nil
	c.tails = nil
	if err := c.list(); err != nil {
		return err
	}
	return c.history()
}
