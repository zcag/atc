package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/zcag/atc/internal/push"
	"github.com/zcag/atc/internal/whatsapp"
)

const (
	// pushDeafAfter is how long a phone may leave a push unconfirmed before it counts as not hearing them.
	pushDeafAfter = 5 * time.Minute
	// With ATC_PUSH_REVIVER set, a phone deaf this long has its push app restarted, at most once per
	// pushReviveEvery, and gets pushReviveWait to hear one before the user is told it didn't help.
	pushReviveAfter = 10 * time.Minute
	pushReviveEvery = 30 * time.Minute
	pushReviveWait  = 10 * time.Minute
)

func (s *Server) pushHeard(w http.ResponseWriter, r *http.Request) {
	var in struct{ Endpoint string }
	json.NewDecoder(r.Body).Decode(&in)
	if s.Push != nil && in.Endpoint != "" {
		s.Push.Heard(in.Endpoint)
	}
	reply(w, map[string]bool{"ok": true})
}

// watchPushes tells the user, once, when a phone stops confirming pushes, and once more when it hears them
// again. It goes on WhatsApp when atc has it, since the pushes are what stopped (to the alerts group when
// ATC_WHATSAPP_ALERTS names one); the log and Settings always.
func (s *Server) watchPushes() {
	w := newPushWatch()
	var revive func(push.Deaf) error
	if cmd := os.Getenv("ATC_PUSH_REVIVER"); cmd != "" {
		revive = func(d push.Deaf) error { return runReviver(cmd, d.Name) }
	}
	for range time.Tick(30 * time.Second) {
		for _, n := range w.step(time.Now(), s.Push.Deaf(pushDeafAfter), revive) {
			s.tellAboutPushes(n.deaf, n.text)
		}
	}
}

// runReviver runs the user's command that restarts a phone's push app, given the phone's name. It exits
// non-zero when it can't: not a phone it knows, or one it can't reach.
func runReviver(cmd, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, cmd, name).CombinedOutput()
	said := strings.TrimSpace(string(out))
	log.Printf("push: %s %q: %v %s", cmd, name, err, said)
	if err != nil && said != "" {
		lines := strings.Split(said, "\n")
		return fmt.Errorf("%s", lines[len(lines)-1])
	}
	return err
}

type pushNote struct {
	deaf bool
	text string
}

// deafSpell is one stretch of a phone not hearing pushes.
type deafSpell struct {
	name    string
	since   time.Time
	told    bool
	revived time.Time
}

type pushWatch struct {
	spells  map[string]*deafSpell
	revived map[string]time.Time
}

func newPushWatch() *pushWatch {
	return &pushWatch{spells: map[string]*deafSpell{}, revived: map[string]time.Time{}}
}

// step decides what to say, and whether to restart a phone's push app (revive, nil when there is no way
// to), given the phones that are deaf now.
func (w *pushWatch) step(now time.Time, deaf []push.Deaf, revive func(push.Deaf) error) []pushNote {
	var notes []pushNote
	tell := func(sp *deafSpell, text string) {
		sp.told = true
		notes = append(notes, pushNote{true, text})
	}
	still := map[string]bool{}
	for _, d := range deaf {
		still[d.Endpoint] = true
		sp := w.spells[d.Endpoint]
		if sp == nil {
			sp = &deafSpell{name: d.Name, since: d.Since}
			w.spells[d.Endpoint] = sp
		}
		missed := fmt.Sprintf("%s hasn't received atc's notifications since %s.", sp.name, sp.since.Format("15:04"))
		check := " Check that it is online and its push app (such as ntfy) is connected."
		switch {
		case sp.told:
		case !sp.revived.IsZero():
			if now.Sub(sp.revived) >= pushReviveWait {
				tell(sp, fmt.Sprintf("%s atc restarted its push app at %s, and it still hears nothing.%s", missed, sp.revived.Format("15:04"), check))
			}
		case revive == nil:
			tell(sp, missed+check)
		case now.Sub(d.Unheard) < pushReviveAfter:
		case now.Sub(w.revived[d.Endpoint]) < pushReviveEvery:
			tell(sp, fmt.Sprintf("%s atc restarted its push app at %s already, so it won't again yet.%s", missed, w.revived[d.Endpoint].Format("15:04"), check))
		default:
			if err := revive(d); err != nil {
				tell(sp, fmt.Sprintf("%s atc couldn't restart its push app (%v).%s", missed, err, check))
			} else {
				sp.revived, w.revived[d.Endpoint] = now, now
			}
		}
	}
	for endpoint, sp := range w.spells {
		if still[endpoint] {
			continue
		}
		delete(w.spells, endpoint)
		switch {
		case !sp.revived.IsZero() && !sp.told:
			notes = append(notes, pushNote{false, fmt.Sprintf("%s stopped getting atc's notifications at %s; atc restarted its push app and it gets them again.", sp.name, sp.since.Format("15:04"))})
		case sp.told:
			notes = append(notes, pushNote{false, fmt.Sprintf("resolved: %s hasn't received atc's notifications since %s: it gets them again.", sp.name, sp.since.Format("15:04"))})
		}
	}
	return notes
}

func (s *Server) tellAboutPushes(deaf bool, text string) {
	log.Printf("push: %s", text)
	wa := s.WhatsApp
	if wa == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if wa.Alerts != "" {
		g, err := wa.FindGroup(ctx, wa.Alerts)
		if err == nil {
			mark := "✅ "
			if deaf {
				mark = "🚨 "
			}
			s.waText(whatsapp.To(ctx, g.ID), mark+text)
			return
		}
		log.Printf("push: the alerts group %q: %v", wa.Alerts, err)
	}
	s.waText(ctx, text)
}
