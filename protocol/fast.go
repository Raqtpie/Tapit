package protocol

import (
	"slices"

	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/session"
)

// RequestsFast identifies explicit changes, including a request to disable
// Fast. Neither case may silently fall back to a legacy model-only write.
func RequestsFast(p Payload) bool {
	switch v := p.(type) {
	case *session.Start:
		return v != nil && v.Fast != nil
	case *message.Send:
		return v != nil && v.Fast != nil
	case *model.Set:
		return v != nil && v.Fast != nil
	case session.Start:
		return v.Fast != nil
	case message.Send:
		return v.Fast != nil
	case model.Set:
		return v.Fast != nil
	}
	return false
}

func standardModels(rows []session.Model) []session.Model {
	if !slices.ContainsFunc(rows, func(m session.Model) bool { return m.Fast }) {
		return rows
	}
	out := slices.Clone(rows)
	for i := range out {
		out[i].Fast = false
	}
	return out
}

// Older peers use strict JSON decoders. Strip the optional setting and all
// catalog flags on their link without changing another peer's snapshot.
func withoutFast(p Payload) Payload {
	switch v := p.(type) {
	case *session.Snapshot:
		r := *v
		r.Models = standardModels(r.Models)
		r.Projects = slices.Clone(r.Projects)
		for i := range r.Projects {
			r.Projects[i].StartModels = standardModels(r.Projects[i].StartModels)
		}
		return &r
	case *model.Snapshot:
		r := *v
		r.Models = standardModels(r.Models)
		r.Fast = nil
		return &r
	}
	return p
}
