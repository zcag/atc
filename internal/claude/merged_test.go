package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergedDiscard(t *testing.T) {
	dir := t.TempDir()
	repo, wt := filepath.Join(dir, "repo"), filepath.Join(dir, "wt")
	git := func(in string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", in, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(repo, 0o755)
	git(repo, "init", "-q", "-b", "main")
	git(repo, "commit", "-q", "--allow-empty", "-m", "base")
	git(repo, "worktree", "add", "-q", "-b", "wt", wt)
	git(wt, "commit", "-q", "--allow-empty", "-m", "work")
	sha := git(wt, "rev-parse", "HEAD")
	refusal := fmt.Sprintf(`claude rm: exit status 1: kept 1234, its worktree is still at “%s” 1 unpushed commits on “wt”: run claude rm 1234 --discard-unpushed %s@abc`, wt, sha)
	ctx := context.Background()

	if got := mergedDiscard(ctx, refusal); got != "" {
		t.Fatalf("unmerged: got %q", got)
	}
	if got := keptReason(ctx, errors.New(refusal)).Error(); got != "1 commit is only in "+wt {
		t.Fatalf("unmerged reason: got %q", got)
	}
	git(repo, "merge", "-q", "--ff-only", "wt")
	os.WriteFile(filepath.Join(wt, "new"), nil, 0o644)
	if got := mergedDiscard(ctx, refusal); got != "" {
		t.Fatalf("dirty: got %q", got)
	}
	os.Remove(filepath.Join(wt, "new"))
	if got := mergedDiscard(ctx, refusal); got != sha+"@abc" {
		t.Fatalf("merged: got %q", got)
	}
	if got := mergedDiscard(ctx, "claude rm: exit status 1: something else"); got != "" {
		t.Fatalf("other error: got %q", got)
	}
}

func TestMergedDiscardCopies(t *testing.T) {
	dir := t.TempDir()
	repo, wt := filepath.Join(dir, "repo"), filepath.Join(dir, "wt")
	git := func(in string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", in, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(in, name string) {
		os.WriteFile(filepath.Join(in, name), []byte(name), 0o644)
		git(in, "add", ".")
		git(in, "commit", "-q", "-m", name)
	}
	os.MkdirAll(repo, 0o755)
	git(repo, "init", "-q", "-b", "main")
	commit(repo, "base")
	git(repo, "worktree", "add", "-q", "-b", "wt", wt)
	commit(wt, "work")
	commit(repo, "other")
	git(repo, "cherry-pick", "wt")
	discard := func() (string, string) {
		sha := git(wt, "rev-parse", "HEAD")
		return mergedDiscard(context.Background(), fmt.Sprintf(`its worktree is still at “%s” claude rm 1234 --discard-unpushed %s@abc`, wt, sha)), sha + "@abc"
	}
	if got, want := discard(); got != want {
		t.Fatalf("cherry-picked: got %q", got)
	}
	git(wt, "merge", "-q", "--no-edit", "main")
	if got, _ := discard(); got != "" {
		t.Fatalf("merge commit: got %q", got)
	}
	git(wt, "reset", "-q", "--hard", "HEAD^")
	commit(wt, "more")
	if got, _ := discard(); got != "" {
		t.Fatalf("one commit missing: got %q", got)
	}
}

func TestKeptReason(t *testing.T) {
	for in, want := range map[string]string{
		`claude rm: exit status 1: kept 1, its worktree is still at “/none” Worktree not removed. The session stays. close anything, then: claude rm 1 --force-remove-worktree ab`: "Worktree not removed. The session stays.",
		`claude rm: exit status 1: no such session`: "claude rm: exit status 1: no such session",
	} {
		if got := keptReason(context.Background(), errors.New(in)).Error(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
