package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func reuseRig(t *testing.T) (c CLI, personal, work string, spawns func(string) int) {
	work, home := withProfiles(t)
	personal = filepath.Join(home, ".claude")
	old := agentsGate
	agentsGate = &gate{last: map[string]gateRun{}}
	t.Cleanup(func() { agentsGate = old })
	bin := filepath.Join(t.TempDir(), "claude")
	os.WriteFile(bin, []byte(`#!/bin/sh
dir=${CLAUDE_CONFIG_DIR:-$HOME/.claude}
echo x >> "$dir/spawns"
[ -e "$dir/fail" ] && { echo broken; exit 1; }
cat "$dir/out.json"
`), 0o755)
	for _, d := range []string{personal, work} {
		os.MkdirAll(filepath.Join(d, "jobs", "aaaa1111"), 0o755)
		write(t, filepath.Join(d, "jobs", "aaaa1111", "state.json"), `{}`)
		write(t, filepath.Join(d, "out.json"), fmt.Sprintf(`[{"id":"aaaa1111","sessionId":"s1","pid":%d,"state":"working"}]`, os.Getpid()))
	}
	spawns = func(dir string) int {
		b, _ := os.ReadFile(filepath.Join(dir, "spawns"))
		return strings.Count(string(b), "x")
	}
	return CLI{Bin: bin}, personal, work, spawns
}

func TestPollReusesTheListWhileNothingChanged(t *testing.T) {
	c, personal, work, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	first, err := c.Agents(ctx)
	if err != nil || len(first) != 2 {
		t.Fatalf("%+v %v", first, err)
	}
	again, err := c.Agents(ctx)
	if err != nil || fmt.Sprint(again) != fmt.Sprint(first) {
		t.Fatalf("reused list differs: %+v %v", again, err)
	}
	if spawns(personal) != 1 || spawns(work) != 1 {
		t.Fatalf("spawned again with nothing changed: %d %d", spawns(personal), spawns(work))
	}
	c.Agents(context.Background())
	if spawns(personal) != 2 || spawns(work) != 2 {
		t.Fatal("a caller that did not ask for reuse got a reused list")
	}
}

func TestPollSpawnsForAChangeInItsOwnProfileOnly(t *testing.T) {
	c, personal, work, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	os.MkdirAll(filepath.Join(work, "jobs", "bbbb2222"), 0o755)
	write(t, filepath.Join(work, "jobs", "bbbb2222", "state.json"), `{}`)
	write(t, filepath.Join(work, "out.json"), `[{"id":"bbbb2222","sessionId":"s2","state":"working"}]`)
	as, _ := c.Agents(ctx)
	if spawns(personal) != 1 || spawns(work) != 2 {
		t.Fatalf("spawns %d %d", spawns(personal), spawns(work))
	}
	if len(as) != 2 || as[1].ID != "bbbb2222" || as[1].Profile != "work" {
		t.Fatalf("the started session is missing right after it started: %+v", as)
	}
}

func TestPollSpawnsWhenAListedProcessDied(t *testing.T) {
	c, personal, _, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	agentsGate.mu.Lock()
	run := agentsGate.last[c.Bin+"\x00personal"]
	run.agents = []Agent{{ID: "aaaa1111", SessionID: "s1", PID: deadPID(t)}}
	agentsGate.last[c.Bin+"\x00personal"] = run
	agentsGate.mu.Unlock()
	c.Agents(ctx)
	if spawns(personal) != 2 {
		t.Fatal("reused a list whose process is gone")
	}
}

func deadPID(t *testing.T) int {
	p, err := os.StartProcess("/bin/true", []string{"true"}, &os.ProcAttr{})
	if err != nil {
		t.Skip(err)
	}
	p.Wait()
	return p.Pid
}

func TestPollSpawnsOnceTheListIsOld(t *testing.T) {
	c, personal, _, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	agentsGate.mu.Lock()
	run := agentsGate.last[c.Bin+"\x00personal"]
	run.at = time.Now().Add(-reuseFor)
	agentsGate.last[c.Bin+"\x00personal"] = run
	agentsGate.mu.Unlock()
	c.Agents(ctx)
	if spawns(personal) != 2 {
		t.Fatal("reused a list older than reuseFor")
	}
}

func TestAFailedSpawnIsNotCoveredByAnOlderList(t *testing.T) {
	c, personal, work, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	write(t, filepath.Join(personal, "fail"), "")
	if _, err := c.Agents(context.Background()); err == nil {
		t.Fatal("the default profile's failure was hidden")
	}
	if _, err := c.Agents(ctx); err == nil {
		t.Fatal("a list from before the failure answered for the broken daemon")
	}
	if spawns(personal) != 3 || spawns(work) != 2 {
		t.Fatalf("spawns %d %d: after a failure the profile must spawn again, the other may reuse", spawns(personal), spawns(work))
	}
	os.Remove(filepath.Join(personal, "fail"))
	if as, err := c.Agents(ctx); err != nil || len(as) != 2 {
		t.Fatalf("%+v %v", as, err)
	}
}

func TestReusedListStillLeavesOutHiddenProcesses(t *testing.T) {
	c, _, _, _ := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	defer Hide(os.Getpid())()
	if as, _ := c.Agents(ctx); len(as) != 0 {
		t.Fatalf("a process atc hid since the list was taken is shown: %+v", as)
	}
}

func TestAnotherClaudeNeverGetsThisOnesList(t *testing.T) {
	c, personal, _, spawns := reuseRig(t)
	ctx := MayReuse(context.Background())
	c.Agents(ctx)
	other := filepath.Join(t.TempDir(), "claude")
	b, _ := os.ReadFile(c.Bin)
	os.WriteFile(other, b, 0o755)
	CLI{Bin: other}.Agents(ctx)
	if spawns(personal) != 2 {
		t.Fatal("a second claude binary was answered with the first one's list")
	}
}

func TestConcurrentPollsAndFreshCallers(t *testing.T) {
	c, _, _, _ := reuseRig(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			ctx := context.Background()
			if i%2 == 0 {
				ctx = MayReuse(ctx)
			}
			if as, err := c.Agents(ctx); err != nil || len(as) != 2 {
				t.Errorf("%+v %v", as, err)
			}
		})
	}
	wg.Wait()
}
