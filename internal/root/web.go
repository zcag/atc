package root

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"
)

//go:embed page.html page.css page.js
var pageFiles embed.FS

var page = template.Must(template.New("page.html").Funcs(template.FuncMap{"lines": lines}).ParseFS(pageFiles, "page.html"))

type row struct {
	N    int
	Text string
	Kind string
}

func lines(v view) []row {
	var out []row
	for i, l := range strings.Split(strings.TrimRight(v.Text, "\n"), "\n") {
		x := row{N: i + 1, Text: l}
		if v.Kind == "diff" {
			switch {
			case strings.HasPrefix(l, "+"):
				x.Kind = "ins"
			case strings.HasPrefix(l, "-"):
				x.Kind = "del"
			}
		}
		out = append(out, x)
	}
	return out
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

type shown struct {
	Machine, Who, Why, State, Via, Cwd string
	Steps                              []view
	Warnings                           []string
	Exit                               int
	Hour, Enroll                       bool
	Until, Seen                        string
	Late                               bool
}

// Web is the approval page. It is open to whoever can reach it and has a request's link: reading needs nothing, a no
// needs nothing, and a yes needs the passkey.
func (s *Service) Web() http.Handler {
	mux := http.NewServeMux()
	for _, f := range []string{"page.css", "page.js"} {
		mux.HandleFunc("GET /"+f, func(w http.ResponseWriter, q *http.Request) { http.ServeFileFS(w, q, pageFiles, f) })
	}
	mux.HandleFunc("GET /r/{code}", s.withRequest(func(w http.ResponseWriter, q *http.Request, r *request) {
		if err := s.refresh(r); err != nil {
			log.Printf("looking again at %s: %v", r.ID, err)
		}
		s.mu.Lock()
		v := shown{Machine: s.c.Name, Who: Visible(r.Who), Why: Visible(r.Why), State: r.State, Via: r.Via, Cwd: Visible(r.Cwd), Steps: r.Views, Warnings: r.Warnings, Exit: r.Exit,
			Hour: len(r.Warnings) == 0, Until: r.At.Add(askTTL).Format("15:04"), Seen: r.seen(), Late: r.State == Expired}
		s.mu.Unlock()
		s.render(w, v)
	}))
	mux.HandleFunc("GET /r/{code}/state", s.withRequest(func(w http.ResponseWriter, q *http.Request, r *request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, map[string]any{"state": r.State, "exit": r.Exit, "failed": r.Failed})
	}))
	mux.HandleFunc("POST /r/{code}/deny", s.withRequest(func(w http.ResponseWriter, q *http.Request, r *request) {
		answer(w, s.decide(r.ID, "", false, false))
	}))
	mux.HandleFunc("POST /r/{code}/sign", s.withRequest(func(w http.ResponseWriter, q *http.Request, r *request) {
		opts, err := s.beginSign(r, q.URL.Query().Get("seen"), q.URL.Query().Get("hour") == "1")
		if err != nil {
			answer(w, err)
			return
		}
		reply(w, opts)
	}))
	mux.HandleFunc("POST /r/{code}/approve", s.withRequest(func(w http.ResponseWriter, q *http.Request, r *request) {
		err := s.finishSign(r.ID, q)
		if err != nil {
			log.Printf("refused an approval of %s from %s: %v", r.ID, q.RemoteAddr, err)
		}
		answer(w, err)
	}))
	enroll := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, q *http.Request) {
			if !s.enrollOpen(q.PathValue("code")) {
				http.Error(w, "This link is used or too old. Run: sudo atc-root enroll", http.StatusNotFound)
				return
			}
			h(w, q)
		}
	}
	mux.HandleFunc("GET /enroll/{code}", enroll(func(w http.ResponseWriter, q *http.Request) { s.render(w, shown{Machine: s.c.Name, Enroll: true}) }))
	mux.HandleFunc("POST /enroll/{code}/sign", enroll(func(w http.ResponseWriter, q *http.Request) {
		opts, err := s.beginEnroll()
		if err != nil {
			answer(w, err)
			return
		}
		reply(w, opts)
	}))
	mux.HandleFunc("POST /enroll/{code}/approve", enroll(func(w http.ResponseWriter, q *http.Request) { answer(w, s.finishEnroll(q)) }))
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if q.Host != s.c.host() {
			http.Error(w, "not here", http.StatusMisdirectedRequest)
			return
		}
		if o := q.Header.Get("Origin"); q.Method == "POST" && o != "" && o != s.c.Origin {
			http.Error(w, "not from here", http.StatusForbidden)
			return
		}
		q.Body = http.MaxBytesReader(w, q.Body, 64<<10)
		mux.ServeHTTP(w, q)
	})
}

func (s *Service) withRequest(h func(http.ResponseWriter, *http.Request, *request)) http.HandlerFunc {
	return func(w http.ResponseWriter, q *http.Request) {
		code := q.PathValue("code")
		s.mu.Lock()
		s.sweep()
		var r *request
		for _, x := range s.reqs {
			if x.Code != "" && same(x.Code, code) {
				r = x
			}
		}
		s.mu.Unlock()
		if r == nil {
			http.Error(w, "That request is over, or never was.", http.StatusNotFound)
			return
		}
		h(w, q, r)
	}
}

func (s *Service) render(w http.ResponseWriter, v shown) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Execute(w, v); err != nil {
		log.Print(err)
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func answer(w http.ResponseWriter, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Tick expires what nobody answered, for the log and the phone; nothing depends on it for safety.
func (s *Service) Tick(every time.Duration) {
	for range time.Tick(every) {
		s.mu.Lock()
		s.sweep()
		s.mu.Unlock()
	}
}
