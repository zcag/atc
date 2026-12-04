package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/settings"
)

func compactAt() int { return settings.CompactAt(os.Getenv(settings.CompactAtKey)) }

// compact types /compact into a session waiting on you, with what to focus on if given, so Claude Code sums the
// conversation up into a small context of its own: the same session, title and terminal, the whole transcript kept.
func (s *Server) compact(w http.ResponseWriter, r *http.Request) {
	var req struct{ Focus string }
	json.NewDecoder(r.Body).Decode(&req)
	id := r.PathValue("id")
	if s.M.OpenCode(id) || s.linkOf(id) != nil {
		http.Error(w, "only a Claude Code session can be compacted", http.StatusBadRequest)
		return
	}
	live, err := s.M.Live(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	i := -1
	for j, x := range live {
		if x.ID == id {
			i = j
		}
	}
	if i < 0 || !live[i].Attachable {
		http.Error(w, "it isn't running; resume it first", http.StatusNotFound)
		return
	}
	x := live[i]
	if why := compactBlocked(x, s.Term.TypedSince(id, x.Last())); why != "" {
		http.Error(w, why, http.StatusConflict)
		return
	}
	cmd := strings.TrimSpace("/compact " + strings.Join(strings.Fields(req.Focus), " "))
	log.Printf("compact %s: %dk context, %q", id, x.Context/1000, cmd)
	s.done(w, id, s.Term.Send(context.WithoutCancel(r.Context()), id, cmd))
}

func compactBlocked(x sessions.Session, typed bool) string {
	switch {
	case x.State == sessions.Working:
		return "It is working; compact it once its turn is over."
	case x.State != sessions.YourTurn:
		return "It is waiting on you; answer it first."
	case typed:
		return "Something is typed into its input box; send or clear it first."
	}
	return ""
}
