// Package model handles thread-scoped host settings, distinct from the
// override on one message and the model recorded for an earlier reply.
package model

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"tapit/protocol/session"
)

type Read struct {
	SessionID string `json:"session_id"`
}
type Set struct {
	SessionID string `json:"session_id"`
	Model     string `json:"model"`
	Effort    string `json:"effort,omitempty"`
	Fast      *bool  `json:"fast,omitempty"` // nil leaves the session's speed unchanged.
	Revision  string `json:"revision"`
}
type Snapshot struct {
	Models    []session.Model `json:"models,omitempty"`
	SessionID string          `json:"session_id"`
	Model     string          `json:"model"`
	Effort    string          `json:"effort,omitempty"`
	Fast      *bool           `json:"fast,omitempty"` // nil means unknown or unsupported.
	Revision  string          `json:"revision"`
	Writable  bool            `json:"writable"`
}

func (Read) Kind() string     { return "model.read" }
func (Set) Kind() string      { return "model.set" }
func (Snapshot) Kind() string { return "model.snapshot" }
func label(s string, n int) bool {
	return len(s) <= n && strings.TrimSpace(s) == s && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) < 0
}
func (v Read) Valid() bool { return v.SessionID != "" && label(v.SessionID, 256) }
func (v Set) Valid() bool {
	return Read{v.SessionID}.Valid() && v.Model != "" && label(v.Model, 256) && label(v.Effort, 48) && v.Revision != "" && label(v.Revision, 160)
}
func (v Snapshot) Valid() bool {
	// Records are already bounded by the wire byte budget. Keep every valid row.
	seen := map[string]bool{}
	for _, row := range v.Models {
		if row.ID == "" || !label(row.ID, 256) || !label(row.Name, 256) || seen[row.ID] {
			return false
		}
		seen[row.ID] = true
		for _, e := range row.Efforts {
			if e == "" || !label(e, 48) {
				return false
			}
		}
	}
	return (v.Fast == nil || v.Model != "") && Read{v.SessionID}.Valid() && label(v.Model, 256) && label(v.Effort, 48) && label(v.Revision, 160) && (!v.Writable || (v.Revision != "" && v.Model != ""))
}
