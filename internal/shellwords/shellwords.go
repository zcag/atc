// Package shellwords writes a command the way a shell would read it back.
package shellwords

import (
	"regexp"
	"strings"
)

var plain = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./~^-]+$`)

func Join(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if plain.MatchString(a) && !strings.HasPrefix(a, "~") && !(i == 0 && strings.Contains(a, "=")) {
			out[i] = a
		} else {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// Simple splits a line that holds nothing a shell would act on.
func Simple(line string) ([]string, bool) {
	f := strings.Fields(line)
	for i, w := range f {
		if !plain.MatchString(w) || strings.HasPrefix(w, "~") || (i == 0 && strings.Contains(w, "=")) {
			return nil, false
		}
	}
	return f, len(f) > 0
}
