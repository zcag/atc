package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zcag/atc/internal/client"
	"github.com/zcag/atc/internal/sessions"
	"github.com/zcag/atc/internal/whatsapp"
)

// A callee is someone the phone line calls who is not a guest. Their number is answered for one conversation: from the
// call out until a call with them ends properly and the guests' conversation closes it (atc dial done), so a
// missed or dropped call can be called back. What the call is about lives in ~/guests/<name>/call.md, which the
// talker hands the guests' conversation on every call with them; a guest dialed gets one too.
type dialer struct {
	guests, callees *whatsapp.Guests
	dir             string
	line            func(ctx context.Context, body map[string]string) error
	now             func() time.Time
}

type DialReq struct {
	To, Name, Called, Reason, Brief, Via, From string
}

type openCall struct {
	Name   string `json:"name"`
	Number string `json:"number"`
	Guest  bool   `json:"guest"`
	Brief  string `json:"brief"`
}

var digitsOnly = regexp.MustCompile(`\D`)

func (s *Server) dialer() *dialer {
	cfg := client.ConfigDir()
	return &dialer{
		guests: &whatsapp.Guests{Path: filepath.Join(cfg, "guests")},
		callees: &whatsapp.Guests{Path: filepath.Join(cfg, "callees"),
			Header: "# people atc called, answered until a call with them ends properly: name number [what they are called] (atc dial)"},
		dir:  sessions.GuestsDir(),
		now:  time.Now,
		line: s.dialLine,
	}
}

func (s *Server) dialLine(ctx context.Context, body map[string]string) error {
	if s.CallLine == "" {
		return fmt.Errorf("atc on %s has no call line (ATC_CALL_LINE)", s.Host)
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", s.CallLine+"/dial", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var r struct{ Event, Error string }
	json.NewDecoder(resp.Body).Decode(&r)
	if resp.StatusCode >= 300 || r.Event == "error" {
		return fmt.Errorf("call line: %s %s", resp.Status, r.Error)
	}
	return nil
}

func tail10(num string) string {
	d := digitsOnly.ReplaceAllString(num, "")
	return d[max(0, len(d)-10):]
}

func findNumber(list map[string]string, num string) (string, bool) {
	for n, x := range list {
		if tail10(x) == tail10(num) {
			return n, true
		}
	}
	return "", false
}

func (d *dialer) brief(name string) string { return filepath.Join(d.dir, name, "call.md") }

// Dial resolves who is called, opens their conversation and has the line ring them.
func (d *dialer) Dial(ctx context.Context, r DialReq) (string, error) {
	to := strings.TrimSpace(r.To)
	if strings.TrimSpace(r.Reason) == "" {
		return "", errors.New("say why: --reason")
	}
	guests, callees := d.guests.List(), d.callees.List()
	name, num, guest := strings.ToLower(strings.TrimSpace(r.Name)), "", false
	if n, ok := guests[strings.ToLower(to)]; ok {
		name, num, guest = strings.ToLower(to), n, true
	} else if n, ok := callees[strings.ToLower(to)]; ok {
		name, num = strings.ToLower(to), n
	} else {
		num = strings.TrimPrefix(strings.Join(strings.Fields(to), ""), "+")
		if g, ok := findNumber(guests, num); ok {
			name, guest = g, true
		} else if c, ok := findNumber(callees, num); ok {
			name = c
		} else if name == "" {
			return "", errors.New("someone new needs a name: --name, lowercase, which their notes go under")
		} else if _, taken := guests[name]; taken {
			return "", fmt.Errorf("%s is a guest with another number; pick another name", name)
		}
	}
	added := false
	if !guest {
		if _, ok := callees[name]; !ok {
			if err := d.callees.Add(name, num); err != nil {
				return "", err
			}
			added = true
		}
		if r.Called != "" {
			d.callees.Call(name, r.Called)
		}
	}
	path := d.brief(name)
	os.MkdirAll(filepath.Dir(path), 0o755)
	earlier, _ := os.ReadFile(path)
	now := d.now()
	var b strings.Builder
	fmt.Fprintf(&b, "# Call to %s (+%s)\n\nPlaced %s, asked by: %s\nReason: %s\n", name, num, now.Format("2006-01-02 15:04"), cmp.Or(strings.TrimSpace(r.From), "not said"), strings.TrimSpace(r.Reason))
	if brief := strings.TrimSpace(r.Brief); brief != "" {
		b.WriteString("\n" + brief + "\n")
	}
	if len(earlier) > 0 {
		b.WriteString("\n## An earlier call to them, still open\n\n" + strings.TrimSpace(string(earlier)) + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	body := map[string]string{"number": "+" + num, "guest": name, "reason": strings.TrimSpace(r.Reason)}
	if r.Via == "whatsapp" {
		body["via"] = "whatsapp"
	}
	if err := d.line(ctx, body); err != nil {
		if added {
			d.callees.Remove(name)
		}
		if len(earlier) > 0 {
			os.WriteFile(path, earlier, 0o644)
		} else {
			os.Remove(path)
		}
		return "", err
	}
	log.Printf("dial: calling %s (guest %v): %s", name, guest, r.Reason)
	return name, nil
}

// Done closes a conversation that ended properly: a callee's number rings out again, and the brief is kept in
// calls/ beside their notes.
func (d *dialer) Done(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	_, callee := d.callees.List()[name]
	path := d.brief(name)
	_, err := os.Stat(path)
	if !callee && err != nil {
		return fmt.Errorf("no open call with %s", name)
	}
	if callee {
		if err := d.callees.Remove(name); err != nil {
			return err
		}
	}
	if err == nil {
		kept := filepath.Join(d.dir, name, "calls", d.now().Format("2006-01-02-1504")+".md")
		os.MkdirAll(filepath.Dir(kept), 0o755)
		if err := os.Rename(path, kept); err != nil {
			return err
		}
	}
	log.Printf("dial: %s done", name)
	return nil
}

// Open is every conversation still open: each callee, and each guest with a brief.
func (d *dialer) Open() []openCall {
	var out []openCall
	for name, num := range d.callees.List() {
		out = append(out, openCall{Name: name, Number: num, Brief: d.brief(name)})
	}
	for name, num := range d.guests.List() {
		if _, err := os.Stat(d.brief(name)); err == nil {
			out = append(out, openCall{Name: name, Number: num, Guest: true, Brief: d.brief(name)})
		}
	}
	slices.SortFunc(out, func(a, b openCall) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (s *Server) dial(w http.ResponseWriter, r *http.Request) {
	d := s.dialer()
	if r.Method == "GET" {
		reply(w, d.Open())
		return
	}
	var in struct {
		DialReq
		Op string
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if in.Op == "done" {
		if err := d.Done(in.Name); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply(w, map[string]string{"name": in.Name})
		return
	}
	name, err := d.Dial(r.Context(), in.DialReq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	reply(w, map[string]string{"name": name, "brief": d.brief(name)})
}
