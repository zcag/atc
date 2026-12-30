package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/zcag/atc/internal/claude"
)

func lineRig(t *testing.T, open OpenLine) (*Hub, *httptest.Server) {
	exe, _ := os.Executable()
	t.Setenv("HUB_FAKE_CLAUDE", "1")
	h := New(Config{Bin: exe, Dir: t.TempDir(), State: t.TempDir(), OpenLine: open,
		Mode: func(ch string) string { return "MODE " + ch }, LineMode: func(ch string) string { return "LINE MODE " + ch }})
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() { srv.Close(); h.Stop() })
	return h, srv
}

func dialAt(t *testing.T, srv *httptest.Server, path string) *conn {
	ws, _, err := websocket.Dial(context.Background(), strings.Replace(srv.URL, "http", "ws", 1)+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{t, ws, make(chan Event, 256)}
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
	t.Cleanup(func() { ws.CloseNow() })
	return c
}

func lines(t *testing.T, srv *httptest.Server) []Line {
	resp, err := http.Get(srv.URL + "/lines")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out []Line
	json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func TestLineTalksThenClosesWhenTheCallLeaves(t *testing.T) {
	sid := NewID()
	_, srv := lineRig(t, func(name, _ string) (int, []byte, error) {
		b, _ := json.Marshal(map[string]any{"session": sid, "dir": t.TempDir(), "title": "Focus"})
		return 200, b, nil
	})
	resp, err := http.Post(srv.URL+"/lines/focus", "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("open: %v %v", resp.Status, err)
	}
	if got := lines(t, srv); len(got) != 1 || got[0].Name != "focus" || got[0].Session != sid {
		t.Fatalf("lines = %+v", got)
	}
	c := dialAt(t, srv, "/lines/focus/ws?channel=phone")
	c.send("message", "hello")
	if got := said(c.until("done")); !strings.Contains(got, "echo: hello") {
		t.Fatalf("said %q", got)
	}
	c.ws.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(10 * time.Second)
	for len(lines(t, srv)) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the line stayed open after the call left")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestLineWrittenToStaysUntilTheTextGoesQuiet(t *testing.T) {
	defer func(d time.Duration) { lineTextHold = d }(lineTextHold)
	lineTextHold = 6 * time.Second
	sid := NewID()
	var via string
	_, srv := lineRig(t, func(_, v string) (int, []byte, error) {
		via = v
		b, _ := json.Marshal(map[string]any{"session": sid, "dir": t.TempDir()})
		return 200, b, nil
	})
	resp, err := http.Post(srv.URL+"/lines/ops?via=whatsapp", "application/json", nil)
	if err != nil || resp.StatusCode != 200 || via != "whatsapp" {
		t.Fatalf("open: %v %v via %q", resp.Status, err, via)
	}
	resp, err = http.Post(srv.URL+"/lines/ops/message", "application/json", strings.NewReader(`{"channel":"whatsapp","text":"hi"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("message: %v %v", resp.Status, err)
	}
	opened := time.Now()
	for len(lines(t, srv)) > 0 {
		if time.Since(opened) > 20*time.Second {
			t.Fatal("the line stayed open after the text went quiet")
		}
		time.Sleep(200 * time.Millisecond)
	}
	if time.Since(opened) < lineTextHold {
		t.Fatalf("closed after %s, while text still held it", time.Since(opened))
	}
}

func TestLineRefusedIsPassedOn(t *testing.T) {
	_, srv := lineRig(t, func(string, string) (int, []byte, error) {
		return http.StatusConflict, []byte(`{"why":"busy","title":"Focus","activity":"running tests"}`), nil
	})
	resp, err := http.Post(srv.URL+"/lines/focus", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]string
	json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusConflict || body["activity"] != "running tests" {
		t.Fatalf("%v %v", resp.Status, body)
	}
	if got := lines(t, srv); len(got) != 0 {
		t.Fatalf("lines = %+v", got)
	}
}

func TestCallKnocksWhileOnALine(t *testing.T) {
	h, srv := lineRig(t, nil)
	h.cfg.Call = CallConfig{URL: "http://127.0.0.1:1", Number: "1"}
	c := dialAt(t, srv, "/ws?channel=phone")
	c.send("line", "focus")
	for h.Status().OnLine != "focus" {
		time.Sleep(10 * time.Millisecond)
	}
	out, err := h.Call(context.Background(), CallReq{Reason: "the build broke"})
	if err != nil || out != Knocked {
		t.Fatalf("call = %v %v", out, err)
	}
	got := c.until("knock")
	if got[len(got)-1].Text != "the build broke" {
		t.Fatalf("knock = %+v", got)
	}
	c.send("line", "")
	for h.Status().OnLine != "" {
		time.Sleep(10 * time.Millisecond)
	}
	c.send("message", "back")
	c.until("done")
	if h.Status().Call != "" {
		t.Fatalf("the knock's reason was not delivered: %+v", h.Status())
	}
}

func TestLineRunsOnTheAccountThatKeepsItsConversation(t *testing.T) {
	work, other, dir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := claude.SetProfiles([]claude.Profile{{Name: "work", Dir: work, Paths: []string{dir}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { claude.SetProfiles(nil) })
	kept, fresh := NewID(), NewID()
	os.MkdirAll(filepath.Join(work, "projects", "p"), 0o755)
	os.WriteFile(filepath.Join(work, "projects", "p", kept+".jsonl"), []byte("{}\n"), 0o644)
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\necho \"$CLAUDE_CONFIG_DIR $*\" > \"$0.ran\"\nexec cat >/dev/null\n"), 0o755)
	for _, c := range []struct{ sid, dir, flag string }{{kept, other, "--resume " + kept}, {fresh, dir, "--session-id " + fresh}} {
		os.Remove(bin + ".ran")
		h := New(Config{Bin: bin, Dir: c.dir, State: t.TempDir()})
		h.saveSID(c.sid)
		if err := h.Start(); err != nil {
			t.Fatal(err)
		}
		var ran string
		for end := time.Now().Add(5 * time.Second); !strings.HasSuffix(ran, "\n") && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			b, _ := os.ReadFile(bin + ".ran")
			ran = string(b)
		}
		h.Stop()
		if !strings.HasPrefix(ran, work+" ") || !strings.Contains(ran, c.flag) {
			t.Errorf("claude ran as %q, want account %s and %s", ran, work, c.flag)
		}
	}
}
