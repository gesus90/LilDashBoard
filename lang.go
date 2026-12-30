package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"html"
	"strings"
)

// Jede Sprache ist eine Datei lang/<Kürzel>.json mit denselben Schlüsseln. In
// geschweiften Klammern stehen Platzhalter, vor einem "|" die Form für genau eins.
//
//go:embed lang
var langFiles embed.FS

// languages ist die Reihenfolge in den Einstellungen.
var languages = []string{"de", "en", "zh", "ja", "es", "fr", "pt", "it"}

func langFile(code string) []byte {
	raw, err := langFiles.ReadFile("lang/" + code + ".json")
	if err != nil {
		panic(err) // fest eingebettet
	}
	return raw
}

// langJS liefert alle Sprachen als JavaScript-Objekt.
func langJS() string {
	var out bytes.Buffer
	for i, code := range languages {
		var text bytes.Buffer
		if err := json.Compact(&text, langFile(code)); err != nil {
			panic(err)
		}
		out.WriteString(string("{,"[min(i, 1)]) + code + ":")
		json.HTMLEscape(&out, text.Bytes())
	}
	return out.String() + "}"
}

// noscriptHTML ist der Hinweis ohne JavaScript, also ohne erkannte Sprache.
func noscriptHTML() string {
	var out strings.Builder
	for _, code := range languages {
		var words map[string]string
		if err := json.Unmarshal(langFile(code), &words); err != nil {
			panic(err)
		}
		out.WriteString(`<p lang="` + code + `">` + html.EscapeString(words["noscript"]) + "</p>")
	}
	return out.String()
}

// Chinesische und japanische Zeichen im Format von dotChars, elf mal elf Punkte
// groß. Es sind nur die, die in den Sprachdateien vorkommen, siehe fonts/update.go.
// Dieselben Zeichen sehen in beiden Sprachen teils verschieden aus.
var (
	//go:embed fonts/zh.txt
	hanZH string
	//go:embed fonts/ja.txt
	hanJA string
	//go:embed fonts/OFL.txt
	hanLicense string
)

const (
	licenseFile = "OFL.txt"
	hanNote     = "Based on Fusion Pixel Font, Copyright (c) 2022, TakWolf (https://takwolf.com). SIL Open Font License 1.1, https://openfontlicense.org"
)

// hanGlyphs liest eine Tabelle. Die elf Reihen liegen mittig zu den Großbuchstaben
// der eigenen Schrift und füllen genau deren Zeilenhöhe.
func hanGlyphs(table string) map[rune]*dotGlyph {
	glyphs := map[rune]*dotGlyph{}
	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		f := strings.Fields(line)
		g := &dotGlyph{}
		g.draw(f[1:], 0, -2)
		glyphs[[]rune(f[0])[0]] = g
	}
	return glyphs
}
