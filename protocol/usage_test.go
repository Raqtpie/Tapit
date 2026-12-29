package protocol

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"tapit/protocol/device"
)

func TestUsageNegotiatesPerAgentOnBothSides(t *testing.T) {
	now := time.Now().Unix()
	want := device.UsageWindow{WindowMinutes: 300, Remaining: 0, ResetsAt: now + 600}
	usage := &device.Usage{Windows: []device.UsageWindow{want, {WindowMinutes: 10080, Remaining: 50, ResetsAt: now}}}
	host := device.Snapshot{Agents: []device.Agent{
		{Name: "codex", Available: true, Capabilities: []string{"session.list", "agent.usage"}, Usage: usage},
		{Name: "legacy", Available: true, Capabilities: []string{"session.list"}, Usage: usage},
		{Name: "offline", Capabilities: []string{"agent.usage"}},
	}}
	peer := ClientOffer()
	old := ClientOffer()
	old.Telemetry.Features = slices.DeleteFunc(old.Telemetry.Features, func(f string) bool { return f == "usage" })
	hello := device.Hello{DeviceID: "phone"}
	// An old strict decoder must see neither the field nor the feature.
	legacy, ok := HostReply(hello, host, old)
	if !ok {
		t.Fatal("legacy hello failed")
	}
	raw, err := (Frame{ID: "snapshot", Body: legacy}).Encode()
	if err != nil || bytes.Contains(raw, []byte(`"usage"`)) || !legacy.(*DeviceSnapshot).Agents[0].Offer.Has("controls", "session.list") {
		t.Fatal("usage changed a legacy snapshot")
	}
	reply, ok := HostReply(hello, host, peer)
	if !ok {
		t.Fatal("hello failed")
	}
	wire := roundTrip(t, reply).(*DeviceSnapshot)
	first := wire.Agents[0]
	if !first.Offer.Has("telemetry", "usage") || first.Usage == nil || !slices.Equal(first.Usage.Windows, []device.UsageWindow{want}) ||
		wire.Agents[1].Usage != nil || wire.Agents[2].Usage != nil || !wire.Agents[2].Offer.Empty() {
		t.Fatal("observation was lost, stale or crossed agents")
	}
	view := func(offer Offer) device.Agent {
		t.Helper()
		local, ok := ClientReply(hello, wire, offer)
		if !ok {
			t.Fatal("rejected snapshot")
		}
		return local.(*device.Snapshot).Agents[0]
	}
	if a := view(peer); !slices.Contains(a.Capabilities, "agent.usage") || a.Usage == nil || a.Usage.Windows[0] != want {
		t.Fatal("missing negotiated usage")
	}
	if a := view(old); a.Usage != nil || slices.Contains(a.Capabilities, "agent.usage") {
		t.Fatal("projected unnegotiated usage")
	}
	wire.Agents[0].Usage.Windows[0].ResetsAt = now
	if a := view(peer); a.Usage != nil || !a.Available || !slices.Equal(usage.Windows[:1], []device.UsageWindow{want}) {
		t.Fatal("expiry in transit must preserve the connection and original data")
	}
}

func TestUsageRequiresExplicitMeasurementsAndOffer(t *testing.T) {
	a := Agent{Name: "codex", Available: true, Offer: HostOffer([]string{"agent.usage"}),
		Usage: &device.Usage{Windows: []device.UsageWindow{{WindowMinutes: 300, Remaining: 0, ResetsAt: 1800000000}}}}
	s := DeviceSnapshot{Agents: []Agent{a}}
	b, err := (Frame{ID: "snapshot", Body: s}).Encode()
	if err != nil || !bytes.Contains(b, []byte(`"remaining":0`)) {
		t.Fatal("missing explicit zero")
	}
	for _, replacement := range []string{"", `"remaining":null,`, `"remaining":101,`, `"remaining":1.5,`, `"remaining":0,"account":"private",`} {
		data := bytes.Replace(b, []byte(`"remaining":0,`), []byte(replacement), 1)
		if _, err := Decode(data); err != ErrInvalid {
			t.Fatalf("accepted malformed window with %q", replacement)
		}
	}
	s.Agents[0].Offer = HostOffer([]string{"session.list"})
	if s.Valid() {
		t.Fatal("usage without an offer")
	}
	s.Agents[0].Offer, s.Agents[0].Available = Offer{}, false
	if s.Valid() {
		t.Fatal("offline agent exposed usage")
	}
}

func TestModelQuotaRoundTripRequiresAGY(t *testing.T) {
	want := []device.UsageWindow{
		{Model: "Shared group", Remaining: 0},
		{Model: "Local model", Remaining: 100, ResetsAt: time.Now().Add(time.Hour).Unix()},
	}
	host := device.Snapshot{Agents: []device.Agent{
		{Name: "agy", Available: true, Capabilities: []string{"agent.usage"}, Usage: &device.Usage{Windows: want}},
	}}
	peer := ClientOffer()
	s, ok := HostSnapshot(host, peer)
	if !ok {
		t.Fatal("rejected group limits")
	}
	reply := roundTrip(t, s).(*DeviceSnapshot)
	raw, err := (Frame{ID: "snapshot", Body: s}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"window_minutes":0,`, `"remaining":0,`, `"resets_at":0,`} {
		if _, err := Decode(bytes.Replace(raw, []byte(field), nil, 1)); err != ErrInvalid {
			t.Fatal("implicit zero accepted for missing field", field)
		}
	}
	v, ok := ClientReply(device.Hello{DeviceID: "phone"}, reply, peer)
	if !ok || !slices.Equal(v.(*device.Snapshot).Agents[0].Usage.Windows, want) {
		t.Fatal("lost unknown duration or reset")
	}
	for _, name := range []string{"codex", "cc", "other"} {
		reply.Agents[0].Name = name
		if reply.Valid() {
			t.Fatal("model quota without AGY")
		}
	}
	reply.Agents[0].Name = "agy"
	reply.Agents[0].Usage.Windows = []device.UsageWindow{{WindowMinutes: 300, Remaining: 50, ResetsAt: time.Now().Add(time.Hour).Unix()}}
	if reply.Valid() {
		t.Fatal("account limit on AGY")
	}
}
