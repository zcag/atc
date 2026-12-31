package history

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskedAtIsTheUsersOwnPrompt(t *testing.T) {
	const session = `do it\n\n[from session \"other\" (ab12cd34 on box) · no reply needed]`
	at := func(m int) string { return fmt.Sprintf("2026-01-02T03:%02d:00Z", m) }
	user := func(m int, text string) string {
		return fmt.Sprintf(`{"type":"user","cwd":"/x","promptId":"p%d","timestamp":%q,"message":{"content":"%s"}}`, m, at(m), text)
	}
	end := func(m int) string {
		return fmt.Sprintf(`{"type":"system","subtype":"turn_duration","timestamp":%q}`, at(m))
	}
	for name, c := range map[string]struct {
		lines []string
		want  int
	}{
		"the user's":                         {[]string{user(1, "why?")}, 1},
		"another session's":                  {[]string{user(1, session)}, 0},
		"a schedule's":                       {[]string{user(1, `[wake-up from your schedule, every 2m]\ncheck`)}, 0},
		"a script's":                         {[]string{user(1, `[message from nightly check]\ndone`)}, 0},
		"news of a task belongs to the turn": {[]string{user(1, "why?"), end(2), user(3, "<task-notification>done</task-notification>")}, 1},
		"a session's while answering":        {[]string{user(1, "why?"), user(2, session)}, 1},
		"a session's after the answer":       {[]string{user(1, "why?"), end(2), user(3, session)}, 0},
		"a keep-warm turn after another's":   {[]string{user(1, session), end(2), user(3, KeepWarmPrompt)}, 0},
	} {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		os.WriteFile(p, []byte(strings.Join(c.lines, "\n")+"\n"), 0o644)
		st, _ := os.Stat(p)
		got := 0
		if a := read(p, st, nil).AskedAt; !a.IsZero() {
			got = a.Minute()
		}
		if got != c.want {
			t.Errorf("%s: asked at minute %d, want %d", name, got, c.want)
		}
	}
}

func TestAskedAtFarBackAfterARestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	f, _ := os.Create(p)
	fmt.Fprintln(f, `{"type":"user","cwd":"/x","promptId":"p","timestamp":"2026-01-02T03:04:00Z","message":{"content":"why?"}}`)
	for range 9 {
		fmt.Fprintf(f, `{"type":"user","promptId":"p","timestamp":"2026-01-02T03:05:00Z","message":{"content":[{"type":"tool_result","content":%q}]}}`+"\n", strings.Repeat("x", 1<<20))
	}
	f.Close()
	st, _ := os.Stat(p)
	if read(p, st, nil).AskedAt.IsZero() {
		t.Error("the prompt of a turn still going was not found")
	}
}

func TestAskedAtOutlivesALongTurn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(p, []byte(`{"type":"user","cwd":"/x","promptId":"p","timestamp":"2026-01-02T03:04:00Z","message":{"content":"why?"}}`+"\n"), 0o644)
	st, _ := os.Stat(p)
	was := read(p, st, nil)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	fmt.Fprintf(f, "%s\n", `{"type":"custom-title","customTitle":"t"}`)
	for range 9 {
		fmt.Fprintf(f, `{"type":"user","promptId":"p","timestamp":"2026-01-02T03:05:00Z","message":{"content":[{"type":"tool_result","content":%q}]}}`+"\n", strings.Repeat("x", 1<<20))
	}
	f.Close()
	st, _ = os.Stat(p)
	if got := read(p, st, was).AskedAt; got != time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC) {
		t.Errorf("asked at %v", got)
	}
}
