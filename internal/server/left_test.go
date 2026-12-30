package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLeftVoiceMessage(t *testing.T) {
	leftRetry = 50 * time.Millisecond
	stt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"water the plants","language":"en"}`))
	}))
	defer stt.Close()
	f := newFakeHub(t, "hub-sid")
	s, ts := hubServer(t, f, nil)
	s.Voice.STT = stt.URL

	now := fmt.Sprintf("%d-0a1b2c3d", time.Now().UnixMilli())
	for range 2 {
		if code, b := api(t, ts, "POST", "/api/left/"+now, "OggS"); code != http.StatusAccepted {
			t.Fatalf("leave: %d %s", code, b)
		}
	}
	eventually(t, "delivered", func() bool { return exists(s.leftDir() + "/" + now + ".sent") })
	if code, _ := api(t, ts, "POST", "/api/left/"+now, "OggS"); code != http.StatusAccepted {
		t.Fatalf("a retry after delivery: %d", code)
	}
	time.Sleep(150 * time.Millisecond)
	got := f.sent()
	if len(got) != 1 || !strings.HasPrefix(got[0], "atc: [voice note, spoken in English] water the plants") || strings.Contains(got[0], "could only be sent now") {
		t.Fatalf("hub got %q", got)
	}

	s.hub.mu.Lock()
	s.hub.up = false
	s.hub.mu.Unlock()
	old := fmt.Sprintf("%d-0a1b2c3e", time.Now().Add(-time.Hour).UnixMilli())
	api(t, ts, "POST", "/api/left/"+old, "OggS")
	time.Sleep(150 * time.Millisecond)
	if n := len(f.sent()); n != 1 {
		t.Fatalf("sent with the hub down: %d", n)
	}
	s.hub.mu.Lock()
	s.hub.up = true
	s.hub.mu.Unlock()
	eventually(t, "the late one", func() bool { return len(f.sent()) == 2 })
	if got := f.sent()[1]; !strings.Contains(got, "could only be sent now") {
		t.Errorf("late message without its time: %q", got)
	}

	for _, id := range []string{"..%2f..%2fx", "1-2"} {
		if code, _ := api(t, ts, "POST", "/api/left/"+id, "OggS"); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", id, code)
		}
	}
}
