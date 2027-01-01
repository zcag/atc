package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zcag/atc/internal/opencode"
	"github.com/zcag/atc/internal/push"
	"github.com/zcag/atc/internal/rootask"
	"github.com/zcag/atc/internal/sessions"
)

const rootAskID = "root-"

// rootAsks are the requests for root that wait on the user. atc shows them and leads to the approval page of the
// machine's root service; only that page, with the user's passkey, can say yes.
type rootAsks struct {
	mu sync.Mutex
	m  map[string]rootask.Told
}

func (a *rootAsks) put(t rootask.Told) (fresh bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]rootask.Told{}
	}
	for id, x := range a.m {
		if time.Since(x.Expires) > time.Hour {
			delete(a.m, id)
		}
	}
	was, known := a.m[t.ID]
	if known && was.State != rootask.Waiting {
		return false
	}
	a.m[t.ID] = t
	return !known && t.State == rootask.Waiting
}

func (a *rootAsks) waiting(id string) (rootask.Told, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.m[id]
	return t, ok && t.State == rootask.Waiting && time.Now().Before(t.Expires)
}

func rootAsk(t rootask.Told) opencode.Ask {
	a := opencode.Ask{ID: rootAskID + t.ID, SessionID: t.Session, Permission: "root on " + t.Machine, Patterns: []string{clip(strings.Join(t.Steps, "; "), 400)}, Open: t.URL}
	a.Key = a.Fingerprint()
	return a
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// attach makes a session that waits for root one that needs the user, unless it already asks them something itself.
func (a *rootAsks) attach(list []sessions.Session) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.m {
		if t.Session == "" || t.State != rootask.Waiting || time.Now().After(t.Expires) {
			continue
		}
		for i := range list {
			if x := &list[i]; x.SessionID == t.Session && len(x.Asks) == 0 {
				x.Asks = []opencode.Ask{rootAsk(t)}
				x.State, x.Activity = sessions.NeedsYou, x.Asks[0].Says()
			}
		}
	}
}

// loose are the waiting requests no session in list shows, such as one from a plain shell.
func (a *rootAsks) loose(list []sessions.Session) []rootask.Told {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []rootask.Told{}
	for _, t := range a.m {
		if t.State != rootask.Waiting || time.Now().After(t.Expires) {
			continue
		}
		if !slices.ContainsFunc(list, func(x sessions.Session) bool {
			return slices.ContainsFunc(x.Asks, func(k opencode.Ask) bool { return k.ID == rootAskID+t.ID })
		}) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b rootask.Told) int { return a.Expires.Compare(b.Expires) })
	return out
}

func (s *Server) postRootAsk(w http.ResponseWriter, r *http.Request) {
	var t rootask.Told
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&t); err != nil || t.ID == "" || t.Machine == "" {
		http.Error(w, "not a root request", http.StatusBadRequest)
		return
	}
	if u, err := url.Parse(t.URL); err != nil || u.Host == "" || u.Scheme != "https" && u.Hostname() != "localhost" {
		http.Error(w, "its page must be on https", http.StatusBadRequest)
		return
	}
	fresh := s.roots.put(t)
	s.refresh()
	w.WriteHeader(http.StatusNoContent)
	tag := rootAskID + t.ID
	if s.Push == nil {
		return
	}
	if t.State != rootask.Waiting {
		go s.Push.Clear([]string{tag})
		return
	}
	if !fresh {
		return
	}
	m := rootPush(t)
	if t.Session != "" {
		if title, bay := s.pushHead(t.Session); title != "atc" {
			m.Title, m.Bay, m.URL = m.Title+": "+title, bay, "/#/s/"+t.Session
		}
	}
	go s.pushAll([]push.Message{m}, true)
}

// rootPush goes out even while the user is in atc elsewhere: the request expires within minutes, and the passkey that
// answers it may only be on the phone.
func rootPush(t rootask.Told) push.Message {
	a := rootAsk(t)
	return push.Message{Title: "Root on " + t.Machine, Body: cmp.Or(t.Why, "An agent asks") + "\n" + a.Patterns[0], Tag: rootAskID + t.ID, URL: "/",
		Ask: &push.Ask{SID: cmp.Or(t.Session, "root"), ID: a.ID, Key: a.Key, Tool: a.Permission, Cmd: a.Patterns[0], Open: a.Open}}
}

// answerRoot passes on a no. A yes is not atc's to give.
func (s *Server) answerRoot(ctx context.Context, id string, a opencode.Answer) error {
	t, ok := s.roots.waiting(strings.TrimPrefix(id, rootAskID))
	if !ok {
		return errors.New("it no longer waits")
	}
	if !a.Reject {
		return errors.New("root is approved on its own page, with your fingerprint or screen lock: open it from atc")
	}
	q, err := http.NewRequestWithContext(ctx, "POST", t.URL+"/deny", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("%s", strings.TrimSpace(string(b)))
	}
	t.State = "denied"
	s.roots.put(t)
	s.refresh()
	return nil
}
