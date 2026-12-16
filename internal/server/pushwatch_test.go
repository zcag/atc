package server

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/push"
)

type reviveLog struct {
	calls int
	err   error
}

func (r *reviveLog) revive(push.Deaf) error { r.calls++; return r.err }

func phoneDeaf(unheard time.Time) []push.Deaf {
	return []push.Deaf{{Name: "phone", Endpoint: "http://ntfy/up", Since: unheard.Add(-2 * time.Minute), Unheard: unheard}}
}

func TestPushWatchWithoutReviverTellsAtOnce(t *testing.T) {
	w, t0 := newPushWatch(), time.Date(2026, 12, 11, 3, 17, 0, 0, time.Local)
	n := w.step(t0.Add(5*time.Minute), phoneDeaf(t0), nil)
	if len(n) != 1 || !n[0].deaf || !strings.Contains(n[0].text, "since 03:15") {
		t.Fatalf("deaf without a reviver: %+v", n)
	}
	if n := w.step(t0.Add(6*time.Minute), phoneDeaf(t0), nil); len(n) != 0 {
		t.Fatalf("told twice: %+v", n)
	}
	alarm := n[0].text
	n = w.step(t0.Add(7*time.Minute), nil, nil)
	if len(n) != 1 || n[0].deaf || n[0].text != "resolved: phone hasn't received atc's notifications since 03:15: it gets them again." {
		t.Fatalf("heard again: %+v", n)
	}
	if a, r := strings.Fields(alarm), strings.Fields(strings.TrimPrefix(n[0].text, "resolved: ")); a[0] != r[0] || a[1] != r[1] {
		t.Fatalf("the resolve %q doesn't start like its alarm %q", n[0].text, alarm)
	}
}

func TestPushWatchRestartsOnceAndSaysItWorked(t *testing.T) {
	w, r, t0 := newPushWatch(), &reviveLog{}, time.Date(2026, 12, 11, 3, 17, 0, 0, time.Local)
	if n := w.step(t0.Add(6*time.Minute), phoneDeaf(t0), r.revive); len(n) != 0 || r.calls != 0 {
		t.Fatalf("acted before 10 minutes: %+v, %d restarts", n, r.calls)
	}
	if n := w.step(t0.Add(10*time.Minute), phoneDeaf(t0), r.revive); len(n) != 0 || r.calls != 1 {
		t.Fatalf("at 10 minutes: %+v, %d restarts", n, r.calls)
	}
	if n := w.step(t0.Add(11*time.Minute), phoneDeaf(t0), r.revive); len(n) != 0 || r.calls != 1 {
		t.Fatalf("while waiting for a push: %+v, %d restarts", n, r.calls)
	}
	n := w.step(t0.Add(12*time.Minute), nil, r.revive)
	if len(n) != 1 || n[0].deaf || !strings.Contains(n[0].text, "restarted its push app and it gets them again") {
		t.Fatalf("after it worked: %+v", n)
	}
}

func TestPushWatchSaysWhenARestartDidNotHelp(t *testing.T) {
	w, r, t0 := newPushWatch(), &reviveLog{}, time.Date(2026, 12, 11, 3, 17, 0, 0, time.Local)
	w.step(t0.Add(10*time.Minute), phoneDeaf(t0), r.revive)
	if n := w.step(t0.Add(19*time.Minute), phoneDeaf(t0), r.revive); len(n) != 0 {
		t.Fatalf("gave up before the wait: %+v", n)
	}
	n := w.step(t0.Add(20*time.Minute), phoneDeaf(t0), r.revive)
	if len(n) != 1 || !n[0].deaf || !strings.Contains(n[0].text, "restarted its push app at 03:27, and it still hears nothing") {
		t.Fatalf("restart didn't help: %+v", n)
	}
	if n := w.step(t0.Add(50*time.Minute), phoneDeaf(t0), r.revive); len(n) != 0 || r.calls != 1 {
		t.Fatalf("same spell, again: %+v, %d restarts", n, r.calls)
	}
	n = w.step(t0.Add(51*time.Minute), nil, r.revive)
	if len(n) != 1 || n[0].deaf || n[0].text != "resolved: phone hasn't received atc's notifications since 03:15: it gets them again." {
		t.Fatalf("heard at last: %+v", n)
	}
}

func TestPushWatchUnreachablePhoneIsToldAsBefore(t *testing.T) {
	w, r, t0 := newPushWatch(), &reviveLog{err: errors.New("the phone is not reachable over adb")}, time.Date(2026, 12, 11, 3, 17, 0, 0, time.Local)
	n := w.step(t0.Add(10*time.Minute), phoneDeaf(t0), r.revive)
	if len(n) != 1 || !n[0].deaf || !strings.Contains(n[0].text, "couldn't restart its push app (the phone is not reachable over adb)") || !strings.Contains(n[0].text, "since 03:15") {
		t.Fatalf("unreachable: %+v", n)
	}
	w.step(t0.Add(11*time.Minute), nil, r.revive)
	r.err = nil
	t1 := t0.Add(20 * time.Minute)
	w.step(t1.Add(10*time.Minute), phoneDeaf(t1), r.revive)
	if r.calls != 2 {
		t.Fatalf("a failed restart held back the next one: %d restarts", r.calls)
	}
}

func TestPushWatchRestartsAtMostOncePer30Minutes(t *testing.T) {
	w, r, t0 := newPushWatch(), &reviveLog{}, time.Date(2026, 12, 11, 3, 17, 0, 0, time.Local)
	w.step(t0.Add(10*time.Minute), phoneDeaf(t0), r.revive)
	w.step(t0.Add(11*time.Minute), nil, r.revive)

	t1 := t0.Add(15 * time.Minute)
	n := w.step(t1.Add(10*time.Minute), phoneDeaf(t1), r.revive)
	if r.calls != 1 || len(n) != 1 || !n[0].deaf || !strings.Contains(n[0].text, "already") {
		t.Fatalf("second spell 25 minutes after a restart: %+v, %d restarts", n, r.calls)
	}
	w.step(t1.Add(11*time.Minute), nil, r.revive)

	t2 := t0.Add(35 * time.Minute)
	if n := w.step(t2.Add(10*time.Minute), phoneDeaf(t2), r.revive); r.calls != 2 || len(n) != 0 {
		t.Fatalf("a spell 35 minutes after the last restart: %+v, %d restarts", n, r.calls)
	}
}

func TestRunReviverPassesTheNameAndItsReason(t *testing.T) {
	dir := t.TempDir()
	cmd := dir + "/revive"
	os.WriteFile(cmd, []byte("#!/bin/sh\necho trying $1\n[ \"$1\" = ok ] && exit 0\necho \"no phone is a $1\"\nexit 1\n"), 0o755)
	if err := runReviver(cmd, "ok"); err != nil {
		t.Fatalf("a restart that worked: %v", err)
	}
	if err := runReviver(cmd, "SM-X"); err == nil || err.Error() != "no phone is a SM-X" {
		t.Fatalf("its reason: %v", err)
	}
}
