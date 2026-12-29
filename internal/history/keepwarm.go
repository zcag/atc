package history

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"
)

// KeepWarm starts the prompt atc types into an idle agent so its prompt cache doesn't expire. Such a turn
// is left out of the transcript's state and turns: to everything but token use, the agent is still where
// its last real turn left it. Read as messages, the whole turn is one "warm" message, which the turn
// before it keeps as a Ping.
const KeepWarm = "[atc: keep-warm]"

// KeepWarmPrompt is the whole keep-warm prompt.
const KeepWarmPrompt = KeepWarm + " This only keeps your prompt cache from expiring. Reply with just: ok. Use no tools and do nothing else."

func IsKeepWarm(prompt string) bool { return strings.HasPrefix(strings.TrimSpace(prompt), KeepWarm) }

// WarmStep follows keep-warm turns through a transcript's user lines: cur is the prompt id of the keep-warm turn
// under way, or "", and next is the same after this line. A keep-warm prompt starts a turn. Any other prompt ends
// it, told by its text and not its id, since a background session can give every prompt the same id; so does a
// line of another prompt. The turn's own tool results carry no text and keep it going.
func WarmStep(cur, id string, content json.RawMessage) (next string, starts bool) {
	text := promptText(content)
	switch {
	case IsKeepWarm(text):
		return cmp.Or(id, KeepWarm), true
	case text != "" || id != "" && id != cur:
		return "", false
	}
	return cur, false
}

func promptText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	json.Unmarshal(raw, &blocks)
	for _, b := range blocks {
		if b.Type == "text" {
			return b.Text
		}
	}
	return ""
}

// CacheTTL is how long Claude Code's prompt cache lasts after its last use.
const CacheTTL = time.Hour

// WarmEvery is how long an idle conversation goes before it gets a keep-warm turn: within CacheTTL, since
// rebuilding the cache costs 40 times what reading it does.
const WarmEvery = 50 * time.Minute

// WarmSaved is how many tokens a call at resume read from a cache that only keep-warm turns kept alive: more than
// CacheTTL after the last real use, within it of the last ping. prefix is what a cold start reads anyway, the system
// prompt every conversation shares.
func WarmSaved(lastReal, lastPing, resume time.Time, cacheRead, prefix int64) int64 {
	if lastPing.IsZero() || resume.Sub(lastReal) <= CacheTTL || resume.Sub(lastPing) > CacheTTL {
		return 0
	}
	return max(cacheRead-prefix, 0)
}

// SavedBy is what reading n cached tokens saved over writing them again for an hour.
func SavedBy(price func(string, Usage) float64, model string, n int64) float64 {
	return price(model, Usage{CacheWrite: n, Write1h: n}) - price(model, Usage{CacheRead: n})
}

// Ping is one keep-warm turn: when it was typed in, what came back, how long it took and what it cost.
type Ping struct {
	At    time.Time `json:"at"`
	Reply string    `json:"reply,omitempty"`
	Ms    int64     `json:"ms,omitempty"`
	Cost  float64   `json:"cost,omitempty"`
}

// warming folds a line of a keep-warm turn into its message. A message queued during the turn is real
// input, so it ends the folding and Claude's answer to it shows as usual.
func (rd *reader) warming(m rawMsg) bool {
	if m.Type == "attachment" && m.Attachment != nil && m.Attachment.Type == "queued_command" {
		rd.warm, rd.warmID = -1, ""
		return false
	}
	w := &rd.msgs[rd.warm]
	switch {
	case m.Type == "system" && m.Subtype == "turn_duration":
		w.Ms = m.DurationMs
		if w.Ms == 0 && !m.Timestamp.IsZero() {
			w.Ms = m.Timestamp.Sub(w.Time).Milliseconds()
		}
	case m.Type == "assistant":
		for _, x := range convert(m, nil) {
			if x.Role == "assistant" {
				w.Text = strings.TrimSpace(w.Text + "\n" + x.Text)
			}
		}
		if u := m.Message.Usage; u != nil && !rd.billed[m.Message.ID] {
			rd.billed[m.Message.ID] = true
			w.Model = m.Message.Model
			if w.Usage == nil {
				w.Usage = &Usage{}
			}
			w.Usage.Input += u.Input
			w.Usage.Output += u.Output
			w.Usage.CacheRead += u.CacheRead
			w.Usage.CacheWrite += u.CacheWrite
			w.Usage.Write1h += u.CacheCreation.Write1h
		}
	}
	return true
}
