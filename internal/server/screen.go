package server

import (
	"slices"
	"strings"

	"github.com/zcag/atc/modes"
)

const screenText = 12000

// sharedScreen is what was on the user's phone when they held the side key, sent along with their words. Shot is the
// uploaded screenshot's path. Text is what the app told Android, scrolled-off content included, so it only stands in for a
// missing screenshot.
type sharedScreen struct{ App, URL, Shot, Text string }

// prompt puts the user's words first, so the session is titled and read by them, then says what the rest is. answer
// tells the session where they want to hear back, "" for nowhere special.
func (x sharedScreen) prompt(words, answer string) string {
	var b strings.Builder
	words = strings.TrimSpace(words)
	if words != "" {
		b.WriteString(words + "\n\n")
	}
	from := slices.DeleteFunc([]string{"shared from the phone's screen", oneLine(x.App), oneLine(x.URL)}, func(v string) bool { return v == "" })
	b.WriteString("[" + strings.Join(from, " · ") + "]\n")
	b.WriteString(modes.Text("screen") + "\n")
	if words == "" {
		b.WriteString("- " + modes.Line("screen.no_words") + "\n")
	}
	if answer != "" {
		b.WriteString("- " + answer + "\n")
	}
	if x.Shot != "" {
		b.WriteString("\n[screenshot: " + x.Shot + "]\n")
	} else if t := strings.TrimSpace(x.Text); t != "" {
		b.WriteString("\n[no screenshot: the app blocks them. The text it gave Android, which may include what was scrolled off]\n" + fenced(clipRunes(t, screenText)) + "\n[end of the screen's text]\n")
	}
	return strings.TrimSpace(b.String())
}

func (s *Server) screenAnswer() string {
	if s.WhatsApp == nil {
		return ""
	}
	return modes.Line("screen.wa")
}
