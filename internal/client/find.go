package client

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zcag/atc/internal/sessions"
)

func (c *Client) Find(q string, withPast bool) (sessions.Session, error) {
	return c.find(q, withPast, c.Live)
}

// FindRecent is Find on the server's last poll: for naming a session, not acting on it.
func (c *Client) FindRecent(q string) (sessions.Session, error) { return c.find(q, true, c.Recent) }

func (c *Client) find(q string, withPast bool, live func() ([]sessions.Session, error)) (sessions.Session, error) {
	pool, err := live()
	if err != nil {
		return sessions.Session{}, err
	}
	if x, err := Resolve(q, pool); err == nil || !withPast {
		return x, err
	}
	past, err := c.History(historyQuery(q), "", 0)
	if err != nil {
		return sessions.Session{}, err
	}
	return Resolve(q, append(pool, past...))
}

func historyQuery(q string) string {
	if _, err := strconv.Atoi(q); err == nil && len(q) < 4 || strings.HasPrefix(q, "@") {
		return ""
	}
	return q
}

func Resolve(q string, pool []sessions.Session) (sessions.Session, error) {
	if n, err := strconv.Atoi(q); err == nil && n >= 1 && n <= len(pool) && len(q) < 4 {
		return pool[n-1], nil
	}
	if agent, ok := strings.CutPrefix(q, "@"); ok {
		var cur *sessions.Session
		for i, s := range pool {
			if s.Agent == agent && (cur == nil || s.Last().After(cur.Last())) {
				cur = &pool[i]
			}
		}
		if cur == nil {
			return sessions.Session{}, fmt.Errorf("agent %s has no conversation yet; atc send @%s starts one", agent, agent)
		}
		return *cur, nil
	}
	var hits []sessions.Session
	seen := map[string]bool{}
	for _, pass := range []func(sessions.Session) bool{
		func(s sessions.Session) bool { return s.ID == q || s.SessionID == q },
		func(s sessions.Session) bool { return strings.HasPrefix(s.SessionID, q) },
		func(s sessions.Session) bool { return strings.EqualFold(s.Title, q) },
		func(s sessions.Session) bool { return strings.Contains(strings.ToLower(s.Title), strings.ToLower(q)) },
	} {
		for _, s := range pool {
			if pass(s) && !seen[s.SessionID] {
				seen[s.SessionID] = true
				hits = append(hits, s)
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	switch len(hits) {
	case 0:
		return sessions.Session{}, fmt.Errorf("no session matches %q", q)
	case 1:
		return hits[0], nil
	}
	msg := fmt.Sprintf("%q matches %d sessions:", q, len(hits))
	for _, h := range hits[:min(len(hits), 8)] {
		msg += "\n  " + h.SessionID[:8] + "  " + h.Title
	}
	return sessions.Session{}, fmt.Errorf("%s", msg)
}
