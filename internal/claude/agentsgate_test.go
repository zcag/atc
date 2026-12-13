package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func gateProfile(t *testing.T, name string) Profile {
	dir := t.TempDir()
	for _, d := range []string{"jobs/aaaa1111", "sessions", "daemon"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	write(t, filepath.Join(dir, "jobs/aaaa1111/state.json"), `{"state":"working"}`)
	write(t, filepath.Join(dir, "sessions/1.json"), `{}`)
	write(t, filepath.Join(dir, "daemon/roster.json"), `{}`)
	return Profile{Name: name, Dir: dir}
}

func write(t *testing.T, path, s string) {
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInputsSeeEveryFileClaudeAgentsReads(t *testing.T) {
	p := gateProfile(t, "t")
	home := p.Dir
	later := time.Now().Add(time.Hour)
	for name, change := range map[string]func(){
		"state rewritten":  func() { write(t, filepath.Join(home, "jobs/aaaa1111/state.json"), `{"state":"blocked"}`) },
		"same size, newer": func() { os.Chtimes(filepath.Join(home, "jobs/aaaa1111/state.json"), later, later) },
		"order sidecar":    func() { write(t, filepath.Join(home, "jobs/aaaa1111/order"), "1") },
		"group sidecar":    func() { write(t, filepath.Join(home, "jobs/aaaa1111/group"), "g") },
		"stateOrder":       func() { write(t, filepath.Join(home, "jobs/aaaa1111/stateOrder"), "1") },
		"new job":          func() { os.Mkdir(filepath.Join(home, "jobs/bbbb2222"), 0o755) },
		"pins":             func() { write(t, filepath.Join(home, "jobs/pins.json"), "[]") },
		"session gone":     func() { os.Remove(filepath.Join(home, "sessions/1.json")) },
		"new session":      func() { write(t, filepath.Join(home, "sessions/2.json"), "{}") },
		"roster rewritten": func() { write(t, filepath.Join(home, "daemon/roster.json"), `{"workers":{}}`) },
		"roster removed":   func() { os.Remove(filepath.Join(home, "daemon/roster.json")) },
	} {
		before := inputs(p)
		if inputs(p) != before {
			t.Fatalf("%s: fingerprint moved with nothing changed", name)
		}
		change()
		if inputs(p) == before {
			t.Errorf("%s: fingerprint did not move", name)
		}
	}
}

func TestInputsAreProfileOwn(t *testing.T) {
	a, b := gateProfile(t, "a"), gateProfile(t, "b")
	before := inputs(a)
	write(t, filepath.Join(b.Dir, "jobs/aaaa1111/state.json"), `{"state":"done"}`)
	if inputs(a) != before {
		t.Error("a change in profile b moved profile a's fingerprint")
	}
}

func run(g *gate, p Profile, as []Agent, during func()) {
	s := g.begin(p)
	if during != nil {
		during()
	}
	g.end(p.Name, p, s, as)
}

func TestGateCountsSkippableAndMisses(t *testing.T) {
	g := &gate{last: map[string]gateRun{}}
	p := gateProfile(t, "t")
	working := []Agent{{ID: "aaaa1111", State: "working"}}
	blocked := []Agent{{ID: "aaaa1111", State: "blocked"}}

	run(g, p, working, nil)
	run(g, p, working, nil)
	if g.stats != (gateStats{spawns: 1, skippable: 1, took: g.stats.took}) {
		t.Fatalf("unchanged files and list: %+v", g.stats)
	}

	run(g, p, blocked, nil)
	if g.stats.misses != 1 || g.stats.skippable != 2 {
		t.Fatalf("list changed with no file change should be a miss: %+v", g.stats)
	}

	write(t, filepath.Join(p.Dir, "jobs/aaaa1111/state.json"), `{"state":"working!"}`)
	run(g, p, working, nil)
	if g.stats.misses != 1 || g.stats.skippable != 2 {
		t.Fatalf("a file change explains the new list: %+v", g.stats)
	}

	run(g, p, blocked, func() { write(t, filepath.Join(p.Dir, "sessions/9.json"), "{}") })
	if g.stats.misses != 1 || g.stats.skippable != 3 {
		t.Fatalf("a change while the spawn ran explains its list and leaves the start skippable: %+v", g.stats)
	}
}

func TestGateSeesDeadProcesses(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip(err)
	}
	g := &gate{last: map[string]gateRun{}}
	p := gateProfile(t, "t")
	run(g, p, []Agent{{ID: "aaaa1111", PID: cmd.Process.Pid, State: "working"}}, nil)
	run(g, p, []Agent{{ID: "aaaa1111", State: "stopped"}}, nil)
	if g.stats.skippable != 0 || g.stats.misses != 0 {
		t.Fatalf("a listed process that died must count as a change: %+v", g.stats)
	}
	g = &gate{last: map[string]gateRun{}}
	run(g, p, []Agent{{ID: "aaaa1111", PID: os.Getpid(), State: "working"}}, nil)
	run(g, p, []Agent{{ID: "aaaa1111", PID: os.Getpid(), State: "working"}}, nil)
	if g.stats.skippable != 1 {
		t.Fatalf("a live process is no change: %+v", g.stats)
	}
}

func TestGateIgnoresOlderSpawnFinishingLate(t *testing.T) {
	g := &gate{last: map[string]gateRun{}}
	p := gateProfile(t, "t")
	old := g.begin(p)
	run(g, p, []Agent{{ID: "aaaa1111", State: "blocked"}}, nil)
	g.end(p.Name, p, old, []Agent{{ID: "aaaa1111", State: "working"}})
	if g.last["t"].agents[0].State != "blocked" {
		t.Fatal("an older spawn replaced a newer one's list")
	}
	run(g, p, []Agent{{ID: "aaaa1111", State: "blocked"}}, nil)
	if g.stats.misses != 0 {
		t.Fatalf("compared against the late older spawn: %+v", g.stats)
	}
}

func TestGateKeepsProfilesApart(t *testing.T) {
	g := &gate{last: map[string]gateRun{}}
	a, b := gateProfile(t, "a"), gateProfile(t, "b")
	run(g, a, []Agent{{ID: "aaaa1111", State: "working"}}, nil)
	run(g, b, []Agent{{ID: "aaaa1111", State: "done"}}, nil)
	run(g, a, []Agent{{ID: "aaaa1111", State: "working"}}, nil)
	if g.stats.misses != 0 || g.stats.spawns != 1 {
		t.Fatalf("profile b's list was compared with profile a's: %+v", g.stats)
	}
}

func TestAgentsDiffNamesWhatChanged(t *testing.T) {
	d := agentsDiff([]Agent{{ID: "a", State: "working"}, {ID: "b", State: "done"}},
		[]Agent{{ID: "a", State: "blocked"}, {ID: "c", State: "working"}})
	for _, want := range []string{"a/ {", "b/ gone (done)", "c/ appeared (working)"} {
		if !strings.Contains(d, want) {
			t.Errorf("diff %q lacks %q", d, want)
		}
	}
	if agentsDiff([]Agent{{ID: "a"}}, []Agent{{ID: "a"}}) != "" {
		t.Error("equal lists differ")
	}
}

func TestGateTellsIDlessSessionsApart(t *testing.T) {
	g := &gate{last: map[string]gateRun{}}
	p := gateProfile(t, "t")
	terminals := []Agent{{SessionID: "s1", Kind: "interactive", PID: os.Getpid()}, {SessionID: "s2", Kind: "interactive", PID: os.Getpid()}}
	run(g, p, terminals, nil)
	run(g, p, []Agent{terminals[1], terminals[0]}, nil)
	if g.stats.misses != 0 || g.stats.skippable != 1 {
		t.Fatalf("the same two terminal sessions in another order: %+v", g.stats)
	}
	if d := agentsDiff(terminals, terminals[:1]); d != "/s2 gone ()" {
		t.Errorf("diff %q", d)
	}
}

func TestAgentOrderUsesEveryField(t *testing.T) {
	ty := reflect.TypeFor[Agent]()
	for i := range ty.NumField() {
		var a, b Agent
		f := reflect.ValueOf(&b).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Int, reflect.Int64:
			f.SetInt(1)
		default:
			t.Fatalf("field %s: add its kind here", ty.Field(i).Name)
		}
		if agentOrder(a, b) == 0 {
			t.Errorf("agentOrder ignores %s", ty.Field(i).Name)
		}
	}
}

func TestGateUnderConcurrentSpawns(t *testing.T) {
	g := &gate{last: map[string]gateRun{}}
	ps := []Profile{gateProfile(t, "a"), gateProfile(t, "b")}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() { run(g, ps[i%2], []Agent{{ID: "aaaa1111", State: "working"}}, nil) })
	}
	wg.Wait()
	if g.stats.misses != 0 || g.stats.spawns > 38 {
		t.Fatalf("%+v", g.stats)
	}
}
