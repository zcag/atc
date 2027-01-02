package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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

const (
	rootAskID    = "root-"
	rootAsksFile = "root-asks.json"
)

// rootAsks are the requests for root that wait on the user. atc shows them and leads to the approval page of the
// machine's root service; only that page, with the user's passkey, can say yes.
type rootAsks struct {
	mu sync.Mutex
	m  map[string]rootask.Told
	// save keeps them over a restart of atc: the services that asked don't say them twice.
	save func(any) error
}

var rootStep = map[string]int{rootask.Waiting: 0, rootask.Expired: 1, rootask.Running: 2, rootask.Done: 3}

// supersedes says t is later news than was. Word arrives out of order, and a request asked again waits anew with a later end.
func supersedes(t, was rootask.Told) bool {
	if !t.Expires.Equal(was.Expires) {
		return t.Expires.After(was.Expires)
	}
	step := func(x rootask.Told) int {
		if n, ok := rootStep[x.State]; ok {
			return n
		}
		return len(rootStep)
	}
	return step(t) > step(was)
}

// late is a request nobody answered in time that can still be approved on its page.
func late(t rootask.Told) bool { return t.State == rootask.Expired && time.Now().Before(t.Until) }

func waits(t rootask.Told) bool { return t.State == rootask.Waiting && time.Now().Before(t.Expires) }

// put takes word of a request: news when it says something new, fresh when it now waits for the user.
func (a *rootAsks) put(t rootask.Told) (news, fresh bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]rootask.Told{}
	}
	for id, x := range a.m {
		if time.Since(x.Expires) > time.Hour && !late(x) {
			delete(a.m, id)
		}
	}
	if was, known := a.m[t.ID]; known && !supersedes(t, was) {
		return false, false
	}
	a.m[t.ID] = t
	if a.save != nil {
		if err := a.save(a.m); err != nil {
			log.Printf("root requests: %v", err)
		}
	}
	return true, t.State == rootask.Waiting
}

// open is a request the user can still answer.
func (a *rootAsks) open(id string) (rootask.Told, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.m[id]
	return t, ok && (waits(t) || late(t))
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
		if t.Session == "" || !waits(t) {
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

// loose are the requests no session in list shows: a waiting one from a plain shell, and those that ran out of time.
func (a *rootAsks) loose(list []sessions.Session) []rootask.Told {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []rootask.Told{}
	for _, t := range a.m {
		if late(t) {
			out = append(out, t)
		}
		if waits(t) && !slices.ContainsFunc(list, func(x sessions.Session) bool {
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
	news, fresh := s.roots.put(t)
	w.WriteHeader(http.StatusNoContent)
	if !news {
		return
	}
	s.refresh()
	if t.Late && t.State == rootask.Done && t.Session != "" {
		s.spawn(func(ctx context.Context) { s.tellLateRoot(ctx, t) })
	}
	tag := rootAskID + t.ID
	if s.Push == nil || late(t) {
		return
	}
	if t.State != rootask.Waiting {
		go s.Push.Clear([]string{tag})
		return
	}
	if !fresh || t.Quiet {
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

// tellLateRoot tells the session that asked how its request ended: it stopped waiting when the time ran out.
func (s *Server) tellLateRoot(ctx context.Context, t rootask.Told) {
	if err := s.sendSession(ctx, t.Session, lateRootText(t)); err != nil {
		log.Printf("root: telling %s that %s ran late: %v", t.Session, t.ID, err)
	}
}

func lateRootText(t rootask.Told) string {
	return fmt.Sprintf("[atc: your root request on %s that ran out of time at %s (%s) has now been approved by the user on their phone, and it ran: exit %d. Don't ask for it again. Its output, on %s: atc-root wait %s]",
		t.Machine, t.Expires.Local().Format("15:04"), cmp.Or(clip(t.Why, 200), clip(strings.Join(t.Steps, "; "), 200)), t.Exit, t.Machine, t.ID)
}

// answerRoot passes on a no. A yes is not atc's to give.
func (s *Server) answerRoot(ctx context.Context, id string, a opencode.Answer) error {
	t, ok := s.roots.open(strings.TrimPrefix(id, rootAskID))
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
	t.State = rootask.Denied
	s.roots.put(t)
	s.refresh()
	return nil
}
