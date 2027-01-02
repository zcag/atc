// Package rootask is what the root service tells atc about a request that waits for the user, apart from the service so
// that atc carries none of it. It is only a pointer to the approval page: nothing here can approve.
package rootask

import "time"

const (
	Waiting = "waiting"
	Running = "running"
	Done    = "done"
	Denied  = "denied"
	Expired = "expired"
)

type Told struct {
	ID       string    `json:"id"`
	Machine  string    `json:"machine"`
	State    string    `json:"state"`
	URL      string    `json:"url"`
	Who      string    `json:"who,omitempty"`
	Session  string    `json:"session,omitempty"`
	Why      string    `json:"why,omitempty"`
	Steps    []string  `json:"steps"`
	Warnings []string  `json:"warnings,omitempty"`
	Expires  time.Time `json:"expires"`
	// Until is how long one that expired can still be approved on its page.
	Until time.Time `json:"until,omitzero"`
	// Quiet is one asked so often without an answer that it should not buzz again.
	Quiet bool `json:"quiet,omitempty"`
	// Late is one approved after it expired, when whoever asked had stopped waiting.
	Late bool `json:"late,omitempty"`
	Exit int  `json:"exit,omitempty"`
}
