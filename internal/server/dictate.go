package server

import (
	"bytes"
	"cmp"
	"compress/flate"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const maxClip = 4 << 20

// dictate turns one clip of speech from a prompt box into text, in English unless ATC_DICTATE_LANGUAGE names another
// language, or "auto" to detect it, which makes every reading slower. ATC_DICTATE_URL reads it with a faster model
// than voice notes need; when that one fails, theirs steps in.
func (s *Server) dictate(w http.ResponseWriter, r *http.Request) {
	if !s.canDictate() {
		http.Error(w, "atc on "+s.Host+" has no speech to text (ATC_STT_URL)", http.StatusNotFound)
		return
	}
	audio, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxClip))
	if err != nil || len(audio) == 0 {
		http.Error(w, "send a WAV clip, at most 4 MB", http.StatusBadRequest)
		return
	}
	at := time.Now()
	var text string
	lang, fast := cmp.Or(s.Voice.DictateLanguage, "en"), s.Voice.Dictate != ""
	if fast {
		text, _, err = s.read(r.Context(), s.Voice.Dictate, s.Voice.DictateModel, audio, "clip.wav", strings.TrimPrefix(lang, "auto"), headerWords(r))
		if err != nil && s.Voice.STT != "" && r.Context().Err() == nil {
			log.Printf("dictate: %v, using ATC_STT_URL", err)
			fast = false
		}
	}
	switch {
	case fast:
	case lang == "auto":
		text, _, err = s.transcribe(r.Context(), audio, "clip.wav", headerWords(r))
	default:
		text, _, err = s.whisper(r.Context(), audio, "clip.wav", lang, headerWords(r))
	}
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		log.Printf("dictate: %v", err)
		http.Error(w, "speech to text: "+err.Error(), http.StatusBadGateway)
		return
	}
	if looped(text) {
		log.Printf("dictate: dropped a looped reading of %d KB in %s", len(audio)>>10, time.Since(at).Round(time.Millisecond))
		text = ""
	}
	reply(w, map[string]string{"text": unstuck(text)})
}

func (s *Server) canDictate() bool { return cmp.Or(s.Voice.Dictate, s.Voice.STT) != "" }

// headerWords are the names the page expects to be said, the session's files and terms, as a sentence: Whisper writes
// in the style of its prompt, so a bare list costs the full stops and capitals.
func headerWords(r *http.Request) string {
	words, _ := url.QueryUnescape(r.Header.Get("X-Words"))
	if rs := []rune(words); len(rs) > 500 {
		words = string(rs[:500])
	}
	if words == "" {
		return ""
	}
	return "Okay, let's look at this. It's about " + words + "."
}

// credits are the lines Whisper learned from subtitle files and writes when it hears noise instead of speech.
var credits = regexp.MustCompile(`(?i)(altyazı\s*:?\s*m\.?\s*k\.?|субтитры (сделал|создавал|делал)\S*( \S+)?|(subtitles|captions|transcribed) by [^.\n]*|[^.\n]*amara\.org[^.\n]*|izlediğiniz için teşekkür(ler| ederim)|thank(s| you) for watching)[.!]*`)

// unstuck takes out subtitle credits, and a last word repeated five times or more, which is Whisper stuck on noise.
func unstuck(text string) string {
	words := strings.Fields(credits.ReplaceAllString(text, " "))
	n := len(words)
	for n > 0 && strings.EqualFold(strings.Trim(words[n-1], ".,!"), strings.Trim(words[len(words)-1], ".,!")) {
		n--
	}
	if len(words)-n >= 5 {
		words = words[:n]
	}
	return strings.Join(words, " ")
}

// looped tells a reading where Whisper got stuck repeating itself, by its own measure: text that compresses over 2.4 times.
func looped(text string) bool {
	if len(text) < 80 {
		return false
	}
	var b bytes.Buffer
	z, _ := flate.NewWriter(&b, flate.DefaultCompression)
	io.WriteString(z, text)
	z.Close()
	return float64(len(text))/float64(b.Len()) > 2.4
}
