package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// homeLinks are the links under home (up to ~/proj/shop/wt-x deep) that lead outside it, by where they lead. Walking home
// takes about a second, so after the first walk it refreshes in the background.
var homeLinks = struct {
	sync.Mutex
	to      map[string]string
	at      time.Time
	walking bool
}{}

const linksFresh = 2 * time.Minute

// HomePath is p as reached through a link under home, or p itself when no link leads there: a session running in
// /mnt/pool/shop/wt-x reads as ~/proj/shop/wt-x and lands in that bay.
func HomePath(p string) string {
	home, _ := os.UserHomeDir()
	if p == "" || home == "" || p == home || strings.HasPrefix(p, home+"/") {
		return p
	}
	homeLinks.Lock()
	if homeLinks.to == nil {
		homeLinks.to, homeLinks.at = walkLinks(home, 3), time.Now()
	}
	if time.Since(homeLinks.at) > linksFresh && !homeLinks.walking {
		homeLinks.walking = true
		go func() {
			to := walkLinks(home, 3)
			homeLinks.Lock()
			homeLinks.to, homeLinks.at, homeLinks.walking = to, time.Now(), false
			homeLinks.Unlock()
		}()
	}
	to := homeLinks.to
	homeLinks.Unlock()
	return linked(p, to)
}

func linked(p string, to map[string]string) string {
	best := ""
	for target := range to {
		if (p == target || strings.HasPrefix(p, target+"/")) && len(target) > len(best) {
			best = target
		}
	}
	if best == "" {
		return p
	}
	return to[best] + strings.TrimPrefix(p, best)
}

func walkLinks(home string, depth int) map[string]string {
	to := map[string]string{}
	real, err := filepath.EvalSymlinks(home)
	if err != nil {
		return to
	}
	var walk func(dir string, left int)
	walk = func(dir string, left int) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			switch {
			case e.Type()&os.ModeSymlink != 0:
				target, err := filepath.EvalSymlinks(p)
				if fi, serr := os.Stat(target); err != nil || serr != nil || !fi.IsDir() || target == real || strings.HasPrefix(target, real+"/") {
					continue
				}
				if cur, ok := to[target]; !ok || len(p) < len(cur) {
					to[target] = p
				}
			case e.IsDir() && left > 1:
				walk(p, left-1)
			}
		}
	}
	walk(home, depth)
	return to
}
