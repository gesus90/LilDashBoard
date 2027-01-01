package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func (d *chatDevice) send(cmd chatCommand) {
	d.t.Helper()
	if err := d.ws.WriteJSON(cmd); err != nil {
		d.t.Fatal(err)
	}
}

// state wartet, bis die Übersicht für eine Session diesen Stand zeigt.
func (d *chatDevice) state(id, want string) {
	d.t.Helper()
	for {
		kind, raw, err := d.next()
		if err != nil {
			d.t.Fatalf("waiting for %s to be %q: %v", id, want, err)
		}
		if kind == "state" && strings.Contains(raw, fmt.Sprintf(`{"id":%q,"state":%q}`, id, want)) {
			return
		}
	}
}

// until überspringt alles bis zu dieser Meldung.
func (d *chatDevice) until(want string) string {
	d.t.Helper()
	for {
		kind, raw, err := d.next()
		if err != nil {
			d.t.Fatalf("waiting for %s: %v", want, err)
		}
		if kind == want {
			return raw
		}
	}
}

// gone erwartet, dass der Server die Verbindung mit diesem Grund trennt.
func (d *chatDevice) gone(code int) {
	d.t.Helper()
	for {
		if _, _, err := d.next(); err != nil {
			wantClose(d.t, err, code)
			return
		}
	}
}

// Zwei Geräte im selben Chat: Beide sehen Nachricht, Antwort und Rückfrage, und von mehreren
// Antworten auf die Rückfrage gilt genau die erste.
func TestChatShared(t *testing.T) {
	a := newAgentTest(t)
	desk := a.login()
	desk.read("ready", "sessions", "session")
	if code := readString(filepath.Join(a.chat.dir.Name(), "login")); code != "" {
		t.Fatal("agents could read a login code")
	}
	phone := a.enter(desk.invite())
	phone.read("ready", "sessions", "session")
	if desk.cookie.Value == phone.cookie.Value || desk.id() == phone.id() {
		t.Fatal("every device needs its own login")
	}

	desk.send(chatCommand{Action: "send", Text: "from the desk", Provider: "codex", Model: "gpt-test"})
	desk.read("sessions")
	if got := desk.read("started"); !strings.Contains(got, `"own":true`) {
		t.Fatal(got)
	}
	ask := asked(t, desk.read("part", "delta", "delta", "ask"))
	// Das Telefon sieht, dass gearbeitet und gewartet wird, aber noch keinen Inhalt.
	if got := phone.read("sessions"); !strings.Contains(got, `"state":"running"`) {
		t.Fatal(got)
	}
	phone.state(testThread, "waiting")

	// Es öffnet den Chat mitten in der Antwort und bekommt alles, was bisher geschah.
	phone.send(chatCommand{Action: "open", ID: testThread})
	got := phone.read("history")
	for _, want := range []string{"from the desk", "[…]!", "touch x", ask, `"live":{`, `"yolo":false`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	// Eine zweite Nachricht gleichzeitig gibt es hier nicht.
	phone.send(chatCommand{Action: "send", ID: testThread, Text: "me too", Provider: "codex", Model: "gpt-test"})
	if got := phone.read("error"); !strings.Contains(got, `"busy"`) {
		t.Fatal(got)
	}
	for _, action := range []string{"delete", "archive", "fork"} {
		phone.send(chatCommand{Action: action, ID: testThread})
		phone.read("error")
	}

	// Beide antworten im selben Augenblick und mehrfach.
	var wait sync.WaitGroup
	for _, d := range []*chatDevice{desk, phone} {
		wait.Go(func() {
			for range 5 {
				d.ws.WriteJSON(chatCommand{Action: "allow", ID: ask, Session: testThread})
			}
		})
	}
	wait.Wait()
	for _, d := range []*chatDevice{desk, phone} {
		resolved, stale, last := 0, 0, ""
		for last != "history" || resolved+stale == 0 {
			kind, raw, err := d.next()
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "resolved":
				resolved++
			case "error":
				if !strings.Contains(raw, `"stale"`) {
					t.Error(raw)
				}
				stale++
			}
			last = kind
		}
		if resolved != 1 {
			t.Errorf("answered %d times", resolved)
		}
	}
	if log := readString(filepath.Join(a.home, "codex.log")); strings.Count(log, `"decision":"accept"`) != 1 || strings.Contains(log, `"decline"`) {
		t.Fatal("approval must reach the agent exactly once")
	}
}

// Jedes Gerät arbeitet in seinem eigenen Chat, auch gleichzeitig. Eine Freigabe gilt nur dort,
// wo der Browser gerade ist.
func TestChatParallel(t *testing.T) {
	a := newAgentTest(t)
	desk := a.login()
	desk.read("ready", "sessions", "session")
	phone := a.enter(desk.invite())
	phone.read("ready", "sessions", "session")

	claude := chatCommand{Action: "send", Text: "test", Provider: "claude", Model: "claude-test", Variant: "low"}
	desk.send(claude)
	desk.read("sessions")
	first := desk.started()
	mine := asked(t, desk.read("part", "delta", "ask"))
	phone.send(claude)
	second := ""
	for second == "" {
		if kind, raw, err := phone.next(); err != nil {
			t.Fatal(err)
		} else if kind == "started" {
			var m struct{ Data struct{ ID string } }
			json.Unmarshal([]byte(raw), &m)
			second = m.Data.ID
		} else if kind == "part" || kind == "ask" {
			t.Fatal("output of another chat ", raw)
		}
	}
	other := asked(t, phone.read("part", "delta", "ask"))
	phone.send(chatCommand{Action: "send", Text: "test", Provider: "codex", Model: "gpt-test"})
	phone.until("ask")

	// Für beide Claude-Aufträge hat die CLI dieselbe Nummer.
	for _, wrong := range []chatCommand{{ID: other, Session: second}, {ID: other, Session: first}, {ID: mine, Session: second}} {
		wrong.Action = "allow"
		desk.send(wrong)
		if got := desk.until("error"); !strings.Contains(got, `"stale"`) {
			t.Fatal(got)
		}
	}
	desk.send(chatCommand{Action: "reject", ID: mine, Session: first})
	if got := desk.until("history"); !strings.Contains(got, first) {
		t.Fatal(got)
	}
	if got := readString(filepath.Join(a.home, "claude.log")); strings.Count(got, `"behavior"`) != 1 || !strings.Contains(got, `"behavior":"deny"`) {
		t.Fatal("answer reached the wrong chat")
	}
	// Das Telefon ist inzwischen woanders, der Auftrag dort läuft trotzdem weiter.
	desk.send(chatCommand{Action: "open", ID: second})
	if got := desk.until("history"); asked(t, got) != other {
		t.Fatal(got)
	}
	desk.send(chatCommand{Action: "abort"})
	desk.until("history")

	// Mehr als maxChatJobs Aufträge gleichzeitig gibt es nicht. Codex läuft schon.
	for range maxChatJobs - 1 {
		desk.send(claude)
		desk.until("ask")
	}
	desk.send(claude)
	if got := desk.until("error"); !strings.Contains(got, `"jobs"`) {
		t.Fatal(got)
	}
	desk.send(chatCommand{Action: "refresh"})
	if got := desk.until("error"); !strings.Contains(got, `"jobs"`) {
		t.Fatal(got)
	}
}

// Meldet sich ein Gerät ab, arbeiten die anderen weiter. Erst mit dem letzten enden die Agenten.
func TestChatLogoutKeepsOthers(t *testing.T) {
	a := newAgentTest(t)
	a.chat.linger = [2]time.Duration{time.Hour, time.Hour} // nach dem letzten Abmelden wartet niemand
	desk := a.login()
	desk.read("ready", "sessions", "session")
	phone := a.enter(desk.invite())
	phone.read("ready", "sessions", "session")
	desk.send(chatCommand{Action: "send", Text: "test", Provider: "codex", Model: "gpt-test"})
	ask := asked(t, desk.until("ask"))
	phone.send(chatCommand{Action: "open", ID: testThread})
	phone.until("history")

	unused := desk.invite()
	desk.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	desk.gone(closeRevoked)
	phone.send(chatCommand{Action: "allow", ID: ask, Session: testThread})
	phone.until("resolved")
	phone.until("history")
	// Der Code eines abgemeldeten Geräts ist wertlos.
	(&browser{t: t, base: a.server.URL}).want(http.StatusUnauthorized, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, unused))

	// Das Tablet ist angemeldet, hat LilChat aber gerade nicht offen. Auch dann arbeitet der
	// Auftrag des Telefons weiter, nachdem es sich abgemeldet hat.
	tablet := a.enter(phone.invite())
	tablet.read("ready", "sessions", "session")
	tablet.ws.Close()
	phone.send(chatCommand{Action: "send", ID: testThread, Text: "again", Provider: "codex", Model: "gpt-test"})
	phone.until("ask")
	phone.want(http.StatusNoContent, "DELETE", devicePath+phone.id(), "{}")
	phone.gone(closeRevoked)
	tablet.connect()
	if got := tablet.read("ready", "sessions"); !strings.Contains(got, `"state":"waiting"`) {
		t.Fatal(got)
	}
	if log := readString(filepath.Join(a.home, "codex.log")); strings.Contains(log, "turn/interrupt") {
		t.Fatal("request aborted by another device")
	}

	// Mit dem letzten Gerät endet er sofort, auch wenn dessen Seite schon zu ist.
	tablet.ws.Close()
	tablet.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	a.gone("codex")
	eventually(t, "a new login code", func() bool { return readString(filepath.Join(a.chat.dir.Name(), "login")) != "" })
}

// Der Code liegt erst wieder auf der Festplatte, wenn auch der letzte Prozess eines Agenten weg ist.
// agy liest Verläufe in einem eigenen, den könnte ein Abmelden überholen.
func TestCodeAfterLastAgent(t *testing.T) {
	a := newAgentTest(t)
	desk := a.login()
	desk.read("ready", "sessions", "session")
	a.chat.mu.Lock()
	hub := a.chat.hub
	a.chat.mu.Unlock()
	release := make(chan struct{})
	hub.later(func() { <-release }, func() {})
	desk.want(http.StatusNoContent, "POST", "/api/logout", "{}")
	desk.gone(closeRevoked)
	<-hub.ctx.Done()
	time.Sleep(200 * time.Millisecond)
	if readString(filepath.Join(a.chat.dir.Name(), "login")) != "" {
		t.Error("an agent could read the code")
	}
	close(release)
	eventually(t, "a new login code", func() bool { return readString(filepath.Join(a.chat.dir.Name(), "login")) != "" })
}

// Neuladen bricht einen laufenden Auftrag nicht ab. Bleibt der Browser weg, endet er.
func TestChatReload(t *testing.T) {
	a := newAgentTest(t)
	a.chat.linger = [2]time.Duration{0, 400 * time.Millisecond}
	desk := a.login()
	desk.read("ready", "sessions", "session")
	desk.send(chatCommand{Action: "send", Text: "test", Provider: "codex", Model: "gpt-test"})
	ask := asked(t, desk.until("ask"))
	desk.ws.Close()
	desk.connect()
	if got := desk.read("ready", "sessions"); !strings.Contains(got, `"state":"waiting"`) {
		t.Fatal(got)
	}
	desk.read("session")
	desk.send(chatCommand{Action: "open", ID: testThread})
	if got := desk.read("history"); asked(t, got) != ask {
		t.Fatal(got)
	}
	if log := readString(filepath.Join(a.home, "codex.log")); strings.Count(log, "initialize ") != 1 || strings.Contains(log, "turn/interrupt") {
		t.Fatal("agents restarted: ", log)
	}
	desk.ws.Close()
	a.gone("codex")
	eventually(t, "a new login code", func() bool { return readString(filepath.Join(a.chat.dir.Name(), "login")) != "" })
	if log := readString(filepath.Join(a.home, "codex.log")); !strings.Contains(log, "turn/interrupt") {
		t.Fatal("request not aborted")
	}

	// Die neu gestartete CLI zählt ihre Rückfragen wieder von vorn. Ein Gerät, das so lange
	// geschlafen hat, zeigt noch die alte. Sie darf den neuen Befehl nicht erlauben.
	desk.connect()
	desk.read("ready", "sessions", "session")
	desk.send(chatCommand{Action: "send", ID: testThread, Text: "test", Provider: "codex", Model: "gpt-test"})
	desk.until("ask")
	desk.send(chatCommand{Action: "allow", ID: ask, Session: testThread})
	if got := desk.until("error"); !strings.Contains(got, `"stale"`) {
		t.Fatal(got)
	}
	if log := readString(filepath.Join(a.home, "codex.log")); strings.Count(log, "initialize ") != 2 || strings.Contains(log, `"decision":"accept"`) {
		t.Fatal("an old answer approved a new command: ", log)
	}
	desk.send(chatCommand{Action: "abort"})
	desk.until("history")
	desk.ws.Close()
	eventually(t, "a new login code", func() bool { return readString(filepath.Join(a.chat.dir.Name(), "login")) != "" })

	// Auf Wunsch starten die Agenten neu, etwa nach einer Anmeldung in der CLI.
	desk.connect()
	desk.read("ready", "sessions", "session")
	desk.send(chatCommand{Action: "refresh"})
	desk.gone(closeRefresh)
	desk.connect()
	desk.read("ready", "sessions", "session")
	// Ein weiteres Gerät ändert nichts. Nach einer neuen Anmeldung in der CLI oder einer Weile tun
	// sie es von selbst, sobald eines dazukommt.
	phone := a.enter(desk.invite())
	phone.read("ready", "sessions", "session")
	a.write(".codex/auth.json", `{"tokens":{"access_token":"`+testToken+`","account_id":"new"}}`)
	phone.ws.Close()
	phone.connect()
	phone.gone(closeRefresh)
	desk.gone(closeRefresh)
	desk.connect()
	desk.read("ready", "sessions", "session")
	a.chat.fresh = 0
	phone.connect()
	phone.gone(closeRefresh)
	desk.gone(closeRefresh)
}

// Ein Code meldet genau ein Gerät an, auch wenn ihn viele gleichzeitig einlösen.
func TestChatCodes(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	now := newTestClock(d.auth)
	race := func(code string) (won []*browser) {
		t.Helper()
		d.forgive()
		results := make(chan *browser, 5)
		for range cap(results) {
			go func() {
				b := d.browser("")
				if status, _, err := b.try("POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, code)); err != nil || status != 200 {
					b = nil
				}
				results <- b
			}()
		}
		for range cap(results) {
			if b := <-results; b != nil {
				won = append(won, b)
			}
		}
		if len(won) > 1 {
			t.Fatalf("one code signed in %d devices", len(won))
		}
		return won
	}
	first := d.code()
	won := race(first)
	if len(won) != 1 || d.code() == first {
		t.Fatal("expected one login and a new code")
	}
	desk := won[0]
	invite := func() string {
		t.Helper()
		var answer struct {
			Code      string
			ExpiresAt int64
		}
		json.Unmarshal([]byte(desk.want(200, "POST", "/api/devices/code", "{}")), &answer)
		if left := time.UnixMilli(answer.ExpiresAt).Sub(d.auth.now()); len(answer.Code) != 9 || left < 9*time.Minute || left > pairingFor {
			t.Fatal(answer)
		}
		return answer.Code
	}
	replaced := invite()
	code := invite()
	if len(race(replaced)) != 0 {
		t.Fatal("old code still works")
	}
	if len(race(strings.ToLower(strings.ReplaceAll(code, "-", " ")))) != 1 || len(race(code)) != 0 {
		t.Fatal("expected exactly one more device")
	}
	late := invite()
	now.Add(pairingFor)
	if len(race(late)) != 0 {
		t.Fatal("expired code accepted")
	}
	if len(desk.devices()) != 2 {
		t.Fatal(desk.devices())
	}
	for _, secret := range []string{first, code, strings.ReplaceAll(code, "-", ""), late, desk.cookie.Value} {
		if strings.Contains(readString(d.audit.path)+readString(d.auth.path), secret) {
			t.Error("secret on disk")
		}
	}
	if got := strings.Count(readString(d.audit.path), `"chat.code"`); got != 3 {
		t.Errorf("%d codes in the log", got)
	}

	// Ist die Liste voll, bleiben alle angemeldet, und der Code gilt weiter.
	for len(desk.devices()) < maxDevices {
		race(d.code())
	}
	d.forgive()
	d.browser("").want(http.StatusConflict, "POST", "/api/chat/login", fmt.Sprintf(`{"code":%q}`, d.code()))
	d.browser("").want(http.StatusConflict, "POST", "/api/terminal/sessions", `{"user":"owner","cols":80,"rows":24}`)
	if len(desk.devices()) != maxDevices {
		t.Fatal(desk.devices())
	}
	var victim string
	for _, other := range desk.devices() {
		if !other.Current {
			victim = other.ID
		}
	}
	desk.want(http.StatusNoContent, "DELETE", devicePath+victim, "{}")
	desk.want(http.StatusNotFound, "DELETE", devicePath+victim, "{}")
	if len(race(d.code())) != 1 {
		t.Fatal("no room after a logout")
	}
}

// Wer sich an der Konsole als Dienstkonto ausgewiesen hat, braucht für LilChat keinen Code. Und
// ein Gerät mit LilChat sieht die Konsolen des Dienstkontos, aber keine anderen.
func TestChatAndConsoleLogin(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	console, _, shell := d.consoleBrowser("", testAccount)
	_, _, foreign := d.consoleBrowser("", "guest")
	if info := console.info(); !info.CanChat || info.Chat || info.CanEditDuration {
		t.Fatalf("%+v", info)
	}
	chat := d.chatBrowser("")
	if info := chat.info(); info.CanChat || !info.Chat || info.Terminal || len(info.Users) != 1 || info.Users[0] != testAccount {
		t.Fatalf("%+v", info)
	}
	if got := chat.shells(); len(got) != 1 || got[0] != shell.ID {
		t.Fatalf("chat login sees %v, foreign is %s", got, foreign.ID)
	}
	// Beginnt ein angemeldetes Gerät eine Sitzung, sehen die anderen sie sofort.
	d.forgive()
	c, started := chat.shell(testAccount, 80, 24)
	if got := console.shells(); len(got) != 2 {
		t.Fatalf("%v misses %s", got, started.ID)
	}
	// Auch wenn schon der Code genügte, steht die Konsole danach in der Geräteliste.
	c.expect("password: ")
	c.send("right\n")
	eventually(t, "the console login is noted", func() bool {
		own := chat.device()
		return own.Chat && slices.Equal(own.Users, []string{testAccount})
	})
	console.want(200, "POST", "/api/chat/console", "{}")
	if info := console.info(); !info.Chat || !info.Terminal || !info.CanEditDuration {
		t.Fatalf("%+v", info)
	}
	live := &chatDevice{browser: console}
	live.connect()
	live.read("ready", "sessions", "session")
}

// Nach einem Neustart sind alle Geräte noch angemeldet. SSH-Verbindungen enden mit dem Dienst.
func TestRestartWithDevices(t *testing.T) {
	home := t.TempDir()
	d := newDashTest(t, home, true)
	console, shell, _ := d.consoleBrowser("Firefox/146.0 Linux", testAccount)
	chat := d.chatBrowser("Chrome/143.0 Android")
	before := chat.devices()
	open := &chatDevice{browser: chat}
	open.connect()
	open.read("ready", "sessions", "session")
	d.close()
	shell.closed(websocket.CloseGoingAway)
	if _, _, err := open.next(); err == nil {
		t.Fatal("chat survived the restart")
	}

	d = newDashTest(t, home, true)
	for _, b := range []*browser{console, chat} {
		b.base = d.server.URL
		if !b.info().Authenticated {
			t.Fatal("device lost its login")
		}
		if got := b.shells(); len(got) != 0 {
			t.Fatal("SSH cannot survive a restart: ", got)
		}
	}
	if after := chat.devices(); len(after) != 2 || len(before) != 2 || after[0].ID != before[0].ID && after[0].ID != before[1].ID || after[0].Name == "" {
		t.Fatalf("%+v became %+v", before, after)
	}
	open.connect()
	open.read("ready", "sessions", "session")
	// Anmeldungen aus v1.8.8 haben noch keinen Namen.
	d.auth.mu.Lock()
	for i := range d.auth.sessions {
		d.auth.sessions[i].Device = ""
	}
	d.auth.mu.Unlock()
	if chat.info(); chat.device().Name != "Chrome · Android" {
		t.Fatal(chat.device())
	}
	// Startet die Konsole neu, sieht sie auch das andere Gerät gleich wieder.
	_, info := console.shell(testAccount, 80, 24)
	if got := chat.shells(); len(got) != 1 || got[0] != info.ID {
		t.Fatal(got)
	}
}
