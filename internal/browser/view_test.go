package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestViewSaysWhyThereIsNoPicture(t *testing.T) {
	b, _ := Open("http://127.0.0.1:1", "")
	b.claim("tab", "a")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.View(w, r, "a", r.URL.Path[1:]) }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for tab, want := range map[string]string{"tab": "fail", "closed": "gone"} {
		ws, _, err := websocket.Dial(ctx, srv.URL+"/"+tab, nil)
		if err != nil {
			t.Fatal(err)
		}
		var o viewOut
		if err := wsjson.Read(ctx, ws, &o); err != nil || o.T != want || strings.TrimSpace(o.Error) == "" {
			t.Fatalf("%s: got %+v, %v; want %s with a reason", tab, o, err, want)
		}
		ws.CloseNow()
	}
}

func TestARestartClosesNoTabs(t *testing.T) {
	b, _ := Open("http://127.0.0.1:1", "")
	b.owner["tab"] = owned{"a", time.Now().Add(-2 * abandoned)}
	b.Reap(nil)
	if b.Owner("tab") != "a" {
		t.Fatal("closed a tab on the first look after a start, before its session could be seen")
	}
	b.reapedAt, b.seen["a"] = time.Time{}, time.Now().Add(-2*abandoned)
	b.Reap(nil)
	if b.Owner("tab") != "" {
		t.Fatal("kept the tab of a session gone for hours")
	}
}
