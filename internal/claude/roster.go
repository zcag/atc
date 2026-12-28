package claude

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

func Forks() map[string]string {
	out := map[string]string{}
	for _, p := range Profiles() {
		forks(p, out)
	}
	return out
}

type rosterForks struct {
	size   int64
	mod    time.Time
	parent map[string]string
}

var forksRead sync.Map

func forks(p Profile, out map[string]string) {
	path := filepath.Join(p.Home(), "daemon", "roster.json")
	st, err := os.Stat(path)
	if err != nil {
		return
	}
	if c, ok := forksRead.Load(path); ok {
		if c := c.(rosterForks); c.size == st.Size() && c.mod.Equal(st.ModTime()) {
			maps.Copy(out, c.parent)
			return
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var r struct {
		Workers map[string]struct {
			SessionID string `json:"sessionId"`
			Dispatch  struct {
				Launch struct {
					Mode      string `json:"mode"`
					SessionID string `json:"sessionId"`
				} `json:"launch"`
			} `json:"dispatch"`
		} `json:"workers"`
	}
	if json.Unmarshal(b, &r) != nil {
		return
	}
	parent := map[string]string{}
	for _, w := range r.Workers {
		if l := w.Dispatch.Launch; l.Mode == "resume" && l.SessionID != "" && l.SessionID != w.SessionID {
			parent[w.SessionID] = l.SessionID
		}
	}
	forksRead.Store(path, rosterForks{st.Size(), st.ModTime(), parent})
	maps.Copy(out, parent)
}

func jobState(id string) ([]byte, error) {
	return os.ReadFile(filepath.Join(ProfileOf(id).Home(), "jobs", id, "state.json"))
}

func JobSession(id string) string {
	b, _ := jobState(id)
	var st struct {
		SessionID string `json:"sessionId"`
	}
	json.Unmarshal(b, &st)
	return st.SessionID
}

type Question struct {
	Question string `json:"question"`
	Header   string `json:"header"`
	Options  []struct {
		Label       string `json:"label"`
		Description string `json:"description"`
	} `json:"options"`
	MultiSelect bool `json:"multiSelect"`
}

type Block struct {
	Questions []Question
	Approve   string
}

type Task struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Group     string `json:"group,omitempty"`
	Failed    bool   `json:"failed,omitempty"`
	StartedAt int64  `json:"startedAt,omitempty"`
	DoneAt    int64  `json:"doneAt,omitempty"`
}

func Background(id string) []Task {
	b, err := jobState(id)
	if err != nil {
		return nil
	}
	var st struct {
		Fan []Task `json:"fan"`
	}
	json.Unmarshal(b, &st)
	var out []Task
	for _, t := range st.Fan {
		if t.Kind == "agent" || t.Kind == "workflow" || t.Kind == "shell" || t.Kind == "monitor" {
			out = append(out, t)
		}
	}
	return out
}

func Asking(id string, toolPending bool) Block {
	b, err := jobState(id)
	if err != nil {
		return Block{}
	}
	return asking(b, func() bool { return toolPending || permissionOpen(id) })
}

// permissionOpen says a permission dialog is on screen, from the status Claude keeps per process. The transcript can't
// always say: Claude may write the tool call down only once it is answered.
func permissionOpen(id string) bool {
	files, _ := filepath.Glob(filepath.Join(ProfileOf(id).Home(), "sessions", "*.json"))
	for _, f := range files {
		var p struct{ JobID, Status, WaitingFor string }
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &p) == nil && p.JobID == id && p.Status == "waiting" && p.WaitingFor == "permission prompt" {
			return true
		}
	}
	return false
}

func asking(b []byte, dialogOpen func() bool) Block {
	var st struct {
		Tempo        string `json:"tempo"`
		Needs        string `json:"needs"`
		NeedsOverlay string `json:"needsOverlay"`
		Block        *struct {
			Questions []Question `json:"questions"`
		} `json:"block"`
	}
	if json.Unmarshal(b, &st) != nil || st.Tempo != "blocked" {
		return Block{}
	}
	if st.Block != nil && len(st.Block.Questions) > 0 {
		return Block{Questions: st.Block.Questions}
	}
	approve, ok := strings.CutPrefix(st.Needs, "approve ")
	if !ok || st.NeedsOverlay != st.Needs && !dialogOpen() {
		return Block{}
	}
	return Block{Approve: approve}
}
