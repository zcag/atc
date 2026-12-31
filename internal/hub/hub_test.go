package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/zcag/atc/internal/startover"
)

func TestMain(m *testing.M) {
	if os.Getenv("HUB_FAKE_CLAUDE") == "1" {
		fakeClaude()
		return
	}
	os.Exit(m.Run())
}

// fakeClaude speaks enough stream-json for the hub: it replays each message, answers
// "echo: <message>", and for a message containing TOOL runs a tool first, taking in what
// arrives meanwhile as joined messages, the way Claude reads them at a tool boundary. The tool
// runs until the test releases it (rig.release) and holds once more after its result, so a test
// acts while a tool runs however slow the machine is.
func fakeClaude() {
	if f := os.Getenv("HUB_FAKE_REFUSE"); f != "" && os.Remove(f) == nil {
		os.Exit(1)
	}
	sid := ""
	for i, a := range os.Args {
		if (a == "--session-id" || a == "--resume") && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
	}
	out := json.NewEncoder(os.Stdout)
	emit := func(v map[string]any) { out.Encode(v) }
	se := func(ev map[string]any) { emit(map[string]any{"type": "stream_event", "event": ev}) }
	textBlock := func(s string) {
		se(map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "text"}})
		for _, w := range strings.SplitAfter(s, " ") {
			se(map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": w}})
		}
		se(map[string]any{"type": "content_block_stop"})
	}
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	tokens := 0
	replay := func(text string) {
		emit(map[string]any{"type": "user", "isReplay": true, "message": map[string]any{"role": "user", "content": text}})
		tokens += 1000
	}
	for l := range lines {
		var m struct {
			Type    string
			Message struct{ Content string }
		}
		json.Unmarshal([]byte(l), &m)
		if m.Type != "user" {
			continue
		}
		text := m.Message.Content
		if strings.Contains(text, "SLOW") && cutBeforeReplay(lines) {
			emit(map[string]any{"type": "result", "subtype": "error_during_execution"})
			continue
		}
		replay(text)
		if strings.Contains(text, "[hub: this conversation is closing") {
			if f := os.Getenv("HUB_FAKE_STUCK_NOTE"); f != "" && os.Remove(f) == nil {
				textBlock("HALF A")
				<-lines
			}
			textBlock("HANDOVER NOTE")
		} else if strings.Contains(text, "TOOL") {
			textBlock("looking")
			se(map[string]any{"type": "content_block_start", "content_block": map[string]any{"type": "tool_use", "name": "Bash"}})
			se(map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"description": `}})
			se(map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "input_json_delta", "partial_json": `"Inbox status"}`}})
			se(map[string]any{"type": "content_block_stop"})
			var joined []string
			interrupted := func() bool {
				for l := range lines {
					var j struct {
						Type    string
						Request struct{ Subtype string }
						Message struct{ Content string }
					}
					json.Unmarshal([]byte(l), &j)
					switch {
					case j.Type == release:
						return false
					case j.Type == "control_request" && j.Request.Subtype == "interrupt":
						return true
					case j.Type == "user":
						replay(j.Message.Content)
						joined = append(joined, last(j.Message.Content))
					}
				}
				return true
			}
			if interrupted() {
				textBlock("tool cancelled")
				emit(map[string]any{"type": "result", "subtype": "error_during_execution"})
				continue
			}
			emit(map[string]any{"type": "user", "parent_tool_use_id": nil, "message": map[string]any{"role": "user",
				"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}}}})
			if interrupted() {
				emit(map[string]any{"type": "result", "subtype": "error_during_execution"})
				continue
			}
			textBlock("done " + strings.Join(joined, "+"))
		} else {
			textBlock("echo: " + last(text))
		}
		emit(map[string]any{"type": "assistant", "message": map[string]any{"usage": map[string]int{"input_tokens": tokens}}})
		emit(map[string]any{"type": "result", "subtype": "success"})
	}
}

// cutBeforeReplay is Claude Code taking ~2 s to replay a message: an interrupt in that time ends
// the turn without the message ever being replayed. Here that time lasts until the next line:
// an interrupt, or the test's release.
func cutBeforeReplay(lines chan string) bool {
	return strings.Contains(<-lines, `"interrupt"`)
}

// release is the line a test writes to the fake's stdin to let a held step go on.
const release = "test_release"

func last(text string) string {
	lines := strings.Split(text, "\n")
	return lines[len(lines)-1]
}

type rig struct {
	t   *testing.T
	h   *Hub
	srv *httptest.Server
}

func newRig(t *testing.T, call CallConfig) *rig { return newRigAt(t, call, nil) }

func newRigAt(t *testing.T, call CallConfig, now func() time.Time) *rig {
	exe, _ := os.Executable()
	t.Setenv("HUB_FAKE_CLAUDE", "1")
	h := New(Config{Bin: exe, Dir: t.TempDir(), State: t.TempDir(), Call: call, Now: now,
		Mode: func(ch string) string {
			if ch == "agent" {
				return ""
			}
			return "MODE " + ch
		}})
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { srv.Close(); h.Stop() })
	return &rig{t, h, srv}
}

// release lets the fake's held step go on. The hub writes it after everything it wrote before,
// so a message sent first is read first.
func (r *rig) release() {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	if err := r.h.write(map[string]string{"type": release}); err != nil {
		r.t.Fatal(err)
	}
}

// finishTool releases a running tool and the step after its result.
func (r *rig) finishTool() { r.release(); r.release() }

type conn struct {
	t  *testing.T
	ws *websocket.Conn
	ev chan Event
}

func (r *rig) dial(channel string) *conn {
	path := "/ws?channel=" + channel
	if channel == "" {
		path = "/events"
	}
	ws, _, err := websocket.Dial(context.Background(), strings.Replace(r.srv.URL, "http", "ws", 1)+path, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	c := &conn{r.t, ws, make(chan Event, 256)}
	go func() {
		for {
			var e Event
			if wsjson.Read(context.Background(), ws, &e) != nil {
				close(c.ev)
				return
			}
			c.ev <- e
		}
	}()
	r.t.Cleanup(func() { ws.CloseNow() })
	return c
}

func (c *conn) send(typ, text string) {
	if err := wsjson.Write(context.Background(), c.ws, map[string]string{"type": typ, "text": text}); err != nil {
		c.t.Fatal(err)
	}
}

// until collects events up to and including the first of type typ.
func (c *conn) until(typ string) []Event {
	var got []Event
	for {
		select {
		case e, ok := <-c.ev:
			if !ok {
				c.t.Fatalf("closed waiting for %s, got %v", typ, got)
			}
			got = append(got, e)
			if e.Type == typ {
				return got
			}
		case <-time.After(5 * time.Second):
			c.t.Fatalf("no %s, got %v", typ, got)
		}
	}
}

func said(es []Event) string {
	var b strings.Builder
	for _, e := range es {
		if e.Type == "text" {
			b.WriteString(e.Delta)
		}
	}
	return b.String()
}

func types(es []Event, typ string) int {
	n := 0
	for _, e := range es {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func TestModeInlinedOnChannelChangeOnly(t *testing.T) {
	r := newRig(t, CallConfig{})
	atc := r.dial("atc")
	all := r.dial("")
	atc.send("message", "hi")
	es := atc.until("done")
	if got := said(es); got != "echo: hi" || types(es, "block") != 1 {
		t.Fatalf("reply %q, events %v", got, es)
	}
	first := all.until("done")
	if first[0].Type != "session" {
		t.Fatalf("watcher first event %v", first[0])
	}
	atc.send("message", "again")
	atc.until("done")
	b, _ := os.ReadFile(filepath.Join(r.h.cfg.State, "home"))
	if strings.TrimSpace(string(b)) != "atc" {
		t.Fatalf("home %q", b)
	}
}

func TestPrefix(t *testing.T) {
	r := newRig(t, CallConfig{})
	var mu sync.Mutex
	var written []string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		written = append(written, string(b))
		mu.Unlock()
		return in.Write(b)
	})
	r.h.mu.Unlock()
	atc, wa := r.dial("atc"), r.dial("whatsapp")
	atc.send("message", "one")
	atc.until("done")
	atc.send("message", "two")
	atc.until("done")
	wa.send("message", "three")
	wa.until("done")
	mu.Lock()
	defer mu.Unlock()
	want := []string{"[talk-mode: atc, until the next talk-mode line]\\nMODE atc\\n[message]\\none", "\"two\"", "[talk-mode: whatsapp, until the next talk-mode line]\\nMODE whatsapp\\n[message]\\nthree"}
	for i, w := range want {
		if !strings.Contains(written[i], w) {
			t.Errorf("message %d: %s, want %s", i, written[i], w)
		}
	}
}

func TestEachCallStartsInPhoneMode(t *testing.T) {
	r := newRig(t, CallConfig{})
	var mu sync.Mutex
	var written []string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		written = append(written, string(b))
		mu.Unlock()
		return in.Write(b)
	})
	r.h.mu.Unlock()
	first := r.dial(Phone)
	first.send("message", "alo")
	first.until("done")
	first.ws.Close(websocket.StatusNormalClosure, "")
	for i := 0; ; i++ {
		r.h.mu.Lock()
		last := r.h.last
		r.h.mu.Unlock()
		if last == "" {
			break
		}
		if i > 200 {
			t.Fatal("the hub never noticed the call ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	second := r.dial(Phone)
	second.send("message", "alo again")
	second.until("done")
	mu.Lock()
	defer mu.Unlock()
	for i, w := range []string{"alo", "alo again"} {
		if !strings.Contains(written[i], "[talk-mode: phone,") || !strings.Contains(written[i], w) {
			t.Errorf("call %d's first message: %s", i+1, written[i])
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }
func (f writerFunc) Close() error                { return nil }

func TestTextWaitsForPhoneTurn(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone, wa := r.dial("phone"), r.dial("whatsapp")
	phone.send("message", "TOOL check")
	first := phone.until("tool")
	wa.send("message", "hello")
	if es := wa.until("held"); len(es) != 1 {
		t.Fatalf("whatsapp got %v before held", es)
	}
	r.finishTool()
	ps := append(first, phone.until("done")...)
	if got := said(ps); got != "looking\n\ndone " {
		t.Fatalf("phone heard %q", got)
	}
	if got := said(wa.until("done")); got != "echo: hello" {
		t.Fatalf("whatsapp got %q", got)
	}
}

func TestCutBeforeReplay(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone := r.dial("phone")
	phone.send("message", "SLOW half a question")
	phone.send("interrupt", "")
	es := phone.until("done")
	if got := said(es); got != "" || !es[len(es)-1].Interrupted {
		t.Fatalf("said %q, done %+v", got, es[len(es)-1])
	}
	phone.send("message", "the whole question")
	if got := said(phone.until("done")); got != "echo: the whole question" {
		t.Fatalf("after the cut: %q", got)
	}
	if st := r.h.Status(); len(st.Pending) != 0 {
		t.Fatalf("pending %v", st.Pending)
	}
}

func TestToolDoneReachesThePhone(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone := r.dial("phone")
	phone.send("message", "TOOL check")
	es := phone.until("tool")
	r.finishTool()
	es = append(es, phone.until("done")...)
	if types(es, "tool") != 1 || types(es, "tool_done") != 1 {
		t.Fatalf("events %v", es)
	}
	var order []string
	for _, e := range es {
		if e.Type == "tool" || e.Type == "tool_done" || e.Type == "done" {
			order = append(order, e.Type)
		}
	}
	if strings.Join(order, ",") != "tool,tool_done,done" {
		t.Fatalf("order %v", order)
	}
	var in []Event
	for _, e := range es {
		if e.Type == "tool_input" {
			in = append(in, e)
		}
	}
	if len(in) != 1 || in[0].Name != "Bash" || in[0].Text != `{"description": "Inbox status"}` {
		t.Fatalf("tool_input %+v", in)
	}
}

func TestToolInputGoesOutOnceItSaysWhatTheCallDoes(t *testing.T) {
	long := strings.Repeat("x", 2*toolInputEnough)
	for _, c := range []struct {
		tool, partial, ref string
		enough             bool
	}{
		{"mcp__atc__send", `{"session": "@op`, "", false},
		{"mcp__atc__send", `{"session": "@ops", "te`, "@ops", true},
		{"mcp__atc__send", `{"text": "\"session\": \"@garden\" ` + long, "", false},
		{"mcp__atc__state", `{"agent": "tracker"`, "@tracker", true},
		{"Bash", `{"command": "` + long, "", false},
		{"Bash", `{"command": "` + long + `", "description": "Inbox status"`, "", true},
		{"WebSearch", `{"query": "` + long, "", true},
	} {
		in := toolInput{name: c.tool}
		in.json.WriteString(c.partial)
		if in.enough() != c.enough || in.session() != c.ref {
			t.Errorf("%s %.40s: enough %v, session %q", c.tool, c.partial, in.enough(), in.session())
		}
	}
}

func TestToolInputCarriesItsTargetsTitle(t *testing.T) {
	r := newRig(t, CallConfig{})
	r.h.cfg.SessionTitle = func(ref string) string { return map[string]string{"0c1d2e3f": "Garden gate"}[ref] }
	phone := r.dial("phone")
	for ref, want := range map[string]string{"0c1d2e3f": "Garden gate", "ffffffff": ""} {
		r.h.mu.Lock()
		in := &toolInput{id: "t-" + ref, name: "mcp__atc__send"}
		in.json.WriteString(`{"session": "` + ref + `", "text": "hel`)
		r.h.sendToolInput(&turn{route: "phone", tool: in})
		r.h.mu.Unlock()
		es := phone.until("tool_input")
		if e := es[len(es)-1]; e.ID != "t-"+ref || e.Title != want {
			t.Fatalf("%s: %+v", ref, e)
		}
	}
}

func TestJoinRoutesToNewest(t *testing.T) {
	r := newRig(t, CallConfig{})
	atc, wa := r.dial("atc"), r.dial("whatsapp")
	atc.send("message", "TOOL build")
	first := atc.until("tool")
	wa.send("message", "status?")
	ws := wa.until("joined")
	r.finishTool()
	ws = append(ws, wa.until("done")...)
	if types(ws, "joined") != 1 || said(ws) != "done status?" {
		t.Fatalf("whatsapp %v", ws)
	}
	as := append(first, atc.until("done")...)
	if said(as) != "looking" {
		t.Fatalf("atc got %q", said(as))
	}
}

func TestAgentReportReachesNoOne(t *testing.T) {
	r := newRig(t, CallConfig{})
	var mu sync.Mutex
	var written []string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		written = append(written, string(b))
		mu.Unlock()
		return in.Write(b)
	})
	r.h.mu.Unlock()
	wa, all := r.dial("whatsapp"), r.dial("")
	wa.send("message", "start it")
	wa.until("done")
	all.until("done")
	r.h.Say(Agent, "report: done")
	if es := all.until("done"); said(es) != "echo: report: done" || es[len(es)-1].Channel != Agent {
		t.Fatalf("agent turn %v", es)
	}
	select {
	case e := <-wa.ev:
		t.Fatalf("whatsapp got %v", e)
	case <-time.After(200 * time.Millisecond):
	}
	mu.Lock()
	note := written[len(written)-1]
	mu.Unlock()
	if !strings.Contains(note, "not on a call; the user last wrote from whatsapp") {
		t.Fatalf("agent note %s", note)
	}

	ph := r.dial(Phone)
	r.h.Say(Agent, "report: merged")
	all.until("done")
	ph.send("message", "ne oldu")
	if got := said(ph.until("done")); got != "echo: ne oldu" {
		t.Fatalf("phone got %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	agent, phone := written[len(written)-2], written[len(written)-1]
	if !strings.Contains(agent, "on a call with you right now") || !strings.Contains(phone, "a report or a guest's message came in while you were on the call") {
		t.Fatalf("agent %s\nphone %s", agent, phone)
	}
}

func TestReportJoiningAReplyLeavesItWithTheUser(t *testing.T) {
	r := newRig(t, CallConfig{})
	var mu sync.Mutex
	var written []string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		written = append(written, string(b))
		mu.Unlock()
		return in.Write(b)
	})
	r.h.mu.Unlock()
	wa, all := r.dial("whatsapp"), r.dial("")
	wa.send("message", "TOOL check the phone")
	wa.until("tool")
	r.h.Say(Agent, "report: adb is back")
	for {
		if e := all.until("joined"); e[len(e)-1].Channel == Agent {
			break
		}
	}
	wa.send("message", "and the toggle?")
	wa.until("read")
	r.h.Say(Agent, "report: drift-watch live")
	r.finishTool()
	es := wa.until("done")
	if got := said(es); !strings.Contains(got, "done report: adb is back+and the toggle?+report: drift-watch live") {
		t.Fatalf("whatsapp got %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	notes := 0
	for _, w := range written {
		if strings.Contains(w, "report: ") && strings.Contains(w, "in the middle of a reply to the user on whatsapp") {
			notes++
		}
	}
	if notes != 2 {
		t.Fatalf("%d of 2 reports told they join the reply: %v", notes, written)
	}
}

func TestInterruptByPhoneOnlyWhenItsOwn(t *testing.T) {
	r := newRig(t, CallConfig{})
	atc := r.dial("atc")
	atc.send("message", "TOOL long")
	atc.until("tool")
	if r.h.Interrupt("phone", false) {
		t.Fatal("phone cut an atc turn")
	}
	if !r.h.Interrupt("whatsapp", true) {
		t.Fatal("forced interrupt refused")
	}
	if es := atc.until("done"); !es[len(es)-1].Interrupted {
		t.Fatalf("done %v", es[len(es)-1])
	}
}

func TestBargeInLetsTheToolFinish(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone := r.dial("phone")
	phone.send("message", "TOOL send it")
	phone.until("tool")
	if !r.h.Interrupt(Phone, false) {
		t.Fatal("barge-in refused")
	}
	r.release()
	es := phone.until("done")
	if strings.Contains(said(es), "cancelled") || strings.Contains(said(es), "done") || !es[len(es)-1].Interrupted {
		t.Fatalf("said %q, done %v", said(es), es[len(es)-1])
	}
	phone.send("message", "next")
	if es := phone.until("done"); !strings.Contains(said(es), "echo: next") {
		t.Fatalf("after the cut: %q", said(es))
	}
}

type line_ struct {
	mu      sync.Mutex
	states  []lineState
	dialed  []string
	via     []string
	reasons []string
	hangups int
}

func (l *line_) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		switch r.URL.Path {
		case "/status":
			st := l.states[0]
			if len(l.states) > 1 {
				l.states = l.states[1:]
			}
			json.NewEncoder(w).Encode(st)
		case "/dial":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			l.dialed = append(l.dialed, b["number"])
			l.reasons = append(l.reasons, b["reason"])
			v, ok := b["via"]
			if !ok {
				v = "-"
			}
			l.via = append(l.via, v)
			fmt.Fprint(w, `{"ok":true}`)
		case "/hangup":
			l.hangups++
			fmt.Fprint(w, `{"ok":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCallAnswered(t *testing.T) {
	l := &line_{states: []lineState{{"idle", "idle"}, {"offhook", "dialing"}, {"offhook", "alerting"}, {"offhook", "active"}}}
	at := time.Date(2026, 1, 2, 9, 41, 0, 0, time.Local)
	r := newRigAt(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond}, func() time.Time { return at })
	out, err := r.h.Call(context.Background(), CallReq{Reason: "deploy done", From: "[from session \"x\"]"})
	if err != nil || out != Answered {
		t.Fatalf("%s %v", out, err)
	}
	if l.dialed[0] != "+900" || l.reasons[0] != "deploy done" {
		t.Fatalf("dialed %v, reasons %v", l.dialed, l.reasons)
	}
	var mu sync.Mutex
	var written string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) { mu.Lock(); written += string(b); mu.Unlock(); return in.Write(b) })
	r.h.mu.Unlock()
	phone := r.dial("phone")
	phone.send("message", "[the user picked up]")
	phone.until("done")
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(written, "[message]\\n[phone · 09:41 · you called the user, they picked up · reason: deploy done]\\n[from session \\\"x\\\"]\\n[the user") {
		t.Fatalf("phone message: %s", written)
	}
	if r.h.Status().Call != "" {
		t.Fatal("call still pending after the phone spoke")
	}
}

func TestCallOpeningWrittenWhileRinging(t *testing.T) {
	states := []lineState{{"idle", "idle"}, {"offhook", "dialing"}}
	for range 40 {
		states = append(states, lineState{"offhook", "alerting"})
	}
	l := &line_{states: append(states, lineState{"offhook", "active"})}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond})
	var mu sync.Mutex
	var written string
	in := r.h.in
	r.h.mu.Lock()
	r.h.in = writerFunc(func(b []byte) (int, error) { mu.Lock(); written += string(b); mu.Unlock(); return in.Write(b) })
	r.h.mu.Unlock()
	done := make(chan string)
	go func() { out, _ := r.h.Call(context.Background(), CallReq{Reason: "deploy done"}); done <- out }()
	for r.h.Status().Call != "dialing" {
		time.Sleep(time.Millisecond)
	}
	phone := r.dial("phone")
	phone.send("message", "[opening]")
	phone.until("done")
	if out := <-done; out != Answered {
		t.Fatal(out)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(written, "you called the user, it is ringing, this is the first thing they hear when they pick up · reason: deploy done]\\n[opening]") {
		t.Fatalf("phone message: %s", written)
	}
	if r.h.Status().Call != "" {
		t.Fatal("call still pending after it was answered")
	}
}

func TestCallNotAnsweredTellsTheChannel(t *testing.T) {
	l := &line_{states: []lineState{{"idle", "idle"}, {"offhook", "dialing"}, {"idle", "disconnected"}}}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond})
	wa := r.dial("whatsapp")
	wa.send("message", "hi")
	wa.until("done")
	out, err := r.h.Call(context.Background(), CallReq{Reason: "soru", Notify: true})
	if err != nil || out != NoAnswer {
		t.Fatalf("%s %v", out, err)
	}
	if got := said(wa.until("done")); !strings.Contains(got, "no answer · reason: soru]") {
		t.Fatalf("whatsapp got %q", got)
	}
}

func TestCallTimesOutAndHangsUp(t *testing.T) {
	l := &line_{states: []lineState{{"idle", "idle"}, {"offhook", "alerting"}}}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond})
	out, _ := r.h.Call(context.Background(), CallReq{Timeout: 1})
	if out != NoAnswer || l.hangups != 1 {
		t.Fatalf("%s, %d hangups", out, l.hangups)
	}
}

func TestCallViaWhatsAppOnlyWhenAsked(t *testing.T) {
	l := &line_{states: []lineState{{"idle", "idle"}, {"offhook", "dialing"}, {"offhook", "active"}}}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond})
	if out, err := r.h.Call(context.Background(), CallReq{WhatsApp: true}); out != Answered {
		t.Fatalf("%s %v", out, err)
	}
	r.h.mu.Lock()
	r.h.call = nil
	r.h.mu.Unlock()
	l.mu.Lock()
	l.states = []lineState{{"idle", "idle"}, {"offhook", "dialing"}, {"offhook", "active"}}
	l.mu.Unlock()
	if out, err := r.h.Call(context.Background(), CallReq{}); out != Answered {
		t.Fatalf("%s %v", out, err)
	}
	if strings.Join(l.via, ",") != "whatsapp,app" {
		t.Fatalf("via %v", l.via)
	}
}

func TestCallFallsBackToThePhoneWhenTheAppDoesNotRing(t *testing.T) {
	states := []lineState{{"idle", "idle"}}
	for range 20 {
		states = append(states, lineState{"offhook", "dialing"})
	}
	l := &line_{states: append(states, lineState{"offhook", "alerting"}, lineState{"offhook", "active"})}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond, AppAck: 50 * time.Millisecond})
	events, done := r.h.Subscribe("")
	defer done()
	if out, err := r.h.Call(context.Background(), CallReq{Reason: "soru"}); out != Answered {
		t.Fatalf("%s %v", out, err)
	}
	if strings.Join(l.via, ",") != "app,-" || l.hangups != 1 {
		t.Fatalf("via %v, %d hangups", l.via, l.hangups)
	}
	for {
		select {
		case e := <-events:
			if e.Type == "ring" {
				if e.Text != "soru" {
					t.Fatalf("ring %q", e.Text)
				}
				return
			}
		case <-time.After(time.Second):
			t.Fatal("no ring event")
		}
	}
}

func TestCallDeclinedInTheAppDoesNotFallBack(t *testing.T) {
	l := &line_{states: []lineState{{"idle", "idle"}, {"offhook", "dialing"}, {"offhook", "alerting"}, {"idle", "idle"}}}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond, AppAck: time.Second})
	if out, _ := r.h.Call(context.Background(), CallReq{}); out != NoAnswer || strings.Join(l.via, ",") != "app" {
		t.Fatalf("%s via %v", out, l.via)
	}
}

func TestCallWhileOnACall(t *testing.T) {
	l := &line_{states: []lineState{{"offhook", "active"}}}
	r := newRig(t, CallConfig{URL: l.server(t).URL, Number: "+900", Poll: 10 * time.Millisecond})
	if out, _ := r.h.Call(context.Background(), CallReq{}); out != Busy || len(l.dialed) != 0 {
		t.Fatalf("%s, dialed %v", out, l.dialed)
	}
}

func TestResetHandsOver(t *testing.T) {
	r := newRig(t, CallConfig{})
	all := r.dial("")
	atc := r.dial("atc")
	atc.send("message", "hi")
	atc.until("done")
	all.until("done")
	old := r.h.Status().Session
	if err := r.h.Reset("test"); err != nil {
		t.Fatal(err)
	}
	if es := all.until("reset"); es[len(es)-1].Text != old {
		t.Fatalf("reset event %v", es[len(es)-1])
	}
	es := all.until("session")
	if sid := es[len(es)-1].Text; sid == old || sid == "" {
		t.Fatalf("new session %q (old %s)", sid, old)
	}
	es = all.until("done")
	if got := said(es); !strings.Contains(got, "HANDOVER NOTE") {
		t.Fatalf("seed turn said %q", got)
	}
	notes, _ := filepath.Glob(filepath.Join(r.h.cfg.State, "handovers", "*.md"))
	if len(notes) != 1 {
		t.Fatalf("handovers %v", notes)
	}
	atc.send("message", "after")
	if got := said(atc.until("done")); got != "echo: after" {
		t.Fatalf("after reset %q", got)
	}
}

func TestResetRule(t *testing.T) {
	now := time.Now()
	h := New(Config{State: t.TempDir(), Reset: startover.Default,
		Now: func() time.Time { return now }})
	for _, c := range []struct {
		quiet   time.Duration
		context int
		due     bool
	}{
		{7 * time.Hour, 50_000, false},
		{7 * time.Hour, 90_000, true},
		{time.Hour, 120_000, false},
		{11 * time.Minute, 160_000, true},
		{5 * time.Minute, 200_000, false},
	} {
		h.lastTurn, h.context = now.Add(-c.quiet), c.context
		if got := h.due() != ""; got != c.due {
			t.Errorf("quiet %s, context %d: due %v", c.quiet, c.context, got)
		}
	}
	h.turn = &turn{}
	h.lastTurn, h.context = now.Add(-7*time.Hour), 200_000
	if h.due() != "" {
		t.Error("due mid-turn")
	}
}

func TestMergedReplayReadsEveryMessage(t *testing.T) {
	h := New(Config{Dir: t.TempDir(), State: t.TempDir()})
	h.pending = []msg{{Phone, "call ended"}, {Phone, "MODE phone\nhello again"}}
	content, _ := json.Marshal("call ended\nMODE phone\nhello again")
	var l line
	l.Type, l.IsReplay, l.Message.Content = "user", true, content
	h.event(l)
	h.event(line{Type: "result", Subtype: "success"})
	if len(h.pending) != 0 || h.turn != nil || h.holds("whatsapp") {
		t.Fatalf("pending %v, turn %v: a merged replay must read both messages", h.pending, h.turn)
	}
}

func TestHeldSurvivesARestart(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone, wa := r.dial("phone"), r.dial("whatsapp")
	phone.send("message", "TOOL check")
	phone.until("tool")
	wa.send("message", "hello")
	wa.until("held")
	r.h.Stop()

	exe, _ := os.Executable()
	h := New(Config{Bin: exe, Dir: r.h.cfg.Dir, State: r.h.cfg.State})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { srv.Close(); h.Stop() })
	again := (&rig{t, h, srv}).dial("whatsapp")
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	if got := said(again.until("done")); got != "echo: hello" {
		t.Fatalf("whatsapp got %q after the restart", got)
	}
	if _, err := os.Stat(h.heldPath()); !os.IsNotExist(err) {
		t.Fatalf("held.json left behind: %v", err)
	}
}

func TestStoppedHubKeepsWhatIsHeld(t *testing.T) {
	r := newRig(t, CallConfig{})
	phone, wa := r.dial("phone"), r.dial("whatsapp")
	phone.send("message", "TOOL check")
	phone.until("tool")
	wa.send("message", "hello")
	wa.until("held")
	r.h.mu.Lock()
	r.h.stopped = true
	r.h.in.Close()
	cmd := r.h.cmd
	r.h.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); r.h.Status().Alive; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("claude %d never exited", cmd.Process.Pid)
		}
	}
	if b, _ := os.ReadFile(r.h.heldPath()); !strings.Contains(string(b), "hello") {
		t.Fatalf("held.json is %q after claude's last words to a stopped hub", b)
	}
}

func TestHeldWaitsForItsChannelAfterARestart(t *testing.T) {
	for _, watcher := range []string{"whatsapp", ""} {
		exe, _ := os.Executable()
		t.Setenv("HUB_FAKE_CLAUDE", "1")
		state := t.TempDir()
		os.WriteFile(filepath.Join(state, "held.json"), []byte(`[{"Channel":"whatsapp","Text":"hello"}]`), 0o644)
		h := New(Config{Bin: exe, Dir: t.TempDir(), State: state})
		srv := httptest.NewServer(h.Handler())
		t.Cleanup(func() { srv.Close(); h.Stop() })
		r := &rig{t, h, srv}
		if err := h.Start(); err != nil {
			t.Fatal(err)
		}
		atc := r.dial("atc")
		atc.send("message", "hi")
		atc.until("done")
		if st := h.Status(); !slices.Equal(st.Held, []string{"whatsapp"}) {
			t.Fatalf("held %v with whatsapp not connected yet", st.Held)
		}
		if got := said(r.dial(watcher).until("done")); got != "echo: hello" {
			t.Fatalf("watcher %q got %q once connected", watcher, got)
		}
	}
}

func TestKeepWarmReachesNoOne(t *testing.T) {
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	r := newRigAt(t, CallConfig{}, clock)
	r.h.cfg.KeepWarm, r.h.cfg.Reset = 3*time.Hour, startover.Default
	all, atc := r.dial(""), r.dial("atc")
	if r.h.warmDue() {
		t.Fatal("due before any turn this process saw")
	}
	atc.send("message", "hi")
	atc.until("done")
	all.until("done")
	last := r.h.lastTurn
	advance(40 * time.Minute)
	if r.h.warmDue() {
		t.Fatal("due at 40 minutes")
	}
	advance(11 * time.Minute)
	r.h.tick(context.Background())
	for deadline := time.Now().Add(5 * time.Second); ; {
		r.h.mu.Lock()
		done := r.h.idle() && !r.h.warmedAt.IsZero()
		r.h.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("keep-warm turn never ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case e := <-all.ev:
		t.Fatalf("a keep-warm turn left the hub: %v", e)
	case <-time.After(200 * time.Millisecond):
	}
	if !r.h.lastTurn.Equal(last) {
		t.Fatal("a keep-warm turn moved the last turn, which the reset rule counts from")
	}
	if r.h.warmDue() {
		t.Fatal("due again right after a ping")
	}
	advance(50 * time.Minute)
	if !r.h.warmDue() {
		t.Fatal("not due 50 minutes after the ping")
	}
	advance(2 * time.Hour)
	if r.h.warmDue() {
		t.Fatal("due past KeepWarm")
	}
	atc.send("message", "after")
	if got := said(atc.until("done")); got != "echo: after" {
		t.Fatalf("after a ping %q", got)
	}
}

// refusedHub is a hub, not started yet, whose first claude exits before it reads anything.
func refusedHub(t *testing.T) (r *rig, refuse string) {
	refuse = filepath.Join(t.TempDir(), "refuse")
	os.WriteFile(refuse, nil, 0o644)
	t.Setenv("HUB_FAKE_REFUSE", refuse)
	exe, _ := os.Executable()
	t.Setenv("HUB_FAKE_CLAUDE", "1")
	h := New(Config{Bin: exe, Dir: t.TempDir(), State: t.TempDir()})
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { srv.Close(); h.Stop() })
	return &rig{t, h, srv}, refuse
}

func TestMessageSurvivesARefusedStart(t *testing.T) {
	r, refuse := refusedHub(t)
	wa := r.dial("whatsapp")
	wa.send("message", "hi")
	es := wa.until("done")
	if said(es) != "echo: hi" || types(es, "error") != 0 {
		t.Fatalf("events %v", es)
	}
	if _, err := os.Stat(refuse); err == nil {
		t.Fatal("the first claude did not refuse")
	}
}

// beforeExitIsNoticed runs do once claude has exited and its stdin is closed, while the hub still takes it for alive.
// exit is what makes it exit.
func (r *rig) beforeExitIsNoticed(exit, do func() error) error {
	r.t.Helper()
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	if err := exit(); err != nil {
		r.t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := r.h.in.Write([]byte("\n")); errors.Is(err, os.ErrClosed) {
			return do()
		}
		if time.Now().After(deadline) {
			r.t.Fatal("claude never exited")
		}
	}
}

func (r *rig) sayHi() error {
	_, err := r.h.say("whatsapp", "hi")
	return err
}

func TestFailedWriteToARefusedStartIsResent(t *testing.T) {
	r, _ := refusedHub(t)
	wa := r.dial("whatsapp")
	if err := r.beforeExitIsNoticed(r.h.start, r.sayHi); err != nil {
		t.Errorf("a kept message was reported as lost: %v", err)
	}
	if es := wa.until("done"); said(es) != "echo: hi" || types(es, "error") != 0 {
		t.Errorf("events %v", es)
	}
}

func TestFailedWriteOutOfResendsIsAnError(t *testing.T) {
	r, _ := refusedHub(t)
	wa := r.dial("whatsapp")
	r.h.fails = resends
	if r.beforeExitIsNoticed(r.h.start, r.sayHi) == nil {
		t.Error("a lost message was reported as sent")
	}
	wa.until("error")
}

func TestFailedWriteToAClaudeThatWasUpIsAnError(t *testing.T) {
	r := newRig(t, CallConfig{})
	wa := r.dial("whatsapp")
	wa.send("message", "hi")
	wa.until("done")
	if r.beforeExitIsNoticed(func() error { return r.h.cmd.Process.Kill() }, r.sayHi) == nil {
		t.Error("a lost message was reported as sent")
	}
	wa.until("error")
}

func TestResetSurvivesARefusedStart(t *testing.T) {
	r, _ := refusedHub(t)
	all, wa := r.dial(""), r.dial("whatsapp")
	if err := r.beforeExitIsNoticed(r.h.start, func() error {
		if err := r.h.reset("asked"); err != nil {
			return err
		}
		_, err := r.h.say("whatsapp", "water the plants")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	all.until("notice")
	r.h.mu.Lock()
	fails := r.h.fails
	r.h.mu.Unlock()
	if fails != 1 {
		t.Errorf("a refused start counted %d times: resending the start-over would never end", fails)
	}
	all.until("reset")
	if es := wa.until("done"); said(es) != "echo: water the plants" || types(es, "held") != 1 {
		t.Errorf("events %v", es)
	}
}

func TestClaudeDyingInAHandoverDropsTheStartOver(t *testing.T) {
	for _, c := range []struct {
		name  string
		reset func(t *testing.T, r *rig, all *conn)
	}{
		{"writing the note", func(t *testing.T, r *rig, all *conn) {
			if err := r.h.Reset("asked"); err != nil {
				t.Fatal(err)
			}
			all.until("block")
		}},
		{"before reading the request", func(t *testing.T, r *rig, all *conn) {
			r.h.cmd.Process.Signal(syscall.SIGSTOP)
			if err := r.h.Reset("asked"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			stuck := filepath.Join(t.TempDir(), "stuck")
			os.WriteFile(stuck, nil, 0o644)
			t.Setenv("HUB_FAKE_STUCK_NOTE", stuck)
			r := newRig(t, CallConfig{})
			all, wa := r.dial(""), r.dial("whatsapp")
			all.until("session")
			for deadline := time.Now().Add(5 * time.Second); !r.up(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("claude never came up")
				}
			}
			sid := r.h.Status().Session
			c.reset(t, r, all)
			wa.send("message", "hi")
			wa.until("held")
			r.h.cmd.Process.Kill()
			if got := said(wa.until("done")); got != "echo: hi" {
				t.Fatalf("the held message got %q", got)
			}
			if now := r.h.Status().Session; now != sid {
				t.Fatalf("the conversation went from %s to %s", sid, now)
			}
			os.Remove(stuck)
			if err := r.h.Reset("asked again"); err != nil {
				t.Fatal(err)
			}
			all.until("reset")
			notes, _ := filepath.Glob(filepath.Join(r.h.cfg.State, "handovers", "*.md"))
			if len(notes) != 1 {
				t.Fatalf("notes %v", notes)
			}
			if b, _ := os.ReadFile(notes[0]); string(b) != "HANDOVER NOTE\n" {
				t.Fatalf("note %q", b)
			}
		})
	}
}

// up is whether the running claude has come up.
func (r *rig) up() bool {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	return r.h.ready
}

func TestStoppedHubStartsNoClaude(t *testing.T) {
	r, _ := refusedHub(t)
	all := r.dial("")
	if err := r.h.Start(); err != nil {
		t.Fatal(err)
	}
	all.until("notice")
	r.h.Stop()
	time.Sleep(1500 * time.Millisecond)
	if r.h.Status().Alive {
		t.Fatal("a stopped hub started another claude")
	}
}
