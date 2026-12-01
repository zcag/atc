package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestKeepWarmTurnLeavesTheTranscriptAsItWas(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-agent")
	os.MkdirAll(dir, 0o755)
	real := []string{
		`{"type":"user","cwd":"/home/u/agent","promptId":"p1","uuid":"u1","timestamp":"2026-10-01T10:00:00Z","message":{"content":"sweep the inbox"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-10-01T10:01:00Z","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"Nothing new."}],"usage":{"input_tokens":1,"cache_read_input_tokens":90000,"cache_creation_input_tokens":10}}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-10-01T10:01:01Z"}`,
		`{"type":"last-prompt","lastPrompt":"sweep the inbox"}`,
	}
	path := filepath.Join(dir, "s.jsonl")
	os.WriteFile(path, []byte(strings.Join(real, "\n")+"\n"), 0o644)
	x := New(root)
	before := x.Scan()[0]

	warm := []string{
		`{"type":"api-request","timestamp":"2026-10-01T10:51:00.100Z"}`,
		`{"type":"user","promptId":"p2","uuid":"u2","timestamp":"2026-10-01T10:51:00Z","message":{"content":"` + KeepWarm + ` Reply with just: ok."}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-10-01T10:51:02Z","message":{"model":"claude-opus-5-5","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"cache_read_input_tokens":90050,"cache_creation_input_tokens":20}}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-10-01T10:51:03Z"}`,
		`{"type":"last-prompt","lastPrompt":"` + KeepWarm + ` Reply with just: ok."}`,
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(strings.Join(warm, "\n") + "\n")
	f.Close()
	got := x.Scan()[0]
	if got.LastPrompt != "sweep the inbox" || got.LastReply != "Nothing new." || got.ReplyID != before.ReplyID ||
		!got.Updated.Equal(before.Updated) || !got.PromptAt.Equal(before.PromptAt) || !got.Ended || got.Context != before.Context {
		t.Fatalf("a keep-warm turn changed the transcript:\nbefore %+v\nafter  %+v", before, got)
	}
	turns, _, err := x.Turns(path)
	if err != nil || len(turns) != 1 || turns[0].Prompt != "sweep the inbox" || turns[0].Reply != "Nothing new." {
		t.Fatalf("turns %+v, %v: want only the real one", turns, err)
	}
	if w := turns[0].Warm; len(w) != 1 || w[0].Reply != "ok" || w[0].Ms != 3000 || !w[0].At.Equal(time.Date(2026, 10, 1, 10, 51, 0, 0, time.UTC)) {
		t.Fatalf("the real turn should keep the keep-warm turn as one ping: %+v", w)
	}
	p, _ := ReadRange(path, 0, 0)
	var roles []string
	for _, m := range p.Messages {
		roles = append(roles, m.Role)
	}
	if got := strings.Join(roles, " "); got != "user assistant done warm" {
		t.Fatalf("messages %q: the keep-warm prompt and its ok should read as one warm message", got)
	}

	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"user","promptId":"p3","uuid":"u3","timestamp":"2026-10-01T12:00:00Z","message":{"content":"and now?"}}` + "\n")
	f.Close()
	if got := x.Scan()[0]; got.Ended || !got.Updated.Equal(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("a real prompt after the keep-warm turn should count again: %+v", got)
	}
}
