package root

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cbor "github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// key is a passkey in software. Each field that lies makes it answer as an attacker's would.
type key struct {
	priv   *ecdsa.PrivateKey
	id     []byte
	origin string
	rpid   string
	flags  byte
}

func newKey(origin, rpid string) *key {
	p, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	id := make([]byte, 16)
	rand.Read(id)
	return &key{p, id, origin, rpid, 0x05}
}

var b64 = base64.RawURLEncoding

func (k *key) client(kind, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return b
}

func (k *key) auth(flags byte) []byte {
	h := sha256.Sum256([]byte(k.rpid))
	return binary.BigEndian.AppendUint32(append(h[:], flags), 0)
}

func (k *key) register(challenge string) map[string]any {
	c := k.client("webauthn.create", challenge)
	pub, _ := k.priv.PublicKey.Bytes()
	cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: pub[1:33], -3: pub[33:]})
	a := append(k.auth(0x45), make([]byte, 16)...)
	a = binary.BigEndian.AppendUint16(a, uint16(len(k.id)))
	a = append(append(a, k.id...), cose...)
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": a})
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(c), "attestationObject": b64.EncodeToString(att)}}
}

func (k *key) sign(challenge string) map[string]any {
	c, a := k.client("webauthn.get", challenge), k.auth(k.flags)
	ch := sha256.Sum256(c)
	h := sha256.Sum256(append(append([]byte{}, a...), ch[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.priv, h[:])
	return map[string]any{"id": b64.EncodeToString(k.id), "rawId": b64.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64.EncodeToString(c), "authenticatorData": b64.EncodeToString(a), "signature": b64.EncodeToString(sig)}}
}

const origin = "https://box.example.ts.net:943"

// web sends one request to the approval page as a browser on the page would.
func web(s *Service, method, path string, body any) (int, string) {
	var in io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	q := httptest.NewRequest(method, origin+path, in)
	w := httptest.NewRecorder()
	s.Web().ServeHTTP(w, q)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func challenge(t *testing.T, s *Service, path string) string {
	t.Helper()
	if _, body := web(s, "GET", strings.TrimSuffix(strings.Split(path, "?")[0], "/sign"), nil); strings.Contains(body, "data-seen") {
		_, seen, _ := strings.Cut(body, `data-seen="`)
		seen, _, _ = strings.Cut(seen, `"`)
		p, q, _ := strings.Cut(path, "?")
		path = p + "?seen=" + seen + "&" + q
	}
	code, body := web(s, "POST", path, nil)
	if code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, code, body)
	}
	var v struct{ PublicKey struct{ Challenge string } }
	json.Unmarshal([]byte(body), &v)
	return v.PublicKey.Challenge
}

func enrolled(t *testing.T, s *Service) *key {
	t.Helper()
	k := newKey(origin, "example.ts.net")
	p := strings.TrimPrefix(s.openEnroll(), origin)
	if code, body := web(s, "POST", p+"/approve", k.register(challenge(t, s, p+"/sign"))); code != http.StatusNoContent {
		t.Fatalf("enroll: %d %s", code, body)
	}
	return k
}
