package server

import (
	"net/http"
	"slices"

	"github.com/zcag/atc/internal/claude"
	"github.com/zcag/atc/internal/sessions"
)

type hiddenAccounts struct {
	Names []string `json:"names"`
	Last  []string `json:"last"`
}

func (s *Server) hiddenAccts() hiddenAccounts {
	h := hiddenAccounts{Names: []string{}, Last: []string{}}
	s.loadPref("hidden.json", &h)
	return h
}

func (s *Server) getHidden(w http.ResponseWriter, r *http.Request) { reply(w, s.hiddenAccts()) }

func (s *Server) putHidden(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names []string `json:"names"`
	}
	if !decodeOr400(w, r, &req, "{names: [account]}", func() bool { return req.Names != nil && len(req.Names) <= 50 }) {
		return
	}
	h := hiddenAccounts{Names: []string{}, Last: []string{}}
	err := s.editPref("hidden.json", &h, func() {
		h.Names = req.Names
		if len(req.Names) > 0 {
			h.Last = req.Names
		}
	})
	if err != nil {
		fail(w, err)
		return
	}
	s.tell("hidden", h)
	s.refresh()
	reply(w, h)
}

func (s *Server) markHidden(list []sessions.Session) {
	names := s.hiddenAccts().Names
	for i := range list {
		p := list[i].Profile
		if p == "" && len(names) > 0 {
			p = claude.ProfileFor(list[i].Cwd).Name
		}
		list[i].Hidden = p != "" && slices.Contains(names, p)
	}
}
