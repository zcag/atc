package claude

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var headless sync.Map

// Headless says the process is a one-shot `claude -p` that a script started: it answers once and exits, and nobody
// types into it.
func Headless(pid int, startedAt int64) bool {
	if pid <= 0 {
		return false
	}
	key := [2]int64{int64(pid), startedAt}
	if v, ok := headless.Load(key); ok {
		return v.(bool)
	}
	var argv []string
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		argv = strings.Split(string(b), "\x00")
	} else if out, err := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(pid)).Output(); err == nil {
		argv = strings.Fields(string(out))
	} else {
		return false
	}
	h := slices.Contains(argv, "-p") || slices.Contains(argv, "--print")
	headless.Store(key, h)
	return h
}
