package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkedPaths(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home, out := filepath.Join(root, "home"), filepath.Join(root, "pool")
	for _, d := range []string{home + "/proj/shop/a", home + "/notes", out + "/shop/wt-fix/app", out + "/deep/x"} {
		os.MkdirAll(d, 0o755)
	}
	os.Symlink(out+"/shop/wt-fix", home+"/proj/shop/wt-fix")
	os.Symlink(home+"/notes", home+"/proj/notes-link")
	os.Symlink(out+"/deep/x", home+"/proj/shop/a/b")
	to := walkLinks(home, 3)
	if len(to) != 1 {
		t.Fatalf("links = %v, want only the one leading outside home", to)
	}
	for p, want := range map[string]string{
		out + "/shop/wt-fix":     home + "/proj/shop/wt-fix",
		out + "/shop/wt-fix/app": home + "/proj/shop/wt-fix/app",
		out + "/shop/wt-fixed":   out + "/shop/wt-fixed",
		"/srv/data":              "/srv/data",
	} {
		if got := linked(p, to); got != want {
			t.Errorf("linked(%q) = %q, want %q", p, got, want)
		}
	}
}
