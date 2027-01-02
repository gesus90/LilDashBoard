package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// writeDemo schreibt die Oberfläche als statische Seite, die ohne Server läuft. Es
// wird nichts gemessen oder abgefragt: Alle Werte erfindet web/demo.js im Browser.
// Dieselbe Programmversion schreibt immer genau dieselben Dateien.
func writeDemo(dir string) error {
	page, _ := demoPage()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"index.html": page, licenseFile: []byte(asset("fonts/" + licenseFile))} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	fmt.Println("Demo written to " + filepath.Join(dir, "index.html"))
	return nil
}
