package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestChatMono(t *testing.T) {
	glyphs, _ := dotGlyphs()
	mono := monoGlyphs(glyphs)
	for c := ' '; c <= '~'; c++ {
		if mono[c] == nil || mono[c].width != 5 {
			t.Errorf("%q needs one code cell", c)
		}
	}
	for _, lang := range []string{"ja", "zh"} {
		for c, g := range hanGlyphs(lang) {
			if g.width+1 != 2*(mono[' '].width+1) {
				t.Errorf("%q needs two code cells", c)
			}
		}
	}
}

// Jede Sprache braucht dieselben Schlüssel und Platzhalter, und jedes Zeichen
// muss es als Punktzeichen geben.
func TestLanguages(t *testing.T) {
	slots := func(text string) []string {
		forms := strings.Split(text, "|")
		found := regexp.MustCompile(`\{\w+\}`).FindAllString(forms[len(forms)-1], -1)
		slices.Sort(found)
		return found
	}
	english := langWords("en")
	for _, code := range languages {
		words, used := langWords(code), map[rune]bool{}
		glyphs, _ := dotGlyphs()
		han := map[rune]*dotGlyph{}
		switch code {
		case "zh":
			han = hanGlyphs("zh")
		case "ja":
			han = hanGlyphs("ja")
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
			if c < 0x2e80 && !strings.Contains(pageScript(), "'"+string(c)+"': '") {
				t.Errorf("%s: %q fehlt in GLYPHS", code, c)
			}
		}
	}
}
