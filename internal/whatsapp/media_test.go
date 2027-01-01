package whatsapp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMediaKind(t *testing.T) {
	for _, c := range []struct {
		mime string
		size int
		ptt  bool
		want string
	}{
		{"image/jpeg", 1 << 20, false, "image"},
		{"image/png; charset=binary", 1 << 10, false, "image"},
		{"image/vnd.dwg", 1 << 20, false, "document"},
		{"image/svg+xml", 1 << 10, false, "document"},
		{"image/jpeg", 6 << 20, false, "document"},
		{"video/mp4", 1 << 20, false, "video"},
		{"video/x-matroska", 1 << 20, false, "document"},
		{"audio/ogg", 1 << 10, false, "audio"},
		{"application/octet-stream", 1 << 10, true, "audio"},
		{"application/pdf", 1 << 10, false, "document"},
	} {
		if got := mediaKind(c.mime, c.size, c.ptt); got != c.want {
			t.Errorf("mediaKind(%q, %d, %v) = %q, want %q", c.mime, c.size, c.ptt, got, c.want)
		}
	}
}

func TestMediaTooBig(t *testing.T) {
	asked := 0
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		w.Write([]byte(`{"messageId":"m"}`))
	}))
	defer gw.Close()
	c := &Client{URL: gw.URL, Session: "s", Owner: "12025550100", http: gw.Client()}
	if _, err := c.Media(context.Background(), make([]byte, maxFile), "video/mp4", "a.mp4", "", false); err != nil || asked != 1 {
		t.Errorf("a file of maxFile: %v, %d requests", err, asked)
	}
	if _, err := c.Media(context.Background(), make([]byte, maxFile+1), "video/mp4", "a.mp4", "", false); err == nil || asked != 1 {
		t.Errorf("a bigger file: %v, %d requests, want an error and none sent", err, asked)
	}
}
