package daemon

import (
	"context"
	"slices"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/device"
)

func supportsCCContinuation(name string, caps []string) bool {
	return name == "cc" && slices.Contains(caps, "session.read") && slices.Contains(caps, "session.continue")
}

func (r *deviceRouter) snapshot(ctx context.Context, peer protocol.Offer) device.Snapshot {
	request, cancel := context.WithTimeout(ctx, requestTimeout(device.Hello{}))
	defer cancel()
	result := device.Snapshot{Agents: []device.Agent{}}
	reads := usageReads{}
	for _, adapter := range r.adapters {
		if client, err := adapter.Open(request); err == nil && client != nil {
			if c, ok := client.(agents.CapabilityProvider); ok {
				caps := slices.Clone(c.Capabilities())
				_, worktrees := workspaceReader(client, caps)
				// A capability label alone cannot make an optional adapter
				// operation callable, even on a previously connected host.
				caps = slices.DeleteFunc(caps, func(cap string) bool {
					var implemented bool
					switch cap {
					case "session.stream", "attachment.chunks", "attachment.steer", "agent.usage":
						// The link owns this feature. Derive it from live reads below.
						return true
					case "session.step":
						_, implemented = client.(agents.StepReader)
					case "session.context":
						_, implemented = client.(agents.ContextReader)
					case "session.changes":
						_, implemented = client.(agents.ChangesReader)
					case "session.panel":
						_, implemented = client.(agents.PanelReader)
					case "session.commands":
						_, implemented = client.(agents.CommandHandler)
					case "session.worktree":
						implemented = worktrees
					case "message.steer":
						_, implemented = client.(agents.TurnSteerer)
					case "session.task":
						_, implemented = client.(agents.TaskHandler)
						implemented = implemented && adapter.Name() == "cc"
					case "session.archive", "session.delete", "session.rename":
						_, implemented = client.(agents.SessionManager)
					default:
						return false
					}
					return !implemented
				})
				if supportsCCContinuation(adapter.Name(), caps) {
					for _, feature := range []string{"approval.expiry", "session.continuation-state"} {
						if !slices.Contains(caps, feature) {
							caps = append(caps, feature)
						}
					}
				}
				if _, ok := client.(agents.FileAuthority); ok && slices.Contains(caps, "session.history") {
					caps = append(caps, "session.file.read", "session.file.stream")
				}
				if !slices.Contains(caps, "agent.route") {
					caps = append(caps, "agent.route")
				}
				if uploadAgent(adapter.Name()) && (slices.Contains(caps, "message.send") || slices.Contains(caps, "session.start")) {
					caps = append(caps, "attachment.chunks")
					if slices.Contains(caps, "message.send") && slices.Contains(caps, "message.steer") {
						caps = append(caps, "attachment.steer")
					}
				}
				if slices.Contains(caps, "session.read") && !slices.Contains(caps, "session.stream") {
					caps = append(caps, "session.stream")
				}
				if slices.Contains(caps, "approval.decision") {
					if (adapter.Name() == "codex" || slices.Contains(caps, "approval.scopes")) && !slices.Contains(caps, "approval.session-choice") {
						caps = append(caps, "approval.session-choice")
					}
					for _, feature := range []string{"approval.details", "approval.host-lifetime", "approval.changes"} {
						if !slices.Contains(caps, feature) {
							caps = append(caps, feature)
						}
					}
				}
				if slices.Contains(caps, "session.start") && !slices.Contains(caps, "session.title") {
					caps = append(caps, "session.title")
				}
				if slices.Contains(caps, "session.stop") && slices.Contains(caps, "session.read") && !slices.Contains(caps, "session.stop.preview") {
					caps = append(caps, "session.stop.preview")
				}
				if slices.Contains(caps, "session.list") && !slices.Contains(caps, "session.activity") {
					caps = append(caps, "session.activity")
				}
				if slices.Contains(caps, "session.history") && !slices.Contains(caps, "session.timing") {
					caps = append(caps, "session.timing")
				}
				provider, supportsUsage := client.(usageRuntime)
				if supportsUsage {
					caps = append(caps, "agent.usage")
				}
				result.Agents = append(result.Agents, device.Agent{Name: adapter.Name(), Available: true, Capabilities: caps})
				if supportsUsage && peer.Has("telemetry", "usage") && request.Err() == nil {
					reads[len(result.Agents)-1] = r.usage.read(ctx, adapter.Name(), provider)
					continue // The read owns this lease until the provider returns.
				}
			}
			client.Close()
		} else if installed, ok := adapter.(agents.ConfiguredAdapter); ok && installed.Configured() {
			// Report an offline installation without exposing a project, a
			// session, or stale capabilities. A disconnect removes the hint.
			result.Agents = append(result.Agents, device.Agent{Name: adapter.Name(), Available: false, Capabilities: []string{}})
		}
	}
	reads.apply(request, result.Agents)
	return result
}
