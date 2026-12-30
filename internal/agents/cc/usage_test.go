//go:build !windows

package cc

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"tapit/protocol/device"
	"tapit/protocol/session"
)

func TestCCUsagePoll(t *testing.T) {
	_, b, v := isolated(t)
	if b.Usage(t.Context()) != nil {
		t.Fatal("a legacy Mod reported a subscription")
	}
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	weekly := reset.Add(48 * time.Hour)
	// Use the exact field names from the Mod's private HTTP request.
	if err := json.Unmarshal([]byte(`{"rateLimits":[
		{"windowMinutes":10080,"remaining":0,"resetsAt":"`+weekly.Format(time.RFC3339)+`"},
		{"windowMinutes":300,"remaining":76,"resetsAt":"`+reset.UTC().Format("2006-01-02T15:04:05.000Z")+`"}
	]}`), &v); err != nil {
		t.Fatal(err)
	}
	want := []device.UsageWindow{
		{WindowMinutes: 300, Remaining: 76, ResetsAt: reset.Unix()},
		{WindowMinutes: 10080, Remaining: 0, ResetsAt: weekly.Unix()},
	}
	if b.dispatch("/poll", v) == nil {
		t.Fatal("bound poll refused")
	}
	got := b.Usage(t.Context())
	if got == nil || !slices.Equal(got.Windows, want) {
		t.Fatal("subscription windows", got)
	}
	got.Windows[0].Remaining = 0
	v.RateLimits = nil
	b.dispatch("/poll", v)
	if got := b.Usage(t.Context()); got == nil || !slices.Equal(got.Windows, want) {
		t.Fatal("an unsampled poll or caller mutation changed the reading", got)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if b.Usage(canceled) != nil {
		t.Fatal("canceled request got usage")
	}
	// Older polls still update engine liveness, not the age of this reading.
	b.engines[v.ID].subscription.seen = time.Now().Add(-engineTTL)
	b.dispatch("/poll", v)
	if b.Usage(t.Context()) != nil {
		t.Fatal("an old Mod kept a stale sample alive")
	}
}

func TestCCUsageRejectsUncertainReadings(t *testing.T) {
	_, b, v := isolated(t)
	reset := time.Now().Add(time.Hour).Format(time.RFC3339)
	past := time.Now().Add(-time.Minute).Format(time.RFC3339)
	week := rateLimit{10080, new(100), reset}
	expired := rateLimit{300, new(90), past}
	for _, rows := range [][]rateLimit{
		{}, {expired}, {week, week}, {week, expired, week}, {{60, new(10), reset}},
		{{300, nil, reset}}, {{300, new(-1), reset}}, {{300, new(101), reset}},
		{{300, new(10), ""}}, {{300, new(10), "2027-02-30T00:00:00Z"}},
	} {
		v.RateLimits = []rateLimit{week, expired}
		b.dispatch("/poll", v)
		if got := b.Usage(t.Context()); got == nil || len(got.Windows) != 1 ||
			got.Windows[0].WindowMinutes != 10080 || got.Windows[0].Remaining != 100 {
			t.Fatal("expected only the unexpired window", got)
		}
		v.RateLimits = rows
		if b.dispatch("/poll", v) == nil || b.Usage(t.Context()) != nil {
			t.Fatal("invalid reading broke the poll or left stale usage", rows)
		}
	}
}

func TestCCUsageRequiresConsistentLiveBindings(t *testing.T) {
	_, b, v := isolated(t)
	reset := time.Now().Add(time.Hour).Format(time.RFC3339)
	hour, week := rateLimit{300, new(50), reset}, rateLimit{10080, new(75), reset}
	v.RateLimits = []rateLimit{week, hour}
	stale := v
	stale.SID = "wrong"
	if b.dispatch("/poll", stale) != nil || b.Usage(t.Context()) != nil {
		t.Fatal("an unrelated engine published usage")
	}
	b.dispatch("/poll", v)
	other := event{ID: otherID, SID: "other", Project: v.Project,
		Self: &session.Info{ID: otherID, Project: v.Project}, RateLimits: []rateLimit{hour, week}}
	if b.dispatch("/poll", other) == nil || b.Usage(t.Context()) == nil {
		t.Fatal("equivalent readings in different orders should agree")
	}
	other.RateLimits[0].Remaining = new(49)
	b.dispatch("/poll", other)
	if got := b.Usage(t.Context()); got == nil || got.Windows[0].Remaining != 49 || got.Windows[1].Remaining != 75 {
		t.Fatal("lost a matching window when a peer spent more", got)
	}
	other.RateLimits = []rateLimit{{300, new(83), reset}, {10080, new(0), reset}}
	b.dispatch("/poll", other)
	if got := b.Usage(t.Context()); got == nil || got.Windows[0].Remaining != 50 || got.Windows[1].Remaining != 0 {
		t.Fatal("expected per-window minima, including zero", got)
	}
	later := time.Now().Add(2 * time.Hour).Format(time.RFC3339)
	for _, incompatible := range [][]rateLimit{{hour}, {hour, {10080, new(0), later}}} {
		other.RateLimits = incompatible
		b.dispatch("/poll", other)
		if got := b.Usage(t.Context()); got != nil {
			t.Fatal("combined different window sets or reset periods", got)
		}
	}
	b.engines[otherID].seen = time.Now().Add(-engineTTL)
	if got := b.Usage(t.Context()); got == nil || got.Windows[0].Remaining != 50 {
		t.Fatal("an offline engine masked a valid reading")
	}
	v.RateLimits = []rateLimit{}
	b.dispatch("/poll", v)
	v.Turn = &turn{TID: "complete", State: "completed"}
	v.RateLimits = []rateLimit{hour}
	if b.dispatch("/end", v) == nil || b.Usage(t.Context()) != nil {
		t.Fatal("a replayed answer revived usage")
	}
}
