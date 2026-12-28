package protocol

import (
	"bytes"
	"encoding/hex"
	"encoding/json"

	"strings"
)

// Push registration is private device-to-daemon data. Neither it nor an
// inner frame is ever the anonymous wake payload.
type PushRegister struct {
	Platform string `json:"platform"`
	Token    string `json:"token"`

	Events []string `json:"events"`
}
type PushUnregister struct {
	Platform string `json:"platform"`
	Token    string `json:"token"`
}

func (PushRegister) Kind() string   { return "device.push.register" }
func (PushUnregister) Kind() string { return "device.push.unregister" }
func (r PushUnregister) Valid() bool {
	if !label(r.Token, 4096) || strings.Contains(r.Token, "://") || strings.ContainsFunc(r.Token, func(c rune) bool { return c < 33 || c > 126 }) {
		return false
	}
	switch r.Platform {
	case "fcm":
		return true
	case "apns":
		_, err := hex.DecodeString(r.Token)
		return err == nil
	}
	return false
}
func event(s string) bool { return s == "approval" || s == "done" }
func (r PushRegister) Valid() bool {
	if !(PushUnregister{Platform: r.Platform, Token: r.Token}).Valid() || len(r.Events) < 1 || len(r.Events) > 2 {
		return false
	}
	for i, e := range r.Events {
		if !event(e) || i > 0 && e == r.Events[0] {
			return false
		}
	}
	return true
}

// Routes can only be resolved by the original paired device, over the
// authenticated control channel. No notification can submit a decision.
type PushResolve struct {
	Route string `json:"route"`
}

func (PushResolve) Kind() string  { return "device.push.resolve" }
func (r PushResolve) Valid() bool { return (Wake{Event: "done", Route: r.Route}).Valid() }

type PushTarget struct {
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
}

func (PushTarget) Kind() string  { return "device.push.target" }
func (r PushTarget) Valid() bool { return label(r.Agent, 128) && label(r.SessionID, 4096) }

// Wake is deliberately NOT a Payload. It cannot contain a provider token,
// message, actual session ID or command. Route is an independent random
// 16-byte handle in lower-case hex, resolved on-device after waking.
type Wake struct {
	Event string `json:"event"`
	Route string `json:"route"`
}

func (w Wake) Valid() bool {
	if !event(w.Event) || len(w.Route) != 32 || strings.ToLower(w.Route) != w.Route {
		return false
	}
	_, err := hex.DecodeString(w.Route)
	return err == nil
}

type wakeWire Wake

func (w Wake) MarshalJSON() ([]byte, error) {
	if !w.Valid() {
		return nil, ErrInvalid
	}
	return json.Marshal(wakeWire(w))
}
func (w *Wake) UnmarshalJSON(data []byte) error {
	var v wakeWire
	if len(data) > MaxBytes || !unique(json.NewDecoder(bytes.NewReader(data)), 0) || !strict(data, &v) || !Wake(v).Valid() {
		return ErrInvalid
	}
	*w = Wake(v)
	return nil
}
