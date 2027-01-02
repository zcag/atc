package root

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// owner is the one user who approves, as the passkey library wants it.
type owner struct {
	ID    []byte                `json:"id"`
	Creds []webauthn.Credential `json:"passkeys"`
}

func (o owner) WebAuthnID() []byte                         { return o.ID }
func (o owner) WebAuthnName() string                       { return "root approvals" }
func (o owner) WebAuthnDisplayName() string                { return "Root approvals" }
func (o owner) WebAuthnCredentials() []webauthn.Credential { return o.Creds }

// signing is a challenge handed to a browser: good once, for one request as it was shown, for one answer.
type signing struct {
	session *webauthn.SessionData
	id      string
	seen    string
	hour    bool
	until   time.Time
}

type enrolling struct {
	code    string
	until   time.Time
	session *webauthn.SessionData
}

const signTTL = 2 * time.Minute

func newWebAuthn(c Config) (*webauthn.WebAuthn, error) {
	return webauthn.New(&webauthn.Config{RPID: c.RPID, RPDisplayName: "Root approvals", RPOrigins: []string{c.Origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementPreferred, UserVerification: protocol.VerificationRequired}})
}

func (s *Service) passkeysPath() string { return filepath.Join(s.c.Dir, "passkeys.json") }

func (s *Service) owner() (o owner, err error) {
	b, err := readOwn(s.passkeysPath())
	if errors.Is(err, os.ErrNotExist) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	return o, json.Unmarshal(b, &o)
}

func (s *Service) enrolled() bool {
	o, err := s.owner()
	return err == nil && len(o.Creds) > 0
}

func (s *Service) beginSign(r *request, seen string, hour bool) (*protocol.CredentialAssertion, error) {
	if err := s.refresh(r); err != nil {
		return nil, fmt.Errorf("this can't run any more: %w", err)
	}
	o, err := s.owner()
	if err != nil {
		return nil, err
	}
	opts, sess, err := s.wa.BeginLogin(o, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	if !r.open() {
		return nil, errNotWaiting
	}
	if !same(r.seen(), seen) {
		return nil, errChanged
	}
	s.signs[sess.Challenge] = signing{sess, r.ID, seen, hour, s.now().Add(signTTL)}
	return opts, nil
}

// finishSign checks a signature against the challenge it answers, which is spent either way, and approves what that
// challenge was made for.
func (s *Service) finishSign(id string, q *http.Request) error {
	a, err := protocol.ParseCredentialRequestResponse(q)
	if err != nil {
		return err
	}
	client := a.Response.CollectedClientData
	s.mu.Lock()
	x, ok := s.signs[client.Challenge]
	delete(s.signs, client.Challenge)
	s.mu.Unlock()
	if !ok || !x.until.After(s.now()) {
		return errors.New("that signature is used up or too old")
	}
	if x.id != id {
		return errors.New("that signature is for another request")
	}
	if client.Origin != s.c.Origin {
		return fmt.Errorf("signed on %s, not here", client.Origin)
	}
	o, err := s.owner()
	if err != nil {
		return err
	}
	if _, err := s.wa.ValidateLogin(o, *x.session, a); err != nil {
		return err
	}
	if !a.Response.AuthenticatorData.Flags.UserVerified() {
		return errors.New("the device did not check who you are")
	}
	return s.decide(x.id, x.seen, true, x.hour)
}

const enrollTTL = 10 * time.Minute

func (s *Service) openEnroll() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code = enrolling{code: random(), until: s.now().Add(enrollTTL)}
	return s.c.Origin + "/enroll/" + s.code.code
}

func (s *Service) enrollOpen(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code.code != "" && same(s.code.code, code) && s.code.until.After(s.now())
}

func (s *Service) beginEnroll() (*protocol.CredentialCreation, error) {
	o, err := s.owner()
	if err != nil {
		return nil, err
	}
	if len(o.ID) == 0 {
		o.ID = []byte(random())
	}
	var have []protocol.CredentialDescriptor
	for _, c := range o.Creds {
		have = append(have, c.Descriptor())
	}
	opts, sess, err := s.wa.BeginRegistration(o, webauthn.WithExclusions(have))
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code.session = sess
	return opts, nil
}

func (s *Service) finishEnroll(q *http.Request) error {
	s.mu.Lock()
	sess := s.code.session
	s.code.session = nil
	s.mu.Unlock()
	if sess == nil {
		return errors.New("start over")
	}
	o, err := s.owner()
	if err != nil {
		return err
	}
	o.ID = sess.UserID
	c, err := s.wa.FinishRegistration(o, *sess, q)
	if err != nil {
		return err
	}
	o.Creds = append(o.Creds, *c)
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.passkeysPath() + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.passkeysPath()); err != nil {
		return err
	}
	s.mu.Lock()
	s.code = enrolling{}
	s.mu.Unlock()
	s.record(&request{ID: "-", At: s.now()}, "passkey added")
	return nil
}

func (c Config) host() string {
	u, err := url.Parse(c.Origin)
	if err != nil {
		return ""
	}
	return u.Host
}
