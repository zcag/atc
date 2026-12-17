package attach

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/creack/pty"
)

type Control struct {
	Type    string `json:"type"`
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	Owner   bool   `json:"owner,omitempty"`
	Viewers int    `json:"viewers,omitempty"`
	Holder  string `json:"holder,omitempty"`
	Viewer  int    `json:"viewer,omitempty"`
	Code    int    `json:"code,omitempty"`
}

type Hub struct {
	Bin        string
	Attach     func(id string) *exec.Cmd
	Env        func(id string) []string
	Asking     func(id string) bool
	Transcript func(id string) string
	mu         sync.Mutex
	groups     map[string]*group
	typing     map[string]*sync.Mutex
	seq        int
}

type group struct {
	viewers    map[*viewer]bool
	owner      *viewer
	cols, rows uint16
}

type viewer struct {
	n          int
	sid        string
	since      time.Time
	resized    atomic.Int64
	conn       *websocket.Conn
	pty        *os.File
	cols, rows uint16
	hidden     bool
	rejoin     bool
	name       string
	typed      time.Time
	wmu        sync.Mutex
	smu        sync.Mutex
	sz         Control
	szSig      chan struct{}
}

func (v *viewer) String() string {
	if v == nil {
		return "nobody"
	}
	name := v.name
	if name == "" {
		name = "?"
	}
	return fmt.Sprintf("#%d (%s)", v.n, name)
}

func (v *viewer) logf(format string, a ...any) {
	log.Printf("term %s %v: %s", Short(v.sid), v, fmt.Sprintf(format, a...))
}

func Short(sid string) string {
	switch {
	case len(sid) <= 8, strings.HasPrefix(sid, "sh-"):
		return sid
	case strings.Contains(sid, "_"):
		return sid[len(sid)-8:]
	}
	return sid[:8]
}

func (v *viewer) queueSize(c Control) {
	v.smu.Lock()
	v.sz = c
	v.smu.Unlock()
	select {
	case v.szSig <- struct{}{}:
	default:
	}
}

func (v *viewer) send(ctx context.Context, typ websocket.MessageType, b []byte) error {
	v.wmu.Lock()
	defer v.wmu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return v.conn.Write(ctx, typ, b)
}

func (v *viewer) control(ctx context.Context, c Control) {
	b, _ := json.Marshal(c)
	v.send(ctx, websocket.MessageText, b)
}

func size(q string, def uint16) uint16 {
	n, err := strconv.Atoi(q)
	if err != nil || n < 10 || n > 1000 {
		return def
	}
	return uint16(n)
}

func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, id string) {
	h.serve(w, r, id, h.command(id))
}

// Run gives a browser a terminal on cmd instead of on a session, in the environment cmd brings or else atc's.
func (h *Hub) Run(w http.ResponseWriter, r *http.Request, id string, cmd *exec.Cmd) {
	if cmd.Env == nil {
		cmd.Env = termEnv()
	}
	h.serve(w, r, id, cmd)
}

func (h *Hub) serve(w http.ResponseWriter, r *http.Request, id string, cmd *exec.Cmd) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	q := r.URL.Query()
	v := &viewer{sid: id, since: time.Now(), conn: conn, szSig: make(chan struct{}, 1), cols: size(q.Get("cols"), 120), rows: size(q.Get("rows"), 40), hidden: q.Get("hidden") != "", rejoin: q.Get("reconnect") != "", name: q.Get("device")}
	h.mu.Lock()
	h.seq++
	v.n = h.seq
	h.mu.Unlock()
	v.pty, err = pty.StartWithSize(cmd, &pty.Winsize{Cols: v.cols, Rows: v.rows})
	if err != nil {
		v.logf("attach failed: %v", err)
		conn.Close(websocket.StatusInternalError, "attach failed: "+err.Error())
		return
	}
	v.logf("connected %dx%d hidden=%v reconnect=%v", v.cols, v.rows, v.hidden, v.rejoin)
	h.join(id, v)
	var sent atomic.Int64
	why := "closed by the browser"
	defer func() {
		cancel()
		h.leave(id, v)
		cmd.Process.Signal(syscall.SIGHUP)
		v.pty.Close()
		v.logf("gone after %s, %s, %dKB sent", time.Since(v.since).Round(time.Second), why, sent.Load()>>10)
	}()

	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := v.pty.Read(buf)
			if at := v.resized.Swap(0); at != 0 && n > 0 {
				v.logf("redrawn %s after the resize", time.Since(time.Unix(0, at)).Round(time.Millisecond))
			}
			sent.Add(int64(n))
			if n > 0 && v.send(ctx, websocket.MessageBinary, buf[:n]) != nil {
				why = "write to the browser failed"
				break
			}
			if err != nil {
				break
			}
		}
		code := 0
		var ee *exec.ExitError
		if err := cmd.Wait(); errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		if ctx.Err() == nil {
			v.logf("%s exited (%d)", strings.Join(cmd.Args, " "), code)
		}
		v.control(ctx, Control{Type: "exit", Code: code})
		conn.Close(websocket.StatusNormalClosure, "attach exited")
		cancel()
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-v.szSig:
				v.smu.Lock()
				c := v.sz
				v.smu.Unlock()
				v.control(ctx, c)
			}
		}
	}()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		var missed time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, pc := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				pc()
				switch {
				case err != nil && ctx.Err() == nil && missed.IsZero():
					missed = time.Now()
					v.logf("no pong: %v", err)
				case err == nil && !missed.IsZero():
					v.logf("pong again after %s silent", time.Since(missed).Round(time.Second))
					missed = time.Time{}
				}
			}
		}
	}()

	for {
		typ, b, err := conn.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) == -1 && ctx.Err() == nil {
				why = err.Error()
			}
			return
		}
		if typ == websocket.MessageBinary {
			if !terminalReport.Match(b) {
				h.mu.Lock()
				v.typed = time.Now()
				h.mu.Unlock()
				h.claim(id, v, typedWhy(b))
			}
			v.pty.Write(b)
			continue
		}
		var c Control
		if json.Unmarshal(b, &c) != nil {
			continue
		}
		switch c.Type {
		case "resize":
			h.resize(id, v, size(strconv.Itoa(int(c.Cols)), v.cols), size(strconv.Itoa(int(c.Rows)), v.rows))
		case "claim":
			h.claim(id, v, "asked for it")
		case "hidden", "visible":
			v.logf("%s", c.Type)
			h.show(id, v, c.Type == "visible")
		}
	}
}

func (h *Hub) command(id string) *exec.Cmd {
	var cmd *exec.Cmd
	if h.Attach != nil {
		cmd = h.Attach(id)
	}
	if cmd == nil {
		cmd = exec.Command(h.Bin, "attach", id)
	}
	cmd.Env = append(termEnv(), h.env(id)...)
	return cmd
}

func (h *Hub) env(id string) []string {
	if h.Env == nil {
		return nil
	}
	return h.Env(id)
}

func termEnv() []string { return append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor") }

func (h *Hub) Viewing(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g := h.groups[id]; id != "" && g != nil {
		for v := range g.viewers {
			if !v.hidden {
				return true
			}
		}
	}
	return false
}

func (h *Hub) TypedSince(id string, t time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g := h.groups[id]; g != nil {
		for v := range g.viewers {
			if v.typed.After(t) {
				return true
			}
		}
	}
	return false
}

func (h *Hub) show(id string, v *viewer, visible bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.groups[id]
	if g == nil {
		return
	}
	v.hidden = !visible
	switch {
	case visible && g.owner != v:
		g.take(v, "became visible")
	case !visible && g.owner == v:
		for o := range g.viewers {
			if !o.hidden {
				g.take(o, v.String()+" was hidden")
				break
			}
		}
	default:
		return
	}
	g.apply()
}

func (h *Hub) join(id string, v *viewer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.groups == nil {
		h.groups = map[string]*group{}
	}
	g := h.groups[id]
	if g == nil {
		g = &group{viewers: map[*viewer]bool{}}
		h.groups[id] = g
	}
	g.viewers[v] = true
	switch {
	case g.owner == nil:
		g.take(v, "first viewer")
	case !v.hidden && !v.rejoin && time.Since(g.owner.typed) > recentInput:
		g.take(v, "joined visible")
	}
	g.apply()
}

func (h *Hub) leave(id string, v *viewer) {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.groups[id]
	if g == nil {
		return
	}
	delete(g.viewers, v)
	if len(g.viewers) == 0 {
		delete(h.groups, id)
		return
	}
	if g.owner == v {
		var next *viewer
		for o := range g.viewers {
			if next == nil || !o.hidden {
				next = o
			}
		}
		g.take(next, v.String()+" left")
	}
	g.apply()
}

func (h *Hub) claim(id string, v *viewer, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g := h.groups[id]; g != nil && g.owner != v {
		g.take(v, why)
		g.apply()
	}
}

func typedWhy(b []byte) string {
	if len(b) > 0 && b[0] == 0x1b {
		return fmt.Sprintf("typed %q", b[:min(len(b), 24)])
	}
	return fmt.Sprintf("typed %dB", len(b))
}

func (h *Hub) resize(id string, v *viewer, cols, rows uint16) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v.cols != cols || v.rows != rows {
		v.logf("resize %dx%d", cols, rows)
	}
	v.cols, v.rows = cols, rows
	if g := h.groups[id]; g != nil && g.owner == v {
		g.apply()
	}
}

const recentInput = 2 * time.Minute

var terminalReport = regexp.MustCompile(`^(\x1b\[[IO]|\x1b\[[?>]?[0-9;]*[cnR]|\x1b\][^\x07\x1b]*(\x07|\x1b\\))+$`)

func (g *group) take(v *viewer, why string) {
	if g.owner != v {
		v.logf("takes the size: %s (was %v)", why, g.owner)
		g.owner = v
	}
}

func (g *group) apply() {
	o := g.owner
	if g.cols != o.cols || g.rows != o.rows {
		o.logf("session size %dx%d (was %dx%d), %d viewers", o.cols, o.rows, g.cols, g.rows, len(g.viewers))
		g.cols, g.rows = o.cols, o.rows
		o.resized.Store(time.Now().UnixNano())
	}
	for v := range g.viewers {
		pty.Setsize(v.pty, &pty.Winsize{Cols: o.cols, Rows: o.rows})
		v.queueSize(Control{Type: "size", Cols: o.cols, Rows: o.rows, Owner: v == o, Viewers: len(g.viewers), Holder: o.name, Viewer: v.n})
	}
}

var landWait = 5 * time.Second

func (h *Hub) Send(ctx context.Context, id, text string) error {
	start := time.Now()
	keys := []string{"\x1b[200~" + text + "\x1b[201~", "\r"}
	took := h.watch(id, text)
	if took == nil {
		err := h.Keys(ctx, id, keys...)
		log.Printf("send %s: typed in %s, unchecked: %v", id, time.Since(start).Round(time.Millisecond), err)
		return err
	}
	var typed time.Duration
	err := h.press(ctx, id, keys, func(again func(string) error) error {
		typed = time.Since(start)
		if took(landWait) {
			return nil
		}
		log.Printf("send %s: the message is typed in but Claude did not take the Enter, pressing it again", id)
		if err := h.untilAnswered(ctx, id); err != nil {
			return err
		}
		if err := again("\r"); err != nil || took(landWait) {
			return err
		}
		return errors.New("the message is typed into the session's input box, but Claude did not take it: press Enter there")
	})
	log.Printf("send %s: typed in %s, landed %s after: %v", id, typed.Round(time.Millisecond), (time.Since(start) - typed).Round(time.Millisecond), err)
	return err
}

func (h *Hub) watch(id, text string) func(time.Duration) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if r := []rune(first); len(r) > 40 {
		first = string(r[:40])
	}
	if h.Transcript == nil || first == "" || strings.ContainsAny(first[:1], "/!") {
		return nil
	}
	path := h.Transcript(id)
	if _, err := os.Stat(path); path == "" || err != nil {
		return nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(first)
	needle := bytes.Trim(bytes.TrimSpace(b.Bytes()), `"`)
	siblings := func() map[string]int64 {
		sizes := map[string]int64{}
		m, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.jsonl"))
		for _, f := range m {
			if st, err := os.Stat(f); err == nil {
				sizes[f] = st.Size()
			}
		}
		return sizes
	}
	before := siblings()
	return func(wait time.Duration) bool {
		for end := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
			for f, size := range siblings() {
				if size == before[f] {
					continue
				}
				if r, err := os.Open(f); err == nil {
					r.Seek(before[f], 0)
					var got bytes.Buffer
					got.ReadFrom(r)
					r.Close()
					if bytes.Contains(got.Bytes(), needle) {
						return true
					}
				}
			}
			if time.Now().After(end) {
				return false
			}
		}
	}
}

const keyGap = 1200 * time.Millisecond

func (h *Hub) Keys(ctx context.Context, id string, keys ...string) error {
	return h.press(ctx, id, keys, nil)
}

// press types keys a key gap apart. A then, when given, runs right after the last key, still attached instead of
// waiting for the screen to go quiet (it never does once Claude starts working), and can press more keys there.
func (h *Hub) press(ctx context.Context, id string, keys []string, then func(again func(string) error) error) error {
	t := h.typist(id)
	t.Lock()
	defer t.Unlock()
	for i, k := range keys {
		if i > 0 {
			time.Sleep(keyGap)
			if err := h.untilAnswered(ctx, id); err != nil {
				return err
			}
		}
		live, cols, rows := h.owner(id)
		if live == nil {
			return h.typeIn(ctx, id, cols, rows, keys[i:], then)
		}
		if _, err := live.Write([]byte(k)); errors.Is(err, os.ErrClosed) {
			return h.typeIn(ctx, id, cols, rows, keys[i:], then)
		} else if err != nil {
			return err
		}
	}
	if then == nil {
		return nil
	}
	return then(func(k string) error {
		live, cols, rows := h.owner(id)
		if live == nil {
			return h.typeIn(ctx, id, cols, rows, []string{k}, nil)
		}
		_, err := live.Write([]byte(k))
		return err
	})
}

func (h *Hub) typist(id string) *sync.Mutex {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.typing == nil {
		h.typing = map[string]*sync.Mutex{}
	}
	if h.typing[id] == nil {
		h.typing[id] = &sync.Mutex{}
	}
	return h.typing[id]
}

func (h *Hub) owner(id string) (*os.File, uint16, uint16) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if g := h.groups[id]; g != nil {
		return g.owner.pty, g.owner.cols, g.owner.rows
	}
	return nil, 120, 40
}

func (h *Hub) typeIn(ctx context.Context, id string, cols, rows uint16, keys []string, then func(again func(string) error) error) error {
	return h.drive(ctx, id, cols, rows, then == nil, func(t *Typist) error {
		for i, k := range keys {
			if i > 0 {
				if err := h.untilAnswered(ctx, id); err != nil {
					return err
				}
			}
			if then != nil && i == len(keys)-1 {
				if _, err := t.f.Write([]byte(k)); err != nil {
					return err
				}
				continue
			}
			if err := t.Key(k); err != nil {
				return err
			}
		}
		if then == nil {
			return nil
		}
		return then(func(k string) error { _, err := t.f.Write([]byte(k)); return err })
	})
}

func (h *Hub) untilAnswered(ctx context.Context, id string) error {
	for h.Asking != nil && h.Asking(id) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil
}

type Typist struct {
	f    *os.File
	mu   sync.Mutex
	seen bytes.Buffer
	out  chan struct{}
	gone chan struct{}
}

var ansi = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[()][0-9A-B]|[=>78])`)

func (t *Typist) settle(quiet, limit time.Duration) error {
	end := time.After(limit)
	for {
		select {
		case <-t.out:
		case <-time.After(quiet):
			return nil
		case <-end:
			return nil
		case <-t.gone:
			return errors.New("the session ended")
		}
	}
}

func (t *Typist) Key(k string) error {
	t.mu.Lock()
	t.seen.Reset()
	t.mu.Unlock()
	if _, err := t.f.Write([]byte(k)); err != nil {
		return err
	}
	t.settle(keyGap, 3*time.Second)
	return nil
}

func (t *Typist) Screen() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return ansi.ReplaceAllString(t.seen.String(), " ")
}

func (t *Typist) Await(re *regexp.Regexp, limit time.Duration) bool {
	end := time.After(limit)
	for !re.MatchString(t.Screen()) {
		select {
		case <-t.out:
		case <-end:
			return false
		case <-t.gone:
			return false
		}
	}
	return true
}

func (h *Hub) Drive(ctx context.Context, id string, fn func(*Typist) error) error {
	return h.drive(ctx, id, 120, 40, true, fn)
}

func (h *Hub) drive(ctx context.Context, id string, cols, rows uint16, settleAfter bool, fn func(*Typist) error) error {
	cmd := exec.CommandContext(ctx, h.Bin, "attach", id)
	cmd.Env = append(termEnv(), h.env(id)...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return err
	}
	defer func() {
		cmd.Process.Signal(syscall.SIGHUP)
		f.Close()
		cmd.Wait()
	}()
	t := &Typist{f: f, out: make(chan struct{}, 1), gone: make(chan struct{})}
	go func() {
		defer close(t.gone)
		buf := make([]byte, 32<<10)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			t.mu.Lock()
			t.seen.Write(buf[:n])
			t.mu.Unlock()
			select {
			case t.out <- struct{}{}:
			default:
			}
		}
	}()
	if err := t.settle(700*time.Millisecond, 8*time.Second); err != nil {
		return err
	}
	if err := fn(t); err != nil {
		return err
	}
	if settleAfter {
		t.settle(time.Second, 4*time.Second)
	}
	return nil
}
