package history

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAgentsSayHowFarEachGot(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "s.jsonl")
	sub := filepath.Join(dir, "s", "subagents")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(tr, nil, 0o644)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"agentType":"general-purpose","description":"Read the docs","toolUseId":"toolu_1","pickedEffortModel":"claude-opus-5-5"}`), 0o644)
	lines := `{"type":"user","isSidechain":true,"timestamp":"2026-11-09T10:00:00Z","message":{"role":"user","content":"read them"}}
{"type":"assistant","isSidechain":true,"timestamp":"2026-11-09T10:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Reading."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls","description":"List the docs"}}]}}
`
	path := filepath.Join(sub, "agent-a1.jsonl")
	os.WriteFile(path, []byte(lines), 0o644)

	runs := Agents(tr)
	if len(runs) != 1 {
		t.Fatalf("%+v", runs)
	}
	a := runs[0]
	if a.Tool != "toolu_1" || a.Name != "Read the docs" || a.Done || a.Steps != 1 || a.Last == nil || a.Last.Detail != "List the docs" || a.Said != "Reading." || a.Started.IsZero() {
		t.Fatalf("%+v %+v", a, a.Last)
	}

	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"description":"Read the docs","toolUseId":"toolu_1","finished":true}`), 0o644)
	os.WriteFile(path, []byte(lines+`{"type":"assistant","isSidechain":true,"timestamp":"2026-11-09T10:01:00Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"Three docs, all current."}]}}
`), 0o644)
	if a := Agents(tr)[0]; !a.Done || a.Said != "Three docs, all current." {
		t.Fatalf("after it finished: %+v", a)
	}
}

func TestAnAgentNamesTheCommandsItLeftRunning(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "s.jsonl")
	sub := filepath.Join(dir, "s", "subagents")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(tr, nil, 0o644)
	os.WriteFile(filepath.Join(sub, "agent-a1.meta.json"), []byte(`{"description":"Fetch","toolUseId":"toolu_1"}`), 0o644)
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(`{"type":"assistant","isSidechain":true,"timestamp":"2026-11-09T10:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"sleep 60","run_in_background":true}}]}}
{"type":"user","isSidechain":true,"timestamp":"2026-11-09T10:00:06Z","message":{"role":"user","content":[{"tool_use_id":"t1","type":"tool_result","content":"Command running in background with ID: b3t567hgy. Output is being written to: x.output"}]}}
`), 0o644)
	f, _ := os.OpenFile(filepath.Join(sub, "agent-a1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"assistant","isSidechain":true,"timestamp":"2026-11-09T10:00:07Z","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"wc -l x"}}]}}
{"type":"user","isSidechain":true,"timestamp":"2026-11-09T10:10:06Z","message":{"role":"user","content":[{"tool_use_id":"t2","type":"tool_result","content":"45 lines\nCommand did not complete within its 600s timeout and was moved to the background (ID: bekvazd5s). Output is being written to: x.output"}]}}
`)
	f.Close()
	if a := Agents(tr)[0]; len(a.Tasks) != 2 || a.Tasks[0] != "b3t567hgy" || a.Tasks[1] != "bekvazd5s" {
		t.Fatalf("%+v", a)
	}
}

func TestAWorkflowsAgentsAreReadWithWhatEachReturned(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "s.jsonl")
	run := filepath.Join(dir, "s", "subagents", "workflows", "wf_1")
	os.MkdirAll(run, 0o755)
	os.WriteFile(tr, nil, 0o644)
	line := `{"type":"user","isSidechain":true,"timestamp":"2026-11-09T10:00:00Z","message":{"role":"user","content":"go"}}` + "\n"
	for _, id := range []string{"a1", "a2", "a3"} {
		os.WriteFile(filepath.Join(run, "agent-"+id+".meta.json"), []byte(`{"agentType":"workflow-subagent","description":"`+id+`","workflowPhase":"Songs"}`), 0o644)
		os.WriteFile(filepath.Join(run, "agent-"+id+".jsonl"), []byte(line), 0o644)
	}
	os.WriteFile(filepath.Join(run, "journal.jsonl"), []byte(`{"type":"launched"}
{"type":"started","agentId":"a1","label":"a1","phase":"Songs"}
{"type":"started","agentId":"a2","label":"a2","phase":"Songs"}
{"type":"started","agentId":"a3","label":"a3","phase":"Songs"}
{"type":"result","agentId":"a1","result":{"status":"set"}}
{"type":"failed","agentId":"a2","error":"timed out"}
`), 0o644)

	by := map[string]AgentRun{}
	for _, a := range Agents(tr) {
		by[a.ID] = a
	}
	if a := by["a1"]; a.Workflow != "wf_1" || a.Phase != "Songs" || !a.Done || a.Failed || string(a.Result) != `{"status":"set"}` {
		t.Fatalf("a1: %+v", a)
	}
	if a := by["a2"]; !a.Done || !a.Failed || string(a.Result) != `"timed out"` {
		t.Fatalf("a2: %+v", a)
	}
	if a := by["a3"]; a.Done || a.Result != nil {
		t.Fatalf("a3: %+v", a)
	}
	if p, err := ReadAgent(tr, "a1"); err != nil || !p.Done || len(p.Messages) != 1 {
		t.Fatalf("read a1: %+v %v", p, err)
	}
}

func TestAWorkflowCallIsDescribedByItsScript(t *testing.T) {
	in := `{"script":"export const meta = {\n  name: 'backfill',\n  description: 'Give each song \\'synced\\' lyrics',\n}"}`
	if d := Detail([]byte(in)); d != `Give each song \'synced\' lyrics` {
		t.Fatalf("%q", d)
	}
	if d := Detail([]byte(`{"scriptPath":"/x/backfill-wf_08-2f3.js"}`)); d != "backfill" {
		t.Fatalf("%q", d)
	}
}
