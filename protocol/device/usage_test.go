package device

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestUsageWindowLimitsAndExpiry(t *testing.T) {
	const now = 1800000000
	valid := &Usage{Windows: []UsageWindow{
		{WindowMinutes: 1, Remaining: 100, ResetsAt: now},
		{WindowMinutes: 300, Remaining: 0, ResetsAt: now + 1},
		{WindowMinutes: 525600, Remaining: 50, ResetsAt: 253402300799},
	}}
	current := valid.Current(now)
	if !current.Valid() || !slices.Equal(current.Windows, valid.Windows[1:]) || valid.Current(253402300799) != nil {
		t.Fatal("window at its reset was not dropped independently")
	}
	current.Windows[0].Remaining = 80
	if valid.Windows[1].Remaining != 0 {
		t.Fatal("projection changed the original observation")
	}
	for _, bad := range []*Usage{
		nil, {}, {Windows: []UsageWindow{}},
		{Windows: []UsageWindow{{WindowMinutes: 0, Remaining: 20, ResetsAt: now + 1}}},
		{Windows: []UsageWindow{{WindowMinutes: 525601, Remaining: 20, ResetsAt: now + 1}}},
		{Windows: []UsageWindow{{WindowMinutes: 300, Remaining: -1, ResetsAt: now + 1}}},
		{Windows: []UsageWindow{{WindowMinutes: 300, Remaining: 101, ResetsAt: now + 1}}},
		{Windows: []UsageWindow{{WindowMinutes: 300, Remaining: 20, ResetsAt: 0}}},
		{Windows: []UsageWindow{{WindowMinutes: 300, Remaining: 20, ResetsAt: now * 1000}}},
		{Windows: []UsageWindow{{WindowMinutes: 300, Remaining: 20, ResetsAt: now + 1}, {WindowMinutes: 300, Remaining: 80, ResetsAt: now + 2}}},
		{Windows: append(slices.Clone(valid.Windows), UsageWindow{WindowMinutes: 60, Remaining: 20, ResetsAt: now + 1})},
	} {
		if bad.Valid() || bad.Current(now) != nil {
			t.Fatalf("accepted invalid observation %+v", bad)
		}
	}
}

func TestModelQuotasStayOnAGY(t *testing.T) {
	const now = 1800000000
	rows := []UsageWindow{
		{Model: strings.Repeat("组", 80), Remaining: 0},
		{Model: "Group A", Remaining: 34, ResetsAt: now + 1},
		{Model: "Group A", WindowMinutes: 300, Remaining: 60},
		{Model: "Group B", WindowMinutes: 300, Remaining: 10, ResetsAt: now},
	}
	u := &Usage{Windows: rows}
	if !u.ValidFor("agy") || u.ValidFor("cc") || u.ValidFor("codex") || !slices.Equal(u.Current(now).Windows, rows[:3]) {
		t.Fatal("model limits crossed agents or unknown resets expired")
	}
	for _, bad := range []UsageWindow{
		{Model: "Group A", Remaining: 21, ResetsAt: now + 2}, // same model and duration
		{WindowMinutes: 60, ResetsAt: now + 1},               // mixed subscription and model limits
		{Model: "Group C", WindowMinutes: -1}, {Model: "Group C", ResetsAt: -1},
		{Model: "Group C", Remaining: 101}, {Model: "Group C", Remaining: -1},
		{Model: " Group C"}, {Model: "Group C "}, {Model: "Group\nC"},
		{Model: "Group\u2028C"}, {Model: "Group\u202eC"}, {Model: "Group\u200bC"},
		{Model: "user@example.test"}, {Model: "https://example.test"},
		{Model: "Group\ufffdC"}, {Model: "\xff"}, {Model: strings.Repeat("组", 81)},
	} {
		if (&Usage{Windows: append(slices.Clone(rows), bad)}).Valid() {
			t.Fatalf("accepted invalid model row %+v", bad)
		}
	}
	for i := len(rows); i <= 32; i++ {
		u.Windows = append(u.Windows, UsageWindow{Model: strconv.Itoa(i)})
		if u.ValidFor("agy") != (len(u.Windows) <= 32) {
			t.Fatal("wrong AGY quota group limit", len(u.Windows))
		}
	}
}
