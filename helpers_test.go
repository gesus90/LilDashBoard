package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Hilfen für mehrere Testdateien. Was hier geöffnet wird, schließt sich am Ende des Tests.

// putFile schreibt eine Datei samt ihren Ordnern.
func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func newAudit(t *testing.T, home string) *auditLog {
	t.Helper()
	a, err := openAudit(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)
	return a
}

func newAuth(t *testing.T, home string, chat, terminal bool) *authStore {
	t.Helper()
	return newAuthWith(t, home, chat, terminal, newSettingsStore(home, nil), nil)
}

func newAuthWith(t *testing.T, home string, chat, terminal bool, settings *settingsStore, audit *auditLog) *authStore {
	t.Helper()
	a, err := openAuth(home, chat, terminal, settings, audit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.close)
	return a
}

func days(a *authStore) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.days
}

// offline sind Einstellungen ohne jeden Agenten.
func offline(home string) chatOptions {
	return chatOptions{home: home, router: "off", zai: "off", agy: "off", codex: "off", claude: "off"}
}

// newTestChat startet LilChat, ohne auth mit einer eigenen Ablage für die Anmeldungen.
func newTestChat(t *testing.T, options chatOptions, auth *authStore) *chatServer {
	t.Helper()
	if auth == nil {
		auth = newAuth(t, options.home, true, false)
	}
	s, err := newChat("", options, auth)
	if err != nil {
		t.Fatal(err)
	}
	s.linger = [2]time.Duration{}
	t.Cleanup(s.close)
	return s
}

// ask schickt eine Anfrage direkt an h.
func ask(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// privateCookie prüft, dass kein Skript und keine fremde Seite an die Anmeldung kommt.
func privateCookie(c *http.Cookie) bool {
	return c != nil && c.HttpOnly && c.SameSite == http.SameSiteStrictMode
}
