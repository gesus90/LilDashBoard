package main

import (
	_ "embed"
	"encoding/base64"
	"net/http"
	"strings"
)

var (
	//go:embed terminal/xterm-6.0.0.js
	xtermJS string
	//go:embed terminal/addon-fit-0.11.0.js
	fitJS string
	//go:embed terminal/xterm-6.0.0.css
	xtermCSS string
	//go:embed licenses/xterm.txt
	xtermLicense string
	//go:embed licenses/xterm-addon-fit.txt
	fitLicense string
	//go:embed terminal/terminal.css
	terminalCSS string
	//go:embed terminal/terminal.js
	terminalJS string
	//go:embed terminal/live.js
	terminalLive string
	//go:embed terminal/demo.js
	terminalDemo string
	//go:embed terminal/login.html
	terminalLogin string
	//go:embed terminal/keys.html
	terminalKeys string
	//go:embed terminal/session.html
	terminalSession string
)

const terminalNav = `<a href="#terminal" data-t-tip="terminal"><i class="ic" aria-hidden="true">/*prompt*/</i><span data-t="terminal"></span></a>
`

func terminalHTML(demo bool) string {
	login, screen := terminalLogin, `<iframe id="term-screen" title="SSH"></iframe>`
	actions := `<button type="button" id="term-sessions-btn" aria-haspopup="dialog"></button>` +
		`<button type="button" id="term-duration-btn" aria-haspopup="dialog" data-t-label="chat.duration"></button>` +
		`<button type="button" id="term-end" data-t="term.end"></button>` +
		`<button type="button" id="term-logout" data-t="term.logout"></button>`
	dialogs := `<dialog id="term-sessions-dialog" class="term-dialog" data-t-label="chat.sessions">` +
		`<div class="term-dialog-head"><b data-t="chat.sessions"></b><button type="button" class="term-x" data-t-label="chat.close">×</button></div>` +
		`<div id="term-dialog-list"></div>` +
		`<div class="term-dialog-actions"><button type="button" id="term-new" data-t="term.new"></button></div>` +
		`</dialog>` +
		`<dialog id="term-duration-dialog" class="term-dialog" data-t-label="chat.duration">` +
		`<div class="term-dialog-head"><b data-t="chat.duration"></b><button type="button" class="term-x" data-t-label="chat.close">×</button></div>` +
		`<p data-t="chat.durationHint"></p>` +
		`<form id="term-days-form" autocomplete="off"><div class="term-days-row">` +
		`<input id="term-days" type="number" min="0" max="365" step="1" inputmode="numeric" required data-t-label="chat.duration">` +
		`<span data-t="chat.days"></span><button type="submit" id="term-days-save" data-t="chat.save"></button></div>` +
		`<div class="term-presets" id="term-presets"></div></form>` +
		`<small id="term-duration-expiry"></small>` +
		`<p id="term-duration-note" role="status"></p>` +
		`<small data-t="term.restart"></small><a href="#settings" data-t="devices.title"></a></dialog>`
	if demo {
		actions = `<button type="button" id="term-duration-btn" aria-haspopup="dialog" data-t-label="chat.duration"></button>`
		dialogs = `<dialog id="term-duration-dialog" class="term-dialog" data-t-label="chat.duration">` +
			`<div class="term-dialog-head"><b data-t="chat.duration"></b><button type="button" class="term-x" data-t-label="chat.close">×</button></div>` +
			`<p data-t="chat.durationHint"></p>` +
			`<form id="term-days-form" autocomplete="off"><div class="term-days-row">` +
			`<input id="term-days" type="number" min="0" max="365" step="1" inputmode="numeric" required data-t-label="chat.duration">` +
			`<span data-t="chat.days"></span><button type="submit" id="term-days-save" data-t="chat.save"></button></div>` +
			`<div class="term-presets" id="term-presets"></div></form>` +
			`<small id="term-duration-expiry"></small>` +
			`<p id="term-duration-note" role="status"></p>` +
			`<small data-t="term.restart"></small><a href="#settings" data-t="devices.title"></a></dialog>`
		login, screen = "", `<div id="term-screen"></div>`
	}
	return `<div id="terminal" hidden>` + login + strings.NewReplacer("/*SCREEN*/", screen, "/*DISCONNECT*/", actions, "/*KEYS*/", terminalKeys).Replace(terminalSession) + dialogs + "</div>\n"
}

func terminalScript(demo bool) string {
	session := terminalLive
	if demo {
		session = terminalDemo
	}
	return strings.Replace(terminalJS, "/*SESSION*/", session, 1)
}

func terminalAssets() (css, js string) {
	// In der Konsole haben auch Leerzeichen und schmale Zeichen dieselbe Breite.
	glyphs, _ := dotGlyphs()
	for c, g := range glyphs {
		if g.width > 5 {
			delete(glyphs, c)
			continue
		}
		for i := range g.dots {
			g.dots[i][0] += (5 - g.width) / 2
		}
		g.width = 5
	}
	font := base64.StdEncoding.EncodeToString(dotFont("LilTTY", "", glyphs))
	css = xtermCSS + "\n@font-face{font-family:LilTTY;src:url(data:font/woff;base64," + font + ") format('woff')}"
	js = "/*!\n" + xtermLicense + "\n" + fitLicense + "\n*/\n" + xtermJS + "\n" + fitJS + "\n"
	return css, js
}

// Nur der Renderer braucht dynamisches CSS. Das Dashboard behält seine Hashes.
// Das eingebettete Dokument selbst darf keine Verbindungen aufbauen.
func (s *terminalServer) renderer() http.Handler {
	css, js := terminalAssets()
	csp := "default-src 'none'; font-src data:; style-src 'unsafe-inline'; script-src " + cspHash(js) +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	page := []byte(`<!doctype html><meta charset="utf-8"><title>SSH</title><style>` + css +
		`html,body{height:100%;margin:0;overflow:hidden}</style><script>` + js + `</script><body></body>`)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.peer(r); !ok {
			http.Error(w, "terminal unavailable", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		w.Write(page)
	})
}
