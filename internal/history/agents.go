package history

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// AgentRun is one agent a session started, as its own transcript tells it: what it was asked to be, how far it got,
// what it is doing now and the last it said.
type AgentRun struct {
	Tool    string    `json:"tool"`
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Type    string    `json:"type,omitempty"`
	Model   string    `json:"model,omitempty"`
	Done    bool      `json:"done,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
	Steps   int       `json:"steps"`
	Last    *Message  `json:"last,omitempty"`
	Said    string    `json:"said,omitempty"`
	Tasks   []string  `json:"tasks,omitempty"`

	Workflow string          `json:"workflow,omitempty"`
	Phase    string          `json:"phase,omitempty"`
	Failed   bool            `json:"failed,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
}

type subagent struct {
	path     string
	workflow string
	meta     struct {
		ToolUseID   string `json:"toolUseId"`
		Finished    bool   `json:"finished"`
		Description string `json:"description"`
		AgentType   string `json:"agentType"`
		Model       string `json:"pickedEffortModel"`
		Phase       string `json:"workflowPhase"`
	}
}

func (a subagent) id() string {
	return strings.TrimPrefix(strings.TrimSuffix(filepath.Base(a.path), ".jsonl"), "agent-")
}

// subagents is every agent the session started: those of its own Agent calls, and every agent of each workflow it
// ran, which Claude keeps one folder further down, a folder per run.
func subagents(transcript string) []subagent {
	dir := filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
	direct, _ := filepath.Glob(filepath.Join(dir, "*.meta.json"))
	flows, _ := filepath.Glob(filepath.Join(dir, "workflows", "*", "*.meta.json"))
	var out []subagent
	for _, mp := range append(direct, flows...) {
		var a subagent
		if b, err := os.ReadFile(mp); err != nil || json.Unmarshal(b, &a.meta) != nil {
			continue
		}
		if filepath.Base(filepath.Dir(filepath.Dir(mp))) == "workflows" {
			a.workflow = filepath.Base(filepath.Dir(mp))
		} else if a.meta.ToolUseID == "" {
			continue
		}
		a.path = strings.TrimSuffix(mp, ".meta.json") + ".jsonl"
		out = append(out, a)
	}
	return out
}

type flowEnd struct {
	failed bool
	result json.RawMessage
}

// workflowEnds reads a workflow run's journal: which of its agents have ended, and what each returned.
func workflowEnds(transcript, run string) map[string]flowEnd {
	out := map[string]flowEnd{}
	scan(filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents", "workflows", run, "journal.jsonl"), func(line []byte) bool {
		var e struct {
			Type    string          `json:"type"`
			AgentID string          `json:"agentId"`
			Result  json.RawMessage `json:"result"`
			Error   json.RawMessage `json:"error"`
		}
		if json.Unmarshal(line, &e) != nil || e.AgentID == "" || e.Type == "started" {
			return true
		}
		if e.Type == "result" {
			out[e.AgentID] = flowEnd{result: e.Result}
		} else {
			why := e.Error
			if why == nil {
				why = e.Result
			}
			out[e.AgentID] = flowEnd{failed: true, result: why}
		}
		return true
	})
	return out
}

func (a subagent) messages(noImages bool) ([]Message, error) {
	f, err := os.Open(a.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rd := newReader(noImages)
	rd.sidechain = true
	rd.read(bufio.NewReaderSize(f, 1<<20), 0)
	return rd.msgs, nil
}

var agentRuns = struct {
	sync.Mutex
	by map[string]agentRunAt
}{by: map[string]agentRunAt{}}

type agentRunAt struct {
	size int64
	done bool
	run  AgentRun
}

// Agents is every agent the session in transcript started, each read again only when its transcript grew.
func Agents(transcript string) []AgentRun {
	var out []AgentRun
	ends := map[string]map[string]flowEnd{}
	for _, a := range subagents(transcript) {
		st, err := os.Stat(a.path)
		if err != nil {
			continue
		}
		var end flowEnd
		if a.workflow != "" {
			if ends[a.workflow] == nil {
				ends[a.workflow] = workflowEnds(transcript, a.workflow)
			}
			end, a.meta.Finished = ends[a.workflow][a.id()]
		}
		agentRuns.Lock()
		got, ok := agentRuns.by[a.path]
		agentRuns.Unlock()
		if !ok || got.size != st.Size() || got.done != a.meta.Finished {
			msgs, err := a.messages(true)
			if err != nil {
				continue
			}
			got = agentRunAt{st.Size(), a.meta.Finished, summarize(a, msgs)}
			agentRuns.Lock()
			agentRuns.by[a.path] = got
			agentRuns.Unlock()
		}
		run := got.run
		run.Updated = st.ModTime()
		run.Failed, run.Result = end.failed, end.result
		out = append(out, run)
	}
	return out
}

var startedTask = regexp.MustCompile(`(?:running in background with ID: |moved to the background \(ID: )(\w+)`)

func summarize(a subagent, msgs []Message) AgentRun {
	run := AgentRun{Tool: a.meta.ToolUseID, ID: a.id(), Name: a.meta.Description, Type: a.meta.AgentType, Model: a.meta.Model, Done: a.meta.Finished, Workflow: a.workflow, Phase: a.meta.Phase}
	for i, m := range msgs {
		if run.Started.IsZero() && !m.Time.IsZero() {
			run.Started = m.Time
		}
		switch m.Role {
		case "tool":
			run.Steps++
			last := msgs[i]
			last.Input, last.Out = nil, nil
			run.Last = &last
			if m.Out != nil {
				if id := startedTask.FindStringSubmatch(m.Out.Text); id != nil {
					run.Tasks = append(run.Tasks, id[1])
				}
			}
		case "assistant":
			if t := strings.TrimSpace(m.Text); t != "" {
				run.Said = clip(t, 600)
			}
		}
	}
	return run
}
