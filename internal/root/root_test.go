package root

import (
	"bufio"
	"context"
	"encoding/json"
	"html"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The service really runs as root and the one asking doesn't, so most of this means something only as root, in a
// container: make test-root. Elsewhere the tests that need it skip.
const asker = 1000

type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func service(t *testing.T) (*Service, *clock) {
	t.Helper()
	d := t.TempDir()
	c := Config{Name: "box", UID: asker, Listen: "127.0.0.1:0", Origin: origin, RPID: "example.ts.net", Dir: d + "/etc", State: d + "/state", Socket: d + "/sock"}
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	ck := &clock{time.Now()}
	s.now = ck.now
	t.Cleanup(func() {
		for range 200 {
			s.mu.Lock()
			busy := false
			for _, r := range s.reqs {
				busy = busy || r.State == Running
			}
			s.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		s.tell.Wait()
	})
	return s, ck
}

func asRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root: make test-root")
	}
}

func cmd(argv ...string) Ask { return Ask{Steps: []Step{{Argv: argv}}} }

func mustAsk(t *testing.T, s *Service, a Ask) *request {
	t.Helper()
	r, err := s.ask(a)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func state(s *Service, r *request) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.State
}

func finish(t *testing.T, s *Service, r *request) (int, string) {
	t.Helper()
	for range 500 {
		if state(s, r) == Done {
			return r.Exit, string(r.out)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("still %s", state(s, r))
	return 0, ""
}

func approve(t *testing.T, s *Service, k *key, r *request, hour string) (int, string) {
	t.Helper()
	return web(s, "POST", "/r/"+r.Code+"/approve", k.sign(challenge(t, s, "/r/"+r.Code+"/sign"+hour)))
}

func TestApprovedRunsOnce(t *testing.T) {
	s, _ := service(t)
	k := enrolled(t, s)
	r := mustAsk(t, s, cmd("echo", "hello"))
	if state(s, r) != Waiting {
		t.Fatal("ran without asking")
	}
	sig := k.sign(challenge(t, s, "/r/"+r.Code+"/sign"))
	if code, body := web(s, "POST", "/r/"+r.Code+"/approve", sig); code != 204 {
		t.Fatal(code, body)
	}
	if exit, out := finish(t, s, r); exit != 0 || out != "hello\n" {
		t.Fatal(exit, out)
	}
	if code, _ := web(s, "POST", "/r/"+r.Code+"/approve", sig); code == 204 {
		t.Error("the same signature was taken twice")
	}
	again := mustAsk(t, s, cmd("echo", "hello"))
	if code, _ := web(s, "POST", "/r/"+again.Code+"/approve", sig); code == 204 || state(s, again) != Waiting {
		t.Error("an old signature approved a new request")
	}
}

func TestForgedApprovals(t *testing.T) {
	s, ck := service(t)
	k := enrolled(t, s)
	r := mustAsk(t, s, cmd("echo", "r"))
	other := mustAsk(t, s, cmd("echo", "other"))
	path := "/r/" + r.Code
	lie := func(f func(*key)) *key { c := *k; f(&c); return &c }
	for name, try := range map[string]func() any{
		"another key": func() any { return newKey(origin, "example.ts.net").sign(challenge(t, s, path+"/sign")) },
		"another key, same id": func() any {
			x := newKey(origin, "example.ts.net")
			x.id = k.id
			return x.sign(challenge(t, s, path+"/sign"))
		},
		"another port on this host": func() any {
			return lie(func(k *key) { k.origin = "https://box.example.ts.net:8443" }).sign(challenge(t, s, path+"/sign"))
		},
		"no port": func() any {
			return lie(func(k *key) { k.origin = "https://box.example.ts.net" }).sign(challenge(t, s, path+"/sign"))
		},
		"another machine": func() any {
			return lie(func(k *key) { k.origin = "https://x.example.ts.net:943" }).sign(challenge(t, s, path+"/sign"))
		},
		"another site's key":            func() any { return lie(func(k *key) { k.rpid = "evil.example" }).sign(challenge(t, s, path+"/sign")) },
		"a tap without the lock":        func() any { return lie(func(k *key) { k.flags = 0x01 }).sign(challenge(t, s, path+"/sign")) },
		"a made up challenge":           func() any { return k.sign(b64.EncodeToString(make([]byte, 32))) },
		"signed for another request":    func() any { return k.sign(challenge(t, s, "/r/"+other.Code+"/sign")) },
		"signed too long ago":           func() any { x := k.sign(challenge(t, s, path+"/sign")); ck.at = ck.at.Add(signTTL); return x },
		"nothing":                       func() any { return nil },
		"just a yes":                    func() any { return map[string]any{"approve": true} },
		"a registration, not a sign-in": func() any { return newKey(origin, "example.ts.net").register(challenge(t, s, path+"/sign")) },
	} {
		if code, _ := web(s, "POST", path+"/approve", try()); code < 400 {
			t.Errorf("%s: accepted", name)
		}
		if got := state(s, r); got != Waiting {
			t.Fatalf("%s: now %s", name, got)
		}
	}
	if state(s, other) != Waiting {
		t.Error("the other request moved")
	}
	ck.at = r.At
	if code, body := approve(t, s, k, r, ""); code != 204 {
		t.Errorf("the real key is refused after all that: %d %s", code, body)
	}
}

func TestEnrollTakesRoot(t *testing.T) {
	s, ck := service(t)
	if _, err := s.ask(cmd("true")); err == nil {
		t.Error("asked though nobody can approve")
	}
	k := newKey(origin, "example.ts.net")
	for _, c := range []string{"", "x", random()} {
		if code, _ := web(s, "POST", "/enroll/"+c+"/sign", nil); code == 200 {
			t.Errorf("enroll open with code %q", c)
		}
	}
	p := strings.TrimPrefix(s.openEnroll(), origin)
	ck.at = ck.at.Add(enrollTTL)
	if code, _ := web(s, "POST", p+"/sign", nil); code == 200 {
		t.Error("an old link works")
	}
	p = strings.TrimPrefix(s.openEnroll(), origin)
	web(s, "POST", p+"/approve", k.register(challenge(t, s, p+"/sign")))
	if !s.enrolled() {
		t.Fatal("not enrolled")
	}
	if code, _ := web(s, "POST", p+"/sign", nil); code == 200 {
		t.Error("the link works twice")
	}
	if st, _ := os.Stat(s.passkeysPath()); st.Mode().Perm() != 0o600 {
		t.Error(st.Mode())
	}
	os.Chmod(s.passkeysPath(), 0o666)
	if s.enrolled() {
		t.Error("believes a passkey file others can write")
	}
}

func TestDenyAndSilence(t *testing.T) {
	s, ck := service(t)
	k := enrolled(t, s)
	r := mustAsk(t, s, cmd("echo", "a"))
	if same := mustAsk(t, s, cmd("echo", "a")); same != r {
		t.Error("asked twice for one thing")
	}
	web(s, "POST", "/r/"+r.Code+"/deny", nil)
	if state(s, r) != Denied {
		t.Fatal(state(s, r))
	}
	if code, _ := web(s, "POST", "/r/"+r.Code+"/approve", k.sign("x")); code == 204 {
		t.Error("approved after a no")
	}
	if _, err := s.ask(cmd("echo", "a")); err == nil {
		t.Error("asked again right after a no")
	}
	r = mustAsk(t, s, cmd("echo", "b"))
	ch := challenge(t, s, "/r/"+r.Code+"/sign")
	ck.at = ck.at.Add(askTTL)
	if code, _ := web(s, "POST", "/r/"+r.Code+"/approve", k.sign(ch)); code == 204 || state(s, r) != Expired {
		t.Error("took a signature from ten minutes ago:", state(s, r))
	}
	if again := mustAsk(t, s, cmd("echo", "b")); again != r || state(s, r) != Waiting {
		t.Error("silence counted as an answer:", state(s, again))
	}
	if _, err := s.ask(cmd("echo", "a")); err == nil {
		t.Error("a no wore off early")
	}
	ck.at = ck.at.Add(coolTTL)
	mustAsk(t, s, cmd("echo", "a"))
}

func expire(s *Service, ck *clock) {
	ck.at = ck.at.Add(askTTL)
	s.mu.Lock()
	s.sweep()
	s.mu.Unlock()
}

func TestApprovedLate(t *testing.T) {
	s, ck := service(t)
	k := enrolled(t, s)
	r := mustAsk(t, s, cmd("echo", "a"))
	expire(s, ck)
	if _, body := web(s, "GET", "/r/"+r.Code, nil); !strings.Contains(body, `data-state="expired"`) || !strings.Contains(body, "echo a") {
		t.Error("its page doesn't show it:", body)
	}
	if code, _ := web(s, "POST", "/r/"+r.Code+"/approve", k.sign("x")); code == 204 {
		t.Error("late, it runs without a signature")
	}
	if code, b := approve(t, s, k, r, ""); code != 204 {
		t.Fatal(b)
	}
	if _, out := finish(t, s, r); out != "a\n" || !r.late {
		t.Error(out, r.late)
	}
	if again := mustAsk(t, s, cmd("echo", "a")); again == r || state(s, again) != Waiting {
		t.Error("one late yes counted twice")
	}

	// What it would run changes after they opened the page.
	r = mustAsk(t, s, Ask{Steps: []Step{{Script: "echo b\n"}}})
	expire(s, ck)
	seen := r.seen()
	r.Warnings = append(r.Warnings, "something new")
	now := r.seen()
	if code, _ := web(s, "POST", "/r/"+r.Code+"/sign?seen="+now, nil); code == 200 {
		t.Error("signs what it would no longer do")
	}
	if code, _ := web(s, "POST", "/r/"+r.Code+"/sign", nil); code == 200 {
		t.Error("signs without saying what was on the screen")
	}
	if code, _ := web(s, "POST", "/r/"+r.Code+"/sign?seen="+seen, nil); code != 200 {
		t.Error("refuses though nothing changed")
	}
	sig := k.sign(challenge(t, s, "/r/"+r.Code+"/sign"))
	r.Warnings = append(r.Warnings, "something new")
	if code, _ := web(s, "POST", "/r/"+r.Code+"/approve", sig); code == 204 || state(s, r) != Expired {
		t.Error("ran what was not on the screen")
	}

	web(s, "POST", "/r/"+r.Code+"/deny", nil)
	if _, err := s.ask(r.Ask); err == nil {
		t.Error("a late no doesn't hold")
	}
}

func TestRepeatsGoQuietAndOldOnesGo(t *testing.T) {
	s, ck := service(t)
	enrolled(t, s)
	var r *request
	for i := range 6 {
		if r = mustAsk(t, s, cmd("echo", "a")); r.quiet() != (i >= loudAsks) {
			t.Errorf("ask %d: quiet %v", i+1, r.quiet())
		}
		if i < 5 {
			expire(s, ck)
		}
	}
	ck.at = ck.at.Add(time.Hour)
	if r = mustAsk(t, s, cmd("echo", "a")); r.quiet() {
		t.Error("quiet for good")
	}
	expire(s, ck)
	ck.at = ck.at.Add(keepLate)
	expire(s, ck)
	if code, _ := web(s, "GET", "/r/"+r.Code, nil); code != 404 || state(s, r) != Gone {
		t.Error("kept for good:", state(s, r))
	}
	for i := range maxLate + 5 {
		mustAsk(t, s, cmd("echo", strings.Repeat("x", i+1)))
		expire(s, ck)
	}
	expire(s, ck)
	if len(s.reqs) != maxLate {
		t.Error("keeps", len(s.reqs))
	}
}

func TestHour(t *testing.T) {
	s, ck := service(t)
	k := enrolled(t, s)
	job := Ask{Steps: []Step{{Argv: []string{"echo", "one"}}, {Argv: []string{"echo", "two"}}}}
	r := mustAsk(t, s, job)
	if code, b := approve(t, s, k, r, "?hour=1"); code != 204 {
		t.Fatal(b)
	}
	if _, out := finish(t, s, r); out != "# echo one\none\n# echo two\ntwo\n" {
		t.Error(out)
	}
	if r := mustAsk(t, s, cmd("echo", "two")); state(s, r) == Waiting {
		t.Error("a step of the job asks again within the hour")
	}
	for _, a := range []Ask{cmd("echo", "two", "x"), cmd("echo", "three"), {Cwd: "/tmp", Steps: []Step{{Argv: []string{"echo", "two"}}}}, {Steps: []Step{{Argv: []string{"echo", "one"}}, {Argv: []string{"id"}}}}} {
		if r := mustAsk(t, s, a); state(s, r) != Waiting {
			t.Errorf("%v ran on another's approval", a)
		}
	}
	ck.at = ck.at.Add(grantTTL)
	if r := mustAsk(t, s, cmd("echo", "two")); state(s, r) != Waiting {
		t.Error("the hour never ends")
	}
}

func TestJobStopsAtFailure(t *testing.T) {
	s, _ := service(t)
	k := enrolled(t, s)
	r := mustAsk(t, s, Ask{Steps: []Step{{Script: "echo a; exit 3\n"}, {Argv: []string{"echo", "never"}}}})
	approve(t, s, k, r, "")
	if exit, out := finish(t, s, r); exit != 3 || strings.Contains(out, "never") {
		t.Error(exit, out)
	}
}

func rule(t *testing.T, s *Service, mode os.FileMode, rules ...Rule) {
	t.Helper()
	b, _ := json.Marshal(rules)
	if err := os.WriteFile(s.rulesPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(s.rulesPath(), mode)
}

func TestRules(t *testing.T) {
	s, _ := service(t)
	enrolled(t, s)
	rule(t, s, 0o644, Rule{Name: "echo", Argv: []string{"echo", "ok"}, Args: []string{"-n", "[a-z]+"}})
	for line, silent := range map[string]bool{"echo ok": true, "echo ok -n abc": true, "echo ok abc1": false, "echo ok -n\nx": false, "echo": false, "echo no": false, "echo ok abc\n": false} {
		r := mustAsk(t, s, cmd(strings.Split(line, " ")...))
		if (state(s, r) != Waiting) != silent {
			t.Errorf("%q: %s", line, state(s, r))
		}
	}
	if r := mustAsk(t, s, Ask{Steps: []Step{{Argv: []string{"echo", "ok"}}, {Argv: []string{"id"}}}}); state(s, r) != Waiting {
		t.Error("a rule for one step let the other through")
	}
	if r := mustAsk(t, s, Ask{Steps: []Step{{Script: "echo ok\n"}}}); state(s, r) != Waiting {
		t.Error("a rule for a command let a script through")
	}
	rule(t, s, 0o666, Rule{Name: "echo", Argv: []string{"echo", "ok"}})
	if r := mustAsk(t, s, cmd("echo", "ok")); state(s, r) != Waiting {
		t.Error("took rules from a file others can write")
	}
}

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{"a\u202eb": "a‹U+202E›b", "x\ry": "x‹U+000D›y", "\x1b[2K": "‹U+001B›[2K", "a\u200bb": "a‹U+200B›b", "ğüş İ\n\t": "ğüş İ\n\t", "a\u00a0b": "a‹U+00A0›b", "a\u3164b": "a‹U+3164›b"} {
		if got := Visible(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	s, _ := service(t)
	enrolled(t, s)
	r := mustAsk(t, s, Ask{Steps: []Step{{Script: "echo hi\n#\u202e\n"}}, Why: "<script>alert(1)</script>"})
	if len(r.Warnings) == 0 {
		t.Error("no warning")
	}
	if _, body := web(s, "GET", "/r/"+r.Code, nil); strings.Contains(body, "<script>alert") || !strings.Contains(html.UnescapeString(body), "‹U+202E›") {
		t.Error("the page lets the request write on it")
	}
}

func TestPageIsOnlyHere(t *testing.T) {
	s, _ := service(t)
	enrolled(t, s)
	r := mustAsk(t, s, cmd("true"))
	for _, x := range [][2]string{{"evil.example", ""}, {"box.example.ts.net:943", "https://evil.example"}} {
		q := httptest.NewRequest("POST", origin+"/r/"+r.Code+"/deny", nil)
		q.Host = x[0]
		if x[1] != "" {
			q.Header.Set("Origin", x[1])
		}
		w := httptest.NewRecorder()
		s.Web().ServeHTTP(w, q)
		if w.Code < 400 || state(s, r) != Waiting {
			t.Error(x, w.Code)
		}
	}
	if code, _ := web(s, "GET", "/r/"+r.ID, nil); code != 404 {
		t.Error("the id the asker polls with opens the page too")
	}
}

func asAsker(t *testing.T, sh string) string {
	t.Helper()
	c := exec.Command("/bin/sh", "-c", sh)
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: asker, Gid: asker}}
	b, _ := c.CombinedOutput()
	return string(b)
}

func askerDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/home", "asker")
	if err != nil {
		t.Fatal(err)
	}
	os.Chown(d, asker, asker)
	os.Chmod(d, 0o755)
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestSwapAfterAsking(t *testing.T) {
	asRoot(t)
	s, _ := service(t)
	k := enrolled(t, s)
	d := askerDir(t)
	asAsker(t, "printf 'echo good\n' > "+d+"/x.sh; chmod +x "+d+"/x.sh; ln -s /usr/bin/id "+d+"/id")
	b, _ := os.ReadFile(d + "/x.sh")
	r := mustAsk(t, s, Ask{Steps: []Step{{Script: string(b), Name: "x.sh"}}})
	asAsker(t, "printf 'echo evil\n' > "+d+"/x.sh")
	approve(t, s, k, r, "")
	if _, out := finish(t, s, r); out != "good\n" {
		t.Error("ran the changed file:", out)
	}
	for _, p := range []string{d + "/x.sh", d + "/id"} {
		if _, err := s.ask(cmd(p)); err == nil {
			t.Errorf("took a program its asker can change: %s", p)
		}
	}
	r = mustAsk(t, s, cmd("sh", d+"/x.sh"))
	if len(r.Warnings) == 0 {
		t.Error("no warning that the file can change")
	}
	if code, _ := approve(t, s, k, r, "?hour=1"); code == 204 {
		t.Error("gave an hour to a file agents can change")
	}
	if out := asAsker(t, "ls "+s.c.State+"/run "+s.c.State+"/out; cat "+s.passkeysPath()); !strings.Contains(out, "ermission denied") {
		t.Error("the asker reads the service's files:", out)
	}
	t.Setenv("PATH", d)
	r = mustAsk(t, s, cmd("id"))
	if r.ready[0].prog != "/usr/bin/id" {
		t.Error("found a program on the wrong PATH:", r.ready[0].prog)
	}
}

func TestStandingDevicesAreNotWarnedAbout(t *testing.T) {
	if p := scriptPaths("cat >/dev/null </dev/stdin 2>/dev/fd/3; cat /dev/sda /etc/x"); !slices.Equal(p, []string{"/dev/sda", "/etc/x"}) {
		t.Error(p)
	}
}

func TestPut(t *testing.T) {
	asRoot(t)
	s, _ := service(t)
	k := enrolled(t, s)
	d := "/etc/atc-root-test"
	os.MkdirAll(d, 0o755)
	defer os.RemoveAll(d)
	f := d + "/unit"
	os.WriteFile(f, []byte("a\nold\n"), 0o640)
	os.Chmod(f, 0o644)
	put := func(p, text string) Ask { return Ask{Steps: []Step{{Put: &Put{Path: p, Content: text}}}} }
	r := mustAsk(t, s, put(f, "a\nnew\n"))
	if v := r.Views[0]; v.Kind != "diff" || !strings.Contains(v.Text, "-old") || !strings.Contains(v.Text, "+new") {
		t.Errorf("%+v", v)
	}
	approve(t, s, k, r, "")
	finish(t, s, r)
	if b, _ := os.ReadFile(f); string(b) != "a\nnew\n" {
		t.Error(string(b))
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o644 {
		t.Error(st.Mode())
	}
	r = mustAsk(t, s, put(f, "third\n"))
	os.WriteFile(f, []byte("someone else\n"), 0o644)
	approve(t, s, k, r, "")
	if exit, _ := finish(t, s, r); exit == 0 {
		t.Error("overwrote what the user never saw")
	}
	asAsker(t, "echo linked > /tmp/asker-unit; chmod 666 /tmp/asker-unit")
	os.Symlink("/tmp/asker-unit", d+"/link")
	r = mustAsk(t, s, put(d+"/link", "linked\n"))
	if v := r.Views[0]; !strings.Contains(v.Title, "until now a link to /tmp/asker-unit") {
		t.Errorf("%+v", v)
	}
	approve(t, s, k, r, "")
	finish(t, s, r)
	if st, _ := os.Lstat(d + "/link"); !st.Mode().IsRegular() || st.Mode().Perm() != 0o644 || st.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Error("the file is still the asker's", st.Mode())
	}
	r = mustAsk(t, s, Ask{Steps: []Step{{Argv: []string{"install", "-d", "-m755", d + "/new"}}, {Put: &Put{Path: d + "/new/f", Content: "x", Mode: 0o755}}}})
	approve(t, s, k, r, "")
	if exit, out := finish(t, s, r); exit != 0 {
		t.Error(exit, out)
	}
	secret := d + "/secret"
	os.WriteFile(secret, []byte("hunter2\n"), 0o600)
	r = mustAsk(t, s, put(secret, "x\n"))
	if _, body := web(s, "GET", "/r/"+r.Code, nil); strings.Contains(body, "hunter2") {
		t.Error("the page shows the asker a root-only file")
	}
	h := askerDir(t)
	if _, err := s.ask(put(h+"/x", "y")); err == nil {
		t.Error("wrote into a folder its asker controls")
	}
	asAsker(t, "ln -s /etc "+h+"/link")
	if _, err := s.ask(put(h+"/link/passwd", "y")); err == nil {
		t.Error("followed the asker's link")
	}
}

func TestChanges(t *testing.T) {
	asRoot(t)
	w := whoIs(asker)
	d := askerDir(t)
	asAsker(t, "touch "+d+"/mine /tmp/asker-mine")
	os.WriteFile("/tmp/roots", nil, 0o644)
	os.WriteFile(d+"/roots", nil, 0o644)
	os.Symlink(d+"/mine", "/etc/to-mine")
	defer os.Remove("/etc/to-mine")
	for p, want := range map[string]bool{"/usr/bin/id": false, "/etc/passwd": false, d + "/mine": true, d + "/roots": true, "/etc/to-mine": true, "/tmp/asker-mine": true, "/tmp/roots": false, d + "/gone": true} {
		if got := w.changes(p); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}

func TestSocketKnowsWhoAsks(t *testing.T) {
	asRoot(t)
	s, _ := service(t)
	s.now = time.Now
	s.c.Socket = "/run/atc-root-test.sock"
	l, err := s.ListenLocal()
	if err != nil {
		t.Fatal(err)
	}
	go s.ServeLocal(l)
	defer l.Close()
	try := func(uid uint32, path string) int {
		// A child with that uid connects, and hands its connection's answer back.
		c := exec.Command(os.Args[0], "-test.run=TestHelperAsks")
		c.Env = append(os.Environ(), "ASK_SOCKET="+s.c.Socket, "ASK_PATH="+path)
		c.Dir = "/"
		c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		b, _ := c.CombinedOutput()
		for _, l := range strings.Split(string(b), "\n") {
			if n, ok := strings.CutPrefix(l, "STATUS "); ok {
				return map[string]int{"200": 200, "403": 403}[n]
			}
		}
		t.Fatalf("uid %d: %s", uid, b)
		return 0
	}
	if got := try(asker, "/enroll"); got != 403 {
		t.Error("the asker can add a passkey:", got)
	}
	if got := try(4242, "/ask"); got != 403 {
		t.Error("another user can ask:", got)
	}
	if got := try(0, "/enroll"); got != 200 {
		t.Error("root can't enroll:", got)
	}
}

func TestHelperAsks(t *testing.T) {
	sock := os.Getenv("ASK_SOCKET")
	if sock == "" {
		t.Skip()
	}
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := http.NewRequestWithContext(context.Background(), "POST", "http://x"+os.Getenv("ASK_PATH"), strings.NewReader("{}"))
	q.Write(c)
	res, err := http.ReadResponse(bufio.NewReader(c), q)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("STATUS " + strings.Fields(res.Status)[0] + "\n")
}

func TestUnitsOfTheAsker(t *testing.T) {
	asRoot(t)
	s, _ := service(t)
	enrolled(t, s)
	d := askerDir(t)
	asAsker(t, "echo true > "+d+"/job.sh")
	// A systemctl that answers as systemd does for three services.
	bin := t.TempDir()
	os.Chmod(filepath.Dir(bin), 0o755)
	os.Chmod(bin, 0o755)
	os.WriteFile(bin+"/systemctl", []byte(`#!/bin/sh
for n; do :; done
case "$1 $n" in
"show bad") echo "User="; echo "ExecStart={ path=`+d+`/job.sh ; argv[]=`+d+`/job.sh ; ignore_errors=no }";;
"show theirs") echo "User=someone"; echo "ExecStart={ path=`+d+`/job.sh ; argv[]=`+d+`/job.sh ; }";;
"show good") echo "User="; echo "ExecStart={ path=/bin/sh ; argv[]=/bin/sh -c /usr/bin/id 2>/dev/null || /usr/bin/id >/dev/null; ; }";;
esac
`), 0o755)
	s.c.Path = bin + ":/usr/bin:/bin"
	rule(t, s, 0o644, Rule{Name: "restart", Argv: []string{"systemctl", "restart"}, Args: []string{"good", "bad", "theirs"}})
	for unit, silent := range map[string]bool{"good": true, "theirs": true, "bad": false} {
		r := mustAsk(t, s, cmd("systemctl", "restart", unit))
		if (state(s, r) != Waiting) != silent {
			t.Errorf("%s: %s %v", unit, state(s, r), r.Warnings)
		}
	}
	if r := mustAsk(t, s, Ask{Steps: []Step{{Script: "systemctl start bad\n"}}}); len(r.Warnings) == 0 {
		t.Error("a script starting it says nothing")
	}
}
