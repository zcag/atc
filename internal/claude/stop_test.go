package claude

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestWaitGone(t *testing.T) {
	cmd := exec.Command("sleep", "0.3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	pid := cmd.Process.Pid
	if err := waitGone(context.Background(), pid, 50*time.Millisecond); err == nil {
		t.Fatal("a running process counted as gone")
	}
	if err := waitGone(context.Background(), pid, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
