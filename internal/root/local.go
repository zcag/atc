package root

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

// Progress is a request as the one who made it follows it.
type Progress struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Via      string   `json:"via,omitempty"`
	URL      string   `json:"url,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Out      []byte   `json:"out,omitempty"`
	Next     int      `json:"next"`
	Exit     int      `json:"exit"`
	Failed   string   `json:"failed,omitempty"`
	// Quiet is a request that shows on their phone without a push, since they left it unanswered several times.
	Quiet bool `json:"quiet,omitempty"`
}

type peerKey struct{}

// ListenLocal opens the socket agents ask on. Anyone may connect; who they are decides what they get.
func (s *Service) ListenLocal() (net.Listener, error) {
	if err := os.Remove(s.c.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", s.c.Socket)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(s.c.Socket, 0o666)
}

func (s *Service) ServeLocal(l net.Listener) error {
	srv := &http.Server{Handler: s.local(), ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			uid, err := peer(c)
			if err != nil {
				log.Printf("who is asking: %v", err)
				return ctx
			}
			return context.WithValue(ctx, peerKey{}, uid)
		}}
	return srv.Serve(l)
}

func (s *Service) local() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ask", func(w http.ResponseWriter, q *http.Request) {
		var a Ask
		if err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 2*maxBytes)).Decode(&a); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r, err := s.ask(a)
		var no refusal
		switch {
		case errors.As(err, &no):
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		p := s.progress(r, 0)
		s.mu.Unlock()
		p.Out, p.Next = nil, 0
		reply(w, p)
	})
	mux.HandleFunc("GET /requests/{id}", func(w http.ResponseWriter, q *http.Request) {
		after, _ := strconv.Atoi(q.URL.Query().Get("after"))
		seen := q.URL.Query().Get("state")
		stop := time.After(25 * time.Second)
		for {
			s.mu.Lock()
			s.sweep()
			r := s.reqs[q.PathValue("id")]
			if r == nil {
				s.mu.Unlock()
				http.Error(w, "no such request", http.StatusNotFound)
				return
			}
			p, change := s.progress(r, after), r.change
			s.mu.Unlock()
			if len(p.Out) > 0 || p.State != seen {
				reply(w, p)
				return
			}
			select {
			case <-change:
			case <-time.After(2 * time.Second):
			case <-stop:
				reply(w, p)
				return
			case <-q.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, q *http.Request) {
		o, err := s.owner()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, map[string]int{"passkeys": len(o.Creds)})
	})
	mux.HandleFunc("GET /rules", func(w http.ResponseWriter, q *http.Request) {
		rules, err := readRules(s.rulesPath())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, rules)
	})
	mux.HandleFunc("POST /enroll", func(w http.ResponseWriter, q *http.Request) {
		if q.Context().Value(peerKey{}) != uint32(0) {
			http.Error(w, "only root can add a device that approves: sudo atc-root enroll", http.StatusForbidden)
			return
		}
		reply(w, map[string]string{"url": s.openEnroll()})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if uid, ok := q.Context().Value(peerKey{}).(uint32); !ok || (uid != s.c.UID && uid != 0) {
			http.Error(w, "this machine takes requests from one user, and you are another", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, q)
	})
}

// progress is what the asker may see. The caller holds the lock.
func (s *Service) progress(r *request, after int) Progress {
	p := Progress{ID: r.ID, State: r.State, Via: r.Via, Warnings: r.Warnings, Exit: r.Exit, Failed: r.Failed, Quiet: r.quiet()}
	if r.Code != "" {
		p.URL = s.link(r)
	}
	after = min(max(after, 0), len(r.out))
	p.Out, p.Next = append([]byte(nil), r.out[after:]...), len(r.out)
	return p
}
