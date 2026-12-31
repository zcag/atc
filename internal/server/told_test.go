package server

import (
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/sessions"
)

func TestOnlyTheFirstAnswerPushes(t *testing.T) {
	at := time.Now()
	never := func(sessions.Session) bool { return false }
	var d told
	d.start(nil, at)
	ended := func(asked time.Time) int {
		out, _ := alerts(map[string]string{"s": sessions.Working}, []sessions.Session{{SessionID: "s", State: sessions.YourTurn, AskedAt: asked}}, never, d.first)
		return len(out)
	}
	if ended(time.Time{}) != 0 {
		t.Error("a turn nobody but another session asked for pushed")
	}
	if ended(at) != 1 || ended(at) != 0 {
		t.Error("an answer pushes once, however many turns follow it")
	}
	if ended(at.Add(time.Minute)) != 1 {
		t.Error("the next question's answer did not push")
	}
	d.start([]sessions.Session{{SessionID: "s", State: sessions.YourTurn, AskedAt: at}}, at)
	if ended(at) != 0 {
		t.Error("an answer from before atc started pushed again")
	}
}

func TestPushesGoOnceDealtWith(t *testing.T) {
	at := time.Now()
	closed := func(sessions.Session) bool { return false }
	opened := func(sessions.Session) bool { return true }
	for _, c := range []struct {
		name, tag string
		was, now  sessions.Session
		open      func(sessions.Session) bool
		gone      bool
	}{
		{"still asking", "s", sessions.Session{State: sessions.NeedsYou}, sessions.Session{State: sessions.NeedsYou}, closed, false},
		{"answered elsewhere", "s", sessions.Session{State: sessions.NeedsYou}, sessions.Session{State: sessions.Working}, closed, true},
		{"an unread answer while the session works on", "s", sessions.Session{State: sessions.YourTurn}, sessions.Session{State: sessions.Working}, closed, false},
		{"opened", "s", sessions.Session{State: sessions.YourTurn}, sessions.Session{State: sessions.YourTurn}, opened, true},
		{"a note after its turn", "s/note", sessions.Session{State: sessions.NeedsYou}, sessions.Session{State: sessions.YourTurn}, closed, false},
		{"a note the user replied to", "s/note", sessions.Session{State: sessions.Working}, sessions.Session{State: sessions.Working, AskedAt: at}, closed, true},
	} {
		c.was.SessionID, c.now.SessionID = "s", "s"
		var d told
		d.start(nil, at)
		d.sent(c.tag, []sessions.Session{c.was}, closed)
		got := d.dealtWith([]sessions.Session{c.now}, c.open)
		if (len(got) == 1) != c.gone {
			t.Errorf("%s: cleared %v", c.name, got)
		}
		if c.gone && len(d.dealtWith([]sessions.Session{c.now}, c.open)) != 0 {
			t.Errorf("%s: cleared twice", c.name)
		}
	}
}

func TestStuckIsSaidOnce(t *testing.T) {
	at := time.Now()
	closed := func(sessions.Session) bool { return false }
	x := []sessions.Session{{SessionID: "s", Title: "Deploy", State: sessions.NeedsYou, Activity: "Bash  git push", Updated: at}}
	var d told
	d.start(nil, at)
	if len(d.waiting(x, closed, at.Add(14*time.Minute))) != 0 {
		t.Error("said too early")
	}
	if len(d.waiting(x, closed, at.Add(15*time.Minute))) != 1 || len(d.waiting(x, closed, at.Add(16*time.Minute))) != 0 {
		t.Error("said once after 15 minutes")
	}
	d.start(x, at.Add(20*time.Minute))
	if len(d.waiting(x, closed, at.Add(21*time.Minute))) != 0 {
		t.Error("a restart said it again")
	}
	if s := stuckText(x[0], "https://atc.example"); !strings.Contains(s, "*Deploy* has waited on you for 15 minutes: Bash git push\nhttps://atc.example/#/s/s") {
		t.Errorf("text %q", s)
	}
	x[0].Private = true
	if s := stuckText(x[0], ""); strings.Contains(s, "Deploy") || strings.Contains(s, "git") {
		t.Errorf("a private session said what it does: %q", s)
	}
}
