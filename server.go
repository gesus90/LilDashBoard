package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"html"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// packed ist eine Antwort, die viele Browser bekommen. Komprimiert wird sie höchstens einmal, für
// den ersten, der das annimmt. Nur für Inhalte ohne Anmeldung: Neben fremden Eingaben ließe die
// Länge einer komprimierten Antwort Rückschlüsse auf Geheimnisse zu.
type packed struct {
	kind string // Content-Type
	raw  []byte
	once sync.Once
	zip  []byte
}

func newPacked(kind string, raw []byte) *packed { return &packed{kind: kind, raw: raw} }

// acceptsGzip: "gzip;q=0" lehnt es ausdrücklich ab.
func acceptsGzip(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		name, quality, weighted := strings.Cut(strings.ReplaceAll(part, " ", ""), ";q=")
		if strings.EqualFold(name, "gzip") {
			q, err := strconv.ParseFloat(quality, 64)
			return !weighted || err == nil && q > 0
		}
	}
	return false
}

func (p *packed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, body := w.Header(), p.raw
	h.Set("Content-Type", p.kind)
	h.Set("Vary", "Accept-Encoding")
	if acceptsGzip(r) {
		p.once.Do(func() {
			var out bytes.Buffer
			z, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
			z.Write(p.raw)
			z.Close()
			p.zip = out.Bytes()
		})
		h.Set("Content-Encoding", "gzip")
		body = p.zip
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

// Die zwei geprüften Werte stehen schon vor dem ersten Zeichnen am HTML-Element.
// Nur die direkte Seite bekommt sie. Skript, Styles und deren CSP bleiben unverändert.
// Wir halten nur die zuletzt verwendete Variante komprimiert vor.
func pageHandler(page []byte, settings *settingsStore) http.HandlerFunc {
	const kind = "text/html; charset=utf-8"
	if settings == nil {
		return newPacked(kind, page).ServeHTTP
	}
	var mu sync.Mutex
	var last string
	var body *packed
	return func(w http.ResponseWriter, r *http.Request) {
		ui := settings.ui()
		attrs := ""
		if ui.Theme != nil {
			attrs += ` data-theme="` + html.EscapeString(*ui.Theme) + `"`
		}
		if ui.Design != nil {
			attrs += ` data-design="` + html.EscapeString(*ui.Design) + `"`
		}
		mu.Lock()
		if body == nil || attrs != last {
			raw := page
			if attrs != "" {
				raw = bytes.Replace(page, []byte("<html "), []byte("<html"+attrs+" "), 1)
			}
			body, last = newPacked(kind, raw), attrs
		}
		current := body
		mu.Unlock()
		current.ServeHTTP(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// newHandler verteilt die Routen. host ist der Wert von -terminal-host.
func newHandler(c *collector, settings *settingsStore, types *typeCounter, terminal *terminalServer, chat *chatServer, host string) http.Handler {
	mux := http.NewServeMux()
	gate := &terminalServer{host: host} // prüft, ob eine Verbindung direkt aus dem privaten Netz kommt
	var auth *authStore
	// Über einen Proxy gibt es die Seite nur ohne alles, was eine direkte Verbindung braucht.
	direct, public := pageOptions{settings: settings != nil, log: "disabled"}, pageOptions{log: "disabled"}
	if terminal != nil {
		gate, auth, direct.terminal = terminal, terminal.auth, true
		mux.HandleFunc("GET /api/terminal/sessions", terminal.handleList)
		mux.HandleFunc("POST /api/terminal/sessions", terminal.handleStart)
		mux.HandleFunc("DELETE /api/terminal/sessions/", terminal.handleDelete)
		mux.Handle("GET /api/terminal", terminal)
		mux.Handle("GET /terminal.html", terminal.renderer())
	}
	if chat != nil {
		if terminal == nil {
			gate = &chat.gate
		}
		if chat.auth != nil {
			auth = chat.auth
		}
		direct.chat, public.chat = chatLive, chatBlocked
		mux.HandleFunc("POST /api/chat/login", chat.handleLogin)
		mux.HandleFunc("POST /api/chat/console", chat.handleConsole)
		mux.HandleFunc("POST /api/devices/code", chat.handleCode)
		mux.HandleFunc("POST "+chatFilePath, chat.handleFile)
		mux.HandleFunc("DELETE "+chatFilePath+"/{id}", chat.handleFile)
		mux.HandleFunc("GET "+chatFilePath+"/{id}/{mode}", chat.handleFile)
		mux.Handle("GET /api/chat", chat)
	}
	if auth != nil {
		mux.HandleFunc("GET /api/session", auth.handleStatus(gate))
		mux.HandleFunc("PUT /api/session/duration", auth.handleDuration(gate))
		mux.HandleFunc("POST /api/logout", auth.handleLogout(gate))
		mux.HandleFunc("GET /api/devices", auth.handleDevices(gate))
		mux.HandleFunc("DELETE /api/devices/", auth.handleDismiss(gate))
		if auth.audit != nil {
			direct.log, public.log = "live", "blocked"
			mux.HandleFunc("GET /api/log", auth.audit.handleGet(gate, auth))
		}
	}
	if settings != nil {
		mux.HandleFunc("GET /api/settings", settings.handleGet(gate))
		mux.HandleFunc("PUT /api/settings", settings.handlePut(gate))
	}
	show := func(o pageOptions) http.HandlerFunc {
		page, csp := buildPage(o)
		var shared *settingsStore
		if o.settings {
			shared = settings
		}
		serve := pageHandler(page, shared)
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", csp)
			serve(w, r)
		}
	}
	directPage, publicPage := show(direct), show(public)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := gate.peer(r); ok {
			directPage(w, r)
		} else {
			publicPage(w, r)
		}
	})
	mux.Handle("GET /"+licenseFile, newPacked("text/plain; charset=utf-8", []byte(asset("fonts/"+licenseFile))))
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		status := c.status.Load()
		if status == nil {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "first measurement is running", http.StatusServiceUnavailable)
			return
		}
		status.ServeHTTP(w, r)
	})
	mux.Handle("GET /api/processes", &processReader{})
	drives := &driveReader{types: types, read: func() ([]drive, []raidArray) {
		list := readDrives("")
		c.mu.Lock()
		fs := c.fs
		c.mu.Unlock()
		return list, readArrays("", fs)
	}}
	mux.Handle("GET /api/drives", drives)
	mux.HandleFunc("GET /api/drives/alerts", drives.alerts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
