package whatsapp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMentions(t *testing.T) {
	var sent map[string]any
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/groups/1@g.us"):
			w.Write([]byte(`{"id":"1@g.us","participants":[{"id":"12025550100@c.us","number":"12025550100"},{"id":"91600000000777@lid","number":"12025550111"},{"id":"91600000000888@lid","number":""},{"id":"12025550122@c.us","number":"12025550122"},{"id":"12025550133@c.us","number":"12025550133"}]}`))
		case strings.HasSuffix(p, "/contacts/91600000000888@lid/phone"):
			w.Write([]byte(`{"phone":"+12025550144"}`))
		case strings.HasSuffix(p, "/contacts/12025550111@c.us"):
			w.Write([]byte(`{"name":"Şule Kaya","pushName":"sule"}`))
		case strings.HasSuffix(p, "/contacts/12025550144@c.us"):
			w.Write([]byte(`{"pushName":"Ada"}`))
		case strings.HasSuffix(p, "/contacts/12025550122@c.us"), strings.HasSuffix(p, "/contacts/12025550133@c.us"):
			w.Write([]byte(`{"pushName":"Ali Veli"}`))
		case strings.HasSuffix(p, "/messages/send-text"), strings.HasSuffix(p, "/messages/send-document"), strings.HasSuffix(p, "/messages/edit"):
			sent = nil
			json.NewDecoder(r.Body).Decode(&sent)
			w.Write([]byte(`{"messageId":"m"}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer gw.Close()
	for k, v := range map[string]string{"URL": gw.URL, "KEY": "k", "SESSION": "s", "OWNER": "12025550100", "SECRET": "0123456789abcdef"} {
		t.Setenv("ATC_WHATSAPP_"+k, v)
	}
	c := FromEnv()
	guests := filepath.Join(t.TempDir(), "guests")
	os.WriteFile(guests, []byte("boss 12025550100\n"), 0o600)
	c.Guests = &Guests{Path: guests}
	ctx := To(context.Background(), "1@g.us")
	g, _ := c.Group(ctx, "1@g.us")

	got := c.NameMentions(ctx, g, "@Boss, @ŞULE and @ada: is @ali in? mail a@b.com, @nobody")
	if want := "@12025550100, @12025550111 and @91600000000888: is @ali in? mail a@b.com, @nobody"; got != want {
		t.Errorf("names:\n got %q\nwant %q", got, want)
	}
	if _, err := c.Text(ctx, got+" @12025550100 @12025550199 at 5", ""); err != nil {
		t.Fatal(err)
	}
	if want := "@12025550100, @91600000000777 and @91600000000888: is @ali in? mail a@b.com, @nobody @12025550100 @12025550199 at 5"; sent["text"] != want {
		t.Errorf("text:\n got %q\nwant %q", sent["text"], want)
	}
	var ids []string
	for _, id := range sent["mentions"].([]any) {
		ids = append(ids, id.(string))
	}
	if want := []string{"12025550100@c.us", "91600000000777@lid", "91600000000888@lid", "12025550199@c.us"}; !slices.Equal(ids, want) {
		t.Errorf("mentions %v, want %v", ids, want)
	}

	c.Media(ctx, []byte("x"), "application/pdf", "a.pdf", "@sule the draft", false)
	if sent["caption"] != "@91600000000777 the draft" || !slices.Equal(sent["mentions"].([]any), []any{"91600000000777@lid"}) {
		t.Errorf("caption %q mentions %v", sent["caption"], sent["mentions"])
	}
	c.Edit(ctx, "m", "@12025550111 fixed")
	if sent["body"] != "@91600000000777 fixed" || !slices.Equal(sent["mentions"].([]any), []any{"91600000000777@lid"}) {
		t.Errorf("edit %q mentions %v", sent["body"], sent["mentions"])
	}

	sent = nil
	c.Text(To(context.Background(), "12025550100@c.us"), "@12025550100", "")
	if sent["mentions"] != nil {
		t.Error("a direct chat got mentions")
	}
}
