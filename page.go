package main

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"html"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
)

//go:embed web chat terminal lang fonts/*.txt brand/opencode.svg licenses/xterm.txt licenses/xterm-addon-fit.txt
var assets embed.FS

// asset liest eine eingebettete Datei.
func asset(name string) string {
	raw, err := assets.ReadFile(name)
	if err != nil {
		panic(err) // fest eingebettet
	}
	return string(raw)
}

// pageScript ist das JavaScript der Seite. Alle Teile stehen in derselben Funktion, main.js
// startet sie zuletzt.
func pageScript() string {
	js := "'use strict';\n(function () {\n"
	for _, name := range []string{"base", "draw", "synchro", "overview", "system", "processes", "drives", "usage", "duration", "settings", "main"} {
		js += asset("web/" + name + ".js")
	}
	return js + "})();\n"
}

var (
	styleComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	codeComment  = regexp.MustCompile(`(?m)^[ \t]*//.*\n`)
	indentation  = regexp.MustCompile(`(?m)^\s+`)
)

// Kommentare und Einrückungen braucht nur, wer die Dateien liest. Kein eigenes CSS oder
// JavaScript hat Zeichenketten über mehrere Zeilen.
func slimCSS(css string) string {
	return indentation.ReplaceAllString(styleComment.ReplaceAllString(css, ""), "")
}
func slimJS(js string) string {
	return indentation.ReplaceAllString(codeComment.ReplaceAllString(js, ""), "")
}

func cspHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// pageParts sind Platzhalter und Inhalte, die in jeder Seite gleich sind. Die Schriften gut zu
// packen dauert, deshalb entstehen sie nur einmal.
var pageParts = sync.OnceValue(func() []string {
	font := func(family, note string, glyphs map[rune]*dotGlyph) string {
		return "data:font/woff;base64," + base64.StdEncoding.EncodeToString(dotFont(family, note, glyphs))
	}
	glyphs, icons := dotGlyphs()
	return append(append(icons, logoSVGs()...), "/*VERSION*/", html.EscapeString(version), "/*NOSCRIPT*/", noscriptHTML(), "/*TEXTS*/", scriptJSON(pageTexts()),
		"/*FONT*/", font("LilDots", "", glyphs), "/*FONT-ZH*/", font("LilDotsZH", hanNote, hanGlyphs("zh")), "/*FONT-JA*/", font("LilDotsJA", hanNote, hanGlyphs("ja")),
		"/*FONT-MONO*/", font("LilDotsMono", "", monoGlyphs(glyphs)),
		"/*LOGO-LIGHT*/", logoURI(logoLight, 1), "/*LOGO-DARK*/", logoURI(logoDark, 1),
		"/*ICON-LIGHT*/", logoURI(logoLight, faviconGrow), "/*ICON-DARK*/", logoURI(logoDark, faviconGrow))
})

// pageOptions sagt, was die Seite anbietet.
type pageOptions struct {
	demo     bool // statischer Export, in dem demo.js statt des Servers die Werte liefert
	terminal bool
	chat     chatMode
	settings bool   // geteilte Einstellungen
	log      string // Protokoll und Geräte: "live", "blocked" (nicht über diese Adresse) oder "disabled"
}

// buildPage setzt die Seite zusammen, dazu die Richtlinie, was sie laden darf: nur
// genau dieses CSS und JavaScript, nichts von außen.
func buildPage(o pageOptions) (page []byte, csp string) {
	api := map[string]string{}
	if o.settings {
		api["settings"] = "api/settings"
	}
	if o.log == "live" {
		api["log"], api["session"], api["devices"] = "api/log", "api/session", "api/devices"
	}
	fill := strings.NewReplacer(append(slices.Clone(pageParts()), "/*API*/", scriptJSON(api), "/*LOG-STATE*/", scriptJSON(o.log))...)

	chatHTML, chatJS := chatPage(o.chat, o.demo)
	parts := []string{"<!--CHAT-->", chatHTML, "/*CHAT-CODE*/", chatJS}
	css, frame := asset("web/style.css")+asset("chat/chat.css"), ""
	if o.terminal {
		terminalHTML, terminalJS := terminalPage(o.demo)
		parts = append(parts, "<!--TERMINAL-NAV-->", terminalNav, "<!--TERMINAL-->", terminalHTML, "/*TERMINAL-CODE*/", terminalJS)
		css, frame = css+asset("terminal/terminal.css"), "; frame-src 'self'"
	}
	insert := strings.NewReplacer(parts...)
	js := slimJS(fill.Replace(insert.Replace(pageScript())))
	css = slimCSS(fill.Replace(css + asset("web/themes.css") + asset("web/synchro.css")))
	base := fill.Replace(insert.Replace(asset("web/page.html")))

	media := ""
	if o.chat == chatLive && !o.demo {
		media = " 'self'; media-src 'self'"
		frame = "; frame-src 'self'"
	}
	policy := func(connect, style, script string) string {
		return "default-src 'none'; connect-src " + connect + "; img-src data:" + media + "; font-src data:; style-src " + style +
			"; script-src " + script + "; base-uri 'none'; form-action 'none'"
	}
	head := ""
	if o.demo {
		// Die netzlose Demo bleibt auch direkt vom Dateisystem aus benutzbar.
		// xterm.js erzeugt beim Zeichnen dynamische Styles für Farbe und Größe.
		ttyCSS, ttyJS := terminalAssets()
		css, js = css+ttyCSS, ttyJS+"\n"+js
		values := slimJS(asset("web/demo.js"))
		csp = policy("'none'", "'unsafe-inline'", cspHash(values)+" "+cspHash(js))
		head = `<meta http-equiv="Content-Security-Policy" content="` + csp + "\">\n<script>" + values + "</script>\n"
	} else {
		csp = policy("'self'", cspHash(css), cspHash(js)) + frame + "; frame-ancestors 'none'" // gilt nur als HTTP-Header
	}
	return []byte(strings.NewReplacer("/*HEAD*/", head, "/*CSS*/", css, "/*JS*/", js).Replace(base)), csp
}

func demoPage() (page []byte, csp string) {
	return buildPage(pageOptions{demo: true, terminal: true, chat: chatLive, log: "disabled"})
}

// logoColors sind die Logofarben eines Farbschemas, abgestimmt auf web/style.css.
type logoColors struct {
	load [5]string // --g1 bis --g5
	rest string    // Ringteil ohne Last
	hand string    // Zeiger und Nabe
	core string    // Nabenkern
}

var (
	logoLight = logoColors{[5]string{"#0e9149", "#4f8f14", "#b08800", "#d95d00", "#c90c2c"}, "#46a983", "#07291c", "#178260"}
	logoDark  = logoColors{[5]string{"#2ed573", "#86dc4c", "#efd832", "#ff922b", "#ff2e44"}, "#2b8e6a", "#ffffff", "#3fd6a0"}
)

// In Originalgröße sind die Punkte als Favicon bei 16 und 32 px zu dünn.
const faviconGrow = 1.4

// logoMix liefert die Lastfarbe an der Stelle t von 0 bis 1.
func logoMix(load [5]string, t float64) string {
	i := min(3, int(t*4))
	f := t*4 - float64(i)
	var a, b [3]int
	fmt.Sscanf(load[i], "#%02x%02x%02x", &a[0], &a[1], &a[2])
	fmt.Sscanf(load[i+1], "#%02x%02x%02x", &b[0], &b[1], &b[2])
	for k := range a {
		a[k] = int(math.Round(float64(a[k]) + f*float64(b[k]-a[k])))
	}
	return fmt.Sprintf("#%02x%02x%02x", a[0], a[1], a[2])
}

// logoURI ist der Punkt-Tacho als SVG, außen herum transparent. Winkel laufen im
// Uhrzeigersinn ab rechts, die Last von 135° über 210° bis zum Zeiger.
// grow vergrößert nur die Punkte, nicht die Form.
func logoURI(c logoColors, grow float64) string {
	var s strings.Builder
	s.WriteString(`<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 512 512'>`)
	dot := func(r, deg, size float64, color string) {
		sin, cos := math.Sincos(deg * math.Pi / 180)
		fmt.Fprintf(&s, `<circle cx='%.1f' cy='%.1f' r='%.1f' fill='%s'/>`, 256+r*cos, 256+r*sin, size*grow, color)
	}
	const size = 11.5
	for _, ring := range []struct {
		r    float64
		dots int
	}{{232, 56}, {196, 48}, {160, 40}} {
		for i := range ring.dots {
			deg := 360 * float64(i) / float64(ring.dots)
			color := c.rest
			if past := math.Mod(deg-135+360, 360); past <= 210 {
				color = logoMix(c.load, past/210)
			}
			dot(ring.r, deg, size, color)
		}
	}
	for i, r := range []float64{58, 90, 120, 148} {
		dot(r, -15, float64(13-i), c.hand)
	}
	dot(0, 0, 2.1*size, c.hand)
	dot(0, 0, size, c.core)
	s.WriteString(`</svg>`)
	return "data:image/svg+xml," + strings.NewReplacer("<", "%3C", ">", "%3E", "#", "%23", ".0'", "'").Replace(s.String())
}

// logoSVGs liefert Paare aus Platzhalter und SVG, in Seite und JavaScript /*logo-codex*/ und
// so weiter. fonts/logos.txt enthält die Anbieterlogos als Raster aus 24 x 24 Punkten. Jeder
// Punkt ist ein Strich der Länge null mit runden Enden. Codex und Z.AI nutzen die Textfarbe,
// die Verläufe von Gemini stammen aus dem Originallogo mit demselben Raster.
func logoSVGs() (pairs []string) {
	paints := map[string][]string{
		"agy":        {"#3186ff", "url(#gem-g)", "url(#gem-r)", "url(#gem-y)"},
		"codex":      {"currentColor"},
		"claude":     {"#d97757"},
		"zai":        {"currentColor"},
		"openrouter": {"#7624f4"},
	}
	fade := func(id, at, color, end string) string {
		return `<linearGradient id="` + id + `" gradientUnits="userSpaceOnUse" ` + at + `><stop stop-color="` + color +
			`"/><stop offset="` + end + `" stop-color="` + color + `" stop-opacity="0"/></linearGradient>`
	}
	dotTable("logos", func(name string, rows []string) {
		var path, s strings.Builder
		for y, row := range rows {
			for x := range row {
				if row[x] == '#' {
					fmt.Fprintf(&path, "M%d.5 %d.5h0", x, y)
				}
			}
		}
		s.WriteString(`<svg viewBox="0 0 24 24" fill="none" stroke-width=".86" stroke-linecap="round" aria-hidden="true">`)
		if name == "agy" {
			s.WriteString("<defs>" + fade("gem-g", `x1="7" y1="15.5" x2="11" y2="12"`, "#08b962", "1") +
				fade("gem-r", `x1="8" y1="5.5" x2="11.5" y2="11"`, "#f94543", "1") +
				fade("gem-y", `x1="3.5" y1="13.5" x2="17.5" y2="12"`, "#fabc12", ".46") + "</defs>")
		}
		for _, paint := range paints[name] {
			s.WriteString(`<path stroke="` + paint + `" d="` + path.String() + `"/>`)
		}
		s.WriteString("</svg>")
		pairs = append(pairs, "/*logo-"+name+"*/", s.String())
	})
	return append(pairs, "/*logo-opencode*/", strings.Join(strings.Fields(asset("brand/opencode.svg")), " "))
}
