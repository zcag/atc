package claude

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The agents gate watches, without acting on it yet, whether `claude agents` could be skipped when none of the files it
// reads changed and none of the processes it listed died. Each spawn is checked against the one before it: a "miss"
// is a changed list with neither, which a gated poll would have shown late.
type gate struct {
	mu       sync.Mutex
	last     map[string]gateRun
	stats    gateStats
	reported time.Time
}

type gateRun struct {
	at     time.Time
	inputs uint64
	agents []Agent
}

type gateStats struct {
	spawns, skippable, misses int
	took                      time.Duration
}

var agentsGate = &gate{last: map[string]gateRun{}}

var jobFiles = []string{"state.json", "order", "stateOrder", "group"}

// inputs fingerprints the files `claude agents` reads for p: every job's state files, the pins, every session file
// and the daemon's roster, by name, size and modification time (Claude's own cache of them keys on the last two).
func inputs(p Profile) uint64 {
	h := fnv.New64a()
	var buf []byte
	stat := func(path string) {
		buf = append(append(buf[:0], path...), 0)
		if fi, err := os.Stat(path); err == nil {
			buf = binary.LittleEndian.AppendUint64(buf, uint64(fi.Size()))
			buf = binary.LittleEndian.AppendUint64(buf, uint64(fi.ModTime().UnixNano()))
		}
		h.Write(buf)
	}
	dir := func(path string, each func(string)) {
		es, _ := os.ReadDir(path)
		for _, e := range es {
			each(filepath.Join(path, e.Name()))
		}
	}
	home := p.Home()
	dir(filepath.Join(home, "jobs"), func(job string) {
		stat(job)
		for _, f := range jobFiles {
			stat(filepath.Join(job, f))
		}
	})
	dir(filepath.Join(home, "sessions"), stat)
	stat(filepath.Join(home, "daemon", "roster.json"))
	return h.Sum64()
}

func alive(as []Agent) bool {
	for _, a := range as {
		if a.PID > 0 {
			if err := syscall.Kill(a.PID, 0); err != nil && !errors.Is(err, syscall.EPERM) {
				return false
			}
		}
	}
	return true
}

type gateStart struct {
	at     time.Time
	inputs uint64
	took   time.Duration
}

func (g *gate) begin(p Profile) gateStart {
	at := time.Now()
	return gateStart{at, inputs(p), time.Since(at)}
}

func (g *gate) end(p Profile, s gateStart, as []Agent) {
	t0 := time.Now()
	after := inputs(p)
	took := s.took + time.Since(t0)
	as = slices.SortedFunc(slices.Values(as), agentOrder)
	g.mu.Lock()
	defer g.mu.Unlock()
	prev, ok := g.last[p.Name]
	if ok && !prev.at.Before(s.at) {
		return
	}
	g.last[p.Name] = gateRun{at: s.at, inputs: s.inputs, agents: as}
	if !ok {
		return
	}
	if time.Since(g.reported) >= 10*time.Minute {
		if !g.reported.IsZero() {
			log.Printf("agents gate: %d spawns, %d skippable, %d misses, fingerprinting %v each",
				g.stats.spawns, g.stats.skippable, g.stats.misses, g.stats.took/time.Duration(max(g.stats.spawns, 1)))
		}
		g.reported, g.stats = time.Now(), gateStats{}
	}
	g.stats.spawns++
	g.stats.took += took
	running := alive(prev.agents)
	if s.inputs == prev.inputs && running {
		g.stats.skippable++
	}
	if after == prev.inputs && running {
		if !slices.Equal(prev.agents, as) {
			g.stats.misses++
			log.Printf("agents gate: profile %s changed with no file or process change: %s", p.Name, agentsDiff(prev.agents, as))
		}
	}
}

func agentOrder(a, b Agent) int {
	return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.PID, b.PID),
		cmp.Compare(a.Cwd, b.Cwd), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.State, b.State),
		cmp.Compare(a.Status, b.Status), cmp.Compare(a.StartedAt, b.StartedAt), cmp.Compare(a.Profile, b.Profile))
}

func (a Agent) key() string { return a.ID + "/" + a.SessionID }

func agentsDiff(old, new []Agent) string {
	by := map[string]Agent{}
	for _, a := range old {
		by[a.key()] = a
	}
	var out []string
	for _, a := range new {
		o, ok := by[a.key()]
		delete(by, a.key())
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s appeared (%s)", a.key(), a.State))
		case o != a:
			out = append(out, fmt.Sprintf("%s %+v -> %+v", a.key(), o, a))
		}
	}
	for id, o := range by {
		out = append(out, fmt.Sprintf("%s gone (%s)", id, o.State))
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}
