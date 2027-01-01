package root

import (
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// who is the user asking, as the files on disk see them.
type who struct {
	uid  uint32
	gids []uint32
}

func whoIs(uid uint32) who {
	w := who{uid: uid}
	u, err := user.LookupId(strconv.Itoa(int(uid)))
	if err != nil {
		return w
	}
	ids, _ := u.GroupIds()
	for _, s := range ids {
		if n, err := strconv.Atoi(s); err == nil {
			w.gids = append(w.gids, uint32(n))
		}
	}
	return w
}

func (w who) may(st os.FileInfo, bit os.FileMode) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	p := st.Mode().Perm()
	switch {
	case s.Uid == w.uid:
		return true
	case slices.Contains(w.gids, s.Gid):
		return p&(bit<<3) != 0
	}
	return p&bit != 0
}

func (w who) owns(st os.FileInfo) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	return !ok || s.Uid == w.uid
}

// changes tells whether the user can change what this path leads to: the file, or any folder or link on the way.
func (w who) changes(path string) bool { return w.walk(path, 0) }

func (w who) walk(path string, depth int) bool {
	if depth > 20 {
		return true
	}
	path = filepath.Clean(path)
	cur := "/"
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		dir, err := os.Stat(cur)
		if err != nil {
			return false
		}
		next := filepath.Join(cur, part)
		st, err := os.Lstat(next)
		if w.may(dir, 2) && (dir.Mode()&os.ModeSticky == 0 || err != nil || w.owns(st) || w.owns(dir)) {
			return true
		}
		if err != nil {
			return false
		}
		if st.Mode()&os.ModeSymlink != 0 {
			to, err := os.Readlink(next)
			if err != nil {
				return true
			}
			if !filepath.IsAbs(to) {
				to = filepath.Join(cur, to)
			}
			return w.walk(filepath.Join(append([]string{to}, parts[i+1:]...)...), depth+1)
		}
		cur = next
	}
	st, err := os.Lstat(cur)
	return err == nil && w.may(st, 2)
}

// reads tells whether the user could read the file themselves, so showing it gives nothing away.
func (w who) reads(path string) bool {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	st, err := os.Stat(path)
	if err != nil || !w.may(st, 4) {
		return false
	}
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		if st, err := os.Stat(d); err != nil || !w.may(st, 1) {
			return false
		}
		if d == "/" {
			return true
		}
	}
}
