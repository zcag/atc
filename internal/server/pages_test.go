package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/hub"
	"github.com/zcag/atc/internal/pages"
	"github.com/zcag/atc/internal/push"
	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/store"
)

func TestShowPage(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	dir := filepath.Join(t.TempDir(), "handover")
	os.MkdirAll(filepath.Join(dir, "img"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<title>PR &amp; notes</title><img src="img/a.png">`), 0o644)
	os.WriteFile(filepath.Join(dir, "img", "a.png"), []byte("png"), 0o644)

	res, body := do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`","note":"look"}`)
	if res.StatusCode != 200 {
		t.Fatalf("show: %d %s", res.StatusCode, body)
	}
	var shown struct {
		Page    pages.Page
		Created bool
		Link    string
	}
	json.Unmarshal([]byte(body), &shown)
	if !shown.Created || shown.Page.Name != "handover" || shown.Page.Title != "PR & notes" || shown.Page.Kind != "html" || shown.Link != "/#/p/l1/handover" {
		t.Fatalf("shown %+v", shown)
	}

	if res, body := get(t, ts.URL+shown.Page.URL, ""); res.StatusCode != 200 || !strings.Contains(body, "<title>") {
		t.Fatalf("page file: %d %s", res.StatusCode, body)
	}
	img := strings.TrimSuffix(shown.Page.URL, "index.html") + "img/a.png"
	if res, body := get(t, ts.URL+img, ""); res.StatusCode != 200 || body != "png" {
		t.Fatalf("relative image: %d %s", res.StatusCode, body)
	}

	_, body = do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`/index.html","name":"handover","title":"Handover"}`)
	json.Unmarshal([]byte(body), &shown)
	if shown.Created || shown.Page.Title != "Handover" || shown.Page.Note != "look" {
		t.Fatalf("showing again should replace, keeping the note: %+v", shown)
	}
	_, body = do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`","name":"handover","at":"#towel"}`)
	json.Unmarshal([]byte(body), &shown)
	if shown.Page.At != "towel" || shown.Page.Ref() != "handover#towel" {
		t.Fatalf("shown at a section: %+v", shown.Page)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`","name":"handover","at":"a b"}`); res.StatusCode != 400 {
		t.Fatalf("an id with a space: %d", res.StatusCode)
	}

	if res, _ := do(t, "PUT", ts.URL+"/api/sessions/l1/pages/handover/state", "tok", `{"ticks":2}`); res.StatusCode != 200 {
		t.Fatalf("set state: %d", res.StatusCode)
	}
	if _, body := get(t, ts.URL+"/api/sessions/l1/pages/handover/state", "tok"); body != `{"ticks":2}` {
		t.Fatalf("state %s", body)
	}

	var live []sessions.Session
	_, body = get(t, ts.URL+"/api/sessions", "tok")
	json.Unmarshal([]byte(body), &live)
	if len(live) != 1 || len(live[0].Shown) != 1 || live[0].Shown[0].URL == "" {
		t.Fatalf("session list carries its pages: %s", body)
	}

	if res, _ := do(t, "DELETE", ts.URL+"/api/sessions/l1/pages/handover", "tok", ""); res.StatusCode != 200 {
		t.Fatalf("take down: %d", res.StatusCode)
	}
	if _, body := get(t, ts.URL+"/api/pages", "tok"); strings.TrimSpace(body) != "[]" {
		t.Fatalf("all pages after take down: %s", body)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+t.TempDir()+`"}`); res.StatusCode != 400 {
		t.Fatalf("a folder without index.html: %d", res.StatusCode)
	}
	if res, _ := do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`","open":true}`); res.StatusCode != 403 {
		t.Fatalf("a session other than the assistant opened a page on the phone: %d", res.StatusCode)
	}
}

type ran struct {
	Code           int
	Stdout, Stderr string
}

func TestPageActions(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mail.html"), []byte(`<title>Mail</title>`), 0o644)
	show := func(actions string) int {
		res, _ := do(t, "POST", ts.URL+"/api/sessions/l1/pages", "tok", `{"path":"`+dir+`/mail.html","actions":`+actions+`}`)
		return res.StatusCode
	}
	run := func(body string) (int, ran) {
		res, out := do(t, "POST", ts.URL+"/api/sessions/l1/pages/mail/run", "tok", body)
		var r ran
		json.Unmarshal([]byte(out), &r)
		return res.StatusCode, r
	}
	if st := show(`{"echo":["printf","%s|"],"where":["pwd"],"fail":["sh","-c","exit 3"]}`); st != 200 {
		t.Fatalf("show: %d", st)
	}

	st, r := run(`{"action":"echo","args":["a b","; touch x","$(touch y)","*"]}`)
	if st != 200 || r.Code != 0 || r.Stdout != "a b|; touch x|$(touch y)|*|" {
		t.Fatalf("args go in order, literally: %d %+v", st, r)
	}
	for _, f := range []string{"x", "y"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Fatalf("an arg reached a shell and made %s", f)
		}
	}
	if _, r := run(`{"action":"where"}`); strings.TrimSpace(r.Stdout) != dir {
		t.Fatalf("runs in the page's folder: %+v", r)
	}
	if _, r := run(`{"action":"fail"}`); r.Code != 3 {
		t.Fatalf("exit code: %+v", r)
	}
	if st, _ := run(`{"action":"rm","args":["-rf","/"]}`); st != 404 {
		t.Fatalf("undeclared action: %d", st)
	}
	show(`{}`)
	if st, _ := run(`{"action":"echo"}`); st != 404 {
		t.Fatalf("showing again replaces the actions: %d", st)
	}
	if st := show(`{"x":[]}`); st != 400 {
		t.Fatalf("an empty command: %d", st)
	}
}

func TestOpensOnThePhone(t *testing.T) {
	f := newFakeHub(t, "hub-sid")
	s, ts := hubServer(t, f, nil)
	eventually(t, "hub sid", func() bool { return s.hubSID() == "hub-sid" })
	file := filepath.Join(t.TempDir(), "picks.html")
	os.WriteFile(file, []byte("<title>Picks</title>"), 0o644)
	s.Pages.Show(pages.Page{Session: "@reports", Name: "summary", Path: file})
	open := func(sid, body string) int {
		res, _ := do(t, "POST", ts.URL+"/api/sessions/"+sid+"/open", "tok", body)
		return res.StatusCode
	}
	if st := open("l1", `{"session":"@reports","name":"summary"}`); st != 403 {
		t.Fatalf("a session other than the assistant: %d", st)
	}
	if st := open("hub-sid", `{"session":"@reports","name":"nope"}`); st != 404 {
		t.Fatalf("a page nobody shows: %d", st)
	}
	if st := open("hub-sid", `{"session":"@reports","name":"summary","at":"a b"}`); st != 400 {
		t.Fatalf("a bad id: %d", st)
	}
	if st := open("hub-sid", `{"session":"@reports","name":"summary","at":"intro"}`); st != 503 {
		t.Fatalf("an existing page, with no phone to push to: %d", st)
	}

	onLine := func(name string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.status.OnLine = name
	}
	f.mu.Lock()
	f.lineEvents["focus"], f.lineEvents["other"] = make(chan hub.Event, 1), make(chan hub.Event, 1)
	f.mu.Unlock()
	const page = `{"session":"@reports","name":"summary"}`
	show := `{"path":"` + file + `","name":"mine","open":true}`
	for _, c := range []struct {
		line, sid string
		want      int
	}{{"", "line-focus", 403}, {"other", "line-focus", 403}, {"focus", "line-focus", 503}, {"focus", "line-other", 403}, {"focus", "l1", 403}, {"focus", "hub-sid", 503}} {
		onLine(c.line)
		if st := open(c.sid, page); st != c.want {
			t.Errorf("%s with the call on %q: %d, want %d", c.sid, c.line, st, c.want)
		}
		res, _ := do(t, "POST", ts.URL+"/api/sessions/"+c.sid+"/pages", "tok", show)
		if ok := res.StatusCode == 200; ok != (c.want != 403) {
			t.Errorf("show --open by %s with the call on %q: %d", c.sid, c.line, res.StatusCode)
		}
	}

	got := make(chan push.Message, 1)
	phone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m push.Message
		if json.NewDecoder(r.Body).Decode(&m); m.Open {
			got <- m
		}
	}))
	defer phone.Close()
	s.Push, _ = push.Open(filepath.Join(t.TempDir(), "devices.json"))
	s.Push.Add(push.Device{Endpoint: phone.URL})
	s.PublicURL = "https://atc.example"
	onLine("focus")
	for body, want := range map[string]string{
		page: "/#/p/@reports/summary",
		`{"session":"9a1a7724-b3a8-435f-91b9-9cd3be3fabb2"}`: "/#/s/9a1a7724-b3a8-435f-91b9-9cd3be3fabb2",
		`{"url":"https://atc.example/#/s/abc/p/x"}`:          "/#/s/abc/p/x",
		`{"url":"https://atc.example"}`:                      "/",
		`{"url":"https://atc.example//evil.example/x"}`:      "/evil.example/x",
		`{"url":"https://shop.example/a?b=c d&e=/#f"}`:       "/https:%2F%2Fshop.example%2Fa%3Fb=c%20d&e=%2F%23f",
	} {
		if st := open("line-focus", body); st != 200 {
			t.Errorf("%s: %d", body, st)
			continue
		}
		if m := <-got; m.URL != want && !(strings.HasPrefix(m.URL, "/#/link/") && strings.HasSuffix(m.URL, want)) {
			t.Errorf("%s opened %s", body, m.URL)
		}
	}
	for _, bad := range []string{`{}`, `{"url":"javascript:alert(1)"}`, `{"url":"intent://x"}`, `{"url":"https:///x"}`} {
		if st := open("line-focus", bad); st != 400 {
			t.Errorf("%s: %d", bad, st)
		}
	}
	if st := open("line-focus", `{"name":"browser"}`); st != 404 {
		t.Errorf("a tab, with no shared browser: %d", st)
	}
}

func TestPageToPhone(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	if res, _ := do(t, "POST", ts.URL+"/api/pages/phone", "tok", `{"session":"l1"}`); res.StatusCode != 400 {
		t.Fatalf("without a name: %d", res.StatusCode)
	}
	if res, body := do(t, "POST", ts.URL+"/api/pages/phone", "tok", `{"session":"l1","name":"handover"}`); res.StatusCode != 404 || !strings.Contains(body, "phone") {
		t.Fatalf("no phone registered: %d %s", res.StatusCode, body)
	}
}

func TestShortIDFindsEndedSession(t *testing.T) {
	ts := newTestServer(t, nil, Voice{})
	file := filepath.Join(t.TempDir(), "a.html")
	os.WriteFile(file, []byte("a"), 0o644)
	const full = "9a1a7724-b3a8-435f-91b9-9cd3be3fabb2"
	for _, sid := range []string{full, "77770000-0000-4000-8000-000000000001", "77770000-0000-4000-8000-000000000002"} {
		if res, body := do(t, "POST", ts.URL+"/api/sessions/"+sid+"/pages", "tok", `{"path":"`+file+`","name":"a"}`); res.StatusCode != 200 {
			t.Fatalf("show: %d %s", res.StatusCode, body)
		}
	}

	for _, ref := range []string{"9a1a7724", "9a1a7724-b3a8", full} {
		var got []pages.Page
		_, body := get(t, ts.URL+"/api/sessions/"+ref+"/pages", "tok")
		json.Unmarshal([]byte(body), &got)
		if len(got) != 1 || got[0].Session != full {
			t.Fatalf("pages of %s: %s", ref, body)
		}
	}
	if res, _ := do(t, "PUT", ts.URL+"/api/sessions/9a1a7724/pages/a/state", "tok", `{"n":1}`); res.StatusCode != 200 {
		t.Fatalf("state through the short id: %d", res.StatusCode)
	}
	if _, body := get(t, ts.URL+"/api/sessions/"+full+"/pages/a/state", "tok"); body != `{"n":1}` {
		t.Fatalf("state landed elsewhere: %s", body)
	}
	if _, body := get(t, ts.URL+"/api/sessions/77770000/pages", "tok"); strings.TrimSpace(body) != "null" {
		t.Fatalf("an ambiguous short id picked one: %s", body)
	}

	st, _ := store.Open(filepath.Join(t.TempDir(), "meta.json"))
	st.Update(full, func(m *store.Meta) { m.Agent = "ops" })
	s := &Server{M: &sessions.Manager{Index: history.New(t.TempDir()), Store: st}}
	s.Pages, _ = pages.Open("")
	if got := s.owner("9a1a7724"); got != "@ops" {
		t.Fatalf("short id of an agent's conversation: %q", got)
	}
}
