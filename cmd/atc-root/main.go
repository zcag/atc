// atc-root runs things as root for agents: by a rule the user wrote, or once they approve it on their phone.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"rsc.io/qr"

	"github.com/zcag/atc/internal/root"
	"github.com/zcag/atc/internal/shellwords"
)

const usage = `atc-root: run something as root without a password. What a rule covers runs at once; the rest waits
until the user approves exactly that on their phone, for 10 minutes at most.

Usage
  atc-root run    [flags] -- COMMAND [ARG...]
  atc-root script [flags] FILE            a whole script; its text is fixed when you ask (- for stdin)
  atc-root job    [flags] FILE            one command per line, one approval, stops at the first that fails
  atc-root put    [flags] FILE DEST       write FILE's text to DEST, shown to them as a diff
  atc-root rules                          what runs without asking
  atc-root log    [N]                     the last N requests (20)
  atc-root wait   ID                      go on following a request, after your shell gave up on it

Flags
  --why TEXT    what it is for, in one plain sentence; they read it first. Always give it
  --on HOST     do it on another machine, over ssh
  --mode MODE   put: the file's permissions, like 0644 (default: as it was, or 0644)

Group what one piece of work needs into one script or job, so they are asked once. Look things up and check the
result without root where you can. In a job file a line may also be: put FILE DEST [MODE].
It prints the command's output and exits with its code; 125 means it did not run, and why is on stderr.
Denied means no: the same thing can't be asked again for an hour. Unanswered is not a no, they may be busy: ask again
when they tell you to or are back, not over and over. For a day they can also still approve it from their phone; it then
runs, and your session is told.

The user, in a terminal
  sudo atc-root install    set it up as a service (Linux); again to update it. Flags: --user NAME (who may ask),
                           --rules FILE, --atc URL (the atc that shows requests), --passkeys FILE (another
                           machine's /etc/atc-root/passkeys.json, instead of enrolling again), and for a page
                           not on Tailscale --origin URL --rpid DOMAIN --listen ADDR
  sudo atc-root enroll     add a phone or computer that can approve
  sudo atc-root uninstall  take it away; --purge also its rules, passkeys and log
`

var (
	dir    = env("ATC_ROOT_DIR", "/etc/atc-root")
	state  = env("ATC_ROOT_STATE", "/var/lib/atc-root")
	socket = env("ATC_ROOT_SOCKET", "/run/atc-root.sock")
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type quit struct {
	code int
	text string
}

func (q quit) Error() string { return q.text }

func main() {
	err := do(os.Args[1:])
	var q quit
	switch {
	case errors.As(err, &q):
		if q.text != "" {
			fmt.Fprintln(os.Stderr, "atc-root: "+q.text)
		}
		os.Exit(q.code)
	case err != nil:
		fmt.Fprintln(os.Stderr, "atc-root:", err)
		os.Exit(125)
	}
}

type flags struct {
	why, on string
	mode    uint32
}

func do(args []string) error {
	if len(args) == 0 || slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		fmt.Print(usage)
		return nil
	}
	verb := args[0]
	switch verb {
	case "serve":
		c, err := root.Load(dir, state, socket)
		if err != nil {
			return err
		}
		return root.Serve(c)
	case "enroll":
		return enroll()
	case "install":
		return install(args[1:])
	case "uninstall":
		purge := slices.Equal(args[1:], []string{"--purge"})
		if len(args) > 1 && !purge {
			return errors.New("uninstall takes only --purge")
		}
		return root.Uninstall(purge, dir, state, socket)
	case "rules":
		return rules()
	case "log":
		return logs(args[1:])
	case "raw":
		var a root.Ask
		if err := json.NewDecoder(os.Stdin).Decode(&a); err != nil {
			return err
		}
		return ask(a)
	case "wait":
		if len(args) != 2 {
			return errors.New("wait needs the request's id")
		}
		return follow(root.Progress{ID: args[1]})
	}
	f, rest, err := parse(args[1:])
	if err != nil {
		return err
	}
	a := root.Ask{Why: f.why, Session: os.Getenv("CLAUDE_CODE_SESSION_ID"), Cwd: "/"}
	switch verb {
	case "run":
		if len(rest) == 0 {
			return errors.New("run needs a command, after --")
		}
		a.Steps = []root.Step{{Argv: rest}}
		if f.on == "" {
			if a.Cwd, err = os.Getwd(); err != nil {
				return err
			}
		}
	case "script":
		if len(rest) != 1 {
			return errors.New("script takes one file; put its arguments in the script")
		}
		b, err := read(rest[0])
		if err != nil {
			return err
		}
		a.Steps = []root.Step{{Script: string(b), Name: filepath.Base(rest[0])}}
	case "job":
		if len(rest) != 1 {
			return errors.New("job takes one file")
		}
		b, err := read(rest[0])
		if err != nil {
			return err
		}
		if a.Steps, err = job(string(b)); err != nil {
			return err
		}
	case "put":
		if len(rest) != 2 {
			return errors.New("put takes the new text's file and where it goes")
		}
		st, err := put(rest[0], rest[1], f.mode)
		if err != nil {
			return err
		}
		a.Steps = []root.Step{st}
	default:
		return fmt.Errorf("unknown command %q (atc-root -h)", verb)
	}
	if f.why == "" {
		fmt.Fprintln(os.Stderr, "atc-root: no --why: the user sees no reason")
	}
	if f.on != "" {
		return remote(f.on, a)
	}
	return ask(a)
}

func parse(args []string) (f flags, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return f, append(rest, args[i+1:]...), nil
		}
		if !strings.HasPrefix(a, "--") {
			rest = append(rest, a)
			continue
		}
		name, v, ok := strings.Cut(a, "=")
		if !ok {
			if i++; i >= len(args) {
				return f, nil, fmt.Errorf("%s needs a value", name)
			}
			v = args[i]
		}
		switch name {
		case "--why":
			f.why = v
		case "--on":
			if strings.HasPrefix(v, "-") {
				return f, nil, fmt.Errorf("%s is not a host", v)
			}
			f.on = v
		case "--mode":
			n, err := strconv.ParseUint(v, 8, 32)
			if err != nil {
				return f, nil, fmt.Errorf("--mode %s: %w", v, err)
			}
			f.mode = uint32(n)
		default:
			return f, nil, fmt.Errorf("unknown flag %s (put the command after --)", name)
		}
	}
	return f, rest, nil
}

func read(name string) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(name)
}

func put(src, dest string, mode uint32) (root.Step, error) {
	b, err := read(src)
	if err != nil {
		return root.Step{}, err
	}
	return root.Step{Put: &root.Put{Path: dest, Content: string(b), Mode: mode}}, nil
}

func job(text string) (steps []root.Step, err error) {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		argv, simple := shellwords.Simple(l)
		switch {
		case simple && argv[0] == "put" && (len(argv) == 3 || len(argv) == 4):
			var mode uint64
			if len(argv) == 4 {
				if mode, err = strconv.ParseUint(argv[3], 8, 32); err != nil {
					return nil, err
				}
			}
			st, err := put(argv[1], argv[2], uint32(mode))
			if err != nil {
				return nil, err
			}
			steps = append(steps, st)
		case simple:
			steps = append(steps, root.Step{Argv: argv})
		default:
			steps = append(steps, root.Step{Script: l + "\n"})
		}
	}
	return steps, nil
}

func remote(host string, a root.Ask) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	c := exec.Command("ssh", host, "atc-root", "raw")
	c.Stdin, c.Stdout, c.Stderr = bytes.NewReader(b), os.Stdout, os.Stderr
	err = c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return quit{code: ee.ExitCode()}
	}
	return err
}

var local = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", socket)
}}}

func call(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, "http://atc-root"+path, body)
	if err != nil {
		return err
	}
	res, err := local.Do(q)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return errors.New("the service isn't running on this machine")
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return quit{125, strings.TrimSpace(string(b))}
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func ask(a root.Ask) error {
	var p root.Progress
	if err := call("POST", "/ask", a, &p); err != nil {
		return err
	}
	if p.State == root.Waiting {
		fmt.Fprintf(os.Stderr, "atc-root: waiting for their approval, up to 10 minutes: %s\n", p.URL)
		if p.Quiet {
			fmt.Fprintln(os.Stderr, "atc-root: they left this unanswered several times within the hour, so it shows in atc but does not buzz")
		}
		for _, w := range p.Warnings {
			fmt.Fprintln(os.Stderr, "atc-root: they are warned:", w)
		}
		fmt.Fprintf(os.Stderr, "atc-root: if this shell stops first, go on with: atc-root wait %s\n", p.ID)
	}
	return follow(p)
}

func follow(p root.Progress) error {
	for {
		id, seen := p.ID, p.State
		next := p.Next
		p = root.Progress{}
		if err := call("GET", fmt.Sprintf("/requests/%s?after=%d&state=%s", id, next, seen), nil, &p); err != nil {
			return quit{125, fmt.Sprintf("lost track of it (%v). If it was still waiting, nothing ran and you can ask again; if it was running, atc-root log and a look at the result tell", err)}
		}
		os.Stdout.Write(p.Out)
		if len(p.Out) > 0 {
			continue
		}
		switch p.State {
		case root.Denied:
			return quit{125, "they denied it. Nothing ran"}
		case root.Expired:
			return quit{125, "nobody answered in 10 minutes. Nothing ran. That is not a no: ask again when they tell you to or are back. They can also still approve it from their phone for a day; if they do, it runs and your session is told"}
		case root.Done:
			return quit{p.Exit, p.Failed}
		}
	}
}

func install(args []string) error {
	var s root.Setup
	f := flag.NewFlagSet("install", flag.ContinueOnError)
	f.StringVar(&s.User, "user", "", "who may ask")
	f.StringVar(&s.Rules, "rules", "", "rules file")
	f.StringVar(&s.Passkeys, "passkeys", "", "another machine's passkeys.json")
	f.StringVar(&s.ATC, "atc", "http://127.0.0.1:7272", "the atc that shows requests")
	f.StringVar(&s.Origin, "origin", "", "the page's address")
	f.StringVar(&s.RPID, "rpid", "", "the passkey's domain")
	f.StringVar(&s.Listen, "listen", "", "address the page listens on")
	if err := f.Parse(args); err != nil {
		return quit{code: 2}
	}
	if f.NArg() > 0 {
		return fmt.Errorf("install takes no %q", f.Arg(0))
	}
	if err := root.Install(s, dir, state, socket); err != nil {
		return err
	}
	fmt.Println("atc-root runs. sudo is untouched.")
	if s.Passkeys == "" {
		fmt.Println("To add a phone that approves: sudo atc-root enroll")
	}
	return nil
}

func enroll() error {
	var out struct{ URL string }
	if err := call("POST", "/enroll", nil, &out); err != nil {
		return err
	}
	fmt.Printf("Open this on the device that should approve, within 10 minutes:\n\n  %s\n\n", out.URL)
	c, err := qr.Encode(out.URL, qr.L)
	if err != nil {
		return err
	}
	for y := -1; y <= c.Size; y += 2 {
		for x := -1; x <= c.Size; x++ {
			fmt.Print([]string{"█", "▀", "▄", " "}[b2i(c.Black(x, y+1))+2*b2i(c.Black(x, y))])
		}
		fmt.Println()
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func rules() error {
	var out []root.Rule
	if err := call("GET", "/rules", nil, &out); err != nil {
		return err
	}
	if len(out) == 0 {
		fmt.Println("No rules: everything asks.")
	}
	for _, r := range out {
		fmt.Printf("%s\n  %s", r.Name, shellwords.Join(r.Argv))
		if len(r.Args) > 0 {
			fmt.Printf("  then any of: %s", strings.Join(r.Args, "  "))
		}
		fmt.Println()
	}
	return nil
}

func logs(args []string) error {
	n := 20
	if len(args) > 0 {
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(filepath.Join(state, "log.jsonl"))
	if err != nil {
		return err
	}
	var last []root.Entry
	at := map[string]int{}
	for _, l := range bytes.Split(b, []byte("\n")) {
		var e root.Entry
		if json.Unmarshal(l, &e) != nil {
			continue
		}
		if i, ok := at[e.ID]; ok && e.ID != "-" {
			last[i] = e
			continue
		}
		at[e.ID] = len(last)
		last = append(last, e)
	}
	for _, e := range last[max(0, len(last)-n):] {
		res := e.What
		if e.Exit != nil {
			res = fmt.Sprintf("exit %d", *e.Exit)
		}
		fmt.Printf("%s  %-8s %-20s %s\n", e.At.Local().Format("2 Jan 15:04"), res, e.Via, e.Why)
		for _, s := range e.Steps {
			fmt.Println("    " + strings.ReplaceAll(strings.TrimSpace(root.Visible(s)), "\n", "\n    "))
		}
	}
	return nil
}
