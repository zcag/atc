package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zcag/atc/internal/whatsapp"
	"github.com/zcag/atc/modes"
)

const (
	leftMax  = 8 << 20
	leftKeep = 7 * 24 * time.Hour
	leftLate = 3 * time.Minute
)

var leftRetry = 20 * time.Second

// leftID names a voice message by when it was recorded (Unix ms) and something random, so messages go in
// the order they were said and one uploaded twice is delivered once.
var leftID = regexp.MustCompile(`^\d{13}-[0-9a-f]{8}$`)

func (s *Server) leftDir() string { return filepath.Join(s.StateDir, "left") }

// leave takes a voice message for the assistant, recorded on the phone without a call. It is on disk before
// the phone hears it arrived, since the phone then drops its own copy.
func (s *Server) leave(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !leftID.MatchString(id) || s.StateDir == "" {
		http.NotFound(w, r)
		return
	}
	audio, err := io.ReadAll(http.MaxBytesReader(w, r.Body, leftMax))
	if err != nil || len(audio) == 0 {
		http.Error(w, "send an Ogg recording, at most 8 MB", http.StatusBadRequest)
		return
	}
	path := filepath.Join(s.leftDir(), id)
	if exists(path+".ogg") || exists(path+".sent") {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	os.MkdirAll(s.leftDir(), 0o700)
	err = os.WriteFile(path+".part", audio, 0o600)
	if err == nil {
		err = os.Rename(path+".part", path+".ogg")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("left: voice message %s, %d KB", id, len(audio)>>10)
	select {
	case s.left <- struct{}{}:
	default:
	}
	w.WriteHeader(http.StatusAccepted)
}

// deliverLeft passes left messages on, oldest first, and keeps trying one the assistant can't take yet.
func (s *Server) deliverLeft(ctx context.Context) {
	for {
		var again <-chan time.Time
		waiting, _ := filepath.Glob(filepath.Join(s.leftDir(), "*.ogg"))
		for _, path := range waiting {
			if err := s.deliver(path); err != nil {
				log.Printf("left: %s: %v, trying again", filepath.Base(path), err)
				again = time.After(leftRetry)
				break
			}
		}
		sent, _ := filepath.Glob(filepath.Join(s.leftDir(), "*.sent"))
		for _, path := range sent {
			if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) > leftKeep {
				os.Remove(path)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.left:
		case <-again:
		}
	}
}

func (s *Server) deliver(path string) error {
	ctx, cancel := waContext()
	defer cancel()
	if s.Hub != nil && !s.hubUp() {
		return errors.New("the assistant's hub is not up")
	}
	audio, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	said, voice, err := s.waPrompt(ctx, whatsapp.Message{Type: "voice", Media: &whatsapp.Media{Mimetype: "audio/ogg", Data: base64.StdEncoding.EncodeToString(audio)}})
	if err != nil {
		return err
	}
	if err := s.tellAssistant(ctx, leftPrompt(said, leftAt(path), s.WhatsApp != nil), voice); err != nil {
		return err
	}
	return os.Rename(path, strings.TrimSuffix(path, ".ogg")+".sent")
}

func leftAt(path string) time.Time {
	ms, _ := strconv.ParseInt(filepath.Base(path)[:13], 10, 64)
	return time.UnixMilli(ms)
}

func leftPrompt(said string, at time.Time, onWhatsApp bool) string {
	late := ""
	if time.Since(at) > leftLate {
		late = fmt.Sprintf(modes.Line("left.late"), at.Format("Mon 15:04"))
	}
	answer := ""
	if onWhatsApp {
		answer = " " + modes.Line("left.wa")
	}
	return said + "\n\n[" + modes.Line("left.voice") + late + answer + "]"
}

// tellAssistant is the user writing to the assistant with no screen open: the answer comes on WhatsApp, or without it as
// a push from the assistant's own conversation.
func (s *Server) tellAssistant(ctx context.Context, text, voice string) error {
	if s.WhatsApp != nil {
		return s.waType(ctx, waMsg{}, text, voice)
	}
	if s.Hub != nil {
		return s.hubSend(ctx, "atc", text)
	}
	id, err := s.keep(ctx, hubName, false)
	if err != nil {
		return err
	}
	x, err := s.waReady(ctx, id)
	if err != nil {
		return err
	}
	return s.Term.Send(ctx, x.ID, text)
}
