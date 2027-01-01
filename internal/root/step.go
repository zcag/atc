package root

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/zcag/atc/internal/shellwords"
)

// Step is one thing to do as root: a command, a script whose text travels with the request, or a file to write.
type Step struct {
	Argv   []string `json:"argv,omitempty"`
	Script string   `json:"script,omitempty"`
	Name   string   `json:"name,omitempty"`
	Put    *Put     `json:"put,omitempty"`
}

type Put struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    uint32 `json:"mode,omitempty"`
}

func (s Step) check() error {
	kinds := 0
	if len(s.Argv) > 0 {
		kinds++
	}
	if s.Script != "" {
		kinds++
	}
	if s.Put != nil {
		kinds++
		if !filepath.IsAbs(s.Put.Path) || filepath.Clean(s.Put.Path) != s.Put.Path {
			return fmt.Errorf("%q is not a clean absolute path", s.Put.Path)
		}
		if s.Put.Mode&^0o777 != 0 {
			return fmt.Errorf("mode %o: only permission bits", s.Put.Mode)
		}
	}
	if kinds != 1 {
		return errors.New("a step is one command, one script or one file")
	}
	for _, a := range s.Argv {
		if strings.ContainsRune(a, 0) {
			return errors.New("a command can't hold a NUL")
		}
	}
	return nil
}

func (s Step) hash(cwd string) string {
	b, _ := json.Marshal([]any{cwd, s})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Line is the step in one line, for a push, a list and the log.
func (s Step) Line() string {
	switch {
	case s.Put != nil:
		return "write " + Visible(s.Put.Path)
	case s.Script != "":
		n := strings.Count(strings.TrimRight(s.Script, "\n"), "\n") + 1
		if s.Name != "" {
			return fmt.Sprintf("script %s, %d lines", Visible(s.Name), n)
		}
		return fmt.Sprintf("a script of %d lines", n)
	}
	return Visible(shellwords.Join(s.Argv))
}

// Visible spells out characters that would hide or reorder what the reader sees.
func Visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == unicode.ReplacementChar || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp) || (unicode.Is(unicode.Zs, r) && r != ' ') || invisible[r]:
			fmt.Fprintf(&b, "‹U+%04X›", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var invisible = map[rune]bool{0x115F: true, 0x1160: true, 0x3164: true, 0xFFA0: true, 0x2800: true, 0x034F: true}

// interpreter is the command a script's first line names, or bash.
func interpreter(script string) []string {
	first, _, _ := strings.Cut(script, "\n")
	if rest, ok := strings.CutPrefix(first, "#!"); ok {
		if f := strings.Fields(rest); len(f) > 0 {
			if filepath.Base(f[0]) == "env" {
				f = f[1:]
				if len(f) > 0 && f[0] == "-S" {
					f = f[1:]
				}
			}
			if len(f) > 0 {
				return f
			}
		}
	}
	return []string{"bash"}
}

// lookup finds a program on root's own PATH, never the asker's.
func (c Config) lookup(name string) (string, error) {
	if strings.Contains(name, "/") {
		if !filepath.IsAbs(name) {
			return "", fmt.Errorf("%s: give the program's full path", name)
		}
		return name, nil
	}
	for _, d := range filepath.SplitList(c.Path) {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s is not on root's PATH (%s): %w", name, c.Path, exec.ErrNotFound)
}

// standing are devices a command reads or writes itself, not files that someone could change for it.
var standing = map[string]bool{"/dev/null": true, "/dev/zero": true, "/dev/full": true, "/dev/random": true, "/dev/urandom": true,
	"/dev/tty": true, "/dev/stdin": true, "/dev/stdout": true, "/dev/stderr": true}

func stands(p string) bool { return standing[p] || strings.HasPrefix(p, "/dev/fd/") }

func scriptPaths(script string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(script, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`;|&<>()=,", r) }) {
		if strings.HasPrefix(w, "/") && !stands(w) {
			out = append(out, filepath.Clean(w))
		}
	}
	return out
}

func isText(b []byte) bool { return !bytes.ContainsRune(b, 0) }
