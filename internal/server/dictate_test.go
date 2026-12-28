package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDictate(t *testing.T) {
	var asked []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, _ := r.FormFile("file")
		clip, _ := io.ReadAll(f)
		asked = append(asked, r.FormValue("language"))
		text := "Fix the header."
		if string(clip) == "stuck" {
			text = strings.Repeat("A.C.", 60)
		}
		fmt.Fprintf(w, `{"text":%q,"language":"en"}`, text)
	}))
	defer up.Close()
	s := &Server{Voice: Voice{STT: up.URL, STTModel: "whisper-1", STTLanguages: []string{"en", "tr"}}}
	post := func(q, clip string) (int, string) {
		w := httptest.NewRecorder()
		s.dictate(w, httptest.NewRequest("POST", "/api/dictate"+q, strings.NewReader(clip)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	for _, c := range []struct{ q, clip, body, lang string }{
		{"", "clip", `{"lang":"en","text":"Fix the header."}`, ""},
		{"?lang=tr", "clip", `{"lang":"tr","text":"Fix the header."}`, "tr"},
		{"?lang=xx", "clip", `{"lang":"en","text":"Fix the header."}`, ""},
		{"", "stuck", `{"lang":"en","text":""}`, ""},
	} {
		code, body := post(c.q, c.clip)
		if code != 200 || body != c.body || asked[len(asked)-1] != c.lang {
			t.Errorf("%s %s: %d %s, asked in %q", c.q, c.clip, code, body, asked[len(asked)-1])
		}
	}
	if code, _ := post("", ""); code != http.StatusBadRequest {
		t.Errorf("an empty clip gives %d", code)
	}
	s.Voice.STT = ""
	if code, _ := post("", "clip"); code != http.StatusNotFound {
		t.Errorf("without speech to text it gives %d", code)
	}
}

func TestLooped(t *testing.T) {
	if looped("Okay, so the list flickers when I switch quickly, and I think the preview is still mounted. Can you check where it gets closed?") {
		t.Error("ordinary speech taken for a loop")
	}
}
