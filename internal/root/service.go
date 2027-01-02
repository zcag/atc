// Package root runs commands as root for a user's agents: by a rule without asking, or after the user approved
// exactly these steps with a passkey. It is the whole of the atc-root service and trusts nothing that runs as the user.
package root

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/zcag/atc/internal/rootask"
)

type Config struct {
	// Name is the machine as the phone shows it.
	Name string `json:"name"`
	// UID is the one user who may ask.
	UID    uint32 `json:"uid"`
	Listen string `json:"listen"`
	// Origin is the address the browser opens, and the only one a signature is taken from.
	Origin string `json:"origin"`
	// RPID is the domain the passkey belongs to: the origin's host, or a domain above it that several machines share.
	RPID string `json:"rpid"`
	Cert string `json:"cert,omitempty"`
	Key  string `json:"key,omitempty"`
	// Tailscale keeps Cert and Key filled and renewed with `tailscale cert`.
	Tailscale bool   `json:"tailscale,omitempty"`
	Path      string `json:"path,omitempty"`
	Notify    Notify `json:"notify,omitzero"`

	Dir    string `json:"-"`
	State  string `json:"-"`
	Socket string `json:"-"`
}

type Notify struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

const (
	askTTL    = 10 * time.Minute
	grantTTL  = time.Hour
	coolTTL   = time.Hour
	stepLimit = 2 * time.Hour
	keepDone  = 6 * time.Hour
	// keepLate is how long a request nobody answered can still be approved from its page.
	keepLate  = 24 * time.Hour
	maxLate   = 30
	loudAsks  = 3
	maxOpen   = 20
	maxSteps  = 50
	maxBytes  = 1 << 20
	maxOutput = 8 << 20
)

const (
	Waiting = "waiting"
	Running = "running"
	Done    = "done"
	Denied  = "denied"
	Expired = "expired"
	Gone    = "gone"
)

// Ask is what a client sends.
type Ask struct {
	Steps   []Step `json:"steps"`
	Cwd     string `json:"cwd,omitempty"`
	Why     string `json:"why,omitempty"`
	Who     string `json:"who,omitempty"`
	Session string `json:"session,omitempty"`
}

type request struct {
	Ask
	ID     string
	Code   string
	At     time.Time
	State  string
	Via    string
	Exit   int
	Failed string
	settled

	late    bool
	asked   []time.Time
	out     []byte
	dropped bool
	ended   time.Time
	change  chan struct{}
}

// settled is what a request's steps come to when looked at now.
type settled struct {
	Views    []view
	Warnings []string
	hashes   []string
	ready    []ready
}

// view is a step as the approval page shows it.
type view struct {
	Title, Kind, Text string
}

// ready is a step settled when it was asked: the program found, the file it replaces remembered.
type ready struct {
	prog string
	old  string
}

type grant struct{ until time.Time }

type Service struct {
	c     Config
	wa    *webauthn.WebAuthn
	now   func() time.Time
	mu    sync.Mutex
	reqs  map[string]*request
	given map[string]grant
	cold  map[string]time.Time
	signs map[string]signing
	code  enrolling
	logMu sync.Mutex
	tell  sync.WaitGroup
}

func New(c Config) (*Service, error) {
	c.Path = cmp.Or(c.Path, "/usr/bin:/usr/sbin:/bin:/sbin")
	wa, err := newWebAuthn(c)
	if err != nil {
		return nil, err
	}
	for _, d := range []string{c.Dir, c.State} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{"out", "run"} {
		if err := os.MkdirAll(filepath.Join(c.State, d), 0o700); err != nil {
			return nil, err
		}
	}
	return &Service{c: c, wa: wa, now: time.Now, reqs: map[string]*request{}, given: map[string]grant{}, cold: map[string]time.Time{}, signs: map[string]signing{}}, nil
}

func random() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// refusal is an answer without asking anyone.
type refusal string

func (r refusal) Error() string { return string(r) }

// ask takes a request: it runs at once when rules or a live approval cover every step, and waits for the user otherwise.
func (s *Service) ask(a Ask) (*request, error) {
	if len(a.Steps) == 0 || len(a.Steps) > maxSteps {
		return nil, refusal(fmt.Sprintf("between 1 and %d steps", maxSteps))
	}
	a.Cwd = cmp.Or(a.Cwd, "/")
	if !filepath.IsAbs(a.Cwd) {
		return nil, refusal("cwd must be a full path")
	}
	r := &request{Ask: a, ID: random(), At: s.now(), change: make(chan struct{})}
	covered, err := r.settle(s)
	if err != nil {
		return nil, refusal(err.Error())
	}
	whole := r.whole()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	for i, h := range r.hashes {
		if covered[i] == "" && s.given[h].until.After(s.now()) {
			covered[i] = "approved earlier"
		}
	}
	late := s.expired(whole)
	if !slices.Contains(covered, "") {
		if late != nil {
			s.forget(late)
		}
		slices.Sort(covered)
		r.Via = strings.Join(slices.Compact(covered), ", ")
		s.reqs[r.ID] = r
		s.start(r)
		return r, nil
	}
	if s.cold[whole].After(s.now()) {
		return nil, refusal("they said no to this within the last hour. Don't ask again; carry on without it, or tell them in your conversation what you need and why")
	}
	if !s.enrolled() {
		return nil, refusal("no passkey is enrolled on this machine yet, so nobody can approve. They run: sudo atc-root enroll")
	}
	open := 0
	for _, x := range s.reqs {
		if x.State == Waiting {
			if x.whole() == whole {
				return x, nil
			}
			open++
		}
	}
	if open >= maxOpen {
		return nil, refusal("too many requests are waiting already")
	}
	if late != nil {
		late.Ask, late.At, late.settled, late.ended = r.Ask, r.At, r.settled, time.Time{}
		r = late
		s.changed(r)
	} else {
		r.Code = random()
		s.reqs[r.ID] = r
	}
	r.State = Waiting
	r.asked = append(slices.DeleteFunc(r.asked, func(t time.Time) bool { return s.now().Sub(t) >= time.Hour }), s.now())
	s.record(r, "asked")
	s.notify(r)
	return r, nil
}

func (r *request) whole() string { return sum([]byte(strings.Join(r.hashes, "\n"))) }

// quiet is an ask they left unanswered so often within the hour that it only shows, without a push.
func (r *request) quiet() bool { return len(r.asked) > loudAsks }

// seen names everything the page shows of a request, so that a signature counts only for what was on the screen.
func (r *request) seen() string {
	return sum(fmt.Appendf(nil, "%q", []any{r.Who, r.Why, r.Cwd, r.hashes, r.Views, r.Warnings, r.ready}))
}

// expired is the request for these same steps that nobody answered. The caller holds the lock.
func (s *Service) expired(whole string) *request {
	for _, x := range s.reqs {
		if x.State == Expired && x.whole() == whole {
			return x
		}
	}
	return nil
}

// forget drops a request nobody answered. The caller holds the lock.
func (s *Service) forget(r *request) {
	r.State = Gone
	s.changed(r)
	delete(s.reqs, r.ID)
	s.notify(r)
}

// settle looks at the request's steps as they stand now, and says by which rule each may run without asking.
func (r *request) settle(s *Service) (covered []string, err error) {
	w := whoIs(s.c.UID)
	rules, err := readRules(s.rulesPath())
	if err != nil {
		log.Printf("no rules apply: %v", err)
	}
	r.settled, covered = settled{}, make([]string, len(r.Steps))
	for i, st := range r.Steps {
		if err := st.check(); err != nil {
			return nil, err
		}
		rd, v, warn, unsafe, err := s.settle(w, st, r.Cwd)
		if err != nil {
			return nil, err
		}
		r.ready, r.Views, r.hashes = append(r.ready, rd), append(r.Views, v), append(r.hashes, st.hash(r.Cwd))
		for _, x := range warn {
			if !slices.Contains(r.Warnings, x) {
				r.Warnings = append(r.Warnings, x)
			}
		}
		if !unsafe && len(st.Argv) > 0 {
			for _, rule := range rules {
				if rule.allows(st.Argv) {
					covered[i] = "rule: " + rule.Name
					break
				}
			}
		}
	}
	return covered, nil
}

// refresh looks again at a request that ran out of time: what its steps would do may have changed since it was asked.
func (s *Service) refresh(r *request) error {
	s.mu.Lock()
	now := request{Ask: r.Ask}
	old, was := r.At, r.State
	s.mu.Unlock()
	if was != Expired {
		return nil
	}
	if _, err := now.settle(s); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.State == Expired && r.At.Equal(old) {
		r.settled = now.settled
	}
	return nil
}

// settle fixes everything about a step that could differ between the approval and the run, and says what can't be fixed.
// unsafe is a step that hands the user's own files root, which no rule may do silently.
func (s *Service) settle(w who, st Step, cwd string) (rd ready, v view, warn []string, unsafe bool, err error) {
	later := func(p string) {
		if _, err := os.Stat(p); err == nil && w.changes(p) {
			warn = append(warn, Visible(p)+" can be changed by any agent after you approve.")
		}
	}
	if line := st.Line(); strings.Contains(line, "‹U+") || strings.Contains(Visible(st.Script), "‹U+") || (st.Put != nil && isText([]byte(st.Put.Content)) && strings.Contains(Visible(st.Put.Content), "‹U+")) {
		warn = append(warn, "It holds hidden or unusual characters, shown as ‹U+…›.")
	}
	switch {
	case st.Put != nil:
		v, rd.old, err = s.settlePut(w, *st.Put)
		return rd, v, warn, false, err
	case st.Script != "":
		in := interpreter(st.Script)
		if rd.prog, err = s.c.lookup(in[0]); err != nil {
			return
		}
		if w.changes(rd.prog) {
			return rd, v, nil, false, fmt.Errorf("%s can be changed by the user asking, so it can't run as root", rd.prog)
		}
		for _, p := range scriptPaths(st.Script) {
			later(p)
		}
		for _, m := range unitLine.FindAllStringSubmatch(st.Script, -1) {
			warn = append(warn, s.units(w, strings.Fields(m[1]))...)
		}
		v = view{Title: cmp.Or(Visible(st.Name), "script"), Kind: "script", Text: Visible(st.Script)}
	default:
		if rd.prog, err = s.c.lookup(st.Argv[0]); err != nil {
			return
		}
		if w.changes(rd.prog) {
			return rd, v, nil, false, fmt.Errorf("%s can be changed by the user asking, so approving it would mean nothing. If it is a script, send its text: atc-root script FILE", rd.prog)
		}
		for _, a := range st.Argv[1:] {
			if _, val, ok := strings.Cut(a, "="); ok && strings.HasPrefix(a, "-") {
				a = val
			}
			if !filepath.IsAbs(a) {
				a = filepath.Join(cwd, a)
			}
			later(a)
		}
		if filepath.Base(rd.prog) == "systemctl" && len(st.Argv) > 1 {
			u := s.units(w, st.Argv[1:])
			warn, unsafe = append(warn, u...), len(u) > 0
		}
		v = view{Kind: "command", Text: st.Line()}
		if d := filepath.Dir(rd.prog); !filepath.IsAbs(st.Argv[0]) && d != "/usr/bin" && d != "/usr/sbin" && d != "/bin" && d != "/sbin" {
			v.Title = rd.prog
		}
	}
	return rd, v, warn, unsafe, nil
}

func (s *Service) settlePut(w who, p Put) (view, string, error) {
	if w.changes(filepath.Dir(p.Path)) {
		return view{}, "", fmt.Errorf("the user asking can write in %s without root", filepath.Dir(p.Path))
	}
	v := view{Title: Visible(p.Path), Kind: "file", Text: Visible(p.Content)}
	if !isText([]byte(p.Content)) {
		v.Text = fmt.Sprintf("binary, %d bytes, sha256 %s", len(p.Content), sum([]byte(p.Content)))
	}
	old, err := os.ReadFile(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		v.Title = "new file " + v.Title
		return v, "", nil
	}
	if err != nil {
		return view{}, "", err
	}
	if !w.reads(p.Path) {
		v.Title = "replaces " + v.Title + " (its present text is root's only, so not shown)"
		return v, sum(old), nil
	}
	if isText([]byte(p.Content)) && isText(old) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, "/usr/bin/diff", "-U2", "--label", "now", "--label", "after", p.Path, "-")
		c.Stdin = strings.NewReader(p.Content)
		b, err := c.Output()
		var ee *exec.ExitError
		if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
			return view{}, "", fmt.Errorf("diff: %w", err)
		}
		if p := strings.SplitN(string(b), "\n", 3); len(p) == 3 {
			b = []byte(p[2])
		}
		v.Title, v.Kind, v.Text = "change "+v.Title, "diff", Visible(string(b))
		if len(b) == 0 {
			v.Text = "no change"
		}
	}
	if to, err := os.Readlink(p.Path); err == nil {
		v.Title += ", until now a link to " + Visible(to) + ", from now root's own file"
	}
	return v, sum(old), nil
}

var (
	unitLine = regexp.MustCompile(`systemctl\s+([^\n;|&]+)`)
	execPath = regexp.MustCompile(`/[^\s;{}"']+`)
)

// units warns about a system service that runs, as root, something the user can change: starting it is then root in full.
func (s *Service) units(w who, args []string) (warn []string) {
	prog, err := s.c.lookup("systemctl")
	if err != nil {
		return nil
	}
	read := []string{"status", "show", "cat", "is-active", "is-enabled", "is-failed", "list-units", "list-timers", "daemon-reload", "reset-failed"}
	var names []string
	verb := ""
	for _, a := range args {
		a = strings.Trim(a, `"'`)
		switch {
		case strings.HasPrefix(a, "-"):
		case verb == "":
			verb = a
		default:
			names = append(names, a)
		}
	}
	if slices.Contains(read, verb) {
		return nil
	}
	for _, n := range names {
		if strings.ContainsAny(n, "$*?[`") {
			warn = append(warn, "Which service "+Visible(n)+" is can't be told beforehand.")
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		b, err := exec.CommandContext(ctx, prog, "show", "-p", "User,FragmentPath,DropInPaths,EnvironmentFiles,ExecStartPre,ExecStart,ExecStartPost,ExecReload,ExecStop,ExecStopPost", "--", n).Output()
		cancel()
		if err != nil {
			warn = append(warn, "What "+Visible(n)+" runs could not be read.")
			continue
		}
		asRoot := true
		for _, l := range strings.Split(string(b), "\n") {
			if u, ok := strings.CutPrefix(l, "User="); ok && u != "" && u != "root" && u != "0" {
				asRoot = false
			}
		}
		for _, l := range strings.Split(string(b), "\n") {
			key, val, _ := strings.Cut(l, "=")
			if key == "User" || (!asRoot && strings.HasPrefix(key, "Exec")) {
				continue
			}
			for _, p := range execPath.FindAllString(val, -1) {
				if _, err := os.Stat(p); err == nil && !stands(p) && w.changes(p) {
					x := Visible(n) + " runs " + Visible(p) + " as root, and any agent can change that file."
					if !slices.Contains(warn, x) {
						warn = append(warn, x)
					}
				}
			}
		}
	}
	return warn
}

var (
	errNotWaiting = errors.New("this request is no longer waiting")
	errChanged    = errors.New("what this would do has changed since you opened the page. Reload it and look again")
)

// open is a request that can still be answered: one that waits, or one nobody answered in time.
func (r *request) open() bool { return r.State == Waiting || r.State == Expired }

// decide is called only once a passkey has signed for this request, or for a no.
func (s *Service) decide(id string, seen string, yes, hour bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	r := s.reqs[id]
	if r == nil || !r.open() {
		return errNotWaiting
	}
	if !yes {
		s.end(r, Denied)
		return nil
	}
	if r.seen() != seen {
		return errChanged
	}
	if hour && len(r.Warnings) > 0 {
		return errors.New("this one can't be approved for an hour")
	}
	r.Via = "approved"
	if hour {
		r.Via = "approved for an hour"
		for _, h := range r.hashes {
			s.given[h] = grant{s.now().Add(grantTTL)}
		}
	}
	if r.late = r.State == Expired; r.late {
		r.Via += ", late"
	}
	s.start(r)
	return nil
}

func (s *Service) end(r *request, state string) {
	r.State, r.ended = state, s.now()
	if state == Denied {
		s.cold[r.whole()] = s.now().Add(coolTTL)
	}
	s.changed(r)
	s.record(r, state)
	if r.Code != "" {
		s.notify(r)
	}
}

func (s *Service) changed(r *request) {
	close(r.change)
	r.change = make(chan struct{})
}

// sweep ends what nobody answered and forgets what is long over. The caller holds the lock.
func (s *Service) sweep() {
	now := s.now()
	var late []*request
	for id, r := range s.reqs {
		switch {
		case r.State == Expired:
			late = append(late, r)
		case r.State == Waiting && now.Sub(r.At) >= askTTL:
			s.end(r, Expired)
		case !r.ended.IsZero() && now.Sub(r.ended) > keepDone:
			delete(s.reqs, id)
		}
	}
	slices.SortFunc(late, func(a, b *request) int { return b.ended.Compare(a.ended) })
	for i, r := range late {
		if i >= maxLate || now.Sub(r.ended) >= keepLate {
			s.forget(r)
		}
	}
	for h, g := range s.given {
		if !g.until.After(now) {
			delete(s.given, h)
		}
	}
	for h, t := range s.cold {
		if !t.After(now) {
			delete(s.cold, h)
		}
	}
	for c, x := range s.signs {
		if !x.until.After(now) {
			delete(s.signs, c)
		}
	}
}

// start runs the steps in order and stops at the first that fails. The caller holds the lock.
func (s *Service) start(r *request) {
	r.State = Running
	s.changed(r)
	s.record(r, Running)
	if r.Code != "" {
		s.notify(r)
	}
	go func() {
		exit, why := 0, ""
		for i, st := range r.Steps {
			if len(r.Steps) > 1 {
				s.write(r, []byte("# "+st.Line()+"\n"))
			}
			if exit, why = s.step(r, st, r.ready[i]); exit != 0 || why != "" {
				exit = cmp.Or(exit, 1)
				break
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		r.Exit, r.Failed = exit, why
		if err := os.WriteFile(filepath.Join(s.c.State, "out", r.ID), r.out, 0o600); err != nil {
			log.Print(err)
		}
		s.end(r, Done)
	}()
}

func (s *Service) write(r *request, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(r.out)+len(b) > maxOutput {
		if !r.dropped {
			r.dropped = true
			r.out = append(r.out, "\n[output cut here]\n"...)
			s.changed(r)
		}
		return
	}
	r.out = append(r.out, b...)
	s.changed(r)
}

type tee struct {
	s *Service
	r *request
}

func (t tee) Write(b []byte) (int, error) { t.s.write(t.r, b); return len(b), nil }

func (s *Service) step(r *request, st Step, rd ready) (int, string) {
	if st.Put != nil {
		if err := writeFile(*st.Put, rd.old); err != nil {
			return 1, err.Error()
		}
		return 0, ""
	}
	argv := st.Argv
	if st.Script != "" {
		f := filepath.Join(s.c.State, "run", random())
		if err := os.WriteFile(f, []byte(st.Script), 0o600); err != nil {
			return 1, err.Error()
		}
		defer os.Remove(f)
		argv = append(interpreter(st.Script), f)
	}
	ctx, cancel := context.WithTimeout(context.Background(), stepLimit)
	defer cancel()
	c := exec.CommandContext(ctx, rd.prog, argv[1:]...)
	c.Args[0] = argv[0]
	c.Dir = r.Cwd
	c.Env = []string{"PATH=" + s.c.Path, "HOME=" + rootHome, "USER=root", "LOGNAME=root", "SHELL=/bin/sh", "LANG=C.UTF-8", "PAGER=cat", "SYSTEMD_PAGER=cat", "ATC_ROOT=" + r.ID}
	c.Stdout, c.Stderr = tee{s, r}, tee{s, r}
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 5 * time.Second
	err := c.Run()
	var ee *exec.ExitError
	switch {
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		return 0, ""
	case ctx.Err() != nil:
		return 124, "stopped after " + stepLimit.String()
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), "ended by " + ws.Signal().String()
		}
		return ee.ExitCode(), ""
	}
	return 127, err.Error()
}

// writeFile replaces a file in one move, if it still is what the user saw.
func writeFile(p Put, old string) error {
	mode, uid, gid := os.FileMode(0o644), 0, 0
	now, err := os.ReadFile(p.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if old != "" {
			return fmt.Errorf("%s is gone since they approved; nothing written", p.Path)
		}
		uid, gid = os.Geteuid(), os.Getegid()
	case err != nil:
		return err
	default:
		if sum(now) != old && !bytes.Equal(now, []byte(p.Content)) {
			return fmt.Errorf("%s changed since they approved; nothing written", p.Path)
		}
		st, err := os.Stat(p.Path)
		if err != nil {
			return err
		}
		if to, err := os.Readlink(p.Path); err == nil && to != "" {
			uid, gid = os.Geteuid(), os.Getegid()
			break
		}
		mode = st.Mode().Perm()
		sys := st.Sys().(*syscall.Stat_t)
		uid, gid = int(sys.Uid), int(sys.Gid)
	}
	if p.Mode != 0 {
		mode = os.FileMode(p.Mode)
	}
	f, err := os.CreateTemp(filepath.Dir(p.Path), ".atc-root-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(p.Content)
	err = errors.Join(err, f.Chown(uid, gid), f.Chmod(mode), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p.Path)
}

func (s *Service) rulesPath() string { return filepath.Join(s.c.Dir, "rules.json") }

// Entry is one line of the log. Files are named by what was written to them; commands and scripts are kept whole.
type Entry struct {
	At       time.Time `json:"at"`
	What     string    `json:"what"`
	ID       string    `json:"id"`
	Who      string    `json:"who,omitempty"`
	Session  string    `json:"session,omitempty"`
	Why      string    `json:"why,omitempty"`
	Via      string    `json:"via,omitempty"`
	Cwd      string    `json:"cwd,omitempty"`
	Steps    []string  `json:"steps"`
	Warnings []string  `json:"warnings,omitempty"`
	Exit     *int      `json:"exit,omitempty"`
	Failed   string    `json:"failed,omitempty"`
}

func (s *Service) record(r *request, what string) {
	e := Entry{At: s.now(), What: what, ID: r.ID, Who: r.Who, Session: r.Session, Why: r.Why, Via: r.Via, Cwd: r.Cwd, Warnings: r.Warnings, Failed: r.Failed}
	for _, st := range r.Steps {
		switch {
		case st.Put != nil:
			e.Steps = append(e.Steps, fmt.Sprintf("write %s (%d bytes, sha256 %s)", st.Put.Path, len(st.Put.Content), sum([]byte(st.Put.Content))))
		case st.Script != "":
			e.Steps = append(e.Steps, st.Script)
		default:
			e.Steps = append(e.Steps, st.Line())
		}
	}
	if what == Done {
		e.Exit = &r.Exit
	}
	b, _ := json.Marshal(e)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	f, err := os.OpenFile(filepath.Join(s.c.State, "log.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, err = f.Write(append(b, '\n'))
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		log.Printf("log: %v", err)
	}
}

func (s *Service) notify(r *request) {
	if s.c.Notify.URL == "" {
		return
	}
	t := rootask.Told{ID: r.ID, Machine: s.c.Name, State: r.State, URL: s.link(r), Who: r.Who, Session: r.Session, Why: r.Why, Warnings: r.Warnings, Expires: r.At.Add(askTTL),
		Quiet: r.quiet(), Late: r.late, Exit: r.Exit}
	if r.State == Expired {
		t.Until = r.ended.Add(keepLate)
	}
	for _, st := range r.Steps {
		t.Steps = append(t.Steps, st.Line())
	}
	b, _ := json.Marshal(t)
	s.tell.Add(1)
	go func() {
		defer s.tell.Done()
		for i := range 4 {
			if i > 0 {
				time.Sleep(time.Duration(i*i) * time.Second)
			}
			q, err := http.NewRequest("POST", s.c.Notify.URL, bytes.NewReader(b))
			if err != nil {
				log.Print(err)
				return
			}
			q.Header.Set("Authorization", "Bearer "+s.c.Notify.Token)
			q.Header.Set("Content-Type", "application/json")
			res, err := (&http.Client{Timeout: 10 * time.Second}).Do(q)
			if err == nil {
				res.Body.Close()
				if res.StatusCode < 300 {
					return
				}
				err = errors.New(res.Status)
			}
			log.Printf("telling %s: %v", s.c.Notify.URL, err)
		}
	}()
}

func (s *Service) link(r *request) string { return s.c.Origin + "/r/" + r.Code }
