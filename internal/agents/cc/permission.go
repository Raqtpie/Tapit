package cc

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/permission"
)

// A poll is normally sent every 250 ms. A connected but stalled Mod must not
// keep advertising an old permission mode, even while the engine is live.
const modeTTL = 2 * time.Second

type modeReport struct {
	Value   string
	Version *uint64  // Missing is different from a reported version of zero.
	CanPlan bool     `json:"canPlan,omitempty"`
	CanExit bool     `json:"canExit,omitempty"`
	ExitKey string   `json:"exitKey,omitempty"`
	NoPlan  bool     `json:"noPlan,omitempty"`
	Desktop []string `json:"desktop,omitempty"`
}

type observedMode struct {
	value     string
	version   uint64
	available bool
	ticket    string
	plan      bool
	choices   []string
}

var desktopModes = []string{"plan", "default", "acceptEdits", "auto", "bypassPermissions"}

func (m *observedMode) observe(r *modeReport, cfg settings) {
	// Missing or invalid reports immediately make the
	// mode unavailable. Keep the last good version to reject late delivery.
	ticket := m.ticket
	m.available, m.ticket = false, ""
	if r == nil || r.Version == nil || *r.Version > 1<<53-1 {
		return
	}
	switch r.Value {
	case "default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions":
	default:
		return
	}
	if m.value != "" && (*r.Version < m.version || *r.Version == m.version && r.Value != m.value) {
		return
	}
	plan := cfg.PermissionSwitch && r.CanPlan && r.Value == "default"
	var choices []string
	for _, mode := range desktopModes {
		if plan && mode == "plan" || cfg.DesktopModes && slices.Contains(desktopModes, r.Value) && mode != r.Value && slices.Contains(r.Desktop, mode) {
			choices = append(choices, mode)
		}
	}
	if m.version != *r.Version || m.plan != plan || !slices.Equal(choices, m.choices) {
		ticket = ""
	}
	*m = observedMode{value: r.Value, version: *r.Version, available: true, plan: plan, choices: choices}
	if len(choices) > 0 {
		if ticket == "" {
			ticket = uuid.NewString()
		}
		m.ticket = ticket
	}
}

func (b *bridge) canSwitch(e *engine) bool {
	return (b.cfg.PermissionSwitch || b.cfg.DesktopModes) && e != nil && e.mode.ticket != "" && time.Since(e.seen) <= modeTTL &&
		!(b.planExitEnabled() && e.mode.value == "plan") &&
		e.current.State != "running" && (e.ask == nil || !e.ask.open()) && !e.hasQuestion()
}

// Permissions never wakes Desktop, issues a command or consults a sibling
// engine. EnterPlanMode requires a current native tool offer.
func (b *bridge) Permissions(ctx context.Context, q permission.Read) (permission.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(q.SessionID)
	if ctx.Err() != nil || !q.Valid() || (!localID.MatchString(q.SessionID) && !isCLI(q.SessionID)) || e == nil || !e.mode.available || time.Since(e.seen) > modeTTL {
		return permission.Snapshot{}, errInactive
	}
	s := permission.Snapshot{
		SessionID: q.SessionID,
		Mode:      e.mode.value,
		Revision:  strconv.FormatUint(e.mode.version, 10),
		Choices:   []string{},
	}
	if e.job == nil && b.canSwitch(e) {
		s.Revision = e.mode.ticket
		s.Choices = slices.Clone(e.mode.choices)
	}
	if q.IncludePlanExit && !q.IncludeOrigin && q.Reader != "" && b.planExitEnabled() && s.Mode == "plan" && localID.MatchString(q.SessionID) {
		b.describePlanExit(e, q.Reader, &s)
	}
	return s, nil
}

// A Desktop confirmation card can outlive this RPC. Never turn an accepted
// request into a success without an independent versioned engine readback.
func (b *bridge) SetPermissions(ctx context.Context, v permission.Set) (permission.Snapshot, error) {
	if !v.Valid() || v.ResetToDefault {
		return permission.Snapshot{}, errInactive
	}
	if v.PlanExit != "" {
		return b.setPlanExit(ctx, v)
	}
	if _, err := b.call(ctx, v.SessionID, command{Op: "switchMode", Mode: v.Mode, ticket: v.Revision}); err != nil {
		return permission.Snapshot{}, err
	}
	s, err := b.Permissions(ctx, permission.Read{SessionID: v.SessionID, IncludePlanExit: v.IncludePlanExit, Reader: v.Reader})
	if err != nil || s.Mode != v.Mode {
		return permission.Snapshot{}, errInactive
	}
	return s, nil
}
