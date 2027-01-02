package report

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReport(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "values.json")
	for _, want := range []int{1, 2} { // ersetzt auch eine vorhandene Datei
		if err := Write(name, map[string]int{"n": want}); err != nil {
			t.Fatal(err)
		}
		var got struct{ N int }
		if err := Read(name, 100, &got); err != nil || got.N != want {
			t.Fatalf("got %d, %v", got.N, err)
		}
	}
	if fi, err := os.Stat(name); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatal("the server must be able to read the file", err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("left %d files", len(files))
	}
	var v any
	if Read(name, 3, &v) == nil || Read(filepath.Join(dir, "missing"), 100, &v) == nil {
		t.Error("accepted a file that is too large or missing")
	}
	if Write(name, func() {}) == nil || Write(filepath.Join(dir, "missing", "x"), 1) == nil {
		t.Error("error hidden")
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("left %d files after an error", len(files))
	}
}
