package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zcag/atc/internal/sessions"
)

func TestDeliverToAgentThatStartedOver(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "worker")
	worker := sessions.Session{SessionID: "worker", ID: "worker", Kind: "background", Title: "worker", Attachable: true, ReportsTo: "first"}
	old := sessions.Session{SessionID: "second", ID: "second", Kind: "transcript", Title: "Ops 12-16 16:01", Agent: "ops"}
	live := []sessions.Session{worker, old}
	var got []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/sessions":
			json.NewEncoder(w).Encode(live)
		case "/api/agents/ops/message":
			b, _ := io.ReadAll(r.Body)
			got = append(got, string(b))
			json.NewEncoder(w).Encode(map[string]string{"ID": "third"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := &Client{URL: ts.URL, Token: "tok", http: ts.Client()}

	d, err := c.Deliver(context.Background(), old, "fyi", false, false, false)
	if err != nil || d.ID != "third" || !d.Resumed || len(got) != 1 {
		t.Fatalf("a message for an agent's earlier conversation must reach its current one: %+v %v %q", d, err, got)
	}

	live = []sessions.Session{{SessionID: "worker", ID: "worker", Kind: "background", Title: "Ops", Attachable: true, Agent: "ops"}, old}
	if _, err := c.Deliver(context.Background(), old, "x", false, false, false); err == nil || len(got) != 1 {
		t.Fatalf("an agent messaged its own earlier conversation, which would wake itself: %v %q", err, got)
	}
}
