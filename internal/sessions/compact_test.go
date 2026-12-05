package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zcag/atc/internal/history"
)

func TestWorthCompactingWantsBigAndLong(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-home-u-p")
	os.MkdirAll(dir, 0o755)
	conversation := func(name string, prompts, context int) string {
		var ls []string
		for i := range prompts {
			ls = append(ls,
				fmt.Sprintf(`{"type":"user","cwd":"/home/u/p","promptId":"p%d","uuid":"u%d","timestamp":"2026-10-01T10:%02d:00Z","message":{"content":"question %d"}}`, i, i, i, i),
				fmt.Sprintf(`{"type":"assistant","uuid":"a%d","timestamp":"2026-10-01T10:%02d:30Z","message":{"id":"a%d","model":"m","content":[{"type":"text","text":"answer"}],"usage":{"input_tokens":1,"cache_read_input_tokens":%d,"cache_creation_input_tokens":0}}}`, i, i, i, context))
		}
		path := filepath.Join(dir, name+".jsonl")
		os.WriteFile(path, []byte(strings.Join(ls, "\n")+"\n"), 0o644)
		return name
	}
	cases := map[string]bool{
		conversation("fresh-investigation", 1, 400_000): false,
		conversation("long-and-big", 6, 400_000):        true,
		conversation("long-and-small", 6, 100_000):      false,
	}
	m := &Manager{Index: history.New(root)}
	t.Setenv("ATC_COMPACT_AT", "")
	t.Setenv("ATC_COMPACT_PROMPTS", "")
	for _, tr := range m.Index.Scan() {
		if got := m.worthCompacting(tr); got != cases[tr.SessionID] {
			t.Errorf("%s: worth compacting %v, want %v", tr.SessionID, got, cases[tr.SessionID])
		}
	}
	t.Setenv("ATC_COMPACT_AT", "off")
	for _, tr := range m.Index.Scan() {
		if m.worthCompacting(tr) {
			t.Errorf("%s: suggested with the suggestion off", tr.SessionID)
		}
	}
}
