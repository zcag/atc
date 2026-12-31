// Package hub keeps one Claude Code session in a stream-json process that several channels
// (the phone, atc, WhatsApp, other sessions) talk into, and routes its replies back.
//
// ws /ws?channel=<name>
//
//	in:  {"type":"message","text":...}  {"type":"note","text":...}  {"type":"interrupt"}
//	out: text{delta} tool{id,name} tool_input{id,name,text,title} block{text} read joined held done{interrupted,subtype} error{error} notice{text}
//
// ws /events gets every event of every channel, each with its channel.
package hub

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/startover"

	"github.com/zcag/atc/modes"
)

const (
	Phone = "phone"
	Agent = "agent"
	// Guest is someone other than the user writing in (a WhatsApp guest); like an agent's report,
	// the reply reaches no one.
	Guest = "guest"
	// GuestCall is a guest calling the assistant's line: spoken like the phone, but not the user.
	GuestCall = "guest-call"
	reset     = "reset"
	// warm carries keep-warm turns: no event of it leaves the hub, and it doesn't count as a turn.
	warm = "keep-warm"
)

type Config struct {
	Bin   string
	Args  []string
	Dir   string
	State string
	// Mode is the text that tells the session how to talk on a channel, "" for none.
	Mode func(channel string) string
	// News is what changed in atc since it was last asked, or with full how things stand; "" for nothing.
	News func(full bool) string
	// SessionTitle is the title of the one session or agent a tool call names, "" when that isn't certain.
	SessionTitle func(ref string) string

	Reset startover.Policy
	// KeepWarm keeps the prompt cache from expiring while the conversation sits idle, for up to that long
	// after its last real turn; 0 never does.
	KeepWarm time.Duration

	Call CallConfig
	Now  func() time.Time

	// Guests is the guests' own conversation, which takes the guest channels; nil keeps them here.
	Guests *Hub
	// GuestDesk is set on that conversation: the user never talks into it, so it is not told where they are.
	GuestDesk bool

	// OpenLine asks atc for an agent's conversation to take onto a call, LineMode is how those talk; see lines.go.
	OpenLine OpenLine
	LineMode func(channel string) string
}

type Event struct {
	Type        string `json:"type"`
	Channel     string `json:"channel,omitempty"`
	Delta       string `json:"delta,omitempty"`
	Name        string `json:"name,omitempty"`
	ID          string `json:"id,omitempty"`
	Title       string `json:"title,omitempty"`
	Text        string `json:"text,omitempty"`
	Error       string `json:"error,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
	Subtype     string `json:"subtype,omitempty"`
}

type Status struct {
	Session  string         `json:"session"`
	PID      int            `json:"pid"`
	Alive    bool           `json:"alive"`
	Context  int            `json:"context"`
	IdleS    int            `json:"idle_s"`
	Owners   []string       `json:"owners"`
	Route    string         `json:"route,omitempty"`
	Pending  []string       `json:"pending"`
	Held     []string       `json:"held"`
	Home     string         `json:"home,omitempty"`
	Call     string         `json:"call,omitempty"`
	OnLine   string         `json:"onLine,omitempty"`
	Channels map[string]int `json:"channels"`

	Reset     startover.Policy `json:"reset"`
	Dir       string           `json:"dir"`
	LastReset time.Time        `json:"lastReset,omitzero"`
}

type msg struct{ channel, text string }

type turn struct {
	channels    []string
	route       string
	block       string
	inText      bool
	text        strings.Builder
	wrote       map[string]bool
	interrupted bool
	tools       int
	cutAfter    bool
	tool        *toolInput
}

type toolInput struct {
	id, name string
	json     strings.Builder
	sent     bool
}

const toolInputEnough = 240

var (
	inputSession     = regexp.MustCompile(`"(session|agent)"\s*:\s*("(?:[^"\\]|\\.)*")`)
	inputDescription = regexp.MustCompile(`"description"\s*:\s*"(?:[^"\\]|\\.)*"`)
)

// enough is whether the input so far says what the call does: whom an atc tool is for, what a command is described as.
// The start of either's text says nothing about that, and a line written from it named the wrong session.
func (t *toolInput) enough() bool {
	switch {
	case strings.HasPrefix(t.name, "mcp__atc__"):
		return inputSession.MatchString(t.json.String())
	case t.name == "Bash":
		return inputDescription.MatchString(t.json.String())
	}
	return t.json.Len() >= toolInputEnough
}

func (t *toolInput) session() (ref string) {
	if !strings.HasPrefix(t.name, "mcp__atc__") {
		return ""
	}
	if m := inputSession.FindStringSubmatch(t.json.String()); m != nil {
		json.Unmarshal([]byte(m[2]), &ref)
		if m[1] == "agent" && ref != "" && !strings.HasPrefix(ref, "@") {
			ref = "@" + ref
		}
	}
	return ref
}

type sub struct {
	channel string
	all     bool
	ch      chan Event
}

// resends is how many times in a row a message goes to a new claude after one that never came up.
const resends = 3

var ErrRestarting = errors.New("claude is restarting, try again")

type Hub struct {
	cfg Config

	mu       sync.Mutex
	cmd      *exec.Cmd
	in       io.WriteCloser
	alive    bool
	sid      string
	pending  []msg
	held     []msg
	turn     *turn
	cutEarly bool
	unsaid   bool
	fresh    bool
	// ready is whether the running claude has come up: one that exits before that has read nothing.
	ready    bool
	last     string
	home     string
	context  int
	lastTurn time.Time
	// spoke is when this process last saw a real turn end, zero until one has: a cache it never used may be cold.
	spoke    time.Time
	warmedAt time.Time
	handover *strings.Builder
	seed     string
	call     *call
	subs     map[*sub]bool
	fails    int
	stopped  bool
	lines    map[string]*Hub
	lineMu   sync.Mutex
	talked   bool
	// wroteAt is when a written channel (not a call, not a report) last spoke into it.
	wroteAt time.Time
	// onLine is the agent the user's call is with instead of this conversation, "" for here.
	onLine string
}

func New(cfg Config) *Hub {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Mode == nil {
		cfg.Mode = func(string) string { return "" }
	}
	h := &Hub{cfg: cfg, subs: map[*sub]bool{}, lines: map[string]*Hub{}, lastTurn: cfg.Now()}
	if b, err := os.ReadFile(h.sidPath()); err == nil {
		h.sid = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(h.homePath()); err == nil {
		h.home = strings.TrimSpace(string(b))
	}
	h.loadHeld()
	return h
}

func (h *Hub) sidPath() string  { return filepath.Join(h.cfg.State, "session") }
func (h *Hub) homePath() string { return filepath.Join(h.cfg.State, "home") }
func (h *Hub) heldPath() string { return filepath.Join(h.cfg.State, "held.json") }

type savedMsg struct{ Channel, Text string }

// saveHeld keeps the messages waiting for a turn to end on disk, so a restart of the hub sends them
// once it is back instead of dropping them while their channel still waits for an answer.
func (h *Hub) saveHeld() {
	if h.cfg.State == "" {
		return
	}
	if len(h.held) == 0 {
		os.Remove(h.heldPath())
		return
	}
	out := make([]savedMsg, len(h.held))
	for i, m := range h.held {
		out[i] = savedMsg{m.channel, m.text}
	}
	b, _ := json.Marshal(out)
	os.MkdirAll(h.cfg.State, 0o755)
	os.WriteFile(h.heldPath(), b, 0o644)
}

func (h *Hub) loadHeld() {
	var saved []savedMsg
	if b, err := os.ReadFile(h.heldPath()); err != nil || json.Unmarshal(b, &saved) != nil {
		return
	}
	for _, m := range saved {
		h.held = append(h.held, msg{m.Channel, m.Text})
	}
	if len(saved) > 0 {
		log.Printf("hub: %d held message(s) kept from before a restart", len(saved))
	}
}

func (h *Hub) Start() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.start()
}

// HasConversation says whether this hub has ever talked to anyone. One that hasn't starts with its first message.
func (h *Hub) HasConversation() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sid != ""
}

func (h *Hub) start() error {
	os.MkdirAll(h.cfg.Dir, 0o755)
	args := append([]string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--replay-user-messages"}, h.cfg.Args...)
	switch {
	case h.sid == "":
		h.saveSID(NewID())
		args = append(args, "--session-id", h.sid)
	case written(h.sid):
		args = append(args, "--resume", h.sid)
	default:
		args = append(args, "--session-id", h.sid)
	}
	cmd := exec.Command(h.cfg.Bin, args...)
	cmd.Dir, cmd.Stderr = cmp.Or(startedIn(h.sid), h.cfg.Dir), os.Stderr
	cmd.Env = claude.StartEnv(h.sid, cmd.Dir)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	h.cmd, h.in, h.alive, h.fresh, h.ready = cmd, in, true, true, false
	log.Printf("hub: claude %d on %s", cmd.Process.Pid, h.sid)
	go h.read(cmd, out)
	unread := h.pending
	h.pending = nil
	if h.seed != "" {
		h.say(reset, h.seed)
		h.seed = ""
	}
	for _, m := range unread {
		h.send(m)
	}
	h.release()
	return nil
}

func (h *Hub) saveSID(sid string) {
	h.sid = sid
	os.MkdirAll(h.cfg.State, 0o755)
	if sid == "" {
		os.Remove(h.sidPath())
		return
	}
	os.WriteFile(h.sidPath(), []byte(sid+"\n"), 0o644)
}

// written is whether the session has a transcript yet: one that never had a turn can't be resumed.
func written(sid string) bool { return transcript(sid) != "" }

func transcript(sid string) string { return claude.Transcript(sid) }

// startedIn is the folder a written session was started in: Claude resumes a session only from there.
func startedIn(sid string) string {
	f, err := os.Open(transcript(sid))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var l struct{ Cwd string }
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Cwd != "" {
			return l.Cwd
		}
	}
	return ""
}

// NewID is a new session id.
func NewID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Left is a channel's connection going away. A phone connection lives exactly as long as a call, so the next
// call's first message must carry the phone mode again even though the last message was also the phone's
// (the previous call's end note).
func (h *Hub) Left(channel string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if spoken(channel) && h.last == channel {
		h.last = ""
	}
	if channel == Phone {
		h.onLine = ""
	}
}

// Say hands text from a channel to the session: "sent", or "held" until the running turn ends.
func (h *Hub) Say(channel, text string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.say(channel, text)
}

func (h *Hub) say(ch, text string) (string, error) {
	if !h.alive && h.sid == "" {
		if err := h.start(); err != nil {
			return "", err
		}
	}
	if !h.alive {
		return "", ErrRestarting
	}
	if ch == warm {
		return "sent", h.send(msg{ch, text})
	}
	if h.holds(ch) {
		h.held = append(h.held, msg{ch, text})
		h.saveHeld()
		h.emit(Event{Type: "held", Channel: ch})
		log.Printf("hub: held %s behind %v", ch, h.busy())
		return "held", nil
	}
	text = h.withNews(ch, text)
	if c := h.call; ch == Phone && c != nil && !c.told {
		text = c.envelope(h.cfg.Now()) + "\n" + text
		c.told = true
		if c.answered {
			h.call = nil
		}
	}
	if aside(ch) {
		text = h.asideNote(ch) + text
	}
	if ch == Phone && h.unsaid {
		text = "[hub: a report or a guest's message came in while you were on the call, see above; tell the user in this reply what they need to hear of it]\n" + text
		h.unsaid = false
	}
	if !aside(ch) && ch != reset {
		if !spoken(ch) {
			h.wroteAt = h.cfg.Now()
		}
		if ch != h.last {
			if mode := h.cfg.Mode(ch); mode != "" {
				text = fmt.Sprintf("[talk-mode: %s, until the next talk-mode line]\n%s\n[message]\n%s", ch, mode, text)
			}
		}
		h.last = ch
		if !spoken(ch) && ch != h.home {
			h.home = ch
			os.WriteFile(h.homePath(), []byte(ch+"\n"), 0o644)
		}
	}
	return "sent", h.send(msg{ch, text})
}

// send writes a message to claude. A claude that exits closes its stdin before read has seen it go, so a failed write
// is an error only when the message doesn't go to the next one.
func (h *Hub) send(m msg) error {
	h.pending = append(h.pending, m)
	err := h.write(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": m.text}})
	if err != nil && h.resending() {
		log.Printf("hub: %s goes to the next claude: %v", m.channel, err)
		h.cmd.Process.Kill()
		return nil
	}
	return err
}

// resending is whether the pending messages go to the next claude when this one exits.
func (h *Hub) resending() bool { return !h.stopped && !h.ready && h.fails < resends }

// aside is a channel whose messages are not the user talking: the reply reaches no one.
func aside(ch string) bool { return ch == Agent || ch == Guest }

// spoken is a live call, whose turns go first and whose reply is said out loud.
func spoken(ch string) bool { return ch == Phone || ch == GuestCall }

func guest(ch string) bool { return ch == Guest || ch == GuestCall }

// asideNote tells the session that its reply to a report or a guest reaches no one, and where
// the user is now, so it can decide whether and how to tell them.
func (h *Hub) asideNote(ch string) string {
	note := "[talk-mode: " + ch + ", for this message only]\n"
	if mode := h.cfg.Mode(ch); mode != "" {
		note += mode + "\n"
	}
	if h.cfg.GuestDesk {
		return note + "[message]\n"
	}
	where := "The user is not on a call"
	if h.onCall() {
		where = "The user is on a call with you right now"
		if h.onLine != "" {
			where = "The user is on a call, on the line with @" + h.onLine + " right now, so they don't hear you. They can come back to you at any moment; `atc call --reason TEXT` tells them on the line that you want them, for what can't wait"
		}
		h.unsaid = true
	}
	if h.home != "" {
		where += "; the user last wrote from " + h.home
	}
	if t := h.turn; t != nil && t.toUser() {
		where += ". You are in the middle of a reply to the user on " + t.route + " and this message joins it: unlike a report on its own, what you write in this turn reaches them there"
	}
	return note + "[now: " + where + "]\n[message]\n"
}

// onCall is whether the user is on a call: the talker holds its phone channel (it connects
// before a call rings and keeps it between calls, and a guest's call is guest-call instead) and
// the line says a call is on.
func (h *Hub) onCall() bool {
	for s := range h.subs {
		if !s.all && s.channel == Phone {
			if h.cfg.Call.URL == "" {
				return true
			}
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			return h.cfg.Call.onCall(ctx)
		}
	}
	return false
}

// holds is the routing rule for a message that arrives while the session is busy: it joins the
// running turn, except that text waits while the phone is part of it, so a call never reads out
// an answer meant for a screen, and everything waits for a handover to finish.
func (h *Hub) holds(ch string) bool {
	if ch == reset {
		return false
	}
	if h.handover != nil {
		return true
	}
	if spoken(ch) {
		return false
	}
	return slices.ContainsFunc(h.busy(), spoken)
}

func (h *Hub) busy() []string {
	var out []string
	if h.turn != nil {
		out = append(out, h.turn.channels...)
	}
	for _, m := range h.pending {
		out = append(out, m.channel)
	}
	return out
}

func (h *Hub) heard(ch string) bool {
	if aside(ch) {
		return true
	}
	for s := range h.subs {
		if s.all || s.channel == ch {
			return true
		}
	}
	return false
}

func (h *Hub) release() {
	if len(h.held) == 0 {
		return
	}
	held := h.held
	h.held = nil
	for _, m := range held {
		if h.holds(m.channel) || !h.alive || !h.heard(m.channel) {
			h.held = append(h.held, m)
			continue
		}
		h.say(m.channel, m.text)
	}
	h.saveHeld()
}

func (h *Hub) write(v any) error {
	b, _ := json.Marshal(v)
	_, err := h.in.Write(append(b, '\n'))
	return err
}

// Interrupt stops the running turn. A channel that is not forcing it (the phone's barge-in)
// only cuts what is being said to it, and lets a running tool finish first so its result is kept.
// Claude Code replays a message only about two seconds after taking it, when its answer starts;
// a cut in that time (the user's turn reopened right after it was sent) stops the turn before it began.
func (h *Hub) Interrupt(ch string, force bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.turn
	if h.alive && t == nil && len(h.pending) > 0 && h.pending[0].channel == ch {
		h.cut()
		h.cutEarly = true
		log.Printf("hub: cut %s before claude replayed it", ch)
		return true
	}
	if t == nil || !force && t.route != ch {
		return false
	}
	if !force && t.tools > 0 {
		t.cutAfter = true
	} else {
		h.cut()
	}
	t.interrupted = true
	for _, c := range t.channels {
		if c != ch {
			h.emit(Event{Type: "notice", Channel: c, Text: "interrupted from " + ch})
		}
	}
	return true
}

func (h *Hub) cut() {
	h.write(map[string]any{"type": "control_request", "request_id": fmt.Sprintf("int%d", time.Now().UnixNano()),
		"request": map[string]string{"subtype": "interrupt"}})
}

type usage struct {
	Input       int `json:"input_tokens"`
	CacheRead   int `json:"cache_read_input_tokens"`
	CacheCreate int `json:"cache_creation_input_tokens"`
}

type line struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	IsReplay  bool   `json:"isReplay"`
	Parent    string `json:"parent_tool_use_id"`
	Message   struct {
		Content json.RawMessage `json:"content"`
		Usage   *usage          `json:"usage"`
	} `json:"message"`
	Event struct {
		Type         string `json:"type"`
		ContentBlock struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
	} `json:"event"`
}

func (h *Hub) read(cmd *exec.Cmd, out io.Reader) {
	r := bufio.NewReaderSize(out, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(b)) > 0 {
			var l line
			if json.Unmarshal(b, &l) == nil {
				h.mu.Lock()
				if !h.stopped {
					h.event(l)
				}
				h.mu.Unlock()
			}
		}
		if err != nil {
			break
		}
	}
	err := cmd.Wait()
	h.mu.Lock()
	h.alive = false
	if h.stopped {
		h.mu.Unlock()
		return
	}
	log.Printf("hub: claude %d exited: %v", cmd.Process.Pid, err)
	if t := h.turn; t != nil {
		for _, c := range t.channels {
			h.emit(Event{Type: "error", Channel: c, Error: "claude exited mid-turn, the reply is lost"})
		}
	}
	if h.resending() {
		if len(h.pending) > 0 {
			log.Printf("hub: %d unread message(s) go to the next claude", len(h.pending))
		}
	} else {
		for _, m := range h.pending {
			h.emit(Event{Type: "error", Channel: m.channel, Error: "claude exited before reading your message"})
		}
		h.pending = nil
	}
	if h.handover != nil && !slices.ContainsFunc(h.pending, func(m msg) bool { return m.channel == reset }) {
		log.Printf("hub: claude exited before its handover note was done, the conversation goes on")
		h.handover = nil
	}
	h.turn = nil
	h.emit(Event{Type: "notice", Text: "claude restarted"})
	quick := h.fails
	if h.seed == "" {
		h.fails++
	}
	h.mu.Unlock()
	time.Sleep(time.Duration(min(quick*quick+1, 30)) * time.Second)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	if err := h.start(); err != nil {
		log.Printf("hub: start claude: %v", err)
	}
}

func (h *Hub) event(l line) {
	switch {
	case l.Type == "system" && l.Subtype == "init":
		h.fails, h.ready = 0, true
		if l.SessionID != "" && l.SessionID != h.sid {
			log.Printf("hub: session %s is now %s", h.sid, l.SessionID)
			h.saveSID(l.SessionID)
		}
		h.emit(Event{Type: "session", Text: h.sid})
	case l.Type == "user" && l.IsReplay && len(l.Message.Content) > 0 && l.Message.Content[0] == '"' && len(h.pending) > 0:
		var replayed string
		json.Unmarshal(l.Message.Content, &replayed)
		for i, m := range h.pending {
			if i > 0 && !strings.Contains(replayed, m.text) {
				break
			}
			h.pending = h.pending[1:]
			h.take(m.channel)
		}
	case l.Type == "user" && !l.IsReplay && l.Parent == "" && h.turn != nil && h.turn.tools > 0:
		var blocks []struct{ Type string }
		json.Unmarshal(l.Message.Content, &blocks)
		for _, b := range blocks {
			if b.Type == "tool_result" {
				h.turn.tools--
				h.emit(Event{Type: "tool_done", Channel: h.turn.route})
			}
		}
		if h.turn.tools <= 0 && h.turn.cutAfter {
			h.turn.tools, h.turn.cutAfter = 0, false
			h.cut()
		}
	case l.Type == "assistant" && l.Message.Usage != nil:
		u := l.Message.Usage
		h.context = u.Input + u.CacheRead + u.CacheCreate
	case l.Type == "result":
		t := h.turn
		if t == nil || !slices.Equal(t.channels, []string{warm}) {
			h.lastTurn = h.cfg.Now()
			h.spoke = h.lastTurn
		}
		h.turn = nil
		if t == nil && h.cutEarly && len(h.pending) > 0 {
			m := h.pending[0]
			h.pending, h.cutEarly = h.pending[1:], false
			log.Printf("hub: turn [%s] cut before it began", m.channel)
			h.emit(Event{Type: "done", Channel: m.channel, Interrupted: true, Subtype: l.Subtype})
			if len(h.pending) == 0 {
				h.release()
			}
			return
		}
		if t == nil {
			return
		}
		log.Printf("hub: turn %v ended (%s), context %d", t.channels, l.Subtype, h.context)
		for _, c := range t.channels {
			h.emit(Event{Type: "done", Channel: c, Interrupted: t.interrupted, Subtype: l.Subtype})
		}
		if slices.Contains(t.channels, reset) && h.handover != nil {
			h.freshStart()
			return
		}
		if len(h.pending) == 0 {
			h.release()
		}
	case l.Type == "stream_event" && h.turn != nil:
		h.stream(l)
	}
}

// take is Claude taking in a message from ch: it starts the turn or joins it. Claude Code merges
// messages queued while it was busy into one, so one replay can read several.
func (h *Hub) take(ch string) {
	h.emit(Event{Type: "read", Channel: ch})
	if h.turn == nil {
		h.turn = &turn{channels: []string{ch}, wrote: map[string]bool{}, interrupted: h.cutEarly}
		h.cutEarly = false
		h.emit(Event{Type: "turn", Channel: ch})
	} else if !slices.Contains(h.turn.channels, ch) {
		h.turn.channels = append(h.turn.channels, ch)
		h.emit(Event{Type: "joined", Channel: ch})
	}
	if !aside(ch) || !h.turn.toUser() {
		h.turn.route = ch
	}
}

// toUser is whether the turn's text goes to the user: a report or a guest's message joining it
// doesn't take that away, since its own reply would reach no one.
func (t *turn) toUser() bool {
	return t.route != "" && !aside(t.route) && t.route != warm && t.route != reset
}

func (h *Hub) stream(l line) {
	t, ev := h.turn, l.Event
	switch ev.Type {
	case "content_block_start":
		switch ev.ContentBlock.Type {
		case "text":
			t.block, t.inText = t.route, true
			t.text.Reset()
			if t.wrote[t.block] {
				h.emit(Event{Type: "text", Channel: t.block, Delta: "\n\n"})
			}
		case "tool_use":
			if l.Parent == "" {
				t.tools++
			}
			t.tool = &toolInput{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
			h.emit(Event{Type: "tool", Channel: t.route, ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name})
		}
	case "content_block_delta":
		if ev.Delta.Type == "input_json_delta" && t.tool != nil {
			t.tool.json.WriteString(ev.Delta.PartialJSON)
			if t.tool.enough() {
				h.sendToolInput(t)
			}
			return
		}
		if ev.Delta.Type != "text_delta" || !t.inText {
			return
		}
		t.text.WriteString(ev.Delta.Text)
		t.wrote[t.block] = true
		if h.handover != nil && slices.Contains(t.channels, reset) {
			h.handover.WriteString(ev.Delta.Text)
		}
		h.emit(Event{Type: "text", Channel: t.block, Delta: ev.Delta.Text})
	case "content_block_stop":
		if t.tool != nil {
			h.sendToolInput(t)
			t.tool = nil
		}
		if t.inText && strings.TrimSpace(t.text.String()) != "" {
			h.emit(Event{Type: "block", Channel: t.block, Text: t.text.String()})
		}
		t.inText = false
	}
}

// sendToolInput passes the tool call's input on once, as soon as there is enough of it to say what the call does (a long
// message to a session streams for seconds), so a channel can say what the tool is doing; it may end mid-JSON. A session
// it names is looked up off the lock, so the event can come after a later tool's: its ID says whose it is.
func (h *Hub) sendToolInput(t *turn) {
	if t.tool.sent {
		return
	}
	t.tool.sent = true
	e := Event{Type: "tool_input", Channel: t.route, ID: t.tool.id, Name: t.tool.name, Text: t.tool.json.String()}
	ref := t.tool.session()
	if ref == "" || h.cfg.SessionTitle == nil {
		h.emit(e)
		return
	}
	go func() {
		e.Title = h.cfg.SessionTitle(ref)
		h.mu.Lock()
		defer h.mu.Unlock()
		h.emit(e)
	}()
}

func (h *Hub) emit(e Event) {
	if e.Channel == warm {
		return
	}
	for s := range h.subs {
		if !s.all && e.Channel != "" && s.channel != e.Channel || !s.all && e.Type == "session" {
			continue
		}
		select {
		case s.ch <- e:
		default:
			log.Printf("hub: %s is not reading, dropped it", s.channel)
			delete(h.subs, s)
			close(s.ch)
		}
	}
}

// Subscribe gets the events of one channel, or of all of them when channel is "".
func (h *Hub) Subscribe(channel string) (<-chan Event, func()) {
	s := &sub{channel: channel, all: channel == "", ch: make(chan Event, 4096)}
	h.mu.Lock()
	h.subs[s] = true
	h.talked = h.talked || spoken(channel)
	if s.all && h.sid != "" {
		s.ch <- Event{Type: "session", Text: h.sid}
	}
	h.release()
	h.mu.Unlock()
	return s.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.subs[s] {
			delete(h.subs, s)
			close(s.ch)
		}
	}
}

func (h *Hub) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := Status{Session: h.sid, Alive: h.alive, Context: h.context, IdleS: int(h.cfg.Now().Sub(h.lastTurn).Seconds()),
		Pending: []string{}, Held: []string{}, Home: h.home, OnLine: h.onLine, Channels: map[string]int{}, Reset: h.cfg.Reset, Dir: h.cfg.Dir}
	if ents, err := os.ReadDir(filepath.Join(h.cfg.State, "handovers")); err == nil {
		for _, e := range ents {
			if i, err := e.Info(); err == nil && i.ModTime().After(st.LastReset) {
				st.LastReset = i.ModTime()
			}
		}
	}
	if h.cmd != nil && h.cmd.Process != nil {
		st.PID = h.cmd.Process.Pid
	}
	if h.turn != nil {
		st.Owners, st.Route = h.turn.channels, h.turn.route
	}
	for _, m := range h.pending {
		st.Pending = append(st.Pending, m.channel)
	}
	for _, m := range h.held {
		st.Held = append(st.Held, m.channel)
	}
	if h.call != nil {
		st.Call = "dialing"
		if h.call.answered {
			st.Call = "answered"
		}
	}
	for s := range h.subs {
		if !s.all {
			st.Channels[s.channel]++
		}
	}
	return st
}

func (h *Hub) idle() bool {
	return h.turn == nil && len(h.pending) == 0 && len(h.held) == 0 && h.call == nil
}

var ErrBusy = errors.New("a turn is running")

// Reset starts the conversation over: the session writes a handover note in one last turn, and
// a new session starts with it as its first message.
func (h *Hub) Reset(why string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.idle() || h.handover != nil {
		return ErrBusy
	}
	return h.reset(why)
}

func (h *Hub) reset(why string) error {
	log.Printf("hub: reset (%s), context %d", why, h.context)
	h.handover = &strings.Builder{}
	_, err := h.say(reset, modes.Line("hub.handover"))
	if err != nil {
		h.handover = nil
	}
	return err
}

func (h *Hub) freshStart() {
	note := strings.TrimSpace(h.handover.String())
	h.handover = nil
	old := h.sid
	dir := filepath.Join(h.cfg.State, "handovers")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, h.cfg.Now().Format("20060102-150405")+"-"+old[:min(8, len(old))]+".md"), []byte(note+"\n"), 0o644)
	h.seed = fmt.Sprintf(modes.Line("hub.new_session"), old, note)
	h.saveSID("")
	h.last, h.context = "", 0
	h.emit(Event{Type: "reset", Text: old})
	h.cmd.Process.Signal(syscall.SIGTERM)
}

// Watch applies the reset rule (cfg.Reset) every tick.
func (h *Hub) Watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		h.tick(ctx)
	}
}

// tick starts the conversation over when the reset rule says so, or keeps its cache warm.
func (h *Hub) tick(ctx context.Context) {
	if why := h.due(); why != "" && !h.cfg.Call.onCall(ctx) {
		h.mu.Lock()
		if h.idle() && h.handover == nil && h.alive {
			h.reset(why)
		}
		h.mu.Unlock()
	}
	if h.warmDue() && !h.cfg.Call.onCall(ctx) {
		h.mu.Lock()
		if h.warmDueLocked() {
			h.warmedAt = h.cfg.Now()
			if _, err := h.say(warm, history.KeepWarmPrompt); err != nil {
				log.Printf("hub: keep warm: %v", err)
			} else {
				log.Printf("hub: keep warm, %s since its last turn, context %d", h.warmedAt.Sub(h.lastTurn).Round(time.Minute), h.context)
			}
		}
		h.mu.Unlock()
	}
}

func (h *Hub) warmDue() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.warmDueLocked()
}

// warmDueLocked is whether an idle conversation is due a keep-warm turn: one this process has used, quiet for
// history.WarmEvery since its last turn or ping, and still within cfg.KeepWarm of its last real turn.
func (h *Hub) warmDueLocked() bool {
	if h.cfg.KeepWarm <= 0 || !h.alive || !h.idle() || h.handover != nil || h.context == 0 || h.spoke.IsZero() {
		return false
	}
	now := h.cfg.Now()
	used := h.lastTurn
	if h.warmedAt.After(used) {
		used = h.warmedAt
	}
	return now.Sub(used) >= history.WarmEvery && now.Sub(h.lastTurn) <= h.cfg.KeepWarm
}

func (h *Hub) due() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	quiet := h.cfg.Now().Sub(h.lastTurn)
	if !h.idle() || h.handover != nil {
		return ""
	}
	return h.cfg.Reset.Due(quiet, h.context)
}

// Stop ends the claude process for good, for tests and shutdown.
func (h *Hub) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	if h.cmd != nil && h.cmd.Process != nil {
		h.in.Close()
		h.cmd.Process.Kill()
	}
	for _, sub := range h.lines {
		go sub.Stop()
	}
}
