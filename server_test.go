package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// Was alle sehen dürfen, geht komprimiert an den Browser und ist ausgepackt dasselbe. Antworten, die
// von einer Anmeldung abhängen, bleiben unkomprimiert: Ihre Länge soll nichts verraten.
func TestCompression(t *testing.T) {
	d := newDashTest(t, t.TempDir(), true)
	c := &collector{}
	c.status.Store(newPacked("application/json", []byte(`{"host":"`+strings.Repeat("x", 500)+`"}`)))
	settings := newSettingsStore(d.home, nil)
	h := newHandler(c, settings, nil, d.term, d.chat, "")
	get := func(path, accept string) *httptest.ResponseRecorder {
		r, w := terminalRequest(path), httptest.NewRecorder()
		r.Header.Set("Accept-Encoding", accept)
		h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/terminal.html", "/" + licenseFile, "/api/status"} {
		plain := get(path, "br")
		if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" || plain.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("%s: %d %v", path, plain.Code, plain.Header())
		}
		if got := get(path, "gzip;q=0, identity"); got.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s: gzip was refused", path)
		}
		for range 2 { // beim zweiten Mal aus dem Speicher
			zipped := get(path, "deflate, GZIP;q=0.8, br")
			if zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Body.Len() >= plain.Body.Len()/2 {
				t.Errorf("%s: %d of %d bytes, %v", path, zipped.Body.Len(), plain.Body.Len(), zipped.Header())
			}
			z, err := gzip.NewReader(zipped.Body)
			if err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(z); err != nil || !bytes.Equal(body, plain.Body.Bytes()) {
				t.Errorf("%s: unpacked answer differs, %v", path, err)
			}
		}
	}
	// Ein Wechsel darf keine alte komprimierte Seite zurücklassen.
	design := "synchro"
	if _, err := settings.applyPatch(uiSettings{Design: &design}); err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(get("/", "gzip").Body)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if body, err := io.ReadAll(z); err != nil || !bytes.HasPrefix(body, []byte("<!doctype html>\n<html data-design=\"synchro\"")) {
		t.Fatalf("compressed page missing updated design: %v", err)
	}
	for _, path := range []string{"/api/settings", "/api/session", "/api/devices", "/api/log", "/api/terminal/sessions"} {
		if got := get(path, "gzip").Header().Get("Content-Encoding"); got != "" {
			t.Errorf("%s is compressed", path)
		}
	}
}

// Kommentare und Einrückungen verschwinden, sonst nichts.
func TestSlimSource(t *testing.T) {
	js := "  // weg\n\n  var a = 'https://x'; // bleibt\n    if (a) b('/* c */');\n"
	if got, want := slimJS(js), "var a = 'https://x'; // bleibt\nif (a) b('/* c */');\n"; got != want {
		t.Errorf("got %q", got)
	}
	css := "/* weg\n   auch weg */\n.a{b:c}\n @media (x){\n  .d{e:f} /* weg */\n }\n"
	if got, want := slimCSS(css), ".a{b:c}\n@media (x){\n.d{e:f} \n}\n"; got != want {
		t.Errorf("got %q", got)
	}
}
