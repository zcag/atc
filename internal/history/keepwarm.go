package history

import (
	"encoding/json"
	"strings"
)

// KeepWarm starts the prompt atc types into an idle agent so its prompt cache doesn't expire. Such a turn
// and its reply are left out of the transcript's state and turns: to everything but token use, the
// agent is still where its last real turn left it.
const KeepWarm = "[atc: keep-warm]"

func IsKeepWarm(prompt string) bool { return strings.HasPrefix(strings.TrimSpace(prompt), KeepWarm) }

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
