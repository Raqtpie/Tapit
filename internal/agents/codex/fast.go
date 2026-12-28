package codex

import (
	"context"

	"tapit/protocol/model"
)

// Only the live catalog can offer Fast. Names, model families and the legacy
// additionalSpeedTiers are not reliable. "fast" is not a serviceTierForTurn ID.
func (m nativeModel) supportsFast() bool {
	if m.Hidden || m.Model == "" {
		return false
	}
	for _, tier := range m.ServiceTiers {
		if tier.ID == "priority" {
			return true
		}
	}
	return false
}

func fastModel(rows []nativeModel, name string) bool {
	found := false
	for _, m := range rows {
		if m.Model == name && !m.Hidden {
			if found || !m.supportsFast() {
				return false
			}
			found = true
		}
	}
	return found
}

func serviceTier(enabled bool) string {
	if enabled {
		return "priority"
	}
	return "default"
}

// A null serviceTier is a real response with no priority selection. A missing
// field (older host) or another service tier must never be presented as Off.
func nativeFast(raw string) *bool {
	switch raw {
	case `"priority"`, `"default"`, "null":
		on := raw == `"priority"`
		return &on
	}
	return nil
}

// Do not use the server's default provider catalog to authorize a change on
// an existing thread. A project or another client can select a different one.
func catalogSnapshot(m model.Snapshot, rows []nativeModel) model.Snapshot {
	m.Models = modelCatalog(rows)
	if len(m.Models) == 0 || !m.Valid() {
		m.Models, m.Fast = nil, nil
	} else if !fastModel(rows, m.Model) {
		m.Fast = nil
	}
	return m
}

func (c *client) permitted(ctx context.Context, provider, name, effort string, fast *bool, keepEffort bool) bool {
	if name == "" {
		return effort == "" && fast == nil
	}
	rows, err := c.providerCatalog(ctx, provider)
	if err != nil || fast != nil && !fastModel(rows, name) {
		return false
	}
	choice, err := resolveSelection(rows, model.Set{Model: name, Effort: effort})
	// An effort-free model needs no override. Only speed-only requests on
	// existing threads may omit an otherwise selectable level.
	return err == nil && (effort != "" || choice.effort == "" || keepEffort && provider != "" && fast != nil)
}
