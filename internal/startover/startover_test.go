package startover

import (
	"testing"
	"time"
)

func TestSettled(t *testing.T) {
	p := Default
	for _, c := range []struct {
		quiet   time.Duration
		context int
		due     bool
	}{
		{time.Hour, 600_000, false},
		{7 * time.Hour, 600_000, true},
		{7 * time.Hour, 50_000, false},
	} {
		if got := p.Settled(c.quiet, c.context) != ""; got != c.due {
			t.Errorf("Settled(%s, %d) = %v, want %v", c.quiet, c.context, got, c.due)
		}
	}
	if p.Due(time.Hour, 600_000) == "" {
		t.Error("Due keeps its short rule")
	}
}
