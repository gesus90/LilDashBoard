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
	disconnect := `<button type="button" id="term-close" data-t="term.close"></button>`
	if demo {
		disconnect = ""
		login, screen = "", `<div id="term-screen"></div>`
	}
	return `<div id="terminal" hidden>` + login + strings.NewReplacer("/*SCREEN*/", screen, "/*DISCONNECT*/", disconnect, "/*KEYS*/", terminalKeys).Replace(terminalSession) + "</div>\n"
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
