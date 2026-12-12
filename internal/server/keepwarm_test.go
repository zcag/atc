package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/attach"
	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/sessions"
)

func idleFor(id string, ctx int, idle time.Duration, now time.Time) warmCand {
	last := now.Add(-idle)
	return warmCand{sessions.Session{SessionID: id, Context: ctx, Updated: last}, &warmth{since: last}}
}

func picked(cs []warmCand) []string {
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.x.SessionID)
	}
	return ids
}

func TestPickWarmWaitsThenStopsAtPings(t *testing.T) {
	now := time.Now()
	cfg := claude.Warmth{Pings: 2, Max: 5}
	c := idleFor("a", 100_000, 40*time.Minute, now)
	if got := pickWarm([]warmCand{c}, cfg, now); len(got) != 0 {
		t.Fatalf("pinged after 40 minutes: %v", picked(got))
	}
	now = now.Add(10 * time.Minute)
	if got := pickWarm([]warmCand{c}, cfg, now); len(got) != 1 || c.w.pings != 1 {
		t.Fatalf("no ping at 50 minutes idle: %v", picked(got))
	}
	if got := pickWarm([]warmCand{c}, cfg, now.Add(10*time.Minute)); len(got) != 0 {
		t.Fatalf("pinged 10 minutes after a ping: %v", picked(got))
	}
	now = now.Add(history.WarmEvery)
	if got := pickWarm([]warmCand{c}, cfg, now); len(got) != 1 || c.w.pings != 2 {
		t.Fatal("no second ping")
	}
	if got := pickWarm([]warmCand{c}, cfg, now.Add(history.WarmEvery)); len(got) != 0 {
		t.Fatalf("a third ping past Pings=2: %v", picked(got))
	}
}

func TestPickWarmLeavesAnExpiredCache(t *testing.T) {
	now := time.Now()
	c := idleFor("a", 100_000, 3*time.Hour, now)
	if got := pickWarm([]warmCand{c}, claude.Warmth{Pings: 3, Max: 5}, now); len(got) != 0 || !c.w.done {
		t.Fatalf("pinged a session whose cache already expired: %v", picked(got))
	}
}

func TestPickWarmCapKeepsTheBiggest(t *testing.T) {
	now := time.Now()
	cfg := claude.Warmth{Pings: 3, Max: 2}
	small := idleFor("small", 80_000, 55*time.Minute, now)
	mid := idleFor("mid", 200_000, 55*time.Minute, now)
	big := idleFor("big", 400_000, 55*time.Minute, now)
	got := picked(pickWarm([]warmCand{small, mid, big}, cfg, now))
	if len(got) != 2 || got[0] != "big" || got[1] != "mid" {
		t.Fatalf("picked %v, want big and mid", got)
	}
	later := now.Add(5 * time.Minute)
	huge := idleFor("huge", 600_000, 55*time.Minute, later)
	got = picked(pickWarm([]warmCand{small, mid, big, huge}, cfg, later))
	if len(got) != 1 || got[0] != "huge" || !mid.w.done {
		t.Fatalf("picked %v and mid done=%v: huge should take mid's place", got, mid.w.done)
	}
	if got := picked(pickWarm([]warmCand{small, mid, big, huge}, cfg, later.Add(time.Minute))); len(got) != 0 {
		t.Fatalf("small got a place while two were warm: %v", got)
	}
}

func TestCompactOnlyWhenItIsYourTurn(t *testing.T) {
	turn := sessions.Session{State: sessions.YourTurn}
	if why := compactBlocked(turn, false); why != "" {
		t.Fatalf("blocked on your turn: %s", why)
	}
	for _, c := range []struct {
		s     sessions.Session
		typed bool
	}{{sessions.Session{State: sessions.Working}, false}, {sessions.Session{State: sessions.NeedsYou}, false}, {turn, true}} {
		if compactBlocked(c.s, c.typed) == "" {
			t.Errorf("%s typed=%v: compacting should wait", c.s.State, c.typed)
		}
	}
}

func TestAgentKeepWarmRemembersItsPingAcrossARestart(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-agent")
	os.MkdirAll(dir, 0o755)
	now := time.Now().UTC()
	at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
	lines := []string{
		`{"type":"user","cwd":"/home/u/agent","promptId":"p1","timestamp":"` + at(70*time.Minute) + `","message":{"content":"sweep"}}`,
		`{"type":"assistant","timestamp":"` + at(70*time.Minute) + `","message":{"id":"a1","model":"m","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"user","promptId":"w1","timestamp":"` + at(20*time.Minute) + `","message":{"content":"` + history.KeepWarm + ` ok"}}`,
		`{"type":"assistant","timestamp":"` + at(20*time.Minute) + `","message":{"id":"w1","model":"m","content":[{"type":"text","text":"ok"}]}}`,
	}
	os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	s := &Server{M: &sessions.Manager{Index: history.New(root)}, Term: &attach.Hub{}}
	cur := sessions.Session{SessionID: "s1", ID: "s1", Attachable: true, Updated: now.Add(-70 * time.Minute)}
	s.keepWarm(Agent{Name: "a", KeepWarm: "6h"}, cur)
	s.mu.Lock()
	got := s.warmed["s1"]
	s.mu.Unlock()
	if want := now.Add(-20 * time.Minute).Truncate(time.Second); !got.Equal(want) {
		t.Fatalf("last ping %v, want the transcript's %v: a restart would ping again at once", got, want)
	}
}
