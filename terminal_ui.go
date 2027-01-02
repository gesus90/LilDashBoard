package main

import (
	"encoding/base64"
	"net/http"
	"strings"
)

const terminalNav = `<a href="#terminal" data-t-tip="terminal"><i class="ic" aria-hidden="true">/*prompt*/</i><span data-t="terminal"></span></a>
`

// terminalPage ist die Ansicht. In der Demo fehlt alles, was es nur mit echten Sitzungen gibt.
func terminalPage(demo bool) (html, js string) {
	login, dialogs, screen := asset("terminal/login.html"), asset("terminal/sessions.html"), `<iframe id="term-screen" title="SSH"></iframe>`
	before, after, session := `<button type="button" id="term-sessions-btn" aria-haspopup="dialog"></button>`,
		`<button type="button" id="term-end" data-t="term.end"></button><button type="button" id="term-logout" data-t="term.logout"></button>`, "terminal/live.js"
	if demo {
		login, dialogs, screen = "", "", `<div id="term-screen"></div>`
		before, after, session = "", "", "terminal/demo.js"
	}
	bar := strings.NewReplacer("/*SCREEN*/", screen, "/*SESSIONS*/", before, "/*END*/", after).Replace(asset("terminal/session.html"))
	return `<div id="terminal" hidden>` + login + bar + dialogs + durationHTML("term") + "</div>\n",
		strings.Replace(asset("terminal/terminal.js"), "/*SESSION*/", asset(session), 1)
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
	css = asset("terminal/xterm-6.0.0.css") + "\n@font-face{font-family:LilTTY;src:url(data:font/woff;base64," + font + ") format('woff')}"
	js = "/*!\n" + asset("licenses/xterm.txt") + "\n" + asset("licenses/xterm-addon-fit.txt") + "\n*/\n" +
		asset("terminal/xterm-6.0.0.js") + "\n" + asset("terminal/addon-fit-0.11.0.js") + "\n"
	return css, js
}

// Nur der Renderer braucht dynamisches CSS. Das Dashboard behält seine Hashes.
// Das eingebettete Dokument selbst darf keine Verbindungen aufbauen.
func (s *terminalServer) renderer() http.Handler {
	css, js := terminalAssets()
	csp := "default-src 'none'; font-src data:; style-src 'unsafe-inline'; script-src " + cspHash(js) +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	page := newPacked("text/html; charset=utf-8", []byte(`<!doctype html><meta charset="utf-8"><title>SSH</title><style>`+css+
		`html,body{height:100%;margin:0;overflow:hidden}</style><script>`+js+`</script><body></body>`))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.peer(r); !ok {
			http.Error(w, "terminal unavailable", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", csp)
		page.ServeHTTP(w, r)
	})
}
