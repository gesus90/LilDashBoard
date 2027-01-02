package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

// writeDemo schreibt die Oberfläche als statische Seite, die ohne Server läuft. Es
// wird nichts gemessen oder abgefragt: Alle Werte erfindet demoJS im Browser.
// Dieselbe Programmversion schreibt immer genau dieselben Dateien.
func writeDemo(dir string) error {
	page, _ := buildPage(true, false, chatDisabled)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"index.html": page, licenseFile: []byte(hanLicense)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	fmt.Println("Demo written to " + filepath.Join(dir, "index.html"))
	return nil
}

// demoJS ersetzt die API durch eine erfundene Aufnahme von drei
// Minuten im selben Format wie snapshot und processList: ruhig, ein Download, ein Rechenjob mit voller CPU und viel RAM,
// Ergebnis schreiben und hochladen, wieder ruhig. Alle Kurven sind über die Länge der
// Schleife periodisch, deshalb gibt es an ihrem Ende keinen Sprung. Welches Bild
// gerade läuft, hängt nur von der Uhrzeit ab, darum passen Verlauf und aktuelle Werte
// auch nach dem Neuladen zusammen.
//
//go:embed web/demo.js
var demoJS string
