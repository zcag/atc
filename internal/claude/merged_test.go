package claude

import (
	"context"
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
