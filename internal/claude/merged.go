package claude

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
)

var (
	discardToken = regexp.MustCompile(`--discard-unpushed (([0-9a-f]{7,40})@\S+)`)
	worktreeAt   = regexp.MustCompile(`its worktree is still at “([^”]+)”`)
)

func gitIn(ctx context.Context, dir string, args ...string) (string, bool) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err == nil
}

// mergedDiscard returns the --discard-unpushed value from a refused rm when discarding loses nothing: the worktree is
// clean and its work is on another local branch. Claude counts only remotes, so a repo without one is always refused.
func mergedDiscard(ctx context.Context, refusal string) string {
	tok, wt := discardToken.FindStringSubmatch(refusal), worktreeAt.FindStringSubmatch(refusal)
	if tok == nil || wt == nil {
		return ""
	}
	if dirty, ok := gitIn(ctx, wt[1], "status", "--porcelain"); !ok || dirty != "" {
		return ""
	}
	own, _ := gitIn(ctx, wt[1], "symbolic-ref", "-q", "HEAD")
	refs, ok := gitIn(ctx, wt[1], "for-each-ref", "--contains", tok[2], "--format=%(refname)", "refs/heads")
	if !ok {
		return ""
	}
	for _, r := range strings.Fields(refs) {
		if r != own {
			return tok[1]
		}
	}
	if n, ok := notInMain(ctx, wt[1], own, tok[2]); ok && n == 0 {
		return tok[1]
	}
	return ""
}

// notInMain counts the commits of sha that the main checkout's branch lacks, a rebased or cherry-picked copy counting as
// there. git cherry skips merges, whose conflict resolutions may be nowhere else, so each one counts as missing.
func notInMain(ctx context.Context, wt, own, sha string) (int, bool) {
	list, ok := gitIn(ctx, wt, "worktree", "list", "--porcelain")
	first, _, _ := strings.Cut(list, "\n\n")
	_, main, found := strings.Cut(first, "\nbranch ")
	main, _, _ = strings.Cut(main, "\n")
	if !ok || !found || main == own {
		return 0, false
	}
	picks, ok1 := gitIn(ctx, wt, "cherry", main, sha)
	merges, ok2 := gitIn(ctx, wt, "rev-list", "--merges", main+".."+sha)
	return strings.Count("\n"+picks, "\n+ ") + len(strings.Fields(merges)), ok1 && ok2
}

// keptReason says in a line why claude rm kept a session, without the commands it suggests; other errors pass as they are.
func keptReason(ctx context.Context, err error) error {
	full := err.Error()
	at := worktreeAt.FindStringSubmatchIndex(full)
	if at == nil {
		return err
	}
	log.Print(full)
	wt := full[at[2]:at[3]]
	if dirty, ok := gitIn(ctx, wt, "status", "--porcelain"); ok && dirty != "" {
		return fmt.Errorf("uncommitted changes in %s", wt)
	}
	if tok := discardToken.FindStringSubmatch(full); tok != nil {
		own, _ := gitIn(ctx, wt, "symbolic-ref", "-q", "HEAD")
		switch n, ok := notInMain(ctx, wt, own, tok[2]); {
		case ok && n == 1:
			return fmt.Errorf("1 commit is only in %s", wt)
		case ok && n > 1:
			return fmt.Errorf("%d commits are only in %s", n, wt)
		}
		return fmt.Errorf("unpushed commits in %s", wt)
	}
	why := strings.TrimSpace(full[at[1]:])
	if i := strings.Index(why, "claude rm"); i >= 0 {
		why = why[:max(strings.LastIndex(why[:i], ". ")+1, 0)]
	}
	if why == "" {
		why = "its worktree could not be removed: " + wt
	}
	return errors.New(why)
}
