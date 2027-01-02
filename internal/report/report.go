// Package report tauscht kleine JSON-Dateien zwischen den optionalen Helfern mit root-Rechten
// und dem Server aus.
package report

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Write ersetzt die Datei in einem Schritt. Jeder darf sie lesen.
func Write(name string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".report-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err := errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// Read liest höchstens limit Bytes, eine größere Datei stammt nicht von einem Helfer.
func Read(name string, limit int64, v any) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return errors.New("file too large")
	}
	return json.Unmarshal(raw, v)
}
