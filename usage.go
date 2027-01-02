package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	usageEvery   = 5 * time.Minute
	usageTimeout = 30 * time.Second
	usageKeep    = time.Hour // so lange gelten letzte Werte bei kurzen Ausfällen
)

// usageView geht an den Browser: nur Prozente, Beträge, Zeiten und eigene Codes.
// Den Satz zu einem Code wie "expired" oder "http:500" bildet die Seite aus den
// Sprachdateien, dort heißt er "code.expired" und hinter dem Doppelpunkt steht {x}.
type usageView struct {
	ID    string `json:"id"`
	State string `json:"state"` // "pending", "ok", "old" (letzte Werte) oder "fail"
	Note  string `json:"note"`  // Code für den Grund bei "old" und "fail"
	At    int64  `json:"at"`    // Zeitpunkt der Werte in ms, 0 = keine
	usageData
}

type usageData struct {
	Plan    string        `json:"plan"`             // Abo, leer = unbekannt
	Extra   string        `json:"extra"`            // Code für das Guthaben neben dem Abo oder leer
	Resets  *usageResets  `json:"resets,omitempty"` // fehlt, wenn es beim Anbieter keine gibt
	Windows []usageWindow `json:"windows,omitempty"`
	Credit  *usageCredit  `json:"credit,omitempty"`
}

// usageResets sind Resets, die man selbst auslösen kann. LilDashBoard zählt sie
// nur und löst nie einen ein.
type usageResets struct {
	Count num    `json:"count"`
	Until int64  `json:"until"` // frühester Ablauf in ms, 0 = keiner bekannt
	Note  string `json:"note"`  // Code für den Grund, falls count fehlt
}

// expire merkt sich den frühesten Ablauf, ms = 0 heißt nie.
func (r *usageResets) expire(ms int64) {
	if ms > 0 && (r.Until == 0 || ms < r.Until) {
		r.Until = ms
	}
}

// usageWindow ist ein Zeitfenster, nach dem das Kontingent wieder voll ist.
type usageWindow struct {
	Label string `json:"label"` // Länge mit m, h, d oder w wie "5h", leer = unbekannt
	Used  num    `json:"used"`  // verbraucht in Prozent
	Reset int64  `json:"reset"` // Zeitpunkt in ms, 0 = unbekannt
	Note  string `json:"note"`  // Code für den Grund, falls used fehlt
}

// usageCredit sind Ausgaben in USD.
type usageCredit struct {
	Day    num    `json:"day"`
	Week   num    `json:"week"`
	Month  num    `json:"month"`
	Total  num    `json:"total"`
	Limit  num    `json:"limit"`  // null = kein Limit oder unbekannt
	Left   num    `json:"left"`   // Rest bis zum Limit
	Period string `json:"period"` // "day", "week", "month" oder leer = kein Reset
	Reset  int64  `json:"reset"`
}

// reason ist der Code eines Fehlers, der auf der Seite und im Log stehen darf. Andere
// Fehlertexte könnten Tokens, Konten oder Pfade enthalten und erscheinen nie.
type reason struct {
	code  string
	brief bool // geht vermutlich vorbei, letzte Werte bleiben so lange stehen
}

func (r reason) Error() string { return r.code }

var (
	errNoLogin = reason{code: "login"}
	errExpired = reason{code: "expired"}
	errAnswer  = reason{code: "answer", brief: true}
)

const notReported = "unreported"

func missing(label, note string) usageWindow {
	return usageWindow{Label: label, Used: none, Note: note}
}

// planName macht aus der Kennung eines Abos wie "prolite" oder "edu_plus" den
// Namen für die Seite. Unerwartete Zeichen gelten als unbekannt.
func planName(id string) string {
	switch id {
	case "prolite":
		return "Pro Lite"
	case "promax":
		return "Pro Max"
	case "", "unknown":
		return ""
	}
	words := strings.Split(id, "_")
	for i, w := range words {
		if w == "" || len(id) > 40 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return ""
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// provider fragt einen Anbieter im Hintergrund ab, unabhängig von Seitenaufrufen.
type provider struct {
	fetch func(context.Context) (usageData, error)
	empty usageData // Beschriftungen, solange Werte fehlen

	mu  sync.Mutex
	cur usageView
}

// usageProviders legt die Anbieter in der Reihenfolge der Seite an.
func usageProviders(agy, codex, claude, zai, router string) (list []*provider) {
	add := func(id, source string, fetch func(context.Context, string) (usageData, error), empty usageData) {
		if source == "off" {
			return
		}
		list = append(list, &provider{
			fetch: func(ctx context.Context) (usageData, error) { return fetch(ctx, source) },
			empty: empty,
			cur:   usageView{ID: id, State: "pending", usageData: empty},
		})
	}
	windows := func(labels ...string) (d usageData) {
		d.Resets = &usageResets{Count: none}
		for _, l := range labels {
			d.Windows = append(d.Windows, missing(l, ""))
		}
		return d
	}
	add("codex", codex, codexUsage, windows("")) // welche Fenster es gibt, sagt erst die Antwort
	add("claude", claude, claudeUsage, windows("5h", "7d"))
	add("agy", agy, agyUsage, windows("5h", "1w"))
	add("zai", zai, zaiUsage, zaiWindows(""))
	add("openrouter", router, openRouterUsage, usageData{Credit: &usageCredit{
		Day: none, Week: none, Month: none, Total: none, Limit: none, Left: none}})
	return list
}

func (p *provider) run(ctx context.Context) {
	tick := time.NewTicker(usageEvery)
	defer tick.Stop()
	for {
		p.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *provider) poll(ctx context.Context) {
	limited, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	data, err := p.fetch(limited)
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().UnixMilli()
	next := usageView{ID: p.cur.ID, State: "ok", At: now, usageData: data}
	if err != nil {
		why := reason{"unavailable", true}
		if !errors.As(err, &why) && limited.Err() != nil {
			why.code = "timeout"
		}
		next = usageView{ID: p.cur.ID, State: "fail", Note: why.code, usageData: p.empty}
		if data.Plan != "" {
			next.Plan = data.Plan // steht bei Claude schon in der Anmeldung
		}
		if why.brief && p.cur.At > 0 && now-p.cur.At < usageKeep.Milliseconds() {
			next.State, next.At, next.usageData = "old", p.cur.At, p.cur.usageData
		}
	}
	if next.Note != p.cur.Note {
		log.Printf("AI usage %s: %s", next.ID, strings.TrimSpace(next.State+" "+next.Note))
	}
	p.cur = next
}

func (p *provider) view() usageView {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

// toolDirs sind der PATH und übliche Orte, die einem systemd-Dienst im PATH
// fehlen. Bei nvm gewinnt die neueste node-Version.
func toolDirs() (dirs []string) {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return dirs
	}
	nvm, _ := filepath.Glob(home + "/.nvm/versions/node/v*/bin")
	age := func(dir string) (n int) {
		var v [3]int
		fmt.Sscanf(filepath.Base(filepath.Dir(dir)), "v%d.%d.%d", &v[0], &v[1], &v[2])
		return v[0]*1e6 + v[1]*1e3 + v[2]
	}
	sort.Slice(nvm, func(i, j int) bool { return age(nvm[i]) > age(nvm[j]) })
	return append(append(dirs, home+"/.local/bin", "/usr/local/bin"), nvm...)
}

// toolCommand bereitet einen Aufruf vor. Der PATH enthält auch den Ordner des
// Programms, weil dort bei codex das nötige node liegt. Nach Ablauf der Zeit
// endet die ganze Prozessgruppe, also auch Unterprozesse.
func toolCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	dirs, path := toolDirs(), ""
	if strings.Contains(name, "/") {
		path, _ = exec.LookPath(name)
	}
	for i := 0; i < len(dirs) && path == "" && !strings.Contains(name, "/"); i++ {
		path, _ = exec.LookPath(filepath.Join(dirs[i], name))
	}
	if path == "" {
		return nil, reason{code: "missing:" + filepath.Base(name)}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(append([]string{filepath.Dir(path)}, dirs...), ":"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// agyUsage liest "agy usage". Jede Zeile nennt mit Tabulatoren getrennt Gruppe,
// Fenster, Rest in Prozent und Reset; es zählt nur die Gruppe mit Gemini. Das
// Abo nennt agy nur in seiner interaktiven Oberfläche.
func agyUsage(ctx context.Context, tool string) (usageData, error) {
	cmd, err := toolCommand(ctx, tool, "--log-file", os.DevNull, "usage")
	if err != nil {
		return usageData{}, err
	}
	cmd.Env = append(cmd.Env, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil {
			return usageData{}, ctx.Err()
		} else if errors.As(err, &exit) && bytes.Contains(bytes.ToLower(exit.Stderr), []byte("sign in")) {
			return usageData{}, errNoLogin
		}
		return usageData{}, reason{"error:agy", true}
	}
	five, week := missing("5h", notReported), missing("1w", notReported)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimSpace(line), "\t")
		if len(f) < 3 || !strings.HasPrefix(f[0], "Gemini") || !strings.HasSuffix(f[1], "Remaining") {
			continue
		}
		w := &five
		if strings.HasPrefix(f[1], "Weekly") {
			w = &week
		} else if !strings.HasPrefix(f[1], "Five Hour") {
			continue
		}
		left := parseNum(strings.TrimSuffix(f[2], "%"))
		if !left.ok() {
			continue
		}
		w.Used, w.Note = 100-left, ""
		if len(f) > 3 {
			if t, err := time.Parse(time.RFC3339, f[3]); err == nil {
				w.Reset = t.UnixMilli()
			}
		}
	}
	if !five.Used.ok() && !week.Used.ok() {
		return usageData{}, errAnswer
	}
	return usageData{Resets: &usageResets{Count: none, Note: "bothunreported"}, Windows: []usageWindow{five, week}}, nil
}

// codexUsage fragt "codex app-server" über JSON-Zeilen nach den Rate-Limits. Das
// liest nur den Kontostand, es läuft kein Modell.
func codexUsage(ctx context.Context, tool string) (usageData, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := toolCommand(ctx, tool, "app-server")
	if err != nil {
		return usageData{}, err
	}
	failed := reason{"silent:Codex", true}
	stdin, err1 := cmd.StdinPipe()
	stdout, err2 := cmd.StdoutPipe()
	if err1 != nil || err2 != nil || cmd.Start() != nil {
		return usageData{}, failed
	}
	defer func() { // Ohne Eingabe beendet sich der Server, sonst wird er beendet.
		stdin.Close()
		defer time.AfterFunc(3*time.Second, cancel).Stop()
		cmd.Wait()
	}()

	fmt.Fprintf(stdin, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"lildashboard","title":"LilDashBoard","version":%q}}}`+"\n", version)
	for lines := bufio.NewReader(stdout); ; {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			if ctx.Err() != nil {
				return usageData{}, ctx.Err()
			}
			return usageData{}, failed
		}
		var msg struct {
			ID     json.RawMessage
			Method string
			Error  *struct{ Message string }
			Result codexLimits
		}
		if json.Unmarshal(line, &msg) != nil || msg.Method != "" {
			continue // Hinweise des Servers
		}
		switch id := string(msg.ID); {
		case msg.Error != nil && strings.Contains(msg.Error.Message, "authentication required"):
			return usageData{}, errNoLogin
		case msg.Error != nil && strings.Contains(msg.Error.Message, "401"):
			return usageData{}, errExpired
		case msg.Error != nil:
			return usageData{}, reason{"error:Codex", true}
		case id == "1":
			io.WriteString(stdin, `{"method":"initialized"}`+"\n"+
				`{"id":2,"method":"account/rateLimits/read","params":{}}`+"\n")
		case id == "2":
			return msg.Result.data()
		}
	}
}

type codexWindow struct {
	UsedPercent        *num
	WindowDurationMins int64
	ResetsAt           int64 // Sekunden
}

// codexLimits ist der genutzte Teil der Antwort auf account/rateLimits/read.
type codexLimits struct {
	RateLimits struct {
		Primary, Secondary *codexWindow
		PlanType           string
		Credits            *struct {
			Unlimited bool
			Balance   string
		}
	}
	RateLimitResetCredits *struct {
		AvailableCount *num
		Credits        []struct {
			Status    string
			ExpiresAt int64 // Sekunden, 0 = nie
		}
	}
}

// data übernimmt die Fenster der Antwort, das kürzere zuerst.
func (l codexLimits) data() (usageData, error) {
	d := usageData{Plan: planName(l.RateLimits.PlanType), Resets: &usageResets{Count: none, Note: notReported}}
	if c := l.RateLimits.Credits; c != nil && c.Unlimited {
		d.Extra = "unlimited"
	} else if c != nil {
		if n := parseNum(c.Balance); n.ok() {
			d.Extra = "credits:" + strconv.FormatFloat(math.Floor(float64(n)), 'f', 0, 64)
		}
	}
	if r := l.RateLimitResetCredits; r != nil && r.AvailableCount != nil {
		*d.Resets = usageResets{Count: *r.AvailableCount}
		for _, c := range r.Credits {
			if c.Status == "available" {
				d.Resets.expire(c.ExpiresAt * 1000)
			}
		}
	}
	list := []*codexWindow{l.RateLimits.Primary, l.RateLimits.Secondary}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i] != nil && (list[j] == nil || list[i].WindowDurationMins < list[j].WindowDurationMins)
	})
	for _, w := range list {
		if w == nil {
			continue
		}
		out := missing(spanLabel(w.WindowDurationMins), notReported)
		out.Reset = w.ResetsAt * 1000
		if w.UsedPercent != nil {
			out.Used, out.Note = *w.UsedPercent, ""
		}
		d.Windows = append(d.Windows, out)
	}
	if d.Windows == nil {
		return d, reason{code: "nolimits"}
	}
	return d, nil
}

// spanLabel fasst eine Fensterlänge in Minuten zusammen, etwa zu "5h" oder "1w".
func spanLabel(mins int64) string {
	for _, u := range []struct {
		mins int64
		unit string
	}{{7 * 24 * 60, "w"}, {24 * 60, "d"}, {60, "h"}, {1, "m"}} {
		if n := mins / u.mins; n > 0 && mins%u.mins == 0 {
			return strconv.FormatInt(n, 10) + u.unit
		}
	}
	return ""
}

// usageClient folgt keinen Weiterleitungen, damit Tokens nur ans Ziel gehen.
var usageClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// usageGet liest JSON von einer festen Adresse. denied gilt bei Status 401.
func usageGet(ctx context.Context, url, authorization string, denied reason, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errAnswer
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("User-Agent", "LilDashBoard/"+version)
	switch req.URL.Host {
	case "api.anthropic.com":
		req.Header.Set("Anthropic-Beta", "oauth-2025-04-20") // sonst gilt das OAuth-Token nicht
	case "api.z.ai":
		req.Header.Set("Accept-Language", "en-US,en")
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := usageClient.Do(req)
	if err != nil {
		return reason{failure(err), true}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return denied
	case http.StatusTooManyRequests:
		return reason{"busy", true}
	default:
		return reason{"http:" + strconv.Itoa(resp.StatusCode), true}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out) != nil {
		return errAnswer
	}
	return nil
}

// claudeUsage fragt dieselbe Adresse wie /usage in Claude Code, mit cedar_ember
// liefert sie auch den Stand der manuellen Resets (/limit-reset). Das ist ein
// reiner Lesezugriff, eingelöst wird über eine andere Adresse. Die Anmeldung
// wird nur gelesen: Erneuern darf sie allein Claude Code, sonst würde dessen
// eigenes Token ungültig.
func claudeUsage(ctx context.Context, file string) (usageData, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return usageData{}, errNoLogin
	} else if err != nil {
		return usageData{}, reason{code: "unreadable"}
	}
	var login struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"`
			Plan        string `json:"subscriptionType"`
			Tier        string `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(raw, &login) != nil || login.OAuth.AccessToken == "" {
		return usageData{}, errNoLogin
	}
	d := usageData{Plan: planName(login.OAuth.Plan)}
	if times, ok := strings.CutPrefix(login.OAuth.Tier, "default_claude_max_"); ok && d.Plan == "Max" {
		d.Plan = strings.TrimSpace("Max " + planName(times)) // "20x"
	}
	if login.OAuth.ExpiresAt <= time.Now().UnixMilli() {
		return d, errExpired
	}
	type window struct {
		Utilization *num       `json:"utilization"`
		ResetsAt    *time.Time `json:"resets_at"`
	}
	var res struct {
		FiveHour *window         `json:"five_hour"`
		SevenDay *window         `json:"seven_day"`
		Resets   json.RawMessage `json:"cedar_ember"`
	}
	if err := usageGet(ctx, "https://api.anthropic.com/api/oauth/usage?cedar_ember=1&skip_spend=1", "Bearer "+login.OAuth.AccessToken, errExpired, &res); err != nil {
		return d, err
	}
	read := func(label string, w *window) usageWindow {
		out := missing(label, notReported)
		if w != nil && w.Utilization != nil {
			out.Used, out.Note = *w.Utilization, ""
		}
		if w != nil && w.ResetsAt != nil {
			out.Reset = w.ResetsAt.UnixMilli()
		}
		return out
	}
	d.Windows = []usageWindow{read("5h", res.FiveHour), read("7d", res.SevenDay)}
	var resets *claudeResets
	if json.Unmarshal(res.Resets, &resets) != nil {
		resets = nil // ändert sich dieser Teil, gelten die Fenster trotzdem
	}
	d.Resets = resets.count(time.Now())
	return d, nil
}

// claudeResets ist der Stand der manuellen Resets. Anthropic gibt ihn nicht
// jedem Programm, dann steht der Grund in Reason und die Zahl bleibt unbekannt.
type claudeResets struct {
	Eligible bool   `json:"eligible"`
	Reason   string `json:"ineligible_reason"`
	Grants   []struct {
		Left   num        `json:"resets_left"`
		Ends   *time.Time `json:"ends_at"`
		Paused bool       `json:"paused"`
	} `json:"grants"`
}

// count zählt wie Claude Code nur Resets, die weder pausiert noch abgelaufen sind.
func (c *claudeResets) count(now time.Time) *usageResets {
	switch {
	case c == nil:
		return &usageResets{Count: none, Note: notReported}
	case c.Eligible || c.Reason == "no_grant":
	case c.Reason == "surface" || c.Reason == "cli_version":
		return &usageResets{Count: none, Note: "claudeonly"}
	case c.Reason == "tier" || c.Reason == "seat":
		return &usageResets{Count: none, Note: "notinplan"}
	default:
		return &usageResets{Count: none, Note: notReported}
	}
	out := &usageResets{}
	for _, g := range c.Grants {
		if g.Left <= 0 || g.Paused || g.Ends != nil && !g.Ends.After(now) {
			continue
		}
		out.Count += g.Left
		if g.Ends != nil {
			out.expire(g.Ends.UnixMilli())
		}
	}
	return out
}

// zaiUsage liest das Kontingent wie das GLM-Coding-Plan-Plugin. Der inoffizielle
// Endpunkt erwartet den Key direkt im Authorization-Header, ohne "Bearer ".
func zaiUsage(ctx context.Context, file string) (usageData, error) {
	key := readString(file)
	if key == "" {
		return usageData{}, reason{code: "nokey"}
	}
	var res zaiLimits
	if err := usageGet(ctx, "https://api.z.ai/api/monitor/usage/quota/limit", key, reason{code: "badkey"}, &res); err != nil {
		return usageData{}, err
	}
	return res.data()
}

type zaiLimits struct {
	Code    int  `json:"code"`
	Success bool `json:"success"`
	Data    struct {
		Level  string `json:"level"`
		Limits []struct {
			Type       string          `json:"type"`
			Unit       int             `json:"unit"`
			Number     int             `json:"number"`
			Percentage *num            `json:"percentage"`
			NextReset  json.RawMessage `json:"nextResetTime"`
		} `json:"limits"`
	} `json:"data"`
}

func zaiWindows(note string) usageData {
	return usageData{Windows: []usageWindow{missing("5h", note), missing("1w", note)}}
}

func (res zaiLimits) data() (usageData, error) {
	// Auch HTTP 200 kann einen Fehler enthalten. Freitext bleibt beim Anbieter.
	switch res.Code {
	case 401, 403:
		return usageData{}, reason{code: "badkey"}
	case 429:
		return usageData{}, reason{"busy", true}
	case 0:
		return usageData{}, errAnswer
	}
	if !res.Success || res.Code != 200 {
		return usageData{}, reason{"error:Z.AI", true}
	}
	if res.Data.Limits == nil {
		return usageData{}, errAnswer
	}
	d := zaiWindows(notReported)
	switch level := strings.ToLower(res.Data.Level); level {
	case "lite", "pro", "max":
		d.Plan = planName(level)
	}
	for _, l := range res.Data.Limits {
		if l.Type != "CREDIT_LIMIT" && l.Type != "TOKENS_LIMIT" {
			continue // insbesondere kein monatliches MCP-Kontingent
		}
		var w *usageWindow
		switch {
		case l.Unit == 3 && l.Number == 5:
			w = &d.Windows[0]
		case l.Unit == 6 && (l.Number == 1 || l.Number == 7):
			w = &d.Windows[1]
		default:
			continue
		}
		if l.Percentage == nil || *l.Percentage < 0 || *l.Percentage > 100 {
			continue
		}
		w.Used, w.Note = *l.Percentage, ""
		// Millisekunden seit 1970, vor dem ersten Verbrauch teils leer.
		var ms int64
		if json.Unmarshal(l.NextReset, &ms) == nil && ms > 0 {
			w.Reset = ms
		}
	}
	if !d.Windows[0].Used.ok() && !d.Windows[1].Used.ok() {
		return d, reason{code: "nolimits"} // u. a. bei leerer Liste im Team-Plan
	}
	return d, nil
}

// openRouterUsage liest Ausgaben und Limit des Keys, alle Beträge in USD.
func openRouterUsage(ctx context.Context, file string) (usageData, error) {
	key := readString(file)
	if key == "" {
		return usageData{}, reason{code: "nokey"}
	}
	var res struct {
		Data *struct {
			Usage   *num   `json:"usage"`
			Daily   *num   `json:"usage_daily"`
			Weekly  *num   `json:"usage_weekly"`
			Monthly *num   `json:"usage_monthly"`
			Limit   *num   `json:"limit"`
			Left    *num   `json:"limit_remaining"`
			Reset   string `json:"limit_reset"`
		} `json:"data"`
	}
	if err := usageGet(ctx, "https://openrouter.ai/api/v1/key", "Bearer "+key, reason{code: "badkey"}, &res); err != nil {
		return usageData{}, err
	}
	d := res.Data
	if d == nil || d.Usage == nil {
		return usageData{}, errAnswer
	}
	value := func(v *num) num {
		if v == nil {
			return none
		}
		return *v
	}
	c := &usageCredit{Day: value(d.Daily), Week: value(d.Weekly), Month: value(d.Monthly), Total: value(d.Usage),
		Limit: value(d.Limit), Left: value(d.Left)}
	if d.Reset == "" && d.Limit == nil {
		d.Reset = "weekly" // ohne Limit zählt, wann der Wochenbetrag neu beginnt
	}
	// Laut OpenRouter beginnen Tag, Woche (montags) und Monat um 0 Uhr UTC.
	now := time.Now().UTC()
	year, month, day := now.Date()
	var next time.Time
	switch d.Reset {
	case "daily":
		c.Period, next = "day", time.Date(year, month, day+1, 0, 0, 0, 0, time.UTC)
	case "weekly":
		c.Period, next = "week", time.Date(year, month, day+7-(int(now.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
	case "monthly":
		c.Period, next = "month", time.Date(year, month+1, 1, 0, 0, 0, 0, time.UTC)
	default:
		return usageData{Credit: c}, nil
	}
	c.Reset = next.UnixMilli()
	return usageData{Credit: c}, nil
}
