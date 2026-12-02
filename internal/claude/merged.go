package claude

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
)

var (
	discardToken = regexp.MustCompile(`--discard-unpushed (([0-9a-f]{7,40})@\S+)`)
	worktreeAt   = regexp.MustCompile(`its worktree is still at “([^”]+)”`)
)

// mergedDiscard returns the --discard-unpushed value from a refused rm when discarding loses nothing: the worktree is
// clean and its commit is on another local branch. Claude counts only remotes, so a repo without one is always refused.
func mergedDiscard(ctx context.Context, refusal string) string {
	tok, wt := discardToken.FindStringSubmatch(refusal), worktreeAt.FindStringSubmatch(refusal)
	if tok == nil || wt == nil {
		return ""
	}
	git := func(args ...string) (string, bool) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", wt[1]}, args...)...).Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	if dirty, ok := git("status", "--porcelain"); !ok || dirty != "" {
		return ""
	}
	own, _ := git("symbolic-ref", "-q", "HEAD")
	refs, ok := git("for-each-ref", "--contains", tok[2], "--format=%(refname)", "refs/heads")
	if !ok {
		return ""
	}
	for _, r := range strings.Fields(refs) {
		if r != own {
			return tok[1]
		}
	}
	return ""
}
