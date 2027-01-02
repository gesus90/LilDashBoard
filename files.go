package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ---------------------------------------------------------------- Eigene Dateien

func owned(fi os.FileInfo) bool { return fi.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) }

// private heißt: Nur das Dienstkonto darf sie lesen.
func private(fi os.FileInfo) bool { return fi.Mode().Perm()&0077 == 0 && owned(fi) }

// privateDir legt einen Ordner an, in den nur das Dienstkonto sehen darf. Was es dort schon gibt,
// muss dieselbe Bedingung erfüllen. what steht in der Fehlermeldung.
func privateDir(path, what string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() || !private(fi) {
		return fmt.Errorf("expected a private %s directory owned by the service user", what)
	}
	return nil
}

// lockedDir ist ein privateDir, das nur ein Prozess zugleich benutzt, bis er es schließt.
func lockedDir(path, what string) (*os.File, error) {
	if err := privateDir(path, what); err != nil {
		return nil, err
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, errors.New(what + " directory already in use")
	}
	return dir, nil
}

// readLimited liest eine Datei, die kleiner als limit ist.
func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err == nil && int64(len(raw)) >= limit {
		err = errors.New("file too large")
	}
	return raw, err
}

// replaceFile ersetzt eine Datei in einem Schritt, ein Abbruch lässt die alte stehen. Nur das
// Dienstkonto darf sie lesen.
func replaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(0600), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

// ---------------------------------------------------------------- Strenges JSON

var errJSON = errors.New("invalid JSON object")

// strictObject liest ein JSON-Objekt streng: keine doppelten Schlüssel auf oberster Ebene und
// keine nachlaufenden Zeichen. Die Werte bleiben roh, auch die unbekannten.
func strictObject(data []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, errJSON
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if _, twice := out[key]; err != nil || !ok || twice {
			return nil, errJSON
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil, errJSON
		}
		out[key] = raw
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil, errJSON
	}
	return out, nil
}

// strictValue liest einen Wert genau dieses Typs, null gilt nicht.
func strictValue[T any](raw json.RawMessage) (v T, ok bool) {
	ok = !bytes.Equal(raw, []byte("null")) && json.Unmarshal(raw, &v) == nil
	return v, ok
}

// ---------------------------------------------------------------- Wiederholung

// every ruft fn sofort und danach in festem Abstand auf, bis ctx endet.
func every(ctx context.Context, interval time.Duration, fn func()) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		fn()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
