package claude

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestAskingOnlyForAnOpenDialog(t *testing.T) {
	pending := map[string]string{
		`{"tempo":"blocked","needs":"approve Bash: git push"}`: "Bash: git push",
		`{"tempo":"idle","needs":"approve Bash: git push"}`:    "",
	}
	for state, want := range pending {
		if got := asking([]byte(state), func() bool { return true }).Approve; got != want {
			t.Errorf("tool pending, %s: got %q, want %q", state, got, want)
		}
	}
	for state, want := range map[string]string{
		`{"tempo":"blocked","needs":"approve Bash: git push","needsOverlay":"approve Bash: git push"}`:     "Bash: git push",
		`{"tempo":"blocked","needs":"approve the review on GitHub; then the flight decision"}`:             "",
		`{"tempo":"blocked","needs":"approve Bash: git push","needsOverlay":"approve Bash: git status"}`:   "",
		`{"tempo":"idle","needs":"approve Bash: git push","needsOverlay":"approve Bash: git push"}`:        "",
		`{"tempo":"blocked","needs":"awaiting input: pick one","needsOverlay":"awaiting input: pick one"}`: "",
	} {
		if got := asking([]byte(state), func() bool { return false }).Approve; got != want {
			t.Errorf("%s: got %q, want %q", state, got, want)
		}
	}
	q := asking([]byte(`{"tempo":"blocked","needs":"Which one?","block":{"questions":[{"question":"Which one?"}]}}`), func() bool { return false })
	if len(q.Questions) != 1 {
		t.Errorf("questions: %+v", q)
	}
}

func TestAskingBeforeTheTranscriptHasTheCall(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	write := func(path, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, path), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("jobs/late0001/state.json", `{"tempo":"blocked","needs":"approve Bash: git push"}`)
	write("sessions/1.json", `{"jobId":"other001","status":"waiting","waitingFor":"permission prompt"}`)
	for status, want := range map[string]string{
		`"status":"waiting","waitingFor":"permission prompt"`: "Bash: git push",
		`"status":"waiting","waitingFor":"dialog open"`:       "",
		`"status":"idle"`: "",
	} {
		write("sessions/2.json", `{"jobId":"late0001",`+status+`}`)
		if got := Asking("late0001", false).Approve; got != want {
			t.Errorf("%s: got %q, want %q", status, got, want)
		}
	}
}

func TestForksFollowTheRoster(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "daemon"), 0o755)
	write := func(child string) {
		b := `{"workers":{"w":{"sessionId":"` + child + `","dispatch":{"launch":{"mode":"resume","sessionId":"parent"}}}}}`
		if err := os.WriteFile(filepath.Join(home, "daemon", "roster.json"), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]string {
		out := map[string]string{}
		forks(Profile{Name: "x", Dir: home}, out)
		return out
	}
	write("one")
	first := read()
	first["mine"] = "changed"
	if got := read(); !maps.Equal(got, map[string]string{"one": "parent"}) {
		t.Fatalf("second read: %v", got)
	}
	write("second")
	if got := read(); !maps.Equal(got, map[string]string{"second": "parent"}) {
		t.Fatalf("after a change: %v", got)
	}
}
