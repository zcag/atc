package client

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zcag/atc/internal/sessions"
)

func TestRelayedApproval(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "me")
	hub := []sessions.Session{{SessionID: "me", ID: "me", Kind: "hub", Agent: "assistant", Title: "assistant", Attachable: true}}
	text, err := Signed(hub, Sign{Approved: true}, "merge it")
	if err != nil || !strings.Contains(text, relayedApproval) {
		t.Fatalf("assistant: %q %v", text, err)
	}
	if text, _ = Signed(hub, Sign{}, "merge it"); strings.Contains(text, relayedApproval) {
		t.Fatalf("not approved but marked: %q", text)
	}
	other := []sessions.Session{{SessionID: "me", ID: "me", Kind: "background", Title: "x", Attachable: true}}
	if text, err = Signed(other, Sign{Approved: true}, "merge it"); err != nil || !strings.Contains(text, relayedApproval) {
		t.Fatalf("another session could not relay the user's go-ahead: %q %v", text, err)
	}
	guests := []sessions.Session{{SessionID: "me", ID: "me", Kind: "hub", Agent: "guests", Title: "guests", Attachable: true}}
	if _, err = Signed(guests, Sign{Approved: true}, "deploy it"); err == nil {
		t.Fatal("the guests' conversation relayed an approval")
	}
	if text, _ = Signed(guests, Sign{Report: true}, "check it"); !strings.Contains(text, "send tool to me") {
		t.Fatalf("a session the guests start must report to them, not the assistant: %q", text)
	}
}

func TestApprovedBySender(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	guests, code := filepath.Join(home, "guests"), filepath.Join(home, "code")
	for name, c := range map[string]struct {
		me sessions.Session
		ok bool
	}{
		"agent off the line":            {sessions.Session{Kind: "background", Agent: "focus", Cwd: code}, true},
		"agent on the line":             {sessions.Session{Kind: "hub", Agent: "focus", Cwd: code}, true},
		"guests":                        {sessions.Session{Kind: "hub", Agent: "guests", Cwd: guests}, false},
		"guests, before the hub has it": {sessions.Session{Kind: "background", Cwd: guests}, false},
		"guest worker":                  {sessions.Session{Kind: "background", Cwd: filepath.Join(guests, "ada")}, false},
		"guest worker gone elsewhere":   {sessions.Session{Kind: "background", Cwd: code, StartCwd: guests}, false},
		"agent for guests on the line":  {sessions.Session{Kind: "hub", Agent: "desk", Cwd: guests}, false},
		"folder only named alike":       {sessions.Session{Kind: "background", Cwd: guests + "-app"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			c.me.SessionID, c.me.ID, c.me.Title, c.me.Attachable = "me", "me", "Focus", true
			pool := []sessions.Session{{SessionID: "other", ID: "other", Kind: "hub", Agent: "assistant"}, c.me}
			t.Setenv("CLAUDE_CODE_SESSION_ID", "me")
			text, err := Signed(pool, Sign{Approved: true}, "push it")
			if c.ok != (err == nil) {
				t.Fatalf("%q %v", text, err)
			}
			if c.ok && (!strings.Contains(text, `from session "Focus" (me`) || !strings.Contains(text, relayedApproval)) {
				t.Fatalf("not signed as itself with the go-ahead: %q", text)
			}
			if strings.Contains(From(pool, Sign{Approved: true}), relayedApproval) != c.ok {
				t.Fatal("the line and the refusal disagree")
			}
			for _, sid := range []string{"stranger", ""} {
				t.Setenv("CLAUDE_CODE_SESSION_ID", sid)
				if _, err := Signed(pool, Sign{Approved: true}, "push it"); err == nil {
					t.Fatalf("a process atc does not know (%q) relayed an approval", sid)
				}
			}
		})
	}
}
