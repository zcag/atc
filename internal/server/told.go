package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/zcag/atc/internal/sessions"
)

// stuckFor is how long a session may wait on the user before it is said on WhatsApp too.
const stuckFor = 15 * time.Minute

// told is what the user was already told by push, so nothing is said twice and a push goes away once it is dealt with.
type told struct {
	answered map[string]time.Time
	out      map[string]pushed
	stuck    map[string]time.Time
}

// pushed is a push that may still be on the phone, and how its session stood when it was sent.
type pushed struct {
	sid, state string
	asked      time.Time
	open       bool
}

const noteTag = "/note"

// start takes the sessions as they are when atc starts: what ended or got stuck before is not news, and a push about
// it may still be on the phone.
func (t *told) start(list []sessions.Session, now time.Time) {
	*t = told{map[string]time.Time{}, map[string]pushed{}, map[string]time.Time{}}
	for _, x := range list {
		if x.State != sessions.YourTurn && x.State != sessions.NeedsYou {
			continue
		}
		t.out[x.SessionID] = pushed{sid: x.SessionID, state: x.State, asked: x.AskedAt}
		if x.State == sessions.YourTurn {
			t.answered[x.SessionID] = x.AskedAt
		} else if now.Sub(x.Updated) >= stuckFor {
			t.stuck[x.SessionID] = x.Updated
		}
	}
}

// first says a turn that just ended is the first since the user wrote to the session, and counts it as said.
func (t *told) first(x sessions.Session) bool {
	if x.AskedAt.IsZero() || !x.AskedAt.After(t.answered[x.SessionID]) {
		return false
	}
	t.answered[x.SessionID] = x.AskedAt
	return true
}

func (t *told) sent(tag string, list []sessions.Session, open func(sessions.Session) bool) {
	if x, ok := find(list, strings.TrimSuffix(tag, noteTag)); ok {
		t.out[tag] = pushed{x.SessionID, x.State, x.AskedAt, open(x)}
	}
}

// dealtWith are the tags of pushes that have nothing left to say: the user opened the session or wrote to it, it no
// longer asks, or it is gone. An answer or an agent's own message stays until the user has seen to it.
func (t *told) dealtWith(list []sessions.Session, open func(sessions.Session) bool) []string {
	var gone []string
	for tag, p := range t.out {
		x, ok := find(list, p.sid)
		asks := p.state == sessions.NeedsYou && !strings.HasSuffix(tag, noteTag)
		if ok && !(open(x) && !p.open) && !x.AskedAt.After(p.asked) && !(asks && x.State != p.state) {
			continue
		}
		delete(t.out, tag)
		gone = append(gone, tag)
	}
	return gone
}

// waiting are the sessions that have waited on the user for stuckFor, each once per wait.
func (t *told) waiting(list []sessions.Session, open func(sessions.Session) bool, now time.Time) []sessions.Session {
	var out []sessions.Session
	for _, x := range list {
		if x.State != sessions.NeedsYou {
			delete(t.stuck, x.SessionID)
			continue
		}
		if x.Updated.IsZero() || now.Sub(x.Updated) < stuckFor || !t.stuck[x.SessionID].IsZero() || open(x) {
			continue
		}
		t.stuck[x.SessionID] = x.Updated
		out = append(out, x)
	}
	return out
}

func stuckText(x sessions.Session, link string) string {
	title, says := x.Title, x.Activity
	if x.Private {
		title, says = sessions.PrivateTitle, ""
	} else if a := pushAsk(x); a != nil {
		says = askBody(a)
	}
	text := fmt.Sprintf("*%s* has waited on you for %d minutes", title, int(stuckFor.Minutes()))
	if says != "" {
		text += ": " + clipRunes(oneLine(says), 300)
	}
	if link != "" {
		text += "\n" + link + "/#/s/" + x.SessionID
	}
	return text
}

func (s *Server) remindStuck(list []sessions.Session, open func(sessions.Session) bool) {
	for _, x := range s.pushed.waiting(list, open, time.Now()) {
		if s.WhatsApp == nil {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if _, err := s.waText(ctx, stuckText(x, s.PublicURL)); err != nil {
				log.Printf("push: %s has waited %s, not said on WhatsApp: %v", x.SessionID, stuckFor, err)
			}
		}()
	}
}
