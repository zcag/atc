package server

import (
	"bytes"
	"compress/flate"
	"io"
	"log"
	"net/http"
	"slices"
	"time"
)

const maxClip = 4 << 20

// dictate turns one clip of speech from a prompt box into text. The page sends a clip again as it grows, so
// ?lang= names the language an earlier reading of it was heard in: detecting it costs as much as the transcription.
func (s *Server) dictate(w http.ResponseWriter, r *http.Request) {
	if s.Voice.STT == "" {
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
	lang := r.URL.Query().Get("lang")
	if slices.Contains(s.Voice.STTLanguages, lang) {
		text, _, err = s.whisper(r.Context(), audio, "clip.wav", lang)
	} else {
		text, lang, err = s.transcribe(r.Context(), audio, "clip.wav")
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
	reply(w, map[string]string{"text": text, "lang": lang})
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
