package history

import (
	"os"
	"path/filepath"
	"strconv"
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

func TestKeptWarmSavesTheRewriteAtResume(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-p")
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "s.jsonl")
	appendLines := func(ls ...string) {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.WriteString(strings.Join(ls, "\n") + "\n")
		f.Close()
	}
	call := func(id, at string, read int) string {
		return `{"type":"assistant","uuid":"` + id + `","timestamp":"` + at + `","message":{"id":"` + id + `","model":"m","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"cache_read_input_tokens":` + strconv.Itoa(read) + `,"cache_creation_input_tokens":10}}}`
	}
	ping := func(n, at string) []string {
		return []string{`{"type":"user","promptId":"w` + n + `","uuid":"wu` + n + `","timestamp":"` + at + `","message":{"content":"` + KeepWarm + ` ok"}}`, call("wa"+n, at, 150000)}
	}
	appendLines(`{"type":"user","cwd":"/home/u/p","promptId":"p1","uuid":"u1","timestamp":"2026-10-01T10:00:00Z","message":{"content":"go"}}`,
		call("a1", "2026-10-01T10:00:10Z", 27000), call("a2", "2026-10-01T10:01:00Z", 140000))
	appendLines(ping("1", "2026-10-01T10:51:00Z")...)
	appendLines(ping("2", "2026-10-01T11:41:00Z")...)
	x := New(root)
	x.Price = func(_ string, u Usage) float64 { return float64(u.Write1h)*8e-6 + float64(u.CacheRead)*0.2e-6 }
	x.Scan()
	if turns, _, _ := x.Turns(path); turns[0].Warmed != nil {
		t.Fatalf("an outcome before any resume: %+v", turns[0].Warmed)
	}
	appendLines(`{"type":"user","promptId":"p2","uuid":"u2","timestamp":"2026-10-01T12:20:00Z","message":{"content":"next"}}`,
		call("a3", "2026-10-01T12:20:05Z", 150100))
	turns, _, _ := x.Turns(path)
	want := float64(150100-27000) * (8e-6 - 0.2e-6)
	if w := turns[0].Warmed; len(turns) != 2 || w == nil || w.Lost || w.Saved < want-1e-9 || w.Saved > want+1e-9 {
		t.Fatalf("warmed %+v, want saved %.4f", turns[0].Warmed, want)
	}

	appendLines(ping("3", "2026-10-01T13:10:00Z")...)
	appendLines(`{"type":"user","promptId":"p3","uuid":"u3","timestamp":"2026-10-01T15:00:00Z","message":{"content":"later"}}`,
		call("a4", "2026-10-01T15:00:05Z", 27000))
	if turns, _, _ = x.Turns(path); turns[1].Warmed == nil || !turns[1].Warmed.Lost {
		t.Fatalf("a resume after the cache expired should count the ping as lost: %+v", turns[1].Warmed)
	}
}

func TestKeepWarmWhenEveryPromptHasOneID(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-agent")
	os.MkdirAll(dir, 0o755)
	user := func(at, text string, meta bool) string {
		return `{"type":"user","cwd":"/home/u/agent","promptId":"p","isMeta":` + strconv.FormatBool(meta) + `,"timestamp":"2026-10-01T` + at + `Z","message":{"content":"` + text + `"}}`
	}
	reply := func(id, at, text string) string {
		return `{"type":"assistant","timestamp":"2026-10-01T` + at + `Z","message":{"id":"` + id + `","model":"m","content":[{"type":"text","text":"` + text + `"}],"usage":{"input_tokens":1,"cache_read_input_tokens":90000,"cache_creation_input_tokens":10}}}`
	}
	lines := []string{
		user("10:00:00", "sweep", false), reply("a1", "10:00:10", "Nothing new."),
		user("10:50:00", KeepWarm+" ok", false), reply("w1", "10:50:02", "ok"),
		user("11:40:00", KeepWarm+" ok", false), reply("w2", "11:40:02", "ok"),
		user("12:00:00", "[wake-up from your schedule] check", false), reply("a2", "12:00:10", "Checked."),
		user("12:50:00", KeepWarm+" ok", false), reply("w3", "12:50:02", "ok"),
		user("13:10:00", "Another Claude session sent a message: done", true), reply("a3", "13:10:10", "Noted."),
	}
	path := filepath.Join(dir, "s.jsonl")
	os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	x := New(root)
	if got := x.Scan()[0]; got.LastReply != "Noted." {
		t.Fatalf("last reply %q: a turn after a keep-warm turn should count", got.LastReply)
	}
	turns, _, _ := x.Turns(path)
	if len(turns) != 2 || len(turns[0].Warm) != 2 || turns[1].Prompt == "" || len(turns[1].Warm) != 1 {
		t.Fatalf("turns %+v: want the scheduled turn on its own after two pings", turns)
	}
	p, _ := ReadRange(path, 0, 0)
	var roles []string
	for _, m := range p.Messages {
		roles = append(roles, m.Role)
	}
	if got := strings.Join(roles, " "); got != "user assistant warm warm user assistant warm assistant" {
		t.Fatalf("messages %q", got)
	}
}

func TestCompactSetsTheContextAtOnce(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-p")
	os.MkdirAll(dir, 0o755)
	lines := []string{
		`{"type":"user","cwd":"/home/u/p","promptId":"p1","uuid":"u1","timestamp":"2026-10-01T10:00:00Z","message":{"content":"go"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-10-01T10:00:10Z","message":{"id":"a1","model":"m","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"cache_read_input_tokens":400000,"cache_creation_input_tokens":10}}}`,
		`{"type":"system","subtype":"compact_boundary","timestamp":"2026-10-01T10:05:00Z","compactMetadata":{"trigger":"manual","preTokens":400011,"postTokens":31000}}`,
	}
	os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	if got := New(root).Scan()[0].Context; got != 31000 {
		t.Fatalf("context %d after compacting, want 31000", got)
	}
}
