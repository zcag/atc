package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zcag/atc/internal/claude"
)

func TestOnlyThePollsPeerRequestsMayReuseTheList(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	bin := fakeClaude(t)
	b, _ := os.ReadFile(bin)
	count := filepath.Join(filepath.Dir(bin), "spawns")
	os.WriteFile(bin, bytes.Replace(b, []byte("agents) cat"), []byte("agents) echo x >> "+count+"; cat"), 1), 0o755)
	spawns := func() int { b, _ := os.ReadFile(count); return strings.Count(string(b), "x") }
	peer := serverWith(t, bin, nil, Voice{})
	f := newFleet([]Peer{{Name: "peer", URL: peer.URL, Token: "tok"}})

	poll := claude.MayReuse(context.Background())
	for range 2 {
		if list := f.gather(poll, sessionsPath); len(list) != 1 || list[0].Host != "peer" {
			t.Fatalf("%+v", list)
		}
	}
	if spawns() != 1 {
		t.Fatalf("the poll's second look at an unchanged peer spawned again: %d", spawns())
	}
	f.gather(context.Background(), sessionsPath)
	if spawns() != 2 {
		t.Fatal("a peer request that is not the poll's reused the list")
	}
	get(t, peer.URL+"/api/sessions?reuse=1", "tok")
	if spawns() != 3 {
		t.Fatal("reuse=1 without local=1 reused the list")
	}
}
