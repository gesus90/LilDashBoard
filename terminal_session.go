package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
)

const (
	terminalBufferCap = 512 << 10 // begrenzter Ausgabepuffer je SSH-Sitzung (nur im RAM)
	terminalChunkCap  = 16 << 10
	terminalQueueCap  = 16      // unbestätigte Blöcke je Browser
	terminalLagCap    = 4 << 20 // so weit darf ein Browser hinter den anderen zurückliegen
	terminalClientCap = 8       // Browser je Sitzung
)

// ringBuffer hält höchstens cap Bytes der jüngsten PTY-Ausgabe im Arbeitsspeicher.
type ringBuffer struct {
	buf  []byte
	head int
	full bool
}

func newRingBuffer(size int) ringBuffer {
	return ringBuffer{buf: make([]byte, size)}
}

func (r *ringBuffer) write(p []byte) {
	n := len(r.buf)
	if n == 0 || len(p) == 0 {
		return
	}
	if len(p) >= n {
		copy(r.buf, p[len(p)-n:])
		r.head = 0
		r.full = true
		return
	}
	end := r.head + len(p)
	if end <= n {
		copy(r.buf[r.head:], p)
		if end == n {
			r.head = 0
			r.full = true
		} else {
			r.head = end
		}
		return
	}
	first := n - r.head
	copy(r.buf[r.head:], p[:first])
	copy(r.buf, p[first:])
	r.head = end - n
	r.full = true
}

func (r *ringBuffer) bytes() []byte {
	if !r.full {
		return slices.Clone(r.buf[:r.head])
	}
	out := make([]byte, len(r.buf))
	n := copy(out, r.buf[r.head:])
	copy(out[n:], r.buf[:r.head])
	skip := 0
	for skip < 3 && skip < len(out) && out[skip]&0xC0 == 0x80 {
		skip++
	}
	return out[skip:]
}

type terminalSize struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

func (size terminalSize) valid() bool {
	return size.Cols >= 2 && size.Cols <= 1000 && size.Rows >= 1 && size.Rows <= 500
}

func (size terminalSize) winsize() *pty.Winsize {
	return &pty.Winsize{Cols: size.Cols, Rows: size.Rows}
}

// ptySession hält den SSH-Prozess unabhängig von den verbundenen Browsern. Alle sehen
// dieselbe Ausgabe und dürfen tippen. Passwörter werden niemals gespeichert oder durchsucht.
type ptySession struct {
	id      string
	owner   string // Gerät, das sie gestartet hat
	device  string // dessen Name
	trusted bool   // es war für diesen Linux-Benutzer schon angemeldet
	user    string
	peerIP  netip.Addr
	created time.Time
	cmd     *exec.Cmd
	pt      *os.File
	done    chan struct{}

	mu         sync.Mutex // Sperrreihenfolge: terminalServer.mu -> ptySession.mu
	cond       *sync.Cond // neue Blöcke, freier Platz oder Ende
	proven     bool       // SSH hat das Passwort angenommen
	lone       bool       // die Anmeldung ließ sich aber nicht speichern
	size       terminalSize
	lastUsed   time.Time
	ring       ringBuffer
	clients    []*terminalClient
	lead       *terminalClient // gibt die Größe vor und beantwortet Abfragen des Programms
	exited     bool
	killed     bool
	killReason string
}

// terminalClient ist ein verbundener Browser. Alles ab want schützt ptySession.mu.
type terminalClient struct {
	ws     *websocket.Conn
	device string
	done   chan struct{}
	once   sync.Once

	want    terminalSize // passt in sein Fenster
	active  time.Time
	queue   []terminalFrame
	waiting int // Platz, den queue belegt
	unacked int
	closed  bool
}

// terminalFrame ist PTY-Ausgabe oder ein terminalState. Beides steht in einer Warteschlange,
// weil eine neue Größe genau an ihrer Stelle im Datenstrom gelten muss.
type terminalFrame struct {
	text  bool
	event bool // ein Ereignis, kein bloßer Stand
	data  []byte
}

// cost ist der Platz im Speicher, auch ein einzelnes Zeichen braucht einen ganzen Eintrag.
func (f terminalFrame) cost() int { return len(f.data) + 64 }

type terminalState struct {
	Attached bool `json:"attached,omitempty"` // zuerst, danach folgt die letzte Ausgabe
	terminalSize
	Lead    bool `json:"lead"`
	Clients int  `json:"clients"`
	Login   bool `json:"login,omitempty"` // SSH hat das Passwort gerade angenommen
}

func newPTYSession(id string) *ptySession {
	ps := &ptySession{id: id, done: make(chan struct{})}
	ps.cond = sync.NewCond(&ps.mu)
	return ps
}

// access nennt, wer die Sitzung sehen darf: own das Gerät, das sie gestartet hat, shared alle
// Geräte desselben Linux-Benutzers. Startet sie jemand ohne Anmeldung, dürfen die anderen erst
// nach dem richtigen Passwort dazu. Sonst könnte ein Fremder ihnen eine Passwortabfrage
// unterschieben und danach mitlesen. War das Gerät schon angemeldet, gilt auch für es selbst
// nur noch die Anmeldung.
func (ps *ptySession) access() (own, shared bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return !ps.trusted && (!ps.proven || ps.lone), ps.trusted || ps.proven
}

// waiting: SSH hat noch kein richtiges Passwort bekommen.
func (ps *ptySession) waiting() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return !ps.proven
}

func (ps *ptySession) info(device string) terminalSessionInfo {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return terminalSessionInfo{
		ID:       ps.id,
		User:     ps.user,
		Created:  ps.created.UnixMilli(),
		LastUsed: ps.lastUsed.UnixMilli(),
		Attached: len(ps.clients) > 0,
		Clients:  len(ps.clients),
		Device:   ps.device,
		Own:      ps.owner == device,
		Waiting:  !ps.proven,
		Cols:     ps.size.Cols,
		Rows:     ps.size.Rows,
	}
}

// pushLocked stellt einen Block an. Folgt ein Stand direkt auf einen anderen, zählt nur der letzte.
// Sonst könnte jemand mit immer neuen Größen die Warteschlange eines hängenden Browsers und
// damit den Arbeitsspeicher füllen.
func (c *terminalClient) pushLocked(f terminalFrame) {
	if n := len(c.queue); n > 0 && f.text && c.queue[n-1].text && !c.queue[n-1].event {
		c.waiting -= c.queue[n-1].cost()
		c.queue = c.queue[:n-1]
	}
	c.queue = append(c.queue, f)
	c.waiting += f.cost()
}

func (ps *ptySession) tellLocked(c *terminalClient, state terminalState) {
	state.terminalSize, state.Lead, state.Clients = ps.size, c == ps.lead, len(ps.clients)
	raw, _ := json.Marshal(state)
	c.pushLocked(terminalFrame{text: true, event: state.Attached || state.Login, data: raw})
}

func (ps *ptySession) tellAllLocked(state terminalState) {
	for _, c := range ps.clients {
		ps.tellLocked(c, state)
	}
	ps.cond.Broadcast()
}

// leadLocked übergibt die Führung. Die Größe richtet sich nach dem Gerät, das zuletzt benutzt
// wurde, die anderen zeigen dasselbe Raster.
func (ps *ptySession) leadLocked(c *terminalClient) {
	if ps.lead = c; c != nil && c.want != ps.size {
		ps.size = c.want
		_ = pty.Setsize(ps.pt, ps.size.winsize())
	}
}

// attach verbindet einen Browser. Er bekommt zuerst die letzte Ausgabe in der bisherigen Größe.
// Mit watch übernimmt er die Führung nur, wenn sonst niemand zusieht.
func (ps *ptySession) attach(c *terminalClient, watch bool, now time.Time) (code int) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.exited || ps.killed {
		return closeNoSession
	}
	if len(ps.clients) >= terminalClientCap {
		return websocket.CloseTryAgainLater
	}
	ps.clients = append(ps.clients, c)
	ps.lastUsed = now
	ps.tellLocked(c, terminalState{Attached: true})
	for replay := ps.ring.bytes(); len(replay) > 0; {
		n := min(len(replay), terminalChunkCap)
		c.pushLocked(terminalFrame{data: replay[:n]})
		replay = replay[n:]
	}
	if ps.lead == nil || !watch {
		c.active = now
		ps.leadLocked(c)
	}
	ps.tellAllLocked(terminalState{})
	return 0
}

// resize merkt sich das Fenster dieses Browsers. Es gilt, solange er führt.
func (ps *ptySession) resize(c *terminalClient, size terminalSize, claim bool, now time.Time) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if c.closed {
		return
	}
	c.want = size
	before, lead := ps.size, ps.lead
	if claim {
		c.active, ps.lastUsed = now, now
	}
	if claim || lead == c {
		ps.leadLocked(c)
	}
	if ps.size != before || ps.lead != lead {
		ps.tellAllLocked(terminalState{})
	}
}

// input schreibt Eingaben in der Reihenfolge ihres Eintreffens. Wer tippt, führt.
func (ps *ptySession) input(c *terminalClient, data []byte, now time.Time) error {
	ps.mu.Lock()
	if c.closed {
		ps.mu.Unlock()
		return os.ErrClosed
	}
	c.active, ps.lastUsed = now, now
	if ps.lead != c {
		ps.leadLocked(c)
		ps.tellAllLocked(terminalState{})
	}
	ps.mu.Unlock()
	ps.pt.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := ps.pt.Write(data)
	return err
}

// deliver gibt Ausgabe an alle verbundenen Browser. Das schnellste Gerät bestimmt das Tempo,
// ein hängendes bremst die anderen nicht. Liegt es zu weit zurück, wird es getrennt, verbindet
// sich neu und bekommt den letzten Stand.
func (ps *ptySession) deliver(chunk []byte) {
	ps.mu.Lock()
	ps.ring.write(chunk)
	var late []*terminalClient
	for _, c := range ps.clients {
		if c.pushLocked(terminalFrame{data: chunk}); c.waiting > terminalLagCap {
			late = append(late, c)
		}
	}
	for _, c := range late {
		ps.removeLocked(c)
		go c.shut(websocket.CloseGoingAway)
	}
	ps.cond.Broadcast()
	for !ps.killed && len(ps.clients) > 0 && !slices.ContainsFunc(ps.clients, func(c *terminalClient) bool { return c.waiting < terminalQueueCap*terminalChunkCap }) {
		ps.cond.Wait()
	}
	ps.mu.Unlock()
}

// next wartet auf den nächsten Block für diesen Browser.
func (ps *ptySession) next(c *terminalClient) (terminalFrame, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for !c.closed {
		if len(c.queue) > 0 && (c.queue[0].text || c.unacked < terminalQueueCap) {
			f := c.queue[0]
			c.queue[0] = terminalFrame{}
			c.queue = c.queue[1:]
			c.waiting -= f.cost()
			if !f.text {
				c.unacked++
			}
			ps.cond.Broadcast()
			return f, true
		}
		ps.cond.Wait()
	}
	return terminalFrame{}, false
}

func (ps *ptySession) ack(c *terminalClient) {
	ps.mu.Lock()
	c.unacked = max(0, c.unacked-1)
	ps.mu.Unlock()
	ps.cond.Broadcast()
}

// removeLocked trägt einen Browser aus. Führte er, übernimmt der zuletzt benutzte.
func (ps *ptySession) removeLocked(c *terminalClient) {
	if c.closed {
		return
	}
	c.closed, c.queue = true, nil
	ps.clients = slices.DeleteFunc(slices.Clone(ps.clients), func(o *terminalClient) bool { return o == c })
	if ps.lead == c {
		ps.lead = nil
		if len(ps.clients) > 0 {
			ps.leadLocked(slices.MaxFunc(ps.clients, func(a, b *terminalClient) int { return a.active.Compare(b.active) }))
		}
	}
	ps.tellAllLocked(terminalState{})
}

// drop trennt einen Browser, die SSH-Sitzung läuft weiter. Ab sofort sieht er nichts mehr, auf
// seine Abschiedsmeldung wartet hier niemand.
func (ps *ptySession) drop(c *terminalClient, code int) {
	ps.mu.Lock()
	ps.removeLocked(c)
	ps.mu.Unlock()
	go c.shut(code)
}

func (c *terminalClient) shut(code int) {
	c.once.Do(func() {
		close(c.done)
		finishTerminal(c.ws, code)
		_ = c.ws.Close()
	})
}

func finishTerminal(ws *websocket.Conn, code int) {
	ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""), time.Now().Add(time.Second))
}

// end trennt alle Browser.
func (ps *ptySession) end(code int) {
	ps.mu.Lock()
	clients := ps.clients
	for _, c := range clients {
		c.closed, c.queue = true, nil
	}
	ps.clients, ps.lead = nil, nil
	ps.cond.Broadcast()
	ps.mu.Unlock()
	for _, c := range clients {
		go c.shut(code)
	}
}

func (ps *ptySession) kill(code int, reason string) {
	ps.mu.Lock()
	ps.killed = true
	if ps.killReason == "" {
		ps.killReason = reason
	}
	ps.mu.Unlock()
	ps.end(code)
	if ps.cmd.Process != nil {
		_ = ps.cmd.Process.Kill()
	}
	_ = ps.pt.Close()
}

// loginChild sucht den Befehl, den ssh nach einer erfolgreichen Anmeldung startet (LocalCommand),
// und beendet ihn, damit die Shell sofort kommt. Vorher hat dieses ssh keinen Kindprozess. Wessen
// Kind ein Prozess ist, legt der Kernel fest, ein anderer Prozess kann sich nicht selbst dazu
// machen. Eine Datei als Zeichen könnte dagegen jedes Werkzeug der Agenten anlegen. Passwort und
// Ausgabe bleiben unbeachtet.
func (ps *ptySession) loginChild(scan bool) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.exited { // die Prozessnummer könnte schon neu vergeben sein
		return false
	}
	pid, known := childOf(ps.cmd.Process.Pid)
	if !known && scan {
		pid = scanChild(ps.cmd.Process.Pid)
	}
	if pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	return pid > 0
}

// childOf fragt den Kernel nach einem Kindprozess. known fehlt ohne CONFIG_PROC_CHILDREN.
func childOf(parent int) (pid int, known bool) {
	lists, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", parent))
	for _, list := range lists { // je Thread, ssh hat nur einen
		raw, _ := os.ReadFile(list)
		if f := bytes.Fields(raw); len(f) > 0 {
			pid, _ = strconv.Atoi(string(f[0]))
			break
		}
	}
	return pid, lists != nil
}

// scanChild sucht dasselbe in allen Prozessen. Hinter dem Namen stehen Status und Elternprozess.
func scanChild(parent int) int {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, _ := os.ReadFile("/proc/" + e.Name() + "/stat")
		if f := bytes.Fields(raw[bytes.LastIndexByte(raw, ')')+1:]); len(f) > 1 && string(f[1]) == strconv.Itoa(parent) {
			return pid
		}
	}
	return 0
}
