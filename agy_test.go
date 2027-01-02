package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	agyTestID     = "af000000-0000-4000-8000-000000000001"
	agyForkID     = "af000000-0000-4000-8000-000000000002"
	agyTestSecret = "dummy-agy-access-token-184"
)

// Läuft als eigene CLI im Testprozess. Im normalen Profil sind alle Befehle
// erlaubt. Die CLI antwortet nur mit privatem Profil und strikten Freigaben.
func TestAgyProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[2] != "--" {
		return
	}
	args := strings.Join(os.Args[3:], " ")
	home := os.Getenv("HOME")
	dir := filepath.Join(home, agyConfig)
	link, err := os.Readlink(filepath.Join(dir, agyToken))
	if err != nil || filepath.Base(home) != "agy" || strings.HasPrefix(link, home) ||
		os.Getenv("SOME_KEY") != "" || os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "true" ||
		strings.Contains(args, "dangerous") || strings.Contains(args, agyTestSecret) {
		os.Exit(3)
	}
	settings := readString(filepath.Join(dir, "settings.json"))
	for _, rule := range []string{`"toolPermission":"strict"`, `"agentMode":""`, "command(*)", "write_file(*)", "read_file(*)", "unsandboxed(*)", `"deny":["mcp(*)"]`} {
		if !strings.Contains(settings, rule) {
			os.Exit(3)
		}
	}
	log, _ := os.OpenFile(filepath.Join(home, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	fmt.Fprintln(log, args)
	switch args {
	case "--log-file /dev/null models":
		fmt.Println("gem-test-high\tGem (High)\ngem-test-low\tGem (Low)\ngem-test-low\tGem (Low)\nplain\tSimple\n--unsafe\tbad")
		os.Exit(0)
	case "--log-file /dev/null conversations clean --yes " + agyTestID, "--log-file /dev/null conversations clean --yes " + agyForkID:
		// Wie die echte CLI lässt sie den Verlauf in brain liegen.
		os.Remove(filepath.Join(dir, "conversations", args[len(args)-36:]+".db"))
		os.Exit(0)
	case "acp --stdio --disable-telemetry --include-default-customizations=false --log-file /dev/null":
	default:
		os.Exit(3)
	}
	reply := func(id int, body string) { fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":%s}`+"\n", id, body) }
	id := agyTestID
	update := func(body string) {
		fmt.Printf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{%s}}}`+"\n", id, body)
	}
	tool := `"toolCallId":"file","kind":"execute","title":"demo","rawInput":{"CommandLine":"touch example","cwd":"/work"}`
	ask := func(rpcID, sid, choices string) {
		fmt.Printf(`{"jsonrpc":"2.0","id":%q,"method":"session/request_permission","params":{"sessionId":%q,"toolCall":{%s},"options":[%s]}}`+"\n", rpcID, sid, tool, choices)
	}
	options := `{"kind":"allow_always","optionId":"forever"},{"kind":"reject_once","optionId":"deny"},{"kind":"allow_once","optionId":"single"}`
	var turn int
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				SessionID, Value, ConfigID string
				Prompt                     []struct{ Text string }
			}
		}
		if json.Unmarshal(scan.Bytes(), &req) != nil {
			os.Exit(3)
		}
		fmt.Fprintln(log, scan.Text())
		var n int
		json.Unmarshal(req.ID, &n)
		switch req.Method {
		case "initialize":
			reply(n, `{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":true,"audio":true}}}`)
		case "session/new", "session/load", "session/fork":
			if !strings.Contains(scan.Text(), `"mcpServers":[]`) {
				os.Exit(3)
			}
			if req.Method == "session/fork" || req.Params.SessionID == agyForkID {
				id = agyForkID
			}
			if req.Method == "session/load" {
				update(`"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"old"}`)
				update(`"sessionUpdate":"tool_call","status":"failed",` + tool + `,"content":[{"type":"content","content":{"type":"text","text":"permission check failed for command: user denied permission"}}]`)
			}
			mode := "default"
			if readString(filepath.Join(home, "unsafe")) == "auto" {
				mode = "auto"
			}
			reply(n, fmt.Sprintf(`{"sessionId":%q,"modes":{"currentModeId":%q},"configOptions":[{"id":"mode","currentValue":%q}]}`, id, mode, mode))
		case "session/set_config_option":
			if req.Params.Value != "gem-test-low" || req.Params.ConfigID != "model" {
				os.Exit(3)
			}
			switch readString(filepath.Join(home, "unsafe")) {
			case "settings":
				os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{}"), 0600)
			case "model":
				reply(n, `{"configOptions":[{"id":"mode","currentValue":"default"},{"id":"model","currentValue":"different"},{"id":"thought_level","currentValue":"low"}]}`)
				continue
			}
			reply(n, `{"configOptions":[{"id":"mode","currentValue":"default"},{"id":"model","currentValue":"gem-test"},{"id":"thought_level","currentValue":"low"}]}`)
		case "session/prompt":
			turn = n
			update(`"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"PRIVATE"}`)
			update(`"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"dummy-agy-"}`)
			update(`"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"access-token-184!"}`)
			if req.Params.Prompt[0].Text == "unknown" {
				ask("foreign", testAlien, options)
				ask("always", id, `{"kind":"allow_always","optionId":"forever"}`)
				ask("ambiguous", id, `{"kind":"allow_once","optionId":"same"},{"kind":"reject_once","optionId":"same"}`)
				fmt.Println(`{"jsonrpc":"2.0","id":"other","method":"fs/write_text_file","params":{}}`)
				continue
			}
			if req.Params.Prompt[0].Text == "stop" {
				fakeTool(home, "agy")
			}
			update(`"sessionUpdate":"tool_call","status":"pending",` + tool)
			ask("approval", id, options)
		case "session/cancel":
			if req.Params.SessionID != id {
				os.Exit(3)
			}
		case "":
			if string(req.ID) == `"other"` {
				reply(turn, `{"stopReason":"end_turn"}`)
				continue
			}
			if string(req.ID) != `"approval"` {
				continue
			}
			if strings.Contains(scan.Text(), `"cancelled"`) {
				reply(turn, `{"stopReason":"cancelled"}`)
				continue
			}
			update(`"sessionUpdate":"tool_call_update","toolCallId":"file","status":"completed","content":[{"type":"content","content":{"type":"text","text":"result"}}]`)
			reply(turn, `{"stopReason":"end_turn"}`)
		default:
			os.Exit(3)
		}
	}
	os.Exit(0)
}

func newAgyTest(t *testing.T) *agentTest {
	t.Helper()
	a := newAgentTest(t)
	binary, _ := os.Executable()
	a.write("test-agy", fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestAgyProcess$ -- \"$@\"\n", binary))
	a.write(filepath.Join(agyConfig, agyToken), `{"token":{"access_token":"`+agyTestSecret+`"}}`)
	a.write(filepath.Join(agyConfig, "settings.json"), `{"toolPermission":"always-proceed"}`)
	a.chat.options.agy = "test-agy"
	a.chat.options.codex, a.chat.options.claude = "off", "off"
	a.chat.options.cwd = a.home
	return a
}

func TestChatAgy(t *testing.T) {
	a := newAgyTest(t)
	a.login()
	ready := a.read("ready")
	if !strings.Contains(ready, `"id":"agy","models":[{"id":"gem-test","name":"Gem","variants":["low","high"]},{"id":"plain","name":"Simple","variants":[]}`) || strings.Contains(ready, "unsafe") {
		t.Fatal(ready)
	}
	a.read("sessions", "session")
	msg := chatCommand{Action: "send", Provider: "agy", Model: "gem-test", Variant: "low", Text: "test"}
	for _, bad := range []chatCommand{
		{Action: "open", ID: testAlien}, {Action: "delete", ID: testAlien}, {Action: "fork", ID: testAlien},
		{Action: "send", Provider: "agy", Model: "gem-test", Variant: "never", Text: "test"},
		{Action: "send", Provider: "agy", Model: "gem-test", Variant: "low", Text: "test", ID: testAlien},
		{Action: "send", Provider: "agy", Model: "gem-test", Variant: "low", Text: " /permissions"},
	} {
		a.ws.WriteJSON(bad)
		a.read("error")
	}
	for _, action := range []string{"reject", "allow", "yolo", "stop"} {
		a.ws.SetReadDeadline(time.Now().Add(20 * time.Second))
		msg.Text = action
		msg.Yolo = action == "yolo"
		a.ws.WriteJSON(msg)
		a.read("sessions", "started", "part", "delta", "part")
		if !msg.Yolo {
			var q struct{ Data chatRequest }
			raw := a.read("ask")
			if json.Unmarshal([]byte(raw), &q) != nil || q.Data.SessionID != agyTestID || !strings.Contains(raw, "touch example") || !strings.Contains(raw, "/work") {
				t.Fatal(raw)
			}
			a.ws.WriteJSON(chatCommand{Action: "allow", ID: "approval", Session: agyTestID})
			a.read("error")
			if action == "stop" {
				a.ws.WriteJSON(chatCommand{Action: "abort"})
				if got := a.read("sessions", "history"); !strings.Contains(got, "MessageAbortedError") {
					t.Fatal(got)
				}
				break
			}
			a.ws.WriteJSON(chatCommand{Action: action, ID: q.Data.ID, Session: agyTestID})
		}
		got := a.read("resolved", "part", "sessions", "history")
		if action == "reject" && !strings.Contains(got, `"status":"rejected"`) {
			t.Fatal(got)
		}
		if action != "reject" && !strings.Contains(got, `"output":"result"`) {
			t.Fatal(got)
		}
		msg.ID = agyTestID
	}
	home := a.chat.options.agyHome()
	tool := readString(filepath.Join(home, "agy.tool"))
	a.write("agy.tool", tool)
	a.gone("agy")
	msg.Text, msg.Yolo = "unknown", true
	a.ws.WriteJSON(msg)
	if got := a.read("sessions", "started", "part", "delta", "part", "sessions", "history"); !strings.Contains(got, `"status":"rejected"`) {
		t.Fatal(got)
	}
	a.ws.WriteJSON(chatCommand{Action: "fork", ID: agyTestID})
	if got := a.read("sessions", "history"); !strings.Contains(got, agyForkID) || !strings.Contains(got, `"status":"rejected"`) {
		t.Fatal(got)
	}
	data := filepath.Join(home, agyConfig)
	for _, id := range []string{agyTestID, agyForkID} {
		putFile(t, filepath.Join(data, "conversations", id+".db"), "")
		putFile(t, filepath.Join(data, "brain", id, agyLogs, "transcript.jsonl"), "{}")
	}
	a.ws.WriteJSON(chatCommand{Action: "delete", IDs: []string{agyTestID, agyForkID}})
	if got := a.read("sessions"); !strings.Contains(got, `"data":[]`) {
		t.Fatal(got)
	}
	if left, _ := filepath.Glob(filepath.Join(data, "*", "af*")); len(left) != 0 {
		t.Fatal("left behind ", left)
	}
	log := readString(filepath.Join(home, "calls"))
	if strings.Count(log, `"optionId":"single"`) != 2 || strings.Count(log, `"optionId":"deny"`) != 1 || strings.Count(log, `"outcome":"cancelled"`) != 4 || strings.Contains(log, "forever") || strings.Contains(log, testAlien) || !strings.Contains(log, "-32601") || !strings.Contains(log, "session/cancel") || strings.Count(log, "conversations clean --yes") != 2 {
		t.Fatal(log)
	}
	for _, v := range []string{"PRIVATE", "dummy-agy-", "access-token-184"} {
		if strings.Contains(a.frames.String(), v) {
			t.Fatal("secret in stream or history")
		}
	}
	if readString(filepath.Join(a.home, agyConfig, "settings.json")) != `{"toolPermission":"always-proceed"}` {
		t.Fatal("global settings changed")
	}
}

func TestAgyGuards(t *testing.T) {
	a := newAgyTest(t)
	o := a.chat.options
	ctx := context.Background()
	if !o.agySafe() {
		t.Fatal("unexpected project settings")
	}
	a.write(".agents/hooks.json", "{}")
	if ag, why := startAgy(ctx, o, nil); ag != nil || why != "agyRules" {
		t.Fatal(why)
	}
	os.Remove(filepath.Join(a.home, ".agents/hooks.json"))
	a.login()
	a.read("ready", "sessions", "session")
	dir := o.agyHome()
	for _, unsafe := range []string{"auto", "settings", "model"} {
		putFile(t, filepath.Join(dir, "unsafe"), unsafe)
		a.ws.WriteJSON(chatCommand{Action: "send", Provider: "agy", Model: "gem-test", Variant: "low", Text: "test"})
		a.read("error")
		if strings.Contains(readString(filepath.Join(dir, "calls")), "session/prompt") {
			t.Fatal("prompt despite unsafe", unsafe)
		}
	}
	os.Remove(o.agyLogin())
	if _, why := startAgy(ctx, o, nil); why != "nologin" {
		t.Fatal(why)
	}
	o.agy = "off"
	if _, why := startAgy(ctx, o, nil); why != "providerOff" {
		t.Fatal(why)
	}
	o.agy = "missing-agy-cli"
	if _, why := startAgy(ctx, o, nil); why != "nocli" {
		t.Fatal(why)
	}
}

func TestAgyUnsafeDetails(t *testing.T) {
	for _, tool := range []acpTool{
		{Kind: "switch_mode", Title: "auto", RawInput: json.RawMessage(`{"mode":"auto"}`)},
		{Kind: "execute", Title: "hidden arguments"},
		{Kind: "unknown", Title: "other", RawInput: json.RawMessage(`{"command":"foo"}`)},
	} {
		if tool.details() != "" {
			t.Errorf("unexpected approval for %s", tool.Kind)
		}
	}
}
