// Package protocol defines Tapit's application protocol. Negotiation selects wire
// representations, never permissions. Each live host still validates commands.
package protocol

import (
	"slices"
	"strings"
	"time"

	"tapit/protocol/device"
	"tapit/protocol/session"
)

const Version = 1

// Version is the highest supported group revision, starting at one.
// An omitted group (revision zero) grants no features.
type Group struct {
	Version  uint16   `json:"version"`
	Features []string `json:"features"`
}

type Offer struct {
	Approvals   Group `json:"approvals,omitzero"`
	Controls    Group `json:"controls,omitzero"`
	Recovery    Group `json:"recovery,omitzero"`
	Attachments Group `json:"attachments,omitzero"`
	Telemetry   Group `json:"telemetry,omitzero"`
	Push        Group `json:"push,omitzero"`
}

func (g Group) Valid() bool {
	if g.Version == 0 {
		return len(g.Features) == 0
	}
	if len(g.Features) == 0 || len(g.Features) > 128 {
		return false
	}
	seen := make(map[string]bool, len(g.Features))
	for _, feature := range g.Features {
		if len(feature) == 0 || len(feature) > 64 || seen[feature] || !token(feature) {
			return false
		}
		seen[feature] = true
	}
	return true
}

func token(s string) bool {
	for i, c := range s {
		if c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '-' || c == '.') {
			continue
		}
		return false
	}
	return s != ""
}

func (o Offer) Valid() bool {
	return o.Approvals.Valid() && o.Controls.Valid() && o.Recovery.Valid() &&
		o.Attachments.Valid() && o.Telemetry.Valid() && o.Push.Valid()
}

func (o *Offer) group(name string) *Group {
	switch name {
	case "approvals":
		return &o.Approvals
	case "controls":
		return &o.Controls
	case "recovery":
		return &o.Recovery
	case "attachments":
		return &o.Attachments
	case "telemetry":
		return &o.Telemetry
	case "push":
		return &o.Push
	}
	return nil
}

func (o Offer) Has(domain, feature string) bool {
	g := o.group(domain)
	return g != nil && g.Version > 0 && slices.Contains(g.Features, feature)
}

// SupportsExtension checks the negotiated representation only, never whether
// a given session is allowed. A reply type alone cannot initiate a request.
func (o Offer) SupportsExtension(p Payload) bool {
	if !o.Valid() {
		return false
	}
	switch v := pointer(p).(type) {
	case *TurnStep, *StepsRead, *SessionSteps:
		return o.Has("telemetry", "step")
	case *ChangesRead, *SessionChanges:
		return o.Has("telemetry", "changes")
	case *ContextRead, *SessionContext:
		return o.Has("telemetry", "context")
	case *session.PanelRead, *session.Panel:
		return o.routedControl("session.panel")
	case *session.CommandsRead:
		return o.routedControl("session.commands") && (!v.IncludeSideChat || o.routedControl("session.commands.side"))
	case *session.RunCommand:
		return o.routedControl("session.commands") && (!v.SideChat || o.routedControl("session.commands.side"))
	case *session.CommandResult:
		return o.routedControl("session.commands") && (v.SideSessionID == "" || o.routedControl("session.commands.side"))
	case *session.Commands:
		return o.routedControl("session.commands")
	case *session.WorkspaceRead, *session.Workspace:
		return o.routedControl("session.worktree")
	case *AttachmentBegin, *AttachmentChunk, *AttachmentCancel:
		return o.Has("attachments", "chunks")
	case *PushResolve:
		return o.Has("push", "fcm") || o.Has("push", "apns")
	case *PushRegister:
		return o.Has("push", v.Platform)
	case *PushUnregister:
		return o.Has("push", v.Platform)
	}
	return false
}

func (o Offer) routedControl(feature string) bool {
	return o.Has("controls", "agent.route") && o.Has("controls", feature) &&
		(feature != "session.worktree" || o.Has("controls", "session.start"))
}

func intersect(a, b Group) Group {
	var r Group
	for _, f := range a.Features {
		if slices.Contains(b.Features, f) {
			r.Features = append(r.Features, f)
		}
	}
	if len(r.Features) > 0 {
		r.Version = min(a.Version, b.Version)
		slices.Sort(r.Features)
	}
	return r
}

// Negotiate is per authenticated peer, per live agent. A malformed offer
// produces no shared capabilities. Do not reuse the result on a reconnect.
func Negotiate(local, peer Offer) Offer {
	if !local.Valid() || !peer.Valid() {
		return Offer{}
	}
	return Offer{
		Approvals:   intersect(local.Approvals, peer.Approvals),
		Controls:    intersect(local.Controls, peer.Controls),
		Recovery:    intersect(local.Recovery, peer.Recovery),
		Attachments: intersect(local.Attachments, peer.Attachments),
		Telemetry:   intersect(local.Telemetry, peer.Telemetry),
		Push:        intersect(local.Push, peer.Push),
	}
}

// Only locally implemented operations enter an agent snapshot.
var hostFeatures = []struct{ domain, prefix, names string }{
	{"attachments", "attachment.", "chunks steer"},
	{"approvals", "approval.", "decision details host-lifetime changes command-file network session-choice scopes read-parents write-parents desktop-prompt"},
	{"controls", "", "device.keepalive agent.route session.list session.start permission.start session.archive session.delete session.rename session.task session.panel session.commands session.commands.side session.worktree session.history session.file.read session.file.stream session.read session.stream session.origins session.title session.stop session.stop.all session.stop.preview message.send message.steer message.model message.effort message.start-default message.start-options model.read model.set model.single-field model.fast permission.read permission.set permission.plan-exit permission.origin question.answer"},
	{"recovery", "", "session.continue session.continuation-state session.prepare-start session.delete-pending approval.expiry"},
	{"telemetry", "session.", "timing activity step context changes replies process reply-key prompt-suggestion steer-position"},
	{"telemetry", "agent.", "usage"},
}

// ClientOffer describes the features understood by the mobile client.
// A consumer supporting fewer operations should send its own smaller offer.
// Push belongs to the device and is never an Agent capability.
func ClientOffer() Offer {
	o := Offer{Push: Group{Version: 1, Features: []string{"apns", "fcm"}}}
	for _, row := range hostFeatures {
		g := o.group(row.domain)
		g.Version = 1
		g.Features = append(g.Features, strings.Fields(row.names)...)
		slices.Sort(g.Features)
	}
	return o
}

func HostOffer(caps []string) Offer {
	var o Offer
	for _, row := range hostFeatures {
		g := o.group(row.domain)
		for _, name := range strings.Fields(row.names) {
			if slices.Contains(caps, row.prefix+name) {
				g.Version = 1
				g.Features = append(g.Features, name)
			}
		}
		slices.Sort(g.Features)
	}
	return o
}

func (o Offer) Capabilities() []string {
	out := []string{}
	if !o.Valid() {
		return out
	}
	for _, row := range hostFeatures {
		for _, name := range strings.Fields(row.names) {
			if o.Has(row.domain, name) {
				out = append(out, row.prefix+name)
			}
		}
	}
	return out
}

// ForAgent binds a negotiated offer to its route. Suppress dependent
// capabilities when the intersection lost their prerequisites.
func (o Offer) ForAgent(name string) Offer {
	if !id(name) || !o.Valid() {
		return Offer{}
	}
	o.Controls.Features = slices.DeleteFunc(slices.Clone(o.Controls.Features), func(feature string) bool {
		switch feature {
		case "session.task":
			return name != "cc" || !o.routedControl(feature)
		case "session.commands.side":
			return name != "codex" || !o.routedControl("session.commands") || !o.routedControl("session.panel") ||
				!o.Has("controls", "session.history") || !o.Has("controls", "session.start") || !o.Has("controls", "message.send")
		case "session.panel", "session.commands", "session.worktree":
			return !o.routedControl(feature)
		}
		return false
	})
	if len(o.Controls.Features) == 0 {
		o.Controls = Group{}
	}
	if o.Has("telemetry", "prompt-suggestion") || o.Has("telemetry", "reply-key") || o.Has("telemetry", "steer-position") {
		o.Telemetry.Features = slices.DeleteFunc(slices.Clone(o.Telemetry.Features), func(feature string) bool {
			switch feature {
			case "prompt-suggestion":
				return name != "codex" && name != "cc" || !o.routedControl("session.read")
			case "reply-key":
				return name != "codex" || !o.routedControl("session.read") || !o.Has("controls", "session.history")
			case "steer-position":
				return name != "cc" || !o.routedControl("session.history") || !o.Has("telemetry", "step")
			}
			return false
		})
		if len(o.Telemetry.Features) == 0 {
			o.Telemetry = Group{}
		}
	}
	return o
}

type DeviceHello struct {
	DeviceID string `json:"device_id"`
	After    int64  `json:"after"`
	Offer    Offer  `json:"offer"`
}

func (DeviceHello) Kind() string  { return "device.hello" }
func (h DeviceHello) Valid() bool { return id(h.DeviceID) && h.After >= 0 && h.Offer.Valid() }

type Agent struct {
	Name      string        `json:"name"`
	Available bool          `json:"available"`
	Offer     Offer         `json:"offer"`
	Usage     *device.Usage `json:"usage,omitempty"`
}

// WithLAN is a device-level opt-in. It is deliberately absent from all
// agent capability lists and from the default offer of an older client.
func (o Offer) WithLAN() Offer {
	if o.Controls.Version == 1 && !o.Has("controls", "device.lan") {
		o.Controls.Features = append(slices.Clone(o.Controls.Features), "device.lan")
		slices.Sort(o.Controls.Features)
	}
	return o
}

type DeviceSnapshot struct {
	LAN    []string `json:"lan,omitempty"`
	Offer  Offer    `json:"offer,omitzero"`
	Agents []Agent  `json:"agents"`
}

func (DeviceSnapshot) Kind() string { return "device.snapshot" }
func (s DeviceSnapshot) Valid() bool {
	if !s.Offer.Valid() || !device.ValidLAN(s.LAN) || len(s.LAN) > 0 && !s.Offer.Has("controls", "device.lan") {
		return false
	}
	seen := map[string]bool{}
	for _, a := range s.Agents {
		if !id(a.Name) || seen[a.Name] || !a.Offer.Valid() || !a.Available && !a.Offer.Empty() {
			return false
		}
		if a.Usage != nil && (!a.Offer.Has("telemetry", "usage") || !a.Usage.ValidFor(a.Name)) {
			return false
		}
		seen[a.Name] = true
	}
	return s.Agents != nil
}

func (o Offer) Empty() bool {
	return o.Approvals.Version|o.Controls.Version|o.Recovery.Version|o.Attachments.Version|o.Telemetry.Version|o.Push.Version == 0
}

// HostSnapshot starts from the daemon's public snapshot, including features
// the daemon itself implements. Offline agents have no residual permissions.
func HostSnapshot(s device.Snapshot, peer Offer) (DeviceSnapshot, bool) {
	if !peer.Valid() || !s.Valid() {
		return DeviceSnapshot{}, false
	}
	supported := HostOffer([]string{"device.keepalive"})
	if len(s.LAN) > 0 {
		supported = supported.WithLAN()
	}
	if len(s.Push) > 0 {
		supported.Push = Group{Version: 1, Features: s.Push}
	}
	out := DeviceSnapshot{Offer: Negotiate(supported, peer), Agents: make([]Agent, len(s.Agents))}
	if out.Offer.Has("controls", "device.lan") {
		out.LAN = slices.Clone(s.LAN)
	}
	now := time.Now().Unix()
	for i, a := range s.Agents {
		r := Agent{Name: a.Name, Available: a.Available}
		if a.Available {
			r.Offer = Negotiate(HostOffer(a.Capabilities), peer).ForAgent(a.Name)
			if r.Offer.Has("telemetry", "usage") {
				r.Usage = a.Usage.Current(now)
			}
		}
		out.Agents[i] = r
	}
	if !out.Valid() {
		return DeviceSnapshot{}, false
	}
	return out, true
}
