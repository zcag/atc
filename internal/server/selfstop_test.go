package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/history"
	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/store"
)

func TestASessionThatStopsItselfStopsOnceItsTurnEnds(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = stop ] && echo \"$2\" >> "+dir+"/stopped\n"), 0o755)
	st, _ := store.Open(filepath.Join(dir, "meta.json"))
	s := &Server{M: &sessions.Manager{CLI: claude.CLI{Bin: bin}, Index: history.New(t.TempDir()), Store: st}, Host: "here"}
	st.Update("sid-a", func(m *store.Meta) { m.StopAfter = "worker" })
	x := sessions.Session{SessionID: "sid-a", ID: "aaaa0001", Attachable: true, State: sessions.Working}
	stopped := func() string { b, _ := os.ReadFile(filepath.Join(dir, "stopped")); return strings.TrimSpace(string(b)) }

	s.stopFinished([]sessions.Session{x})
	x.State = sessions.NeedsYou
	s.stopFinished([]sessions.Session{x})
	time.Sleep(100 * time.Millisecond)
	if got := stopped(); got != "" {
		t.Fatalf("stopped mid-turn or while asking: %q", got)
	}

	x.State = sessions.YourTurn
	s.stopFinished([]sessions.Session{x})
	s.stopFinished([]sessions.Session{x})
	for end := time.Now().Add(2 * time.Second); stopped() == "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := stopped(); got != "aaaa0001" {
		t.Fatalf("once its turn ended it should stop exactly once: %q", got)
	}
	if st.Get("sid-a").StopAfter != "" {
		t.Fatal("the ask outlives the stop, so a resumed session would stop again")
	}
}
