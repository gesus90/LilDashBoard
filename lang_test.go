package main

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Jede Sprache braucht dieselben Schlüssel und Platzhalter, und jedes Zeichen
// muss es als Punktzeichen geben.
func TestLanguages(t *testing.T) {
	read := func(code string) (words map[string]string) {
		if err := json.Unmarshal(langFile(code), &words); err != nil {
			t.Fatal(code, err)
		}
		return words
	}
	slots := func(text string) []string {
		forms := strings.Split(text, "|")
		found := regexp.MustCompile(`\{\w+\}`).FindAllString(forms[len(forms)-1], -1)
		slices.Sort(found)
		return found
	}
	english := read("en")
	for _, code := range languages {
		words, used := read(code), map[rune]bool{}
		glyphs, _ := dotGlyphs()
		han := map[rune]*dotGlyph{}
		switch code {
		case "zh":
			han = hanGlyphs(hanZH)
		case "ja":
			han = hanGlyphs(hanJA)
		}
		maps.Copy(glyphs, han)
		if len(words) != len(english) {
			t.Errorf("%s: %d Texte, en hat %d", code, len(words), len(english))
		}
		for key, text := range words {
			if _, ok := english[key]; !ok {
				t.Errorf("%s: %s fehlt in en", code, key)
			} else if !slices.Equal(slots(text), slots(english[key])) {
				t.Errorf("%s: %s: andere Platzhalter als en", code, key)
			}
			for _, c := range text {
				used[c] = true
				if glyphs[c] == nil && c != '\u00ad' && c != '\u200b' { // unsichtbare Umbruchstellen
					t.Errorf("%s: %s: Punktzeichen für %q fehlt, siehe fonts/update.go", code, key, c)
				}
			}
		}
		for c := range han {
			if !used[c] {
				t.Errorf("%s: %q wird nicht gebraucht, siehe fonts/update.go", code, c)
			}
		}
		// Die Laufzeit erscheint in doppelten Punktreihen aus GLYPHS.
		for _, c := range regexp.MustCompile(`\{\w+\}`).ReplaceAllString(words["uptime.value"], "") {
			if c < 0x2e80 && !strings.Contains(scriptJS(), "'"+string(c)+"': '") {
				t.Errorf("%s: %q fehlt in GLYPHS", code, c)
			}
		}
	}
}
