package main

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"html"
	"math"
	"strings"
)

// Texte stehen in den Sprachdateien: data-t nennt den Schlüssel für den Inhalt,
// data-t-label den für aria-label und data-t-tip den für den Hinweis.
var (
	//go:embed web/page.html
	pageHTML string
	//go:embed web/style.css
	styleCSS string
	//go:embed web/*.js
	scripts embed.FS
)

// scriptJS ist das JavaScript der Seite. Alle Teile stehen in derselben Funktion, main.js
// startet sie zuletzt.
func scriptJS() string {
	var out strings.Builder
	out.WriteString("'use strict';\n(function () {\n")
	for _, name := range []string{"base", "draw", "overview", "system", "processes", "drives", "usage", "settings", "main"} {
		raw, err := scripts.ReadFile("web/" + name + ".js")
		if err != nil {
			panic(err) // fest eingebettet
		}
		out.Write(raw)
	}
	out.WriteString("})();\n")
	return out.String()
}

func cspHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// buildPage setzt die Seite zusammen, dazu die Richtlinie, was sie laden darf: nur
// genau dieses CSS und JavaScript, nichts von außen. In der Demo steht beides in
// der Datei, und statt des Servers liefert demoJS die Werte.
func buildPage(demo, withTerminal bool, mode chatMode) (page []byte, csp string) {
	return buildPageOpts(demo, withTerminal, mode, false, "disabled")
}

func buildPageOpts(demo, withTerminal bool, mode chatMode, settingsLive bool, logState string) (page []byte, csp string) {
	dataURI := func(mime string, data []byte) string {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	svg := func(s string) string { return dataURI("image/svg+xml", []byte(s)) }
	font := func(name, note string, glyphs map[rune]*dotGlyph) string {
		return dataURI("font/woff", dotFont(name, note, glyphs))
	}
	glyphs, icons := dotGlyphs()
	settingsAPI, logAPI, sessionAPI, devicesAPI := `''`, `''`, `''`, `''`
	if !demo && settingsLive {
		settingsAPI = `'api/settings'`
	}
	if !demo && logState == "live" {
		logAPI = `'api/log'`
		sessionAPI = `'api/session'`
		devicesAPI = `'api/devices'`
	}
	if demo {
		logState = "demo"
	}
	fill := strings.NewReplacer(append(append(icons, logoSVGs()...), "/*VERSION*/", html.EscapeString(version),
		"/*FONT*/", font("LilDots", "", glyphs), "/*FONT-ZH*/", font("LilDotsZH", hanNote, hanGlyphs(hanZH)), "/*FONT-JA*/", font("LilDotsJA", hanNote, hanGlyphs(hanJA)),
		"/*LANGS*/", langJS(), "/*NOSCRIPT*/", noscriptHTML(),
		"/*SETTINGS-API*/", settingsAPI, "/*LOG-API*/", logAPI, "/*SESSION-API*/", sessionAPI, "/*DEVICES-API*/", devicesAPI, "/*LOG-STATE*/", `'`+logState+`'`,
		"/*LOGO-LIGHT*/", svg(logoSVG(logoLight, 1)), "/*LOGO-DARK*/", svg(logoSVG(logoDark, 1)),
		"/*ICON-LIGHT*/", svg(logoSVG(logoLight, faviconGrow)), "/*ICON-DARK*/", svg(logoSVG(logoDark, faviconGrow)))...)
	base, css, js := pageHTML, styleCSS, scriptJS()
	chatHTML, chatJS := chatPage(mode, demo)
	base = strings.Replace(base, "<!--CHAT-->", chatHTML, 1)
	js = strings.Replace(js, "/*CHAT-CODE*/", chatJS, 1)
	css += chatCSS
	frame := ""
	if withTerminal || demo {
		base = strings.Replace(base, "<!--TERMINAL-NAV-->", terminalNav, 1)
		base = strings.Replace(base, "<!--TERMINAL-->", terminalHTML(demo), 1)
		css += terminalCSS
		js = strings.Replace(js, "/*TERMINAL-CODE*/", terminalScript(demo), 1)
		if !demo {
			frame = "; frame-src 'self'"
		}
	}
	css, js = fill.Replace(css), fill.Replace(js)
	head, connect, code, styles := "", "'self'", cspHash(js), cspHash(css)
	if demo {
		// Die netzlose Demo bleibt auch direkt vom Dateisystem aus benutzbar.
		// xterm.js erzeugt beim Zeichnen dynamische Styles für Farbe und Größe.
		ttyCSS, ttyJS := terminalAssets()
		css += ttyCSS
		styles = "'unsafe-inline'"
		js = ttyJS + "\n" + js
		connect, code = "'none'", cspHash(demoJS)+" "+cspHash(js)
	}
	csp = "default-src 'none'; connect-src " + connect + "; img-src data:; font-src data:; style-src " + styles +
		"; script-src " + code + "; base-uri 'none'; form-action 'none'" + frame
	if demo {
		head = `<meta http-equiv="Content-Security-Policy" content="` + csp + "\">\n<script>" + demoJS + "</script>\n"
	} else {
		csp += "; frame-ancestors 'none'" // gilt nur als HTTP-Header
	}
	page = []byte(strings.NewReplacer("/*HEAD*/", head, "/*CSS*/", css, "/*JS*/", js).Replace(fill.Replace(base)))
	return page, csp
}

// logoColors sind die Logofarben eines Farbschemas, abgestimmt auf styleCSS.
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

// logoSVG ist der Punkt-Tacho, außen herum transparent. Winkel laufen im
// Uhrzeigersinn ab rechts, die Last von 135° über 210° bis zum Zeiger.
// grow vergrößert nur die Punkte, nicht die Form.
func logoSVG(c logoColors, grow float64) string {
	var s strings.Builder
	s.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">`)
	dot := func(r, deg, size float64, color string) {
		sin, cos := math.Sincos(deg * math.Pi / 180)
		fmt.Fprintf(&s, `<circle cx="%.1f" cy="%.1f" r="%.1f" fill="%s"/>`, 256+r*cos, 256+r*sin, size*grow, color)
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
	return s.String()
}

// dotLogos sind die Anbieterlogos als Raster aus 24 x 24 Punkten, in Seite und
// JavaScript als /*logo-codex*/ und so weiter.
//
//go:embed fonts/logos.txt
var dotLogos string

//go:embed brand/opencode.svg
var openCodeLogo string

// logoSVGs liefert Paare aus Platzhalter und SVG. Jeder Punkt ist ein Strich der
// Länge null mit runden Enden. Codex und Z.AI nutzen die Textfarbe, die Verläufe von
// Gemini stammen aus dem Originallogo mit demselben 24er-Raster.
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
	dotTable(dotLogos, func(name string, rows []string) {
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
	return append(pairs, "/*logo-opencode*/", strings.Join(strings.Fields(openCodeLogo), " "))
}
