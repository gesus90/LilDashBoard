package main

import (
	"encoding/json"
	"html"
	"maps"
	"slices"
	"strings"
)

// languages ist die Reihenfolge in den Einstellungen. Jede Sprache ist eine Datei
// lang/<Kürzel>.json mit denselben Schlüsseln. In geschweiften Klammern stehen
// Platzhalter, vor einem "|" die Form für genau eins.
var languages = []string{"de", "en", "zh", "ja", "es", "fr", "pt", "it"}

func langWords(code string) (words map[string]string) {
	if err := json.Unmarshal([]byte(asset("lang/"+code+".json")), &words); err != nil {
		panic(err)
	}
	return words
}

// texts sind alle Sprachen für die Seite. Die Schlüssel stehen darin nur einmal, die Texte
// jeder Sprache in derselben Reihenfolge.
type texts struct {
	Keys  []string   `json:"keys"`
	Codes []string   `json:"codes"`
	Words [][]string `json:"words"`
}

func pageTexts() texts {
	out := texts{Keys: slices.Sorted(maps.Keys(langWords("en"))), Codes: languages}
	for _, code := range languages {
		words, list := langWords(code), []string{}
		for _, key := range out.Keys {
			list = append(list, words[key])
		}
		out.Words = append(out.Words, list)
	}
	return out
}

// scriptJSON schreibt einen Wert so, dass er auch in einem Skript der Seite stehen darf.
func scriptJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// noscriptHTML ist der Hinweis ohne JavaScript, also ohne erkannte Sprache.
func noscriptHTML() string {
	var out strings.Builder
	for _, code := range languages {
		out.WriteString(`<p lang="` + code + `">` + html.EscapeString(langWords(code)["noscript"]) + "</p>")
	}
	return out.String()
}

// Chinesische und japanische Zeichen im Format der Punktschrift, elf mal elf Punkte groß. Es
// sind nur die, die in den Sprachdateien vorkommen, siehe fonts/update.go. Dieselben Zeichen
// sehen in beiden Sprachen teils verschieden aus.
const (
	licenseFile = "OFL.txt"
	hanNote     = "Based on Fusion Pixel Font, Copyright (c) 2022, TakWolf (https://takwolf.com). SIL Open Font License 1.1, https://openfontlicense.org"
)

// hanGlyphs liest die Tabelle einer Sprache. Die elf Reihen liegen mittig zu den
// Großbuchstaben der eigenen Schrift und füllen genau deren Zeilenhöhe.
func hanGlyphs(code string) map[rune]*dotGlyph {
	glyphs := map[rune]*dotGlyph{}
	dotTable(code, func(name string, rows []string) { glyphs[[]rune(name)[0]] = newDotGlyph(rows, -2) })
	return glyphs
}
