package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	chatConnCap = 16       // gleichzeitig verbundene Browser und Tabs
	chatLagCap  = 64 << 20 // so viel darf für einen langsamen Browser anstehen
	// Ein Neuladen oder ein kurzer Netzwechsel bricht keinen Auftrag ab.
	chatIdleLinger = 3 * time.Second
	chatBusyLinger = 30 * time.Second
	// Modelle und Anmeldungen der CLIs liest der Chat beim Start. Sind sie so alt oder haben sie
	// sich geändert, beginnt er beim nächsten Öffnen neu, sofern kein Auftrag läuft.
	chatFresh = time.Hour
)

// chatConn ist die Verbindung zu einem Browser. Eigene Goroutinen lesen und schreiben, damit ein
// langsames Gerät den gemeinsamen Chat nicht aufhält.
type chatConn struct {
	device string // Kennung in authStore
	hash   string // Token beim Verbinden
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	view   chatView
	joined chan struct{} // vom Chat begrüßt
	days   chan struct{} // neue Sitzungsdauer
	wake   chan struct{}

	mu      sync.Mutex
	queue   [][]byte
	waiting int
	code    int
}

func newChatConn(parent context.Context, ws *websocket.Conn, rec sessionRecord) *chatConn {
	c := &chatConn{device: rec.ID, hash: rec.Hash, ws: ws, joined: make(chan struct{}), days: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
	c.ctx, c.cancel = context.WithCancel(parent)
	c.view.device = rec.ID
	c.view.write = c.write
	return c
}

// stop trennt den Browser. Es gilt der erste Grund.
func (c *chatConn) stop(code int) {
	c.mu.Lock()
	if c.code == 0 {
		c.code = code
	}
	c.mu.Unlock()
	c.cancel()
}

func (c *chatConn) reason() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.code
}

// write stellt eine Nachricht an, ohne zu warten.
func (c *chatConn) write(msg []byte) {
	c.mu.Lock()
	c.queue = append(c.queue, msg)
	c.waiting += len(msg)
	late := c.waiting > chatLagCap
	c.mu.Unlock()
	if late { // nach dem Neuverbinden bekommt er den aktuellen Stand
		c.stop(websocket.CloseGoingAway)
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *chatConn) send(kind string, data any) {
	msg, err := json.Marshal(chatFields{"type": kind, "data": data})
	if err == nil {
		c.write(msg)
	}
}

func (c *chatConn) writer() {
	defer c.cancel()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ping.C:
			if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
			continue
		case <-c.wake:
		}
		for c.ctx.Err() == nil {
			c.mu.Lock()
			if len(c.queue) == 0 {
				c.queue = nil
				c.mu.Unlock()
				break
			}
			msg := c.queue[0]
			c.queue[0] = nil
			c.queue = c.queue[1:]
			c.waiting -= len(msg)
			c.mu.Unlock()
			// Lange Verläufe brauchen über eine schwache Verbindung ihre Zeit.
			c.ws.SetWriteDeadline(time.Now().Add(time.Minute))
			if c.ws.WriteMessage(websocket.TextMessage, msg) != nil {
				return
			}
		}
	}
}

func (c *chatConn) reader(commands chan<- chatCommand) {
	defer c.cancel()
	c.ws.SetReadLimit(1 << 20) // reicht für das Löschen von mehreren zehntausend Sessions
	alive := func(string) error { return c.ws.SetReadDeadline(time.Now().Add(90 * time.Second)) }
	alive("")
	c.ws.SetPongHandler(alive)
	for {
		var cmd chatCommand
		kind, data, err := c.ws.ReadMessage()
		if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &cmd) != nil {
			return
		}
		select {
		case commands <- cmd:
		case <-c.ctx.Done():
			return
		}
	}
}

type chatInput struct {
	conn *chatConn
	cmd  chatCommand
}

// chatHub betreibt die Agenten, solange mindestens ein Browser verbunden ist. Alle teilen sich
// dieselben Prozesse. Erst nach deren Ende gibt es wieder einen Einmalcode auf der Festplatte.
type chatHub struct {
	server *chatServer
	chat   *chatSession
	conns  []*chatConn
	ctx    context.Context
	cancel context.CancelFunc
	join   chan *chatConn
	leave  chan *chatConn
	inbox  chan chatInput
	finish chan func()
	work   sync.WaitGroup // liest nebenher Verläufe, agy startet dafür einen eigenen Prozess
	done   chan struct{}
	code   int // Grund für das Ende, erst nach done lesen
}

func newChatHub(s *chatServer) *chatHub {
	h := &chatHub{server: s, join: make(chan *chatConn), leave: make(chan *chatConn), inbox: make(chan chatInput),
		finish: make(chan func()), done: make(chan struct{})}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.chat = &chatSession{options: s.options, files: s.files, later: h.later, ctx: h.ctx}
	h.chat.audit = func(deleted map[string]string) {
		s.auth.audit.record(auditEvent{Event: "chat.deleted", Scope: "chat", Outcome: "ok", Changes: deleted})
	}
	return h
}

func (h *chatHub) later(work, finish func()) {
	h.work.Go(func() {
		work()
		select {
		case h.finish <- finish:
		case <-h.ctx.Done():
		}
	})
}

func (h *chatHub) run() {
	h.code = h.serve()
	h.cancel()
	for _, c := range h.conns {
		c.stop(h.code)
	}
	h.chat.stop()
	h.work.Wait() // erst ohne jeden Agenten gibt es wieder einen Code
	if h.chat.cleaned != nil {
		h.chat.cleaned() // was schon gelöscht ist, auch aus der eigenen Liste nehmen
	}
	h.server.ended(h)
}

func (h *chatHub) serve() (code int) {
	updates := newAgentQueue()
	events, err := h.chat.start(h.ctx, updates)
	if err == nil {
		err = h.chat.init()
	}
	if h.ctx.Err() != nil {
		return websocket.CloseGoingAway
	} else if err != nil {
		log.Printf("chat: could not start (%v)", err)
		return closeNoStart
	}
	started, inputs := time.Now(), h.chat.options.inputs()
	linger := h.server.linger
	idle := time.NewTimer(chatIdleLinger) // der erste Browser wartet schon
	defer idle.Stop()
	for {
		busy := h.chat.busy()
		select {
		case <-h.ctx.Done():
			return websocket.CloseGoingAway
		case <-idle.C:
			if len(h.conns) == 0 {
				return 0
			}
		case c := <-h.join:
			h.conns = append(h.conns, c)
			if !busy && (time.Since(started) > h.server.fresh || h.chat.options.inputs() != inputs) {
				return closeRefresh
			}
			h.chat.join(&c.view)
			close(c.joined)
		case c := <-h.leave:
			h.conns = without(h.conns, c)
			h.chat.leave(&c.view)
			if len(h.conns) > 0 {
				break
			}
			if busy {
				idle.Reset(linger[1])
			} else {
				idle.Reset(linger[0])
			}
		case in := <-h.inbox:
			if err := h.chat.command(&in.conn.view, in.cmd); errors.Is(err, errRefresh) {
				return closeRefresh
			} else if err != nil {
				h.chat.fail(&in.conn.view, err)
			}
		case finish := <-h.finish:
			finish()
		case event, ok := <-events:
			err := errOpenCodeGone
			if ok {
				err = h.chat.event(event)
			}
			if err != nil {
				log.Printf("chat: closed after an OpenCode error (%v)", err)
				return closeCrashed
			}
		case <-updates.ready:
			for _, update := range updates.take() {
				if h.chat.agentEvent(update) != nil {
					log.Printf("chat: closed after an agent error (%s)", update.Kind)
					return closeCrashed
				}
			}
		}
		if busy && !h.chat.busy() && len(h.conns) == 0 {
			idle.Reset(linger[0]) // fertig, und niemand sieht zu
		}
	}
}
