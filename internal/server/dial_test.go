package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zcag/atc/internal/whatsapp"
)

func testDialer(t *testing.T) (*dialer, *[]map[string]string) {
	dir := t.TempDir()
	var dialed []map[string]string
	d := &dialer{
		guests:  &whatsapp.Guests{Path: filepath.Join(dir, "guests")},
		callees: &whatsapp.Guests{Path: filepath.Join(dir, "callees"), Header: "# callees"},
		dir:     filepath.Join(dir, "home"),
		now:     func() time.Time { return time.Date(2030, 1, 2, 9, 30, 0, 0, time.UTC) },
		line: func(_ context.Context, body map[string]string) error {
			dialed = append(dialed, body)
			return nil
		},
	}
	d.guests.Add("pat", "12025550121")
	return d, &dialed
}

func TestDialSomeoneNew(t *testing.T) {
	d, dialed := testDialer(t)
	ctx := context.Background()
	if _, err := d.Dial(ctx, DialReq{To: "+1 202 555 0199", Reason: "confirm Friday"}); err == nil {
		t.Fatal("someone new without a name was dialed")
	}
	name, err := d.Dial(ctx, DialReq{To: "+1 202 555 0199", Name: "Ada", Called: "Ada L", Reason: "confirm Friday", Brief: "ask about 10:00", From: "[from session \"x\"]"})
	if err != nil || name != "ada" {
		t.Fatal(name, err)
	}
	if got := (*dialed)[0]; got["number"] != "+12025550199" || got["guest"] != "ada" || got["reason"] != "confirm Friday" {
		t.Fatal(got)
	}
	if d.callees.List()["ada"] != "12025550199" || d.callees.Called()["ada"] != "Ada L" {
		t.Fatal(d.callees.List(), d.callees.Called())
	}
	b, _ := os.ReadFile(d.brief("ada"))
	for _, want := range []string{"confirm Friday", "ask about 10:00", `asked by: [from session "x"]`, "2030-01-02 09:30"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("brief has no %q:\n%s", want, b)
		}
	}
	if open := d.Open(); len(open) != 1 || open[0].Guest {
		t.Fatal(open)
	}
	if name, _ := d.Dial(ctx, DialReq{To: "12025550199", Reason: "again"}); name != "ada" {
		t.Fatal("a second call to an open callee's number got", name)
	}
	if b, _ := os.ReadFile(d.brief("ada")); !strings.Contains(string(b), "still open") || !strings.Contains(string(b), "ask about 10:00") {
		t.Fatalf("the earlier brief was lost:\n%s", b)
	}
	if err := d.Done("ada"); err != nil {
		t.Fatal(err)
	}
	if len(d.callees.List()) != 0 || len(d.Open()) != 0 {
		t.Fatal("still open after done")
	}
	if _, err := os.Stat(filepath.Join(d.dir, "ada", "calls", "2030-01-02-0930.md")); err != nil {
		t.Fatal("the brief was not kept:", err)
	}
	if d.Done("ada") == nil {
		t.Fatal("done twice")
	}
}

func TestDialGuest(t *testing.T) {
	d, dialed := testDialer(t)
	for _, to := range []string{"pat", "+1 (202) 555-0121"} {
		if name, err := d.Dial(context.Background(), DialReq{To: to, Reason: "lunch"}); err != nil || name != "pat" {
			t.Fatal(to, name, err)
		}
	}
	if len(d.callees.List()) != 0 || len(*dialed) != 2 {
		t.Fatal("a guest became a callee", d.callees.List())
	}
	if _, err := d.Dial(context.Background(), DialReq{To: "12025550188", Name: "pat", Reason: "x"}); err == nil {
		t.Fatal("a new number took a guest's name")
	}
	d.Done("pat")
	if d.guests.List()["pat"] == "" {
		t.Fatal("done removed a guest")
	}
}

func TestDialLineRefused(t *testing.T) {
	d, _ := testDialer(t)
	d.line = func(context.Context, map[string]string) error { return errors.New("line busy") }
	if _, err := d.Dial(context.Background(), DialReq{To: "12025550199", Name: "ada", Reason: "x"}); err == nil {
		t.Fatal("no error")
	}
	if len(d.callees.List()) != 0 {
		t.Fatal("a refused call left the number open")
	}
	if _, err := os.Stat(d.brief("ada")); err == nil {
		t.Fatal("a refused call left a brief")
	}
}
