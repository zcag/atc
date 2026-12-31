package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/zcag/atc/internal/attach"
	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/push"
	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/store"
	"github.com/zcag/atc/internal/summary"
)

const localAgents = `[{"id":"loc00001","sessionId":"l1","kind":"background","pid":1,"state":"done","cwd":"/tmp","name":"local one"}]`

func fakeClaude(t *testing.T) string {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "agents.json"), []byte(localAgents), 0o644)
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte(`#!/bin/sh
case "$1" in
agents) cat "`+dir+`/agents.json" ;;
--bg) echo "$@" >> "`+dir+`/started"; echo "backgrounded · abcd1234 · x" ;;
attach) IFS= read -r line; printf '%s' "$line" > "`+dir+`/sent"; echo "$2" > "`+dir+`/attached" ;;
rm) echo "$2" >> "`+dir+`/removed" ;;
esac
`), 0o755)
	return bin
}

func newTestServer(t *testing.T, peers []Peer, voice Voice, roots ...string) *httptest.Server {
	return serverWith(t, fakeClaude(t), peers, voice, roots...)
}

func serve(t *testing.T, s *Server) *httptest.Server {
	h := s.Handler()
	t.Cleanup(s.Close)
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func serverWith(t *testing.T, bin string, peers []Peer, voice Voice, roots ...string) *httptest.Server {
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	s := &Server{
		M:    &sessions.Manager{CLI: claude.CLI{Bin: bin}, Index: history.New(t.TempDir()), Store: st},
		Term: &attach.Hub{Bin: bin}, Roots: roots,
		Web:   fstest.MapFS{"index.html": {Data: []byte("<!doctype html>atc")}, "vendor/fonts/f.woff2": {Data: []byte("font")}, "board.js": {Data: []byte("export {}")}},
		Token: "tok", Host: "here", Peers: peers, Voice: voice,
	}
	ts := serve(t, s)
	return ts
}

func TestSendNowPressesClaudesChord(t *testing.T) {
	bin := fakeClaude(t)
	b, _ := os.ReadFile(bin)
	os.WriteFile(bin, bytes.Replace(b, []byte("attach) IFS= read -r line; printf '%s' \"$line\""), []byte("attach) stty raw -echo; head -c 2"), 1), 0o755)
	ts := serverWith(t, bin, nil, Voice{})
	if res, body := do(t, "POST", ts.URL+"/api/sessions/loc00001/keys", "tok", `{"keys":"send-now"}`); res.StatusCode != 200 {
		t.Fatalf("send-now: %d %s", res.StatusCode, body)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "sent")); string(b) != "\x18\x13" {
		t.Fatalf("typed %q, want Claude's send-now chord ctrl+x ctrl+s", b)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions/loc00001/keys", "tok", `{"keys":"x"}`); res.StatusCode != 400 {
		t.Fatalf("any other key is refused: %d", res.StatusCode)
	}
}

func TestFontsLoadFromPages(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	res, body := get(t, ts.URL+"/vendor/fonts/f.woff2", "")
	if res.StatusCode != 200 || body != "font" || res.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("a sandboxed page can't load atc's fonts: %d %q %v", res.StatusCode, body, res.Header)
	}
	if res, _ := get(t, ts.URL+"/board.js", ""); res.StatusCode != 200 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("a sandboxed page can't import the board's module: %d %v", res.StatusCode, res.Header)
	}
}

func get(t *testing.T, url, token string) (*http.Response, string) {
	return do(t, "GET", url, token, "")
}

func do(t *testing.T, method, url, token, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

func TestAuth(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	if res, _ := get(t, ts.URL+"/api/sessions", ""); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	if res, _ := get(t, ts.URL+"/api/sessions", "wrong"); res.StatusCode != 401 {
		t.Fatalf("wrong token: %d", res.StatusCode)
	}
	if res, body := get(t, ts.URL+"/api/sessions", "tok"); res.StatusCode != 200 || !strings.Contains(body, "local one") {
		t.Fatalf("bearer: %d %s", res.StatusCode, body)
	}
	if res, body := get(t, ts.URL+"/", ""); res.StatusCode != 200 || !strings.Contains(body, "atc") {
		t.Fatalf("page should load without a token: %d", res.StatusCode)
	}
	res, _ := get(t, ts.URL+"/?token=tok", "")
	if res.StatusCode != http.StatusFound || len(res.Cookies()) == 0 || res.Cookies()[0].Value != "tok" || !res.Cookies()[0].HttpOnly {
		t.Fatalf("login link: %d %v", res.StatusCode, res.Cookies())
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/sessions", nil)
	req.AddCookie(res.Cookies()[0])
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != 200 {
		t.Fatalf("cookie: %v %v", err, r)
	}
}

func TestCrossSiteRefused(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	post := func(origin string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/api/sessions", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer tok")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	for _, o := range []string{"null", "https://evil.example"} {
		if c := post(o); c != http.StatusForbidden {
			t.Fatalf("origin %s: %d", o, c)
		}
	}
	for _, o := range []string{"", ts.URL} {
		if c := post(o); c == http.StatusForbidden {
			t.Fatalf("origin %q refused", o)
		}
	}
}

type seen struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (s *seen) last() *http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) == 0 {
		return nil
	}
	return s.reqs[len(s.reqs)-1]
}

func TestPeersAreMergedAndForwarded(t *testing.T) {
	var log seen
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.mu.Lock()
		log.reqs = append(log.reqs, r.Clone(r.Context()))
		log.mu.Unlock()
		if r.URL.Path == "/api/sessions" && r.Method == "GET" {
			w.Write([]byte(`[{"sessionId":"p1","host":"laptop-own-name","id":"peer0001","kind":"background","state":"working","title":"remote one"}]`))
			return
		}
		w.Write([]byte(`{"id":"peer0001"}`))
	}))
	ts := newTestServer(t, []Peer{{Name: "lap", URL: peer.URL, Token: "ptok"}}, Voice{})

	_, body := get(t, ts.URL+"/api/sessions", "tok")
	var list []sessions.Session
	json.Unmarshal([]byte(body), &list)
	hosts := map[string]string{}
	for _, s := range list {
		hosts[s.Title] = s.Host
	}
	if hosts["local one"] != "here" || hosts["remote one"] != "lap" {
		t.Fatalf("merged list hosts: %v", hosts)
	}
	if r := log.last(); r.URL.Query().Get("local") != "1" || r.Header.Get("Authorization") != "Bearer ptok" {
		t.Fatalf("peer asked without local=1 or its token: %v %v", r.URL, r.Header)
	}

	do(t, "POST", ts.URL+"/api/sessions/peer0001/stop", "tok", "")
	if r := log.last(); r.Method != "POST" || r.URL.Path != "/api/sessions/peer0001/stop" || r.Header.Get("Authorization") != "Bearer ptok" {
		t.Fatalf("stop not forwarded: %s %s %v", r.Method, r.URL, r.Header)
	}

	do(t, "POST", ts.URL+"/api/sessions?host=lap", "tok", `{"dir":"~/x"}`)
	if r := log.last(); r.URL.Path != "/api/sessions" || r.URL.Query().Has("host") {
		t.Fatalf("new session not forwarded cleanly: %s", r.URL)
	}

	if res, _ := do(t, "POST", ts.URL+"/api/sessions/loc00001/stop", "tok", ""); res.StatusCode != 200 || log.last().URL.Path == "/api/sessions/loc00001/stop" {
		t.Fatalf("a local session must not be forwarded: %d", res.StatusCode)
	}

	peer.Close()
	if res, body := do(t, "POST", ts.URL+"/api/sessions/peer0001/stop", "tok", ""); res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "lap is unreachable") {
		t.Fatalf("unreachable peer: %d %s", res.StatusCode, body)
	}
}

func TestAlerts(t *testing.T) {
	prev := map[string]string{"a": sessions.Working, "b": sessions.YourTurn, "c": sessions.Working, "e": sessions.YourTurn, "f": sessions.Working,
		"g": sessions.Working, "h": sessions.Working}
	list := []sessions.Session{
		{SessionID: "a", Title: "A", State: sessions.YourTurn, LastReply: "All tests pass."},
		{SessionID: "b", Title: "B", State: sessions.NeedsYou, Activity: "Bash  rm -rf build"},
		{SessionID: "c", Title: "C", State: sessions.YourTurn, ID: "open0001"},
		{SessionID: "d", Title: "D", State: sessions.NeedsYou},
		{SessionID: "e", Title: "E", State: sessions.Working},
		{SessionID: "f", Title: "F", State: sessions.NeedsYou, Parked: true},
		{SessionID: "g", Title: "G", State: sessions.YourTurn, LastReply: "A long report…", Summarizing: true},
		{SessionID: "h", Title: "H", State: sessions.YourTurn, LastReply: "A long report…", ID: "hhhh0001", Attachable: true,
			Summary: &summary.Summary{Status: "Found: the cache is stale", Gist: []string{"Clearing it fixes the test"}, Replies: []string{"clear it", "why stale?"}}},
	}
	got, later := alerts(prev, list, func(s sessions.Session) bool { return s.ID == "open0001" }, func(sessions.Session) bool { return true })
	if len(got) != 4 || got[2].Title != "F" {
		t.Fatalf("want 4 alerts, a parked session that needs you among them, got %+v", got)
	}
	got = append(got[:2], got[3])
	if got[0].Title != "A" || got[0].Body != "All tests pass." || got[0].URL != "/#/s/a" {
		t.Errorf("finished turn: %+v", got[0])
	}
	if got[1].Title != "B" || got[1].Body != "Needs you: Bash  rm -rf build" {
		t.Errorf("needs you: %+v", got[1])
	}
	if got[2].Body != "Found: the cache is stale\nClearing it fixes the test" {
		t.Errorf("summary as the body: %q", got[2].Body)
	}
	if got[2].Session != "hhhh0001" || strings.Join(got[2].Replies, "|") != "clear it|why stale?" || got[0].Replies != nil {
		t.Errorf("suggested replies ride along only with a summary that has them: %+v", got)
	}
	if len(later) != 1 || later[0].Tag != "g" {
		t.Fatalf("a turn still being summarized waits: %+v", later)
	}
}

func TestReleaseHeldPush(t *testing.T) {
	s := &Server{held: map[string]held{
		"ready": {push.Message{Tag: "ready", Body: "raw"}, time.Now().Add(time.Minute)},
		"slow":  {push.Message{Tag: "slow", Body: "raw"}, time.Now().Add(time.Minute)},
		"late":  {push.Message{Tag: "late", Body: "raw"}, time.Now().Add(-time.Second)},
		"moved": {push.Message{Tag: "moved", Body: "raw"}, time.Now().Add(time.Minute)},
	}}
	list := []sessions.Session{
		{SessionID: "ready", State: sessions.YourTurn, Summary: &summary.Summary{Status: "Done: shipped"}},
		{SessionID: "slow", State: sessions.YourTurn, Summarizing: true},
		{SessionID: "late", State: sessions.YourTurn, Summarizing: true},
		{SessionID: "moved", State: sessions.Working},
	}
	out := map[string]string{}
	for _, m := range s.release(list) {
		out[m.Tag] = m.Body
	}
	if len(out) != 2 || out["ready"] != "Done: shipped" || out["late"] != "raw" {
		t.Fatalf("released %v", out)
	}
	if _, ok := s.held["slow"]; !ok || len(s.held) != 1 {
		t.Fatalf("still held: %v", s.held)
	}
}

func TestTranscribe(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		if err != nil || r.FormValue("model") != "whisper-1" || r.FormValue("response_format") != "verbose_json" {
			http.Error(w, "bad form", 400)
			return
		}
		b, _ := io.ReadAll(f)
		if string(b) != "RIFFfake" {
			http.Error(w, "audio not passed through", 400)
			return
		}
		fmt.Fprintf(w, `{"text":"  merhaba dünya ","language":%q}`, r.FormValue("language"))
	}))
	defer up.Close()
	s := &Server{Voice: Voice{STT: up.URL, STTModel: "whisper-1", STTLanguage: "en"}}
	if text, lang, err := s.transcribe(context.Background(), []byte("RIFFfake"), "voice.ogg", ""); err != nil || text != "merhaba dünya" || lang != "en" {
		t.Fatalf("transcribe: %q %q %v", text, lang, err)
	}
}

func TestVoiceLanguages(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, _ := r.FormFile("file")
		audio, _ := io.ReadAll(f)
		lang := r.FormValue("language")
		mu.Lock()
		asked = append(asked, lang)
		mu.Unlock()
		text := map[string]string{"turkish/tr": "Merhaba, nasılsın?", "turkish/en": "Merhaba nasilsin", "english/tr": "How are you?", "english/en": "How are you?"}[string(audio)+"/"+lang]
		fmt.Fprintf(w, `{"text":%q,"language":%q}`, cmp.Or(text, "Hvernig"), cmp.Or(lang, "is"))
	}))
	defer up.Close()
	s := &Server{Voice: Voice{STT: up.URL, STTModel: "whisper-1", STTLanguage: "tr", STTLanguages: []string{"en", "tr"}}}
	for audio, want := range map[string][2]string{"turkish": {"tr", "Merhaba, nasılsın?"}, "english": {"en", "How are you?"}} {
		if text, lang, err := s.transcribe(context.Background(), []byte(audio), "voice.ogg", ""); err != nil || lang != want[0] || text != want[1] {
			t.Errorf("%s heard as %q %q %v, want %v", audio, lang, text, err, want)
		}
	}
}

func TestSpeakers(t *testing.T) {
	engine := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Model, Voice string }
			json.NewDecoder(r.Body).Decode(&in)
			fmt.Fprintf(w, "%s %s %s", name, in.Model, in.Voice)
		}))
	}
	def, tr := engine("kokoro"), engine("piper")
	defer def.Close()
	defer tr.Close()
	s := &Server{Voice: Voice{TTS: def.URL, TTSModel: "kokoro-82m", TTSVoice: "af_heart", Speakers: map[string]Speaker{"tr": {URL: tr.URL, Model: "piper-tr", Voice: "fahrettin"}}}}
	for _, c := range []struct{ text, lang, want string }{
		{"Done, the invoice is ready.", "", "kokoro kokoro-82m af_heart"},
		{"Rapor hazır, cuma günü gönderilecek.", "", "piper piper-tr fahrettin"},
		{"Tamam", "tr", "piper piper-tr fahrettin"},
		{"Merhaba dünya", "en", "kokoro kokoro-82m af_heart"},
	} {
		res, err := s.speak(context.Background(), c.text, c.lang)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if string(b) != c.want {
			t.Errorf("speak(%q, %q) went to %q, want %q", c.text, c.lang, b, c.want)
		}
	}
}

func TestMergeHistory(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 10, 1, 0, m, 0, 0, time.UTC) }
	got := mergeHistory([][]sessions.Session{
		{{Title: "a", Updated: at(1)}, {Title: "c", Updated: at(3)}},
		{{Title: "b", Updated: at(2)}, {Title: "d", Updated: at(4)}},
	}, 3)
	if len(got) != 3 || got[0].Title != "d" || got[1].Title != "c" || got[2].Title != "b" {
		t.Fatalf("got %v", got)
	}
}

func TestStartWorktreeAndSend(t *testing.T) {
	bin := fakeClaude(t)
	ts := serverWith(t, bin, nil, Voice{})
	dir := t.TempDir()
	b, _ := json.Marshal(map[string]any{"dir": dir, "name": "Fix the Login bug!", "prompt": "go", "worktree": true})
	if res, body := do(t, "POST", ts.URL+"/api/sessions", "tok", string(b)); res.StatusCode != 400 || !strings.Contains(body, "not in a git repository") {
		t.Fatalf("worktree outside a repo: %d %s", res.StatusCode, body)
	}
	repo := filepath.Join(dir, "repo")
	if err := exec.Command("git", "init", "-q", repo).Run(); err != nil {
		t.Fatal(err)
	}
	if res, body := do(t, "POST", ts.URL+"/api/sessions", "tok", string(b)); res.StatusCode != 400 || !strings.Contains(body, "start in the repo itself ("+repo+")") {
		t.Fatalf("worktree in a folder of repos: %d %s", res.StatusCode, body)
	}
	b, _ = json.Marshal(map[string]any{"dir": repo, "name": "Fix the Login bug!", "prompt": "go", "worktree": true})
	if res, body := do(t, "POST", ts.URL+"/api/sessions", "tok", string(b)); res.StatusCode != 200 {
		t.Fatalf("start: %d %s", res.StatusCode, body)
	}
	if args, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "started")); !strings.Contains(string(args), "--worktree=fix-the-login-bug-") || !strings.Contains(string(args), "--name Fix the Login bug! go") {
		t.Errorf("start args: %s", args)
	}
	if res, body := do(t, "POST", ts.URL+"/api/sessions/loc00001/send", "tok", `{"text":"hello there"}`); res.StatusCode != 200 {
		t.Fatalf("send: %d %s", res.StatusCode, body)
	}
	if sent, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "sent")); string(sent) != "\x1b[200~hello there\x1b[201~" {
		t.Errorf("sent %q", sent)
	}
}

func TestWorktreeName(t *testing.T) {
	if got := worktreeName("Fix the Login bug!"); !strings.HasPrefix(got, "fix-the-login-bug-") {
		t.Errorf("got %q", got)
	}
	if got := worktreeName(""); !strings.HasPrefix(got, "atc-") {
		t.Errorf("got %q", got)
	}
}

func TestWidgetList(t *testing.T) {
	list := []sessions.Session{
		{SessionID: "a", Title: "A", State: sessions.NeedsYou},
		{SessionID: "b", Title: "B", State: sessions.Working, Parked: true},
		{SessionID: "c", Title: "C", State: sessions.Stopped},
		{SessionID: "d", Title: "D", State: sessions.Working, PromptAt: time.Unix(100, 0)},
	}
	got := widgetList(list)
	if len(got) != 2 || got[0].SID != "a" || got[1].SID != "d" || !got[1].Since.Equal(time.Unix(100, 0)) {
		t.Fatalf("got %+v", got)
	}
	moved := widgetList(append([]sessions.Session{}, list[0], sessions.Session{SessionID: "d", Title: "D", State: sessions.Working, PromptAt: time.Unix(200, 0)}))
	if widgetKey(got) != widgetKey(moved) {
		t.Error("a new time alone must not count as a change")
	}
}

func TestOutputFileLinks(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: fakeClaude(t)}, Index: history.New(t.TempDir()), Store: st}, Term: &attach.Hub{}, Web: fstest.MapFS{}, Token: "tok"}
	ts := serve(t, s)
	dir := filepath.Join(t.TempDir(), "my site")
	os.MkdirAll(filepath.Join(dir, "css"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>hi</h1>"), 0o644)
	os.WriteFile(filepath.Join(dir, "css", "a.css"), []byte("h1{}"), 0o644)
	os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("no"), 0o644)
	link := s.fileURL("sid1", filepath.Join(dir, "index.html"), time.Now().Add(time.Hour).Unix())

	res, body := get(t, ts.URL+link, "")
	if res.StatusCode != 200 || body != "<h1>hi</h1>"+pageKeysScript || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("page: %d %q %v", res.StatusCode, body, res.Header)
	}
	if res, body := get(t, ts.URL+strings.Replace(link, "index.html", "css/a.css", 1), ""); res.StatusCode != 200 || body != "h1{}" {
		t.Errorf("a file next to it should load untouched: %d %q", res.StatusCode, body)
	}
	os.WriteFile(filepath.Join(dir, "Sunu kasım.pdf"), []byte("%PDF"), 0o644)
	if res, body := get(t, ts.URL+strings.Replace(link, "index.html", "Sunu%20kas%C4%B1m.pdf", 1)+"?download", ""); res.StatusCode != 200 || body != "%PDF" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment; filename*=utf-8''Sunu%20kas%C4%B1m.pdf") {
		t.Errorf("?download should send the file as an attachment under its own name: %d %q %q", res.StatusCode, body, res.Header.Get("Content-Disposition"))
	}
	if res, body := get(t, ts.URL+link+"?download", ""); body != "<h1>hi</h1>" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("a downloaded page is the file as it is: %q", body)
	}
	withHelper := filepath.Join(dir, "helper.html")
	os.WriteFile(withHelper, []byte(`<script src="/atc.js"></script>`), 0o644)
	if _, body := get(t, ts.URL+s.fileURL("sid1", withHelper, time.Now().Add(time.Hour).Unix()), ""); body != `<script src="/atc.js"></script>` {
		t.Errorf("a page with atc.js already forwards its keys: %q", body)
	}
	if res, _ := get(t, ts.URL+strings.Replace(link, "my%20site/index.html", "secret.txt", 1), ""); res.StatusCode != 404 {
		t.Errorf("a file outside its folder must not load: %d", res.StatusCode)
	}
	if res, _ := get(t, ts.URL+strings.Replace(link, "/o/", "/o/x", 1), ""); res.StatusCode == 200 {
		t.Error("a forged token must not load")
	}
	old := s.fileURL("sid1", filepath.Join(dir, "index.html"), time.Now().Add(-time.Minute).Unix())
	if res, _ := get(t, ts.URL+old, ""); res.StatusCode != http.StatusGone {
		t.Errorf("expired: %d", res.StatusCode)
	}
	if res, _ := get(t, ts.URL+strings.Replace(link, "sid1", "sid2", 1), ""); res.StatusCode != 404 {
		t.Errorf("another session's link must not load: %d", res.StatusCode)
	}
}

func TestPagesSite(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: fakeClaude(t)}, Index: history.New(t.TempDir()), Store: st}, Term: &attach.Hub{},
		Web:   fstest.MapFS{"index.html": {Data: []byte("app")}, "atc.js": {Data: []byte("kit")}, "app.js": {Data: []byte("app")}, "vendor/fonts/a.woff2": {Data: []byte("font")}, "themes/x.css": {Data: []byte("css")}},
		Token: "tok", PagesURL: "https://pages.example"}
	ts := serve(t, s)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>hi</h1>"), 0o644)
	link := s.fileURL("sid1", filepath.Join(dir, "index.html"), time.Now().Add(time.Hour).Unix())
	on := func(host, path, tok string) (*http.Response, string) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Host = host
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}

	res, body := on("pages.example", link, "")
	if csp := res.Header.Get("Content-Security-Policy"); res.StatusCode != 200 || !strings.HasPrefix(body, "<h1>hi</h1>") || !strings.HasPrefix(csp, "sandbox ") || !strings.HasSuffix(csp, " allow-same-origin") {
		t.Errorf("a page on the pages site keeps its origin: %d %q %q", res.StatusCode, body, csp)
	}
	if res, _ := on("atc.example", link, ""); strings.Contains(res.Header.Get("Content-Security-Policy"), "allow-same-origin") {
		t.Error("a page on atc's own site must stay without an origin")
	}
	for _, p := range []string{"/atc.js", "/vendor/fonts/a.woff2", "/themes/x.css"} {
		if res, _ := on("pages.example", p, ""); res.StatusCode != 200 {
			t.Errorf("the page kit %s: %d", p, res.StatusCode)
		}
	}
	for _, p := range []string{"/", "/app.js", "/api/me", "/api/sessions", "/?token=tok"} {
		if res, _ := on("pages.example", p, "tok"); res.StatusCode != 404 {
			t.Errorf("the pages site serves only pages, yet %s: %d", p, res.StatusCode)
		}
	}
	if res, _ := on("atc.example", "/api/me", "tok"); res.StatusCode != 200 {
		t.Errorf("atc's own site: %d", res.StatusCode)
	}
}

func TestStartFromPreset(t *testing.T) {
	bin := fakeClaude(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "brief.md"), []byte("You are the helper."), 0o644)
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: bin}, Index: history.New(t.TempDir()), Store: st}, Term: &attach.Hub{}, Web: fstest.MapFS{}, Token: "tok", Host: "here",
		Presets: []Preset{{Name: "helper", Dir: dir, Brief: "brief.md"}}}
	ts := serve(t, s)
	if res, body := do(t, "POST", ts.URL+"/api/sessions", "tok", `{"preset":"helper","prompt":"hi"}`); res.StatusCode != 200 {
		t.Fatalf("start: %d %s", res.StatusCode, body)
	}
	args, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "started"))
	if !strings.Contains(string(args), "--append-system-prompt You are the helper. --name helper hi") {
		t.Errorf("args: %s", args)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions", "tok", `{"preset":"nope"}`); res.StatusCode != 400 {
		t.Errorf("unknown preset: %d", res.StatusCode)
	}
	_, body := get(t, ts.URL+"/api/presets", "tok")
	if !strings.Contains(body, `"name":"helper"`) || !strings.Contains(body, `"host":"here"`) {
		t.Errorf("presets: %s", body)
	}

	s.Engines = []Engine{{Name: "qwen", Model: "qwen3", URL: "http://gpubox:11439", Token: "secret", Args: []string{"--extra-flag"}}}
	os.WriteFile(filepath.Join(filepath.Dir(bin), "agents.json"), []byte(`[{"id":"abcd1234","sessionId":"s9","kind":"background"}]`), 0o644)
	if res, body := do(t, "POST", ts.URL+"/api/sessions", "tok", `{"preset":"helper","engine":"qwen"}`); res.StatusCode != 200 {
		t.Fatalf("start with engine: %d %s", res.StatusCode, body)
	}
	args, _ = os.ReadFile(filepath.Join(filepath.Dir(bin), "started"))
	if !strings.Contains(string(args), `"ANTHROPIC_BASE_URL":"http://gpubox:11439"`) || !strings.Contains(string(args), "--model qwen3") || !strings.Contains(string(args), "--extra-flag") {
		t.Errorf("engine args: %s", args)
	}
	if e, ok := s.engineOf("s9"); !ok || e.Name != "qwen" {
		t.Errorf("engine not remembered for the new session: %+v", st.Get("s9"))
	}
	if _, body := get(t, ts.URL+"/api/engines", "tok"); !strings.Contains(body, `"name":"qwen"`) || strings.Contains(body, "secret") || strings.Contains(body, "gpubox") {
		t.Errorf("engines: %s", body)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions", "tok", `{"preset":"helper","engine":"nope"}`); res.StatusCode != 400 {
		t.Errorf("unknown engine: %d", res.StatusCode)
	}
}

type fakeTypist struct {
	keys    []string
	screens []string
}

func (f *fakeTypist) Key(k string) error { f.keys = append(f.keys, k); return nil }
func (f *fakeTypist) Await(re *regexp.Regexp, _ time.Duration) bool {
	return len(f.screens) > 0 && re.MatchString(f.screens[0])
}
func (f *fakeTypist) Screen() string {
	if len(f.screens) == 0 {
		return ""
	}
	s := f.screens[0]
	f.screens = f.screens[1:]
	return s
}

func TestClaudeAnswerTypesWhatTheScreenShows(t *testing.T) {
	q := func(text string, opts ...string) claude.Question {
		x := claude.Question{Question: text}
		for _, o := range opts {
			x.Options = append(x.Options, struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			}{Label: o})
		}
		return x
	}
	single, multi := "❯ 1. Red", "❯ 1. [ ] Small"
	cases := []struct {
		qs      []claude.Question
		screens []string
		ans     [][]string
		want    string
	}{
		{[]claude.Question{q("Fruit?", "Apple", "Pear")}, []string{single}, [][]string{{"Pear"}}, `["2"]`},
		{[]claude.Question{q("Fruit?", "Apple", "Pear")}, []string{single}, [][]string{{"banana"}}, `["3","banana","\r"]`},
		{[]claude.Question{q("Sizes?", "S", "M", "L"), q("Colour?", "Red", "Blue")}, []string{multi, single}, [][]string{{"S", "xl"}, {"Blue"}}, `["1","\u001b[B\u001b[B\u001b[B","xl","\u001b[B","\r","2","1"]`},
		{[]claude.Question{q("Sizes?", "S", "M")}, []string{multi}, [][]string{{"M"}}, `["2","\u001b[B\u001b[B\u001b[B","\r","1"]`},
	}
	for _, c := range cases {
		f := &fakeTypist{screens: c.screens}
		err := claudeAnswer(f, c.qs, c.ans)
		got, _ := json.Marshal(f.keys)
		if err != nil || string(got) != c.want {
			t.Errorf("%v: got %s %v, want %s", c.ans, got, err, c.want)
		}
	}
}

func TestClaudeApprovePicksYesFromTheScreen(t *testing.T) {
	for screen, want := range map[string]string{
		"Do you want to proceed?   ❯   1.   Yes    2.   No    Esc to cancel":                                `["1"]`,
		"1. Yes earlier  Do you want to proceed? ❯ 1. Yes  2. Yes, and don't ask again for git push  3. No": `["1"]`,
		"nothing asked": `null`,
	} {
		f := &fakeTypist{screens: []string{screen}}
		err := claudeApprove(f, false)
		got, _ := json.Marshal(f.keys)
		if string(got) != want || (err != nil) != (want == "null") {
			t.Errorf("%q: got %s %v, want %s", screen, got, err, want)
		}
	}
}

func TestSendFromSessionWaitsForAnswer(t *testing.T) {
	bin := fakeClaude(t)
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	var asking atomic.Bool
	asking.Store(true)
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: bin}, Index: history.New(t.TempDir()), Store: st},
		Term: &attach.Hub{Bin: bin}, Web: fstest.MapFS{}, Token: "tok", Host: "here", asking: func(string) bool { return asking.Load() }}
	ts := serve(t, s)
	sent := filepath.Join(filepath.Dir(bin), "sent")
	if res, body := do(t, "POST", ts.URL+"/api/sessions/loc00001/send", "tok", `{"text":"heads-up","from":"other"}`); res.StatusCode != 200 || !strings.Contains(body, `"held":true`) {
		t.Fatalf("send: %d %s", res.StatusCode, body)
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(sent); err == nil {
		t.Fatal("a session's message was typed into an open question")
	}
	asking.Store(false)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if b, _ := os.ReadFile(sent); string(b) == "\x1b[200~heads-up\x1b[201~" {
			return
		}
	}
	t.Fatal("the held message never arrived after the answer")
}

func TestEnterWaitsForQuestionOpenedAfterPaste(t *testing.T) {
	bin := fakeClaude(t)
	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	var asking atomic.Bool
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: bin}, Index: history.New(t.TempDir()), Store: st},
		Term: &attach.Hub{Bin: bin, Asking: func(string) bool { return asking.Load() }}, Web: fstest.MapFS{}, Token: "tok", Host: "here", asking: func(string) bool { return false }}
	ts := serve(t, s)
	sent := filepath.Join(filepath.Dir(bin), "sent")
	asking.Store(true)
	go func() { time.Sleep(4 * time.Second); asking.Store(false) }()
	start := time.Now()
	if res, body := do(t, "POST", ts.URL+"/api/sessions/loc00001/send", "tok", `{"text":"heads-up","from":"other"}`); res.StatusCode != 200 {
		t.Fatalf("send: %d %s", res.StatusCode, body)
	}
	if b, _ := os.ReadFile(sent); string(b) != "\x1b[200~heads-up\x1b[201~" || time.Since(start) < 4*time.Second {
		t.Fatalf("Enter went in while a question was open: %q after %s", b, time.Since(start))
	}
}
