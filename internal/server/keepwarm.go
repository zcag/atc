package server

import (
	"cmp"
	"context"
	"log"
	"slices"
	"time"

	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/opencode"
	"github.com/zcag/atc/internal/sessions"
)

// warmth is one session's idle stretch as keep-warm sees it: since is the real turn it started after, pings how many
// keep-warm turns it had since, last the latest, and done that it gets no more.
type warmth struct {
	since time.Time
	pings int
	last  time.Time
	done  bool
}

func (w *warmth) used(x sessions.Session) time.Time {
	if w.last.After(x.Last()) {
		return w.last
	}
	return x.Last()
}

func (w *warmth) alive(x sessions.Session, now time.Time) bool {
	return w.pings > 0 && !w.done && now.Sub(w.used(x)) < history.CacheTTL
}

// keepSessionsWarm keeps idle sessions' prompt cache from expiring as their account's keepWarm says: a keep-warm turn
// each history.WarmEvery a session sits on your turn, up to Pings, and at most Max sessions warm at once, the biggest contexts
// first, since they have the most at stake.
func (s *Server) keepSessionsWarm(live []sessions.Session) {
	now := time.Now()
	hubs := map[string]bool{}
	for _, l := range s.links() {
		hubs[l.session()] = true
	}
	state := map[string]*warmth{}
	byProfile := map[string][]warmCand{}
	for _, x := range live {
		p, ok := claude.ProfileNamed(x.Profile)
		if !ok || x.Agent != "" || hubs[x.SessionID] || x.Harness == opencode.Harness || !x.Attachable {
			continue
		}
		if _, on := p.Warmth(); !on {
			continue
		}
		w := s.sessWarm[x.SessionID]
		if w == nil || !w.since.Equal(x.Last()) {
			w = &warmth{since: x.Last()}
			if now.Sub(x.Last()) >= history.WarmEvery {
				w = s.warmthFrom(x)
			}
		}
		state[x.SessionID] = w
		if x.State != sessions.YourTurn || s.Term.TypedSince(x.ID, x.Last()) {
			continue
		}
		byProfile[p.Name] = append(byProfile[p.Name], warmCand{x, w})
	}
	s.sessWarm = state
	for name, cs := range byProfile {
		p, _ := claude.ProfileNamed(name)
		cfg, _ := p.Warmth()
		for _, c := range pickWarm(cs, cfg, now) {
			go s.sendKeepWarm(c.x, c.w.pings, cfg.Pings)
		}
	}
}

type warmCand struct {
	x sessions.Session
	w *warmth
}

// pickWarm is which of an account's idle sessions get a keep-warm turn now, counted into their warmth. A session
// that would take a place beyond cfg.Max gets the smallest warm one's when its context is bigger.
func pickWarm(cs []warmCand, cfg claude.Warmth, now time.Time) []warmCand {
	bigFirst := func(a, b warmCand) int { return cmp.Compare(b.x.Context, a.x.Context) }
	slices.SortFunc(cs, bigFirst)
	var warm, out []warmCand
	for _, c := range cs {
		if c.w.alive(c.x, now) {
			warm = append(warm, c)
		}
	}
	for _, c := range cs {
		idle := now.Sub(c.w.used(c.x))
		if c.w.done || c.w.pings >= cfg.Pings || idle < history.WarmEvery {
			continue
		}
		if idle >= history.CacheTTL {
			c.w.done = true
			continue
		}
		if c.w.pings == 0 {
			if len(warm) >= cfg.Max {
				small := warm[len(warm)-1]
				if small.x.Context >= c.x.Context {
					continue
				}
				small.w.done = true
				warm = warm[:len(warm)-1]
				log.Printf("keep warm %s: gives its place to %s (%dk over %dk)", short(small.x.SessionID), short(c.x.SessionID), c.x.Context/1000, small.x.Context/1000)
			}
			warm = append(warm, c)
			slices.SortFunc(warm, bigFirst)
		}
		c.w.pings++
		c.w.last = now
		out = append(out, c)
	}
	return out
}

// warmthFrom starts a session's idle stretch, counting the keep-warm turns its transcript already has since its last
// real turn, so a restart neither forgets them nor sends more than the account allows.
func (s *Server) warmthFrom(x sessions.Session) *warmth {
	w := &warmth{since: x.Last()}
	if ps := s.pingsSince(x); len(ps) > 0 {
		w.pings, w.last = len(ps), ps[len(ps)-1].At
	}
	return w
}

// pingsSince is the keep-warm turns x's transcript has had since its last real turn: what a restart reads back so it
// doesn't send them again.
func (s *Server) pingsSince(x sessions.Session) []history.Ping {
	t, ok := s.M.Index.Find(x.SessionID)
	if !ok {
		return nil
	}
	turns, _, err := s.M.Index.Turns(t.Path)
	if err != nil || len(turns) == 0 {
		return nil
	}
	var ps []history.Ping
	for _, p := range turns[len(turns)-1].Warm {
		if p.At.After(x.Last()) {
			ps = append(ps, p)
		}
	}
	return ps
}

func (s *Server) sendKeepWarm(x sessions.Session, n, of int) {
	mu := s.keyLock("warm " + x.SessionID)
	if !mu.TryLock() {
		return
	}
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Term.Send(ctx, x.ID, history.KeepWarmPrompt); err != nil {
		log.Printf("keep warm %s: %v", short(x.SessionID), err)
		return
	}
	log.Printf("keep warm %s: %d of %d, %dk context, idle %s", short(x.SessionID), n, of, x.Context/1000, time.Since(x.Last()).Round(time.Minute))
}

func short(sid string) string { return sid[:min(len(sid), 8)] }
