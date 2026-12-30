package protocol

import (
	"encoding/json"
	"strings"
	"tapit/protocol/device"
	"testing"
)

func TestLANHintsNegotiatedOnlyOnPairedHello(t *testing.T) {
	old := ClientOffer()
	offer := old.WithLAN()
	if old.Has("controls", "device.lan") || !offer.Valid() {
		t.Fatal("modified default offer")
	}
	input := device.Snapshot{LAN: []string{"192.168.1.4:56218"}, Agents: []device.Agent{}}
	h, ok := HostSnapshot(input, old)
	if !ok || len(h.LAN) > 0 || h.Offer.Has("controls", "device.lan") {
		t.Fatal("leaked hints to an older phone")
	}
	h, ok = HostSnapshot(input, offer)
	if !ok || len(h.LAN) != 1 || !h.Valid() {
		t.Fatal("missing hint", h)
	}
	if _, ok := ClientReply(&device.Hello{}, &h, old); ok {
		t.Fatal("received unrequested LAN hints")
	}
	hjson, _ := json.Marshal(h)
	public, _ := json.Marshal(input)
	if strings.Contains(string(public), "192.168") || !strings.Contains(string(hjson), "192.168") {
		t.Fatal("LAN hint crossed the wrong boundary")
	}
	for _, bad := range [][]string{{"10.0.0.1:443"}, {"hostname.local:1111"}, {"172.32.1.2:2000"}, {"127.0.0.1:4096"}, {"[::1]:3000"}, {"https://192.168.1.3:2000"}, {"192.168.1.4:2000", "192.168.1.4:2000"}, {"10.0.0.1:2021", "10.0.0.2:2022", "10.0.0.3:2023", "10.0.0.4:2024", "10.0.0.5:2025"}} {
		h.LAN = bad
		if h.Valid() {
			t.Fatalf("bad hint %q", bad)
		}
	}
}
