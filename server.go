package main

import (
	"io"
	"net/http"
)

func newHandler(c *collector, settings *settingsStore, types *typeCounter, terminal *terminalServer, chat *chatServer) http.Handler {
	return makeHandler(c, settings, types, terminal, chat, "")
}

func makeHandler(c *collector, settings *settingsStore, types *typeCounter, terminal *terminalServer, chat *chatServer, settingsHost string) http.Handler {
	mode := chatDisabled
	if chat != nil {
		mode = chatBlocked
	}
	mux := http.NewServeMux()
	var gate *terminalServer
	if chat != nil {
		mode = chatLive
		gate = &chat.gate
		mux.HandleFunc("POST /api/chat/login", chat.handleLogin)
		mux.HandleFunc("POST /api/chat/console", chat.handleConsole)
		mux.HandleFunc("POST /api/devices/code", chat.handleCode)
		mux.Handle("GET /api/chat", chat)
	}
	if terminal != nil {
		gate = terminal
		mux.HandleFunc("GET /api/terminal/sessions", terminal.handleList)
		mux.HandleFunc("POST /api/terminal/sessions", terminal.handleStart)
		mux.HandleFunc("DELETE /api/terminal/sessions/", terminal.handleDelete)
		mux.Handle("GET /api/terminal", terminal)
		mux.Handle("GET /terminal.html", terminal.renderer())
	}
	var auth *authStore
	if chat != nil && chat.auth != nil {
		auth = chat.auth
	} else if terminal != nil && terminal.auth != nil {
		auth = terminal.auth
	}
	if gate != nil && auth != nil {
		mux.HandleFunc("GET /api/session", auth.handleStatus(gate))
		mux.HandleFunc("PUT /api/session/duration", auth.handleDuration(gate))
		mux.HandleFunc("POST /api/logout", auth.handleLogout(gate))
		mux.HandleFunc("GET /api/devices", auth.handleDevices(gate))
		mux.HandleFunc("DELETE /api/devices/", auth.handleDismiss(gate))
	}
	var audit *auditLog
	if auth != nil && auth.audit != nil {
		audit = auth.audit
	}
	if gate != nil && auth != nil && audit != nil {
		mux.HandleFunc("GET /api/log", audit.handleGet(gate, auth))
	}
	settingsGate := gate
	if settingsGate == nil {
		settingsGate = &terminalServer{host: settingsHost}
	}
	if settings != nil {
		mux.HandleFunc("GET /api/settings", settings.handleGet(settingsGate))
		mux.HandleFunc("PUT /api/settings", settings.handlePut(settingsGate))
	}
	defaultLogState := "disabled"
	if gate != nil && auth != nil && audit != nil {
		defaultLogState = "blocked"
	}
	defaultMode := chatDisabled
	if chat != nil {
		defaultMode = chatBlocked
	}
	defaultPage, defaultCSP := buildPageOpts(false, false, defaultMode, false, defaultLogState)
	directLogState := "disabled"
	if gate != nil && auth != nil && audit != nil {
		directLogState = "live"
	}
	directPage, directCSP := buildPageOpts(false, terminal != nil, mode, settings != nil, directLogState)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		page, csp := defaultPage, defaultCSP
		if _, allowed := settingsGate.peer(r); allowed {
			page, csp = directPage, directCSP
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		w.Write(page)
	})
	mux.HandleFunc("GET /"+licenseFile, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, hanLicense)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		b := c.json.Load()
		if b == nil {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "first measurement is running", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(*b)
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
