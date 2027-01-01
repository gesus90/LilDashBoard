package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// OpenCode läuft mit den Rechten des Dienstkontos. Nur dieses Konto darf
// sich anmelden. Der Einmalcode ist lokal (auch per SSH) lesbar und gehört
// weder in die URL noch in Cookies. Während eines Chats gibt es keinen Code.
type chatServer struct {
	gate    terminalServer
	dir     *os.File
	options chatOptions
	mu      sync.Mutex
	code    string
}

func newChat(host, home, router, zai string) (*chatServer, error) {
	if err := validatePrivateHost(host); err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("chat needs an absolute home directory")
	}
	path := filepath.Join(home, ".local/share/lildashboard/chat")
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("expected a private chat directory owned by the service user")
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, errors.New("chat directory already in use")
	}
	s := &chatServer{
		gate:    terminalServer{host: host, idle: 15 * time.Minute},
		dir:     dir,
		options: chatOptions{cwd: cwd, home: home, root: path, router: router, zai: zai},
	}
	if err := s.issue(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *chatServer) close() {
	s.gate.close()
	os.Remove(filepath.Join(s.dir.Name(), "login"))
	s.dir.Close()
}

func (s *chatServer) issue() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := rand.Text()
	f, err := os.CreateTemp(s.dir.Name(), ".login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(code + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir.Name(), "login")); err != nil {
		return err
	}
	s.code = code
	return nil
}

func (s *chatServer) login(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" || subtle.ConstantTimeCompare([]byte(s.code), []byte(code)) != 1 {
		return false
	}
	if os.Remove(filepath.Join(s.dir.Name(), "login")) != nil {
		return false
	}
	s.code = ""
	return true
}

func (s *chatServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws := s.gate.upgrade(w, r, "/api/chat")
	if ws == nil {
		return
	}
	defer s.gate.release(ws)
	defer ws.Close()
	ws.SetReadLimit(256)
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, data, err := ws.ReadMessage()
	if err != nil || kind != websocket.TextMessage || !s.login(string(data)) {
		finishTerminal(ws, websocket.ClosePolicyViolation)
		return
	}
	defer func() {
		if s.issue() != nil {
			log.Print("chat: could not renew login code")
		}
	}()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	commands := make(chan chatCommand, 4)
	ws.SetReadLimit(64 << 10)
	alive := func(string) error { return ws.SetReadDeadline(time.Now().Add(time.Minute)) }
	alive("")
	ws.SetPongHandler(alive)
	go func() {
		defer cancel()
		for {
			var cmd chatCommand
			kind, data, err := ws.ReadMessage()
			if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &cmd) != nil {
				return
			}
			select {
			case commands <- cmd:
			case <-ctx.Done():
				return
			}
		}
	}()
	oc, err := startOpenCode(ctx, s.options)
	if err != nil {
		finishTerminal(ws, 4002)
		return
	}
	chat := &chatSession{api: oc, write: func(message []byte) error {
		ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return ws.WriteMessage(websocket.TextMessage, message)
	}}
	defer func() {
		cancel()
		if chat.busy {
			// Die Browserverbindung ist schon weg. OpenCode kann Werkzeuge in
			// eigenen Prozessgruppen starten, daher vor SIGTERM selbst abbrechen.
			cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
			if r, err := oc.request(cleanup, "POST", "/session/"+chat.current+"/abort", nil); err == nil {
				r.Close()
			}
			stop()
		}
		oc.stop()
	}()
	events, err := oc.events(ctx)
	if err != nil || chat.init() != nil {
		finishTerminal(ws, 4002)
		return
	}
	timeout := time.NewTimer(s.gate.idle)
	defer timeout.Stop()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timeout.C:
			finishTerminal(ws, 4001)
			return
		case <-ping.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
		case cmd := <-commands:
			timeout.Reset(s.gate.idle)
			if err := chat.command(cmd); err != nil {
				if chat.send("error", "request") != nil {
					return
				}
			}
		case event, ok := <-events:
			if !ok || chat.event(event) != nil {
				finishTerminal(ws, 4003)
				return
			}
		}
	}
}
