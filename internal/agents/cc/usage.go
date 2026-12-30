package cc

import (
	"context"
	"slices"
	"time"

	"tapit/protocol/device"
)

// A nil slice is a poll without a sample (including older Mods). An empty
// slice explicitly withdraws the previous reading. Zero remaining is valid.
type rateLimit struct {
	WindowMinutes int
	Remaining     *int
	ResetsAt      string
}

type subscriptionReading struct {
	usage device.Usage
	seen  time.Time
}

func subscriptionSample(limits []rateLimit, now time.Time) subscriptionReading {
	if len(limits) == 0 || len(limits) > 2 {
		return subscriptionReading{}
	}
	var usage device.Usage
	for _, limit := range limits {
		if limit.WindowMinutes != 5*60 && limit.WindowMinutes != 7*24*60 || limit.Remaining == nil {
			return subscriptionReading{}
		}
		reset, err := time.Parse(time.RFC3339, limit.ResetsAt)
		if err != nil {
			return subscriptionReading{}
		}
		usage.Windows = append(usage.Windows, device.UsageWindow{
			WindowMinutes: limit.WindowMinutes, Remaining: *limit.Remaining, ResetsAt: reset.Unix(),
		})
	}
	if !usage.Valid() {
		return subscriptionReading{}
	}
	slices.SortFunc(usage.Windows, func(a, b device.UsageWindow) int { return a.WindowMinutes - b.WindowMinutes })
	return subscriptionReading{usage: usage, seen: now}
}

// Heartbeats can repeat an older reading. Compare the sorted, unexpired
// windows by duration and reset time before using the lower balance.
// Current returns a copy, so a stale peer cannot alter another Mod's sample.
func (b *bridge) Usage(ctx context.Context) *device.Usage {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	var out *device.Usage
	for id, e := range b.engines {
		if ctx.Err() != nil {
			return nil
		}
		if now.Sub(e.subscription.seen) > engineTTL || b.live(id) == nil {
			continue
		}
		current := e.subscription.usage.Current(now.Unix())
		if current == nil {
			continue
		}
		if out == nil {
			out = current
			continue
		}
		if len(out.Windows) != len(current.Windows) {
			return nil
		}
		for i, w := range current.Windows {
			prev := &out.Windows[i]
			if prev.WindowMinutes != w.WindowMinutes || prev.ResetsAt != w.ResetsAt {
				return nil
			}
			prev.Remaining = min(prev.Remaining, w.Remaining)
		}
	}
	return out
}
