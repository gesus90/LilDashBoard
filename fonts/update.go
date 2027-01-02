//go:build ignore

// Schreibt zh.txt und ja.txt neu: genau die Zeichen, die in den Sprachdateien
// vorkommen und die eigene Punktschrift nicht hat. Nötig nach jeder Änderung an
// lang/zh.json oder lang/ja.json, "go test" meldet fehlende Zeichen.
//
//	go run fonts/update.go <Ordner>
//
// Der Ordner enthält die entpackte Datei fusion-pixel-font-12px-proportional-bdf
// von https://github.com/TakWolf/fusion-pixel-font/releases
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Ein Zeichen füllt elf mal elf Punkte, die unterste Reihe liegt unter der Grundlinie.
const cell, below = 11, 1

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("Aufruf: go run fonts/update.go <Ordner mit den BDF-Dateien>")
	}
	for lang, font := range map[string]string{"zh": "zh_hans", "ja": "ja"} {
		if err := update(lang, filepath.Join(os.Args[1], "fusion-pixel-12px-proportional-"+font+".bdf")); err != nil {
			log.Fatal(lang, ": ", err)
		}
	}
}

func update(lang, font string) error {
	raw, err := os.ReadFile("lang/" + lang + ".json")
	if err != nil {
		return err
	}
	var words map[string]string
	if err := json.Unmarshal(raw, &words); err != nil {
		return err
	}
	wanted := map[rune]bool{}
	for _, text := range words {
		for _, c := range text {
			if c >= 0x2e80 { // davor liegt alles, was die eigene Schrift abdeckt
				wanted[c] = true
			}
		}
	}
	lines, err := glyphs(font, wanted)
	if err != nil {
		return err
	}
	if len(lines) != len(wanted) {
		return fmt.Errorf("%d von %d Zeichen gefunden", len(lines), len(wanted))
	}
	sort.Strings(lines)
	return os.WriteFile("fonts/"+lang+".txt", []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// glyphs liest die gesuchten Zeichen aus einer BDF-Datei, eine Zeile je Zeichen
// im Format von chars.txt.
func glyphs(path string, wanted map[rune]bool) (lines []string, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var c rune
	var advance, width, height, left, bottom, row int
	var rows [cell][cell]byte
	bitmap := false
	for in := bufio.NewScanner(file); in.Scan(); {
		f := strings.Fields(in.Text())
		if len(f) == 0 {
			continue
		}
		num := func(i int) int { n, _ := strconv.Atoi(f[i]); return n }
		switch {
		case f[0] == "ENCODING":
			c = rune(num(1))
		case f[0] == "DWIDTH":
			advance = num(1)
		case f[0] == "BBX":
			width, height, left, bottom = num(1), num(2), num(3), num(4)
		case f[0] == "BITMAP":
			bitmap, row = wanted[c], cell-below-bottom-height
			rows = [cell][cell]byte{}
			if bitmap && (advance != cell+1 || left < 0 || left+width > cell || row < 0 || row+height > cell) {
				return nil, fmt.Errorf("%c passt nicht ins Raster", c)
			}
		case f[0] == "ENDCHAR" && bitmap:
			bitmap = false
			line := string(c)
			for _, r := range rows {
				line += " "
				for _, dot := range r {
					line += string(".#"[dot])
				}
			}
			lines = append(lines, line)
		case bitmap:
			bits, err := strconv.ParseUint(f[0], 16, 64)
			if err != nil {
				return nil, err
			}
			for x := range width {
				rows[row][left+x] = byte(bits >> (4*len(f[0]) - 1 - x) & 1)
			}
			row++
		}
	}
	return lines, nil
}
