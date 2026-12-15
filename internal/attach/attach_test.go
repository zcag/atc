package attach

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type tviewer struct {
	c   *websocket.Conn
	ctl chan Control
	out chan string
}

func connect(t *testing.T, url string, cols, rows int) *tviewer {
	t.Helper()
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	c, _, err := websocket.Dial(context.Background(), url+sep+"cols="+itoa(cols)+"&rows="+itoa(rows), nil)
	if err != nil {
		t.Fatal(err)
	}
	v := &tviewer{c: c, ctl: make(chan Control, 16), out: make(chan string, 64)}
	go func() {
		for {
			typ, b, err := c.Read(context.Background())
			if err != nil {
				close(v.ctl)
				return
			}
			if typ == websocket.MessageText {
				var m Control
				json.Unmarshal(b, &m)
				v.ctl <- m
			} else {
				v.out <- string(b)
			}
		}
	}()
	return v
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (v *tviewer) next(t *testing.T) Control {
	t.Helper()
	select {
	case m, ok := <-v.ctl:
		if !ok {
			t.Fatal("connection closed")
		}
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("no control message")
	}
	return Control{}
}

func (v *tviewer) until(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var got strings.Builder
	for {
		select {
		case s := <-v.out:
			got.WriteString(s)
			if strings.Contains(got.String(), want) {
				return
			}
		case <-deadline:
			t.Fatalf("never saw %q in %q", want, got.String())
		}
	}
}

func TestOwnershipInputAndExit(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nstty -echo\nwhile read l; do echo \"got:$l\"; [ \"$l\" = quit ] && exit 3; done\n"), 0o755)
	h := &Hub{Bin: bin}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "s1") }))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")

	a := connect(t, url, 100, 30)
	if m := a.next(t); !m.Owner || m.Cols != 100 || m.Viewers != 1 {
		t.Fatalf("first viewer: %+v", m)
	}
	b := connect(t, url, 60, 20)
	if m := b.next(t); !m.Owner || m.Cols != 60 || m.Viewers != 2 {
		t.Fatalf("newest viewer should own the size: %+v", m)
	}
	if m := a.next(t); m.Owner || m.Cols != 60 {
		t.Fatalf("older viewer should follow: %+v", m)
	}
	if !h.Viewing("s1") || h.Viewing("other") {
		t.Fatal("Viewing is wrong")
	}

	a.c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"claim"}`))
	if m := a.next(t); !m.Owner || m.Cols != 100 {
		t.Fatalf("claim: %+v", m)
	}
	b.next(t)

	b.c.Write(context.Background(), websocket.MessageBinary, []byte("hello\n"))
	if m := b.next(t); !m.Owner {
		t.Fatalf("typing should take ownership: %+v", m)
	}
	b.until(t, "got:hello")

	a.c.Write(context.Background(), websocket.MessageBinary, []byte("quit\n"))
	for {
		m := a.next(t)
		if m.Type == "exit" {
			if m.Code != 3 {
				t.Fatalf("exit code: %+v", m)
			}
			break
		}
	}
}

func TestHiddenViewers(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nstty -echo\nwhile read l; do echo \"got:$l\"; done\n"), 0o755)
	h := &Hub{Bin: bin}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "s1") }))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")

	a := connect(t, url, 100, 30)
	a.next(t)
	b := connect(t, url+"?hidden=1", 60, 20)
	if m := b.next(t); m.Owner || m.Cols != 100 {
		t.Fatalf("a hidden viewer must not take the size: %+v", m)
	}
	a.next(t)
	a.c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"hidden"}`))
	time.Sleep(100 * time.Millisecond)
	if h.Viewing("s1") {
		t.Fatal("only hidden viewers left, so nobody is looking")
	}
	b.c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"visible"}`))
	for {
		if m := b.next(t); m.Owner && m.Cols == 60 {
			break
		}
	}
	if !h.Viewing("s1") {
		t.Fatal("a visible viewer is looking")
	}
}

func TestReconnectKeepsTheOwner(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nstty -echo\nwhile read l; do echo \"got:$l\"; done\n"), 0o755)
	h := &Hub{Bin: bin}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "s1") }))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")

	desk := connect(t, url, 160, 50)
	desk.next(t)
	phone := connect(t, url+"?reconnect=1", 40, 30)
	if m := phone.next(t); m.Owner || m.Cols != 160 {
		t.Fatalf("a reconnecting screen must not take the size: %+v", m)
	}
	if m := desk.next(t); !m.Owner || m.Cols != 160 {
		t.Fatalf("the desk keeps the size: %+v", m)
	}
}

func TestTypingHolderKeepsTheSize(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nstty -echo\nwhile read l; do echo \"got:$l\"; done\n"), 0o755)
	h := &Hub{Bin: bin}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "s1") }))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")

	desk := connect(t, url+"?device=desk", 160, 50)
	desk.next(t)
	desk.c.Write(context.Background(), websocket.MessageBinary, []byte("hi\n"))
	desk.until(t, "got:hi")
	phone := connect(t, url+"?device=phone", 40, 30)
	if m := phone.next(t); m.Owner || m.Cols != 160 || m.Holder != "desk" {
		t.Fatalf("someone typing keeps the size, and the newcomer learns who: %+v", m)
	}
	phone.c.Write(context.Background(), websocket.MessageBinary, []byte("yo\n"))
	for {
		if m := phone.next(t); m.Owner && m.Cols == 40 {
			break
		}
	}
}

func TestTerminalReportsDoNotTakeTheSize(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\nstty -echo\nwhile read l; do echo \"got:$l\"; done\n"), 0o755)
	h := &Hub{Bin: bin}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.Serve(w, r, "s1") }))
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http")

	desk := connect(t, url+"?device=desk", 160, 50)
	desk.next(t)
	phone := connect(t, url+"?device=phone", 40, 30)
	desk.next(t)
	phone.next(t)
	desk.c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"claim"}`))
	desk.next(t)
	phone.next(t)
	for _, r := range []string{"\x1b[O", "\x1b[I", "\x1b[?997;1n", "\x1b[12;1R", "\x1b]11;rgb:0000/0000/0000\x1b\\"} {
		phone.c.Write(context.Background(), websocket.MessageBinary, []byte(r))
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case m := <-desk.ctl:
		t.Fatalf("a terminal's automatic reply took the size: %+v", m)
	default:
	}
}

func TestShortKeysLogsByTheUniquePart(t *testing.T) {
	for in, want := range map[string]string{
		"260ef954":                             "260ef954",
		"260ef954-1c2d-4e5f-8a9b-0c1d2e3f4a5b": "260ef954",
		"ses_e92825d24ffez9G2bPLMRSuduy":       "LMRSuduy",
	} {
		if got := Short(in); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSendChecksClaudeTookIt(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte(`#!/bin/bash
while IFS= read -r line; do
  [ -n "$line" ] && printf '%s' "${line//\"/\\\"}" > "$TX.box"
  echo >> "$TX.enters"
  [ $(wc -l < "$TX.enters") -ge $TAKE_AT ] && printf '{"type":"user","message":{"content":"%s"}}\n' "$(cat "$TX.box")" >> "${INTO:-$TX}"
done
`), 0o755)
	landWait = time.Second
	for _, c := range []struct {
		takeAt string
		into   string
		ok     bool
	}{{"1", "", true}, {"2", "", true}, {"9", "", false}, {"1", "resumed.jsonl", true}} {
		tx := filepath.Join(dir, "tx"+c.takeAt+c.into+".jsonl")
		os.WriteFile(tx, []byte("{\"type\":\"user\",\"message\":{\"content\":\"hello older\"}}\n"), 0o644)
		env := []string{"TX=" + tx, "TAKE_AT=" + c.takeAt}
		if c.into != "" {
			env = append(env, "INTO="+filepath.Join(dir, c.into))
		}
		h := &Hub{Bin: bin, Env: func(string) []string { return env }, Transcript: func(string) string { return tx }}
		if err := h.Send(context.Background(), "s"+c.takeAt+c.into, `hello "there"`); (err == nil) != c.ok {
			t.Errorf("taken at Enter %s into %q: err %v", c.takeAt, c.into, err)
		}
	}
}

func TestAwaitWaitsForASlowPaint(t *testing.T) {
	ty := &Typist{out: make(chan struct{}, 1), gone: make(chan struct{})}
	go func() {
		for _, s := range []string{"Attaching…", "\x1b[2J", "Do you want to proceed?\r\n❯ 1. Yes\r\n  2. No"} {
			time.Sleep(300 * time.Millisecond)
			ty.mu.Lock()
			ty.seen.WriteString(s)
			ty.mu.Unlock()
			ty.out <- struct{}{}
		}
	}()
	yes := regexp.MustCompile(`(\d)\.\s+Yes\s`)
	if !ty.Await(yes, 5*time.Second) {
		t.Fatalf("gave up on %q", ty.Screen())
	}
	if ty.Await(regexp.MustCompile(`never`), 200*time.Millisecond) {
		t.Fatal("matched what is not there")
	}
}
