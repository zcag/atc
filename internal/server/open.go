package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zcag/atc/internal/browser"
	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/pages"
	"github.com/zcag/atc/internal/push"
)

// browserTabs stands where a page's name does for a session's tabs in the shared browser, as in the web UI.
const browserTabs = "browser"

// mayOpen is who may put something on the phone's screen: the assistant, and the agent the user's call is with
// while it is with them.
func (s *Server) mayOpen(w http.ResponseWriter, r *http.Request) bool {
	sid := s.fullID(r.PathValue("sid"))
	if sid != "" && (sid == s.hubSID() || s.hasCall(r.Context(), sid)) {
		return true
	}
	http.Error(w, "only the assistant, or an agent while the user's call is with it, opens things on the phone's screen", http.StatusForbidden)
	return false
}

// hasCall asks the hub each time: an agent's line stays open after the call has moved on from it.
func (s *Server) hasCall(ctx context.Context, sid string) bool {
	if s.Hub == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	st, err := s.Hub.Status(ctx)
	if err != nil || st.OnLine == "" {
		return false
	}
	lines, err := s.Hub.Lines(ctx)
	if err != nil {
		return false
	}
	for _, l := range lines {
		if l.Name == st.OnLine {
			return l.Session == sid
		}
	}
	return false
}

func (s *Server) pushOpen(m push.Message, owner string) {
	if s.Push != nil {
		m.Open = true
		m.Title, m.Bay = s.pushHead(owner)
		go s.Push.Send(m)
	}
}

func showing(p pages.Page, link string) push.Message {
	return push.Message{Tag: p.Session + "/" + p.Name, URL: link, Body: "Showing you " + cmp.Or(p.Title, p.Name) + prefixed(": ", p.Note)}
}

// openOnPhone puts a page, a session, one of its browser tabs or a link on the phone's screen.
func (s *Server) openOnPhone(w http.ResponseWriter, r *http.Request) {
	var req struct{ Session, Name, At, URL string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" && req.Session == "" && req.URL == "" {
		http.Error(w, "what to open: {session, name, at}, {session} or {url}", http.StatusBadRequest)
		return
	}
	if !s.mayOpen(w, r) {
		return
	}
	caller := r.PathValue("sid")
	sid := s.fullID(cmp.Or(req.Session, caller))
	if fromAgent(r) && claude.Private(sid) {
		http.Error(w, "no such session", http.StatusNotFound)
		return
	}
	var m push.Message
	owner := caller
	switch {
	case req.URL != "":
		link, host, err := s.phoneLink(req.URL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m = push.Message{Tag: "open/" + req.URL, URL: link, Body: "Open " + host}
	case req.Name == "":
		owner = sid
		m = push.Message{Tag: sid + "/open", URL: "/#/s/" + url.PathEscape(sid), Body: "Open the session"}
	case req.Name == browserTabs:
		t, err := s.tabOf(r.Context(), sid, req.At)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		owner = sid
		m = push.Message{Tag: sid + "/" + browserTabs, URL: "/#/p/" + url.PathEscape(sid) + "/" + browserTabs + "#" + t.ID, Body: "Open the browser tab " + cmp.Or(t.Title, t.URL)}
		s.refresh()
	default:
		owner = s.owner(sid)
		p, ok := s.Pages.Get(owner, req.Name)
		if !ok {
			http.Error(w, "no page "+req.Name+" of "+owner+" on "+s.Host, http.StatusNotFound)
			return
		}
		ref, err := pages.Ref(p.Name, strings.TrimPrefix(req.At, "#"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m = showing(p, s.aloneLink(owner, ref))
	}
	if s.Push == nil || s.Push.Count() == 0 {
		http.Error(w, "atc on "+s.Host+" has no phone to push to", http.StatusServiceUnavailable)
		return
	}
	s.pushOpen(m, owner)
	reply(w, map[string]string{"ok": "opened", "link": m.URL})
}

// phoneLink is the atc path that shows a link on the phone: atc's own links as they are, any other through a page
// that hands it to the phone's browser. In atc's WebView it would replace atc, with the call's bar in it, and have
// none of the user's logins; the call itself runs in the app's foreground service, which goes on behind the browser.
// The time in it makes a second ask for the same link open it again.
func (s *Server) phoneLink(raw string) (link, host string, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return "", "", badf("a link starts with http:// or https://")
	}
	if own, err := url.Parse(s.PublicURL); err == nil && own.Host != "" && own.Host == u.Host {
		u.Scheme, u.Host, u.User = "", "", nil
		return "/" + strings.TrimLeft(u.String(), "/"), own.Host, nil
	}
	return "/#/link/" + strconv.FormatInt(time.Now().UnixMilli(), 36) + "/" + url.PathEscape(raw), u.Host, nil
}

// tabOf is the session's newest tab, or its newest with words in its title or address.
func (s *Server) tabOf(ctx context.Context, sid, words string) (browser.Tab, error) {
	if s.Browser == nil {
		return browser.Tab{}, badf("%s has no browser for sessions (ATC_BROWSER)", s.Host)
	}
	all, err := s.Browser.Tabs(ctx)
	if err != nil {
		return browser.Tab{}, err
	}
	words = strings.ToLower(words)
	var hit browser.Tab
	for _, t := range all[sid] {
		if strings.Contains(strings.ToLower(t.Title+" "+t.URL), words) && (hit.ID == "" || t.Opened.After(hit.Opened)) {
			hit = t
		}
	}
	if hit.ID == "" {
		return hit, badf("that session has no tab%s in the shared browser", prefixed(" matching ", words))
	}
	return hit, nil
}
