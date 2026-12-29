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
	post := func(set, clip string) (int, string) {
		s.Voice.DictateLanguage = set
		w := httptest.NewRecorder()
		s.dictate(w, httptest.NewRequest("POST", "/api/dictate", strings.NewReader(clip)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	for _, c := range []struct{ set, clip, body, lang string }{
		{"", "clip", `{"text":"Fix the header."}`, "en"},
		{"tr", "clip", `{"text":"Fix the header."}`, "tr"},
		{"auto", "clip", `{"text":"Fix the header."}`, ""},
		{"", "stuck", `{"text":""}`, "en"},
	} {
		code, body := post(c.set, c.clip)
		if code != 200 || body != c.body || asked[len(asked)-1] != c.lang {
			t.Errorf("%s %s: %d %s, asked in %q", c.set, c.clip, code, body, asked[len(asked)-1])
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

func TestUnstuck(t *testing.T) {
	for in, want := range map[string]string{
		"Altyazı M.K.":                        "",
		"Altyazı M.K. Altyazı M.K.":           "",
		"Субтитры сделал DimaTorzok":          "",
		"Fix it. Altyazı M.K.":                "Fix it.",
		"send it, send it the of a a a a a a": "send it, send it the of",
		"no, no, no, wait":                    "no, no, no, wait",
		"Listeye altyazı ekle.":               "Listeye altyazı ekle.",
	} {
		if got := unstuck(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestDictateFastModel(t *testing.T) {
	says := func(text string, code int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"text":%q}`, text)
		}))
	}
	fast, slow, down := says("fast", 200), says("slow", 200), says("", 500)
	defer fast.Close()
	defer slow.Close()
	defer down.Close()
	for _, c := range []struct {
		url, stt string
		code     int
		body     string
	}{
		{fast.URL, slow.URL, 200, `{"text":"fast"}`},
		{down.URL, slow.URL, 200, `{"text":"slow"}`},
		{fast.URL, "", 200, `{"text":"fast"}`},
		{down.URL, "", 502, ""},
	} {
		s, w := &Server{Voice: Voice{Dictate: c.url, STT: c.stt}}, httptest.NewRecorder()
		s.dictate(w, httptest.NewRequest("POST", "/api/dictate", strings.NewReader("clip")))
		if w.Code != c.code || (c.body != "" && strings.TrimSpace(w.Body.String()) != c.body) {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body)
		}
	}
}
