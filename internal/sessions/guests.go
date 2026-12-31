package sessions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Guests is the guests' conversation's name as an agent, and its folder's under home.
const Guests = "guests"

// GuestsDir is where every session working for guests runs.
func GuestsDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, Guests)
}

// ForGuests is whether this is the guests' conversation or a session it started in ~/guests: it speaks for the
// user's guests and never for the user.
func (x Session) ForGuests() bool {
	dir := GuestsDir()
	return x.Agent == Guests || slices.ContainsFunc([]string{x.Cwd, x.StartCwd}, func(d string) bool {
		return d == dir || strings.HasPrefix(d, dir+"/")
	})
}
