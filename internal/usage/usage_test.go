package usage

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/history"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestCost(t *testing.T) {
	tok := Tokens{Input: 1_000_000, Output: 1_000_000, CacheRead: 1_000_000, CacheWrite: 1_000_000}
	cases := []struct {
		model   string
		write1h int64
		fast    bool
		want    float64
	}{
		{"claude-opus-5-5", 0, false, 4 + 20 + 0.2 + 5},
		{"claude-opus-5-6", 0, false, 4 + 20 + 0.2 + 5},
		{"claude-fable-5-2", 0, false, 8 + 40 + 0.2 + 10},
		{"claude-sonnet-5-6", 0, false, 2 + 10 + 0.1 + 2.5},
		{"claude-opus-5-5", 1_000_000, false, 4 + 20 + 0.2 + 8},
		{"claude-opus-5-5", 0, true, 2 * (4 + 20 + 0.2 + 5)},
		{"claude-opus-4-8", 0, false, 5 + 25 + 0.5 + 6.25},
		{"claude-opus-4-1-20250805", 0, false, 15 + 75 + 1.5 + 18.75},
		{"claude-sonnet-4-5-20250929", 0, false, 3 + 15 + 0.3 + 3.75},
		{"claude-fable-5-1", 0, false, 10 + 50 + 0.25 + 12.5},
		{"claude-fable-5", 0, false, 10 + 50 + 1 + 12.5},
		{"claude-haiku-5-5", 0, false, 5 * (0.1 + 0.5 + 0.01 + 0.125)},
	}
	for _, c := range cases {
		got, ok := Cost(c.model, tok, c.write1h, c.fast)
		if !ok || !near(got, c.want) {
			t.Errorf("%s 1h=%d fast=%v: %v, want %v", c.model, c.write1h, c.fast, got, c.want)
		}
	}
	if got, _ := Cost("claude-haiku-5-5", Tokens{Input: 1000, Output: 1000}, 0, false); !near(got, (0.1*1000+0.5*1000)/1e6) {
		t.Errorf("short haiku prompt priced at the long rate: %v", got)
	}
	if _, ok := Cost("gpt-4", tok, 0, false); ok {
		t.Error("unknown model should be unpriced")
	}
}

const transcript = `{"type":"user","timestamp":"2026-10-01T10:00:00Z","origin":{"kind":"human"},"message":{"content":"fix it"}}
{"type":"assistant","timestamp":"2026-10-01T10:00:05Z","message":{"id":"m1","model":"claude-opus-5-5","content":[{"type":"thinking"}],"usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}
{"type":"assistant","timestamp":"2026-10-01T10:00:06Z","message":{"id":"m1","model":"claude-opus-5-5","content":[{"type":"tool_use"}],"usage":{"input_tokens":10,"output_tokens":40,"cache_read_input_tokens":100,"cache_creation_input_tokens":50,"cache_creation":{"ephemeral_1h_input_tokens":50}}}}
{"type":"user","timestamp":"2026-10-01T10:00:07Z","message":{"content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]}}
{"type":"assistant","timestamp":"2026-10-01T10:30:00Z","message":{"id":"m2","model":"claude-opus-5-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":1,"output_tokens":10,"cache_read_input_tokens":200,"cache_creation_input_tokens":0}}}
{"type":"user","timestamp":"2026-10-01T11:00:00Z","origin":{"kind":"task-notification"},"message":{"content":"<task-notification>"}}
{"type":"user","timestamp":"2026-10-01T11:00:01Z","isMeta":true,"message":{"content":"meta"}}
{"type":"user","timestamp":"2026-10-01T12:00:00Z","message":{"content":"older format prompt"}}
{"type":"assistant","timestamp":"2026-10-01T12:00:30Z","isSidechain":true,"agentId":"x1","message":{"id":"s1","model":"claude-haiku-4-5","content":[{"type":"tool_use"}],"usage":{"input_tokens":5,"output_tokens":5,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
{"type":"assistant","timestamp":"2026-10-01T12:01:00Z","message":{"id":"m3","model":"<synthetic>","content":[{"type":"text","text":"limit"}],"usage":{"input_tokens":0,"output_tokens":0}}}
`

func TestSessionStats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "abc.jsonl")
	os.WriteFile(path, []byte(transcript), 0o644)
	sub := filepath.Join(dir, "abc", "subagents")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "agent-a1.jsonl"), []byte(`{"type":"assistant","isSidechain":true,"agentId":"a1","timestamp":"2026-10-01T10:10:00Z","message":{"id":"a","model":"claude-sonnet-5-5","content":[{"type":"tool_use"},{"type":"tool_use"}],"usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}
`), 0o644)

	var s Scanner
	st := s.Session(path)
	want := Tokens{Input: 10 + 1 + 5 + 1000, Output: 40 + 10 + 5 + 100, CacheRead: 300, CacheWrite: 50}
	if st.Tokens != want || st.Total != want.Total() || st.Messages != 4 {
		t.Fatalf("tokens %+v messages %d, want %+v", st.Tokens, st.Messages, want)
	}
	if st.Turns != 2 || st.ToolCalls != 4 || st.Subagents.Count != 2 || st.Subagents.Messages != 2 {
		t.Fatalf("turns %d tools %d subagents %+v", st.Turns, st.ToolCalls, st.Subagents)
	}
	if st.Wall != 2*3600+60 || st.Active != 6+10*60+60 {
		t.Fatalf("wall %d active %d", st.Wall, st.Active)
	}
	opus, _ := Cost("claude-opus-5-5", Tokens{10, 40, 100, 50}, 50, false)
	opus2, _ := Cost("claude-opus-5-5", Tokens{1, 10, 200, 0}, 0, false)
	haiku, _ := Cost("claude-haiku-4-5", Tokens{5, 5, 0, 0}, 0, false)
	sonnet, _ := Cost("claude-sonnet-5-5", Tokens{1000, 100, 0, 0}, 0, false)
	if !near(st.Cost, opus+opus2+haiku+sonnet) || !near(st.Subagents.Cost, haiku+sonnet) {
		t.Fatalf("cost %v sub %v", st.Cost, st.Subagents.Cost)
	}
	if !near(st.Costs.Sum(), st.Cost) || !near(st.Costs.Output, (40*20+10*20+5*5+100*10)/1e6) {
		t.Fatalf("split %+v", st.Costs)
	}
	if len(st.Models) != 3 || st.Models[1].Model != "claude-opus-5-5" || st.Models[1].Messages != 2 {
		t.Fatalf("models %+v", st.Models)
	}

	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"assistant","timestamp":"2026-10-01T12:02:00Z","message":{"id":"m4","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":7,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n")
	f.Close()
	if st := s.Session(path); st.Input != want.Input+7 || st.Turns != 2 {
		t.Fatalf("incremental rescan: input %d turns %d", st.Input, st.Turns)
	}
}

func TestReport(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "-p")
	os.MkdirAll(filepath.Join(proj, "s1", "subagents"), 0o755)
	today := time.Now().UTC().Format(time.RFC3339)
	line := func(id string) string {
		return `{"type":"assistant","timestamp":"` + today + `","message":{"id":"` + id + `","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}` + "\n"
	}
	os.WriteFile(filepath.Join(proj, "s1.jsonl"), []byte(line("a")+line("b")), 0o644)
	os.WriteFile(filepath.Join(proj, "s1", "subagents", "agent-x.jsonl"), []byte(line("c")), 0o644)
	os.WriteFile(filepath.Join(proj, "s2.jsonl"), []byte(line("a")+line("d")), 0o644)
	os.WriteFile(filepath.Join(proj, "s3.jsonl"), []byte(strings.ReplaceAll(line("q"), "claude-opus-5-5", "qwen3:30b")), 0o644)
	var s Scanner
	if st := s.Session(filepath.Join(proj, "s3.jsonl")); len(st.Local) != 1 || len(st.Unpriced) != 0 || st.Total != 2 {
		t.Fatalf("local session %+v", st)
	}
	days := s.Report(root, time.Now().AddDate(0, 0, -6), false).Days
	last := days[len(days)-1]
	if len(days) != 7 || last.Day != time.Now().Format(time.DateOnly) || last.Messages != 4 || last.Sessions != 2 || last.Total != 8 || !near(last.Hours[time.Now().Hour()], last.Cost) {
		t.Fatalf("days %+v", days)
	}
	merged := MergeDays(days, []Day{{Day: last.Day, Part: Part{Tokens: Tokens{Input: 5}, Cost: 1, Messages: 1}, Sessions: 1}})
	if m := merged[len(merged)-1]; m.Input != 9 || m.Total != 13 || m.Sessions != 3 || len(merged) != 7 || !near(m.Hours[time.Now().Hour()], last.Cost) {
		t.Fatalf("merged %+v", m)
	}
	hours := s.Report(root, time.Now().Truncate(time.Hour).Add(-23*time.Hour), true)
	if h := hours.Days[len(hours.Days)-1]; len(hours.Days) != 24 || h.Day != time.Now().Format("2006-01-02T15") || h.Messages != 4 || h.Hours != nil {
		t.Fatalf("hours %+v", hours.Days)
	}
	all := s.Report(root, time.Time{}, false)
	if len(all.Days) != 1 || all.First != last.Day || all.Previous != 0 {
		t.Fatalf("all time %+v", all)
	}
	slices := 0.0
	for _, x := range all.Sessions {
		for _, c := range x.Slices[last.Day] {
			slices += c[0] + c[1] + c[2] + c[3]
			if c[4] == 0 || c[5] == 0 {
				t.Fatalf("slice %v", c)
			}
		}
	}
	if math.Abs(slices-last.Cost) > 0.001 {
		t.Fatalf("slices %f, day %f", slices, last.Cost)
	}
	older := t.TempDir()
	os.MkdirAll(filepath.Join(older, "-p"), 0o755)
	stamp := func(ago time.Duration, id string) string {
		return strings.ReplaceAll(line(id), today, time.Now().Add(-ago).UTC().Format(time.RFC3339))
	}
	os.WriteFile(filepath.Join(older, "-p", "s.jsonl"), []byte(stamp(time.Hour, "new")+stamp(30*time.Hour, "prev")+stamp(60*time.Hour, "gone")), 0o644)
	var o Scanner
	day := o.Report(older, time.Now().Add(-24*time.Hour), false)
	one := o.Report(older, time.Time{}, false).Sessions["s"].Cost / 3
	if !near(day.Previous, one) || !near(day.Sessions["s"].Cost, one) || day.First != time.Now().Add(-30*time.Hour).Format(time.DateOnly) {
		t.Fatalf("previous %+v", day)
	}
	sp := s.Spend(root, time.Now().Add(-time.Hour))
	if !near(sp.Cost, last.Cost) || len(sp.Sessions) != 2 || !near(sp.Sessions["s1"].Cost, 3*sp.Sessions["s2"].Cost) || sp.Sessions["s1"].Messages != 3 || len(sp.Models) != 1 {
		t.Fatalf("spend %+v", sp)
	}
}

func TestReportCountsKeptWarm(t *testing.T) {
	t.Run("own ids", func(t *testing.T) { keptWarm(t, func(id string) string { return id }) })
	t.Run("one id for every prompt", func(t *testing.T) { keptWarm(t, func(string) string { return "p" }) })
}

func keptWarm(t *testing.T, pid func(string) string) {
	root := t.TempDir()
	proj := filepath.Join(root, "-p")
	os.MkdirAll(proj, 0o755)
	at := func(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format(time.RFC3339) }
	call := func(id string, ago time.Duration, read int) string {
		return `{"type":"assistant","timestamp":"` + at(ago) + `","message":{"id":"` + id + `","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":` + strconv.Itoa(read) + `,"cache_creation_input_tokens":10}}}`
	}
	prompt := func(id, text string, ago time.Duration) string {
		return `{"type":"user","promptId":"` + pid(id) + `","timestamp":"` + at(ago) + `","message":{"content":"` + text + `"}}`
	}
	lines := []string{
		prompt("p1", "go", 200*time.Minute), call("a", 200*time.Minute, 27000), call("b", 199*time.Minute, 300000),
		prompt("w1", "[atc: keep-warm] ok", 149*time.Minute), call("w1", 149*time.Minute, 300000),
		prompt("w2", "[atc: keep-warm] ok", 99*time.Minute), call("w2", 99*time.Minute, 300000),
		prompt("p2", "next", 60*time.Minute), call("c", 60*time.Minute, 300100),
	}
	os.WriteFile(filepath.Join(proj, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	var s Scanner
	var w Warm
	for _, d := range s.Report(root, time.Now().AddDate(0, 0, -1), false).Days {
		if d.Warm != nil {
			w.add(*d.Warm)
		}
	}
	ping, _ := Cost("claude-opus-5-5", Tokens{1, 1, 300000, 10}, 0, false)
	saved := history.SavedBy(Priced, "claude-opus-5-5", 300100-27000)
	if w.Pings != 2 || !near(w.Cost, 2*ping) || !near(w.Saved, saved) {
		t.Fatalf("warm %+v, want 2 pings at %.4f and %.4f saved", w, ping, saved)
	}
}

const usageBody = `{"five_hour":{"utilization":2.0,"resets_at":"2026-10-23T06:49:59.908602+00:00"},
"seven_day":{"utilization":72.0,"resets_at":"2026-10-25T22:59:59.908620+00:00"},"seven_day_opus":null,
"limits":[{"kind":"session","group":"session","percent":2,"severity":"normal","resets_at":"2026-10-23T06:49:59.908602+00:00","scope":null},
{"kind":"weekly_all","group":"weekly","percent":72,"severity":"warning","resets_at":"2026-10-25T22:59:59.908620+00:00","scope":null},
{"kind":"weekly_scoped","group":"weekly","percent":0,"severity":"normal","resets_at":"2026-10-25T23:00:00+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null}}]}`

func TestParseWindows(t *testing.T) {
	now := time.Date(2026, 10, 23, 5, 0, 0, 0, time.UTC)
	ws := ParseWindows([]byte(usageBody), now)
	if len(ws) != 3 || ws[0].Label != "Current session" || ws[0].Percent != 2 || ws[1].Label != "This week, all models" ||
		ws[1].Severity != "warning" || ws[2].Label != "This week, Fable" || ws[1].ResetsAt.Day() != 25 {
		t.Fatalf("windows %+v", ws)
	}
	if ws := ParseWindows([]byte(usageBody), now.Add(3*time.Hour)); len(ws) != 2 || ws[0].Key == "session" {
		t.Fatalf("a window that already reset should be dropped: %+v", ws)
	}
	legacy := `{"five_hour":{"utilization":40.5,"resets_at":"2026-10-23T06:49:59Z"},"seven_day":null,"seven_day_opus":{"utilization":10,"resets_at":"2026-10-25T23:00:00Z"}}`
	if ws := ParseWindows([]byte(legacy), now); len(ws) != 2 || ws[0].Percent != 40.5 || ws[1].Label != "This week, Opus" {
		t.Fatalf("legacy %+v", ws)
	}
}

func TestLimitsClient(t *testing.T) {
	body := []byte(strings.ReplaceAll(usageBody, "2026-10-2", "2999-10-2"))
	none := func() ([]byte, time.Time, error) { return nil, time.Time{}, os.ErrNotExist }
	cached := func() ([]byte, time.Time, error) { return body, time.Unix(1, 0), nil }

	if l := (&LimitsClient{Cached: none, Tapped: none}).Get(context.Background()); l.Error == "" || len(l.Windows) != 0 {
		t.Fatalf("nothing reported should say how to get a reading: %+v", l)
	}
	c := &LimitsClient{Cached: cached, Tapped: none}
	if l := c.Get(context.Background()); l.Source != "cached" || len(l.Windows) != 3 {
		t.Fatalf("cached %+v", l)
	}
	c.Tapped = func() ([]byte, time.Time, error) {
		return []byte(`{"five_hour":{"utilization":42,"resets_at":"2999-01-01T00:00:00Z"}}`), time.Now(), nil
	}
	if l := c.Get(context.Background()); l.Source != "statusline" || l.Error != "" || len(l.Windows) != 3 || l.Windows[0].Percent != 42 {
		t.Fatalf("status line should update its windows and keep the rest: %+v", l)
	}
}

func TestTap(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if err := Tap(strings.NewReader(`{"model":{}}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadTapped(); err == nil {
		t.Fatal("input without rate limits should record nothing")
	}
	dir, now := t.TempDir(), time.Now()
	tap := func(session string, answered time.Time, week int) {
		t.Helper()
		p := filepath.Join(dir, session+".jsonl")
		line := fmt.Sprintf(`{"type":"assistant","timestamp":%q}`+"\n"+`{"type":"user","timestamp":%q}`+"\n",
			answered.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano))
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		in := fmt.Sprintf(`{"transcript_path":%q,"rate_limits":{"five_hour":{"used_percentage":5,"resets_at":32503680000},"seven_day":{"used_percentage":%d,"resets_at":32503680000000}}}`, p, week)
		if err := Tap(strings.NewReader(in)); err != nil {
			t.Fatal(err)
		}
	}
	week := func(want float64, why string) {
		t.Helper()
		b, at, err := ReadTapped()
		ws := ParseWindows(b, now)
		if err != nil || now.Sub(at) > time.Hour || len(ws) != 2 || ws[0].Percent != 5 || ws[1].Percent != want || ws[1].ResetsAt.Year() != 3000 {
			t.Fatalf("%s: %s %v %v %+v", why, b, at, err, ws)
		}
	}
	tap("busy", now.Add(-10*time.Minute), 8)
	week(8, "first reading")
	tap("idle", now.Add(-3*time.Hour), 6)
	week(8, "an idle session redrawing keeps the newer reading")
	tap("busy", now, 7)
	week(7, "a newer reading replaces a higher one")
}
