package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/opencode"
	"github.com/zcag/atc/internal/rootask"
	"github.com/zcag/atc/internal/sessions"
)

func TestRootAskNeedsTheUserAndOnlyTheirPageSaysYes(t *testing.T) {
	var denied []string
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { denied = append(denied, r.Method+" "+r.URL.Path) }))
	defer page.Close()
	s := &Server{kick: make(chan struct{}, 1)}
	told := rootask.Told{ID: "1", Machine: "box", State: rootask.Waiting, URL: page.URL + "/r/x", Session: "s1", Steps: []string{"systemctl stop a", "systemctl start a"}, Expires: time.Now().Add(time.Minute)}
	if _, fresh := s.roots.put(told); !fresh {
		t.Fatal("not new")
	}
	list := []sessions.Session{{SessionID: "s1", State: sessions.Working}, {SessionID: "s2", State: sessions.Working}}
	s.roots.attach(list)
	if list[1].State != sessions.Working || list[0].State != sessions.NeedsYou || list[0].Activity != "Wants root on box: systemctl stop a; systemctl start a" {
		t.Fatalf("%+v", list)
	}
	if a := pushAsk(list[0]); a.Open != told.URL || a.Tool != "root on box" {
		t.Errorf("%+v", a)
	}
	never := func(sessions.Session) bool { return false }
	if now, later := alerts(map[string]string{"s1": sessions.Working}, list, never, never); len(now)+len(later) != 0 {
		t.Error("pushed twice: as the session's ask and as the request")
	}
	if m := rootPush(told); m.Tag != "root-1" || m.Ask.Open != told.URL || m.Ask.SID != "s1" {
		t.Errorf("%+v", m)
	}
	asked := []sessions.Session{{SessionID: "s1", State: sessions.NeedsYou, Asks: []opencode.Ask{{ID: "claude"}}}}
	if s.roots.attach(asked); len(asked[0].Asks) != 1 || asked[0].Asks[0].ID != "claude" {
		t.Error("hid the session's own question")
	}
	for _, a := range []opencode.Answer{{Reply: "once"}, {Reply: "always"}, {}} {
		if err := s.answerRoot(context.Background(), "root-1", a); err == nil || len(denied) != 0 {
			t.Errorf("atc took %+v for an answer", a)
		}
	}
	if err := s.answerRoot(context.Background(), "root-1", opencode.Answer{Reject: true}); err != nil || strings.Join(denied, ",") != "POST /r/x/deny" {
		t.Error(err, denied)
	}
	shell := rootask.Told{ID: "9", Machine: "box", State: rootask.Waiting, URL: told.URL, Expires: time.Now().Add(time.Minute)}
	s.roots.put(shell)
	if l := s.roots.loose(list); len(l) != 1 || l[0].ID != "9" {
		t.Errorf("only the one no session shows: %+v", l)
	}
	list = []sessions.Session{{SessionID: "s1", State: sessions.Working}}
	s.roots.put(told)
	s.roots.attach(list)
	if list[0].State != sessions.Working {
		t.Error("a late word brought an answered one back")
	}
	told.ID, told.Expires = "2", time.Now().Add(-time.Second)
	s.roots.put(told)
	if s.roots.attach(list); list[0].State != sessions.Working {
		t.Error("an expired one still asks")
	}
}

func TestRootAskThatRanOutOfTime(t *testing.T) {
	s := &Server{kick: make(chan struct{}, 1), StateDir: t.TempDir()}
	s.roots.save = func(v any) error { return s.savePref(rootAsksFile, v) }
	end := time.Now().Add(-time.Minute)
	told := rootask.Told{ID: "1", Machine: "box", State: rootask.Waiting, URL: "https://box/r/x", Session: "s1", Expires: end}
	with := func(state string, f func(*rootask.Told)) rootask.Told {
		x := told
		x.State = state
		if f != nil {
			f(&x)
		}
		return x
	}
	s.roots.put(told)
	ran := with(rootask.Expired, func(x *rootask.Told) { x.Until = time.Now().Add(time.Hour) })
	if news, fresh := s.roots.put(ran); !news || fresh {
		t.Error("expiry:", news, fresh)
	}
	list := []sessions.Session{{SessionID: "s1", State: sessions.Working}}
	s.roots.attach(list)
	if l := s.roots.loose(list); list[0].State != sessions.Working || len(l) != 1 || l[0].State != rootask.Expired {
		t.Errorf("%+v %+v", list, l)
	}
	if _, ok := s.roots.open("1"); !ok {
		t.Error("can't be denied any more")
	}
	kept := rootAsks{}
	s.loadPref(rootAsksFile, &kept.m)
	if len(kept.loose(nil)) != 1 {
		t.Error("a restart of atc loses it")
	}
	again := with(rootask.Waiting, func(x *rootask.Told) { x.Expires = time.Now().Add(time.Minute) })
	if _, fresh := s.roots.put(again); !fresh {
		t.Error("asked again, it does not reach the phone")
	}
	if news, _ := s.roots.put(ran); news {
		t.Error("late word of the first time ended the second")
	}
	s.roots.put(with(rootask.Done, func(x *rootask.Told) { x.Expires = again.Expires }))
	if news, _ := s.roots.put(with(rootask.Running, func(x *rootask.Told) { x.Expires = again.Expires })); news || len(s.roots.loose(nil)) != 0 {
		t.Error("done, then running")
	}
	old := rootask.Told{ID: "2", Machine: "box", State: rootask.Expired, Expires: end}
	if s.roots.put(old); len(s.roots.loose(nil)) != 0 {
		t.Error("offers one its service can't approve any more")
	}
}
