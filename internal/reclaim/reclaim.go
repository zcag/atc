// Package reclaim moves the coldest program memory of Claude's sessions to swap while the machine runs low,
// before Claude's daemon frees memory by retiring idle sessions (it does under 1 GiB available).
package reclaim

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	every = 10 * time.Second
	step  = 512 << 20
	busy  = 40
)

func Run(ctx context.Context, slice string, below int64) {
	if below <= 0 {
		return
	}
	var dir string
	var plain bool
	var spell *spell
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if dir == "" {
			dir = cgroupDir(slice)
		}
		avail, swapFree := meminfo()
		if dir == "" || avail < 0 || avail >= below || !swappable(dir) || swapFree < step {
			if spell != nil && avail >= below {
				spell.end(dir)
				spell = nil
			}
			continue
		}
		if spell == nil {
			spell = start(dir, avail)
		}
		spell.low = min(spell.low, avail)
		if pressure() >= busy {
			spell.skipped++
			continue
		}
		err := reclaim(dir, min(below-avail, step), &plain)
		if err != nil && !errors.Is(err, syscall.EAGAIN) {
			log.Printf("reclaim %s: %v", slice, err)
			dir = ""
		}
	}
}

func reclaim(dir string, n int64, plain *bool) error {
	path, amount := filepath.Join(dir, "memory.reclaim"), strconv.FormatInt(n, 10)
	if !*plain {
		err := os.WriteFile(path, []byte(amount+" swappiness=max"), 0)
		if !errors.Is(err, syscall.EINVAL) {
			return err
		}
		*plain = true
	}
	return os.WriteFile(path, []byte(amount), 0)
}

type spell struct {
	at        time.Time
	swap, low int64
	skipped   int
}

func start(dir string, avail int64) *spell {
	return &spell{at: time.Now(), swap: read(dir, "memory.swap.current"), low: avail}
}

func (s *spell) end(dir string) {
	moved := read(dir, "memory.swap.current") - s.swap
	log.Printf("reclaim: memory ran low for %s (lowest %d MiB available); Claude's sessions swap %+d MiB, %d MiB in swap now; %d ticks skipped under pressure",
		time.Since(s.at).Round(time.Second), s.low>>20, moved>>20, read(dir, "memory.swap.current")>>20, s.skipped)
}

func pressure() float64 {
	b, err := os.ReadFile("/proc/pressure/memory")
	if err != nil {
		return 0
	}
	var avg float64
	fmt.Sscanf(string(b), "some avg10=%f", &avg)
	return avg
}

func cgroupDir(slice string) string {
	out, err := exec.Command("systemctl", "--user", "show", "-P", "ControlGroup", slice).Output()
	cg := strings.TrimSpace(string(out))
	if err != nil || cg == "" {
		return ""
	}
	return filepath.Join("/sys/fs/cgroup", cg)
}

func swappable(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "memory.swap.max"))
	return err == nil && strings.TrimSpace(string(b)) != "0"
}

func read(dir, name string) int64 {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func meminfo() (avail, swapFree int64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1, 0
	}
	return field(b, "MemAvailable:"), field(b, "SwapFree:")
}

func field(b []byte, name string) int64 {
	i := bytes.Index(b, []byte(name))
	if i < 0 {
		return -1
	}
	var kb int64
	fmt.Sscan(string(b[i+len(name):]), &kb)
	return kb << 10
}
