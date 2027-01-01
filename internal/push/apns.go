package push

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sideshow/apns2"
	"github.com/sideshow/apns2/token"
)

// An iOS app registers apns:<device token>, or apns-sandbox:<device token> for a build run from Xcode.
const (
	applePrefix        = "apns:"
	appleSandboxPrefix = "apns-sandbox:"
)

func appleToken(endpoint string) (tok string, sandbox, ok bool) {
	if t, ok := strings.CutPrefix(endpoint, appleSandboxPrefix); ok {
		return t, true, true
	}
	t, ok := strings.CutPrefix(endpoint, applePrefix)
	return t, false, ok
}

// IsApple reports whether endpoint is an iOS app's.
func IsApple(endpoint string) bool {
	_, _, ok := appleToken(endpoint)
	return ok
}

// Apple sends to the iOS app through APNs with the team's auth key.
type Apple struct {
	topic               string
	production, sandbox *apns2.Client
}

// NewApple reads the .p8 auth key at keyFile. topic is the app's bundle id.
func NewApple(keyFile, keyID, teamID, topic string) (*Apple, error) {
	key, err := token.AuthKeyFromFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("apns key: %w", err)
	}
	tok := &token.Token{AuthKey: key, KeyID: keyID, TeamID: teamID}
	return &Apple{topic: topic, production: apns2.NewTokenClient(tok).Production(), sandbox: apns2.NewTokenClient(tok).Development()}, nil
}

// SetHost points both environments at host, for a test.
func (a *Apple) SetHost(host string, c *http.Client) {
	for _, cl := range []*apns2.Client{a.production, a.sandbox} {
		cl.Host, cl.HTTPClient = host, c
	}
}

// send returns the HTTP status APNs answered, gone when the token is no longer valid for this app.
func (a *Apple) send(endpoint string, payload []byte, collapse string) (status int, gone bool, err error) {
	tok, sandbox, _ := appleToken(endpoint)
	n := &apns2.Notification{DeviceToken: tok, Topic: a.topic, Payload: payload, PushType: apns2.PushTypeAlert,
		Priority: apns2.PriorityHigh, Expiration: time.Now().Add(time.Hour), CollapseID: collapse}
	cl := a.production
	if sandbox {
		cl = a.sandbox
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := cl.PushWithContext(ctx, n)
	if err != nil {
		return 0, false, err
	}
	if !res.Sent() {
		err = fmt.Errorf("apns: %s", res.Reason)
	}
	gone = res.StatusCode == http.StatusGone || res.Reason == apns2.ReasonBadDeviceToken || res.Reason == apns2.ReasonDeviceTokenNotForTopic
	return res.StatusCode, gone, err
}

// applePayload is v as an alert, with the rest under "atc" for the app's actions: a session's push
// in its session's thread, a ring as a call. The widget feed has no iOS counterpart.
func applePayload(v any) (payload []byte, collapse string, ok bool) {
	switch m := v.(type) {
	case Message:
		aps := map[string]any{"alert": map[string]string{"title": m.Title, "body": m.Body}, "sound": "default",
			"thread-id": cmp.Or(m.Session, m.Tag), "category": appleCategory(m)}
		atc := m
		atc.Title, atc.Body = "", ""
		b, _ := json.Marshal(map[string]any{"aps": aps, "atc": atc})
		if m.Session == "" {
			collapse = m.Tag
		}
		return b, collapse, true
	case map[string]any:
		ring, _ := m["ring"].(map[string]any)
		if ring == nil {
			return nil, "", false
		}
		reason, _ := ring["reason"].(string)
		aps := map[string]any{"alert": map[string]string{"title": "The assistant is calling", "body": reason}, "sound": "default", "category": "ring"}
		b, _ := json.Marshal(map[string]any{"aps": aps, "atc": map[string]string{"url": "/#/call"}})
		return b, "ring", true
	}
	return nil, "", false
}

// appleCategory picks the actions the iOS app offers: a permission's Allow once and Deny, a reply
// field on a session's push. A question opens the app, whose buttons are fixed when it registers them.
func appleCategory(m Message) string {
	switch {
	case m.Ask != nil && m.Ask.Tool != "" && m.Ask.Open == "":
		return "permission"
	case m.Ask != nil:
		return ""
	case m.Session != "":
		return "reply"
	}
	return ""
}
