package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAppleGetsAlertsAndRingsButNoWidgetFeed(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any
	var collapse []string
	apns := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dead") {
			w.WriteHeader(http.StatusGone)
			io.WriteString(w, `{"reason":"Unregistered"}`)
			return
		}
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		got, collapse = append(got, b), append(collapse, r.Header.Get("apns-collapse-id"))
		mu.Unlock()
	}))
	apns.EnableHTTP2 = true
	apns.StartTLS()
	defer apns.Close()

	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	keyFile := filepath.Join(t.TempDir(), "key.p8")
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	a, err := NewApple(keyFile, "KEY", "TEAM", "io.github.zcag.atc")
	if err != nil {
		t.Fatal(err)
	}
	a.SetHost(apns.URL, apns.Client())

	p, _ := Open(filepath.Join(t.TempDir(), "devices.json"))
	p.Apple = a
	p.Add(Device{Endpoint: "apns:ipad", Name: "iPad"})
	p.Add(Device{Endpoint: "apns:dead", Name: "old iPad"})

	p.SendWidget(map[string]any{"sessions": []any{}})
	p.Send(Message{Title: "fix the build", Body: "Finished.", Tag: "s1/turn", Session: "s1", URL: "/#/s/s1"})
	p.Send(Message{Title: "deploy", Body: "Wants to run make deploy", Session: "s2", Ask: &Ask{SID: "s2", ID: "a", Key: "k", Tool: "Bash"}})
	p.Ring("standup in 5")
	if len(got) != 3 {
		t.Fatalf("got %d pushes, want 3 (no widget feed)", len(got))
	}
	if n := len(p.Devices()); n != 1 {
		t.Fatalf("an unregistered token was kept: %d devices", n)
	}
	aps := func(i int) map[string]any { return got[i]["aps"].(map[string]any) }
	if aps(0)["category"] != "reply" || aps(0)["thread-id"] != "s1" || got[0]["atc"].(map[string]any)["url"] != "/#/s/s1" || collapse[0] != "" {
		t.Fatalf("a turn: %v %q", got[0], collapse[0])
	}
	if aps(1)["category"] != "permission" || got[1]["atc"].(map[string]any)["ask"].(map[string]any)["key"] != "k" {
		t.Fatalf("a permission: %v", got[1])
	}
	if aps(2)["category"] != "ring" || collapse[2] != "ring" {
		t.Fatalf("a ring: %v", got[2])
	}
}
