package claude

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os/exec"
	"slices"
	"sync"
	"time"
)

// A `claude agents` run that fails or runs late says nothing about whether Claude Code works: on a starved machine it is
// only slow. So a profile that has given a list once answers with that list while a run fails or is still going, and
// Stale says since when. Callers asking at once share one run, timed by probeFor rather than by the first caller's
// deadline, so a busy machine gets the new list late instead of piling up runs that are each killed before they finish.
// Only a missing binary is passed on as an error once a list was seen.

const probeFor = 90 * time.Second

// overdue is how long a caller that has a kept list waits on a run before it takes that list, and after which the
// list counts as stale. A run takes well under a second on an idle machine.
const overdue = 4 * time.Second

type keeper struct {
	mu      sync.Mutex
	good    map[string]keptList
	failing map[string]error
	flights map[string]*flight
}

type keptList struct {
	at     time.Time
	agents []Agent
}

type flight struct {
	at     time.Time
	done   chan struct{}
	agents []Agent
	err    error
}

var agentsKeep = newKeeper()

func newKeeper() *keeper {
	return &keeper{good: map[string]keptList{}, failing: map[string]error{}, flights: map[string]*flight{}}
}

func missingBinary(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

func (k *keeper) list(ctx context.Context, key string, run func(context.Context) ([]Agent, error)) ([]Agent, error) {
	k.mu.Lock()
	f := k.flights[key]
	if f == nil {
		f = &flight{at: time.Now(), done: make(chan struct{})}
		k.flights[key] = f
		go func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeFor)
			defer cancel()
			as, err := run(rctx)
			k.settle(key, f, as, err)
		}()
	}
	_, kept := k.good[key]
	k.mu.Unlock()
	var late <-chan time.Time
	if kept {
		t := time.NewTimer(time.Until(f.at.Add(overdue)))
		defer t.Stop()
		late = t.C
	}
	select {
	case <-late:
		return k.fallback(key, context.DeadlineExceeded)
	case <-f.done:
		if f.err == nil {
			return slices.Clone(f.agents), nil
		}
		return k.fallback(key, f.err)
	case <-ctx.Done():
		return k.fallback(key, ctx.Err())
	}
}

func (k *keeper) settle(key string, f *flight, as []Agent, err error) {
	k.mu.Lock()
	delete(k.flights, key)
	if err == nil {
		k.good[key] = keptList{f.at, as}
		if was, ok := k.failing[key]; ok {
			log.Printf("claude agents answers again after %v (last error: %v)", time.Since(f.at).Round(time.Millisecond), was)
			delete(k.failing, key)
		}
	} else {
		if _, ok := k.failing[key]; !ok {
			log.Printf("claude agents failed after %v, showing the last list: %v", time.Since(f.at).Round(time.Millisecond), err)
		}
		k.failing[key] = err
	}
	k.mu.Unlock()
	f.agents, f.err = as, err
	close(f.done)
}

func (k *keeper) fallback(key string, err error) ([]Agent, error) {
	if missingBinary(err) {
		return nil, err
	}
	k.mu.Lock()
	kept, ok := k.good[key]
	k.mu.Unlock()
	if !ok {
		return nil, err
	}
	return slices.Clone(kept.agents), nil
}

// stale is when the oldest list still answering was asked for, among profiles whose last run failed or whose run now
// is overdue; zero when every list is current.
func (k *keeper) stale() time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	var since time.Time
	for key, kept := range k.good {
		f := k.flights[key]
		if _, failed := k.failing[key]; failed || f != nil && time.Since(f.at) > overdue {
			if since.IsZero() || kept.at.Before(since) {
				since = kept.at
			}
		}
	}
	return since
}

func (k *keeper) answered(within time.Duration) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	for key, kept := range k.good {
		f := k.flights[key]
		if _, failed := k.failing[key]; !failed && time.Since(kept.at) < within && (f == nil || time.Since(f.at) <= overdue) {
			return true
		}
	}
	return false
}

// Stale is when the session list atc shows was taken, while Claude Code has not answered since (a failed or overdue
// `claude agents`); zero while it is current.
func Stale() time.Time { return agentsKeep.stale() }

// Answered says a `claude agents` run gave a list within d, none has failed since and none is overdue.
func Answered(d time.Duration) bool { return agentsKeep.answered(d) }
