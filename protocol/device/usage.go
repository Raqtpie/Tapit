package device

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Usage contains only host-observed quota windows. Account identifiers,
// plan names and raw provider responses never enter the device snapshot.
type Usage struct {
	Windows []UsageWindow `json:"windows"`
}

type UsageWindow struct {
	WindowMinutes int    `json:"window_minutes"`
	Remaining     int    `json:"remaining"`       // percent, including an explicit zero
	ResetsAt      int64  `json:"resets_at"`       // Unix seconds
	Model         string `json:"model,omitempty"` // AGY quota group or model
}

// Zero is meaningful for every measurement. Reject missing or null fields.
func (w *UsageWindow) UnmarshalJSON(data []byte) error {
	type window UsageWindow
	v := window{WindowMinutes: -1, Remaining: -1, ResetsAt: -1}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	if !UsageWindow(v).Valid() {
		return errors.New("invalid usage window")
	}
	*w = UsageWindow(v)
	return nil
}

func (w UsageWindow) Valid() bool {
	if w.WindowMinutes < 0 || w.WindowMinutes > 365*24*60 || w.Remaining < 0 || w.Remaining > 100 ||
		w.ResetsAt < 0 || w.ResetsAt > 253402300799 { // Unix seconds through 9999-12-31
		return false
	}
	if w.Model == "" {
		return w.WindowMinutes != 0 && w.ResetsAt != 0
	}
	// Native AGY quotas can omit the window duration or the next reset.
	if !utf8.ValidString(w.Model) || utf8.RuneCountInString(w.Model) > 80 || strings.TrimSpace(w.Model) != w.Model ||
		strings.ContainsAny(w.Model, "@\u2028\u2029\ufffd") || strings.Contains(w.Model, "://") {
		return false
	}
	return !strings.ContainsFunc(w.Model, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
}

func (u *Usage) Valid() bool {
	if u == nil || len(u.Windows) == 0 || len(u.Windows) > 32 {
		return false
	}
	grouped := u.Windows[0].Model != ""
	if !grouped && len(u.Windows) > 3 {
		return false
	}
	type key struct {
		model   string
		minutes int
	}
	seen := make(map[key]bool, len(u.Windows))
	for _, w := range u.Windows {
		k := key{w.Model, w.WindowMinutes}
		if !w.Valid() || (w.Model != "") != grouped || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

func (u *Usage) ValidFor(agent string) bool {
	return u.Valid() && (u.Windows[0].Model != "") == (agent == "agy")
}

// Current returns an independent snapshot. Expiry can occur in transit, so
// filter at projection time instead of making a valid frame fail to decode.
func (u *Usage) Current(now int64) *Usage {
	if !u.Valid() {
		return nil
	}
	var out Usage
	for _, w := range u.Windows {
		if w.ResetsAt == 0 || w.ResetsAt > now {
			out.Windows = append(out.Windows, w)
		}
	}
	if len(out.Windows) == 0 {
		return nil
	}
	return &out
}
