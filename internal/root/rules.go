package root

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
)

// Rule lets a command run without asking. Argv must match word for word; every word after it must match one of Args
// as a whole. What isn't named is not allowed.
type Rule struct {
	Name string   `json:"name"`
	Argv []string `json:"argv"`
	Args []string `json:"args,omitempty"`
}

func (r Rule) allows(argv []string) bool {
	if len(r.Argv) == 0 || len(argv) < len(r.Argv) || !slices.Equal(argv[:len(r.Argv)], r.Argv) {
		return false
	}
	for _, a := range argv[len(r.Argv):] {
		if !slices.ContainsFunc(r.Args, func(p string) bool {
			re, err := regexp.Compile(`\A(?:` + p + `)\z`)
			return err == nil && re.MatchString(a)
		}) {
			return false
		}
	}
	return true
}

func readRules(path string) ([]Rule, error) {
	b, err := readOwn(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Rule
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, r := range out {
		if len(r.Argv) == 0 || r.Name == "" {
			return nil, fmt.Errorf("%s: a rule needs a name and argv", path)
		}
		for _, p := range r.Args {
			if _, err := regexp.Compile(p); err != nil {
				return nil, fmt.Errorf("%s: rule %q: %w", path, r.Name, err)
			}
		}
	}
	return out, nil
}

// readOwn reads a file only this service's user can change.
func readOwn(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o022 != 0 || !(who{uid: uint32(os.Geteuid())}).owns(st) {
		return nil, fmt.Errorf("%s can be changed by others: it must belong to root, mode 0644 or stricter", path)
	}
	b := make([]byte, st.Size())
	_, err = f.ReadAt(b, 0)
	if st.Size() == 0 {
		err = nil
	}
	return b, err
}
