package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/store"
)

func TestAnAgentAskingToStartOverMidTurnStartsOverOnceItEnds(t *testing.T) {
	s, ts, bin, st := agentServer(t)
	dir := filepath.Dir(bin)
	agents := func(state string) {
		os.WriteFile(filepath.Join(dir, "agents.json"), []byte(`[{"id":"abcd1234","sessionId":"m1","kind":"background","pid":1,"state":"`+state+`"}]`), 0o644)
	}
	st.Update("m1", func(m *store.Meta) { m.Agent = "mail" })
	agents("working")

	res, body := do(t, "POST", ts.URL+"/api/agents/mail/reset?by=Mail", "tok", "")
	if res.StatusCode != 202 || !strings.Contains(body, `"queued":true`) {
		t.Fatalf("asked mid-turn it queues: %d %s", res.StatusCode, body)
	}
	if st.Get("m1").ResetAfter != "Mail" {
		t.Fatal("the ask is not recorded")
	}
	sent := func() string { b, _ := os.ReadFile(filepath.Join(dir, "sent")); return string(b) }

	live, _ := s.M.Live(context.Background())
	s.resetFinished(live)
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(sent(), handoverPrompt[:40]) || st.Get("m1").ResetAfter == "" {
		t.Fatal("started over mid-turn")
	}

	agents("done")
	live, _ = s.M.Live(context.Background())
	s.resetFinished(live)
	s.resetFinished(live)
	if st.Get("m1").ResetAfter != "" {
		t.Fatal("the ask outlives the start over, so the new turn would start over again")
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(sent(), handoverPrompt[:40]) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if n := strings.Count(sent(), handoverPrompt[:40]); n != 1 {
		t.Fatalf("once its turn ended it asks for a handover exactly once, got %d: %q", n, sent())
	}
}
