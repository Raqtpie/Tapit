package codex

import (
	"context"
	"time"

	"tapit/protocol/device"
)

const usageMethod = "account/rateLimits/read"

// Decode only subscription windows. Other buckets can describe a specific
// model or feature, and credit balances are independent of these limits.
type rateLimits struct {
	LimitID, PlanType  string
	Primary, Secondary rateLimitWindow
}

type rateLimitWindow struct {
	UsedPercent        *int
	WindowDurationMins int
	ResetsAt           int64
}

// Reconnects and account changes invalidate cached usage. Ordinary limit
// updates keep the same source so they cannot trigger a polling loop.
func (c *client) UsageSource() string {
	select {
	case <-c.done:
		return ""
	default:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.usageSource == "" {
		return c.instance
	}
	return c.usageSource
}

func (c *client) Usage(ctx context.Context) *device.Usage {
	if ctx.Err() != nil {
		return nil
	}
	var reply struct {
		RateLimits          rateLimits
		RateLimitsByLimitID *struct{ Codex rateLimits }
	}
	params := object{"excludeResetCreditDetails": true}
	source := c.UsageSource()
	if c.call(ctx, usageMethod, params, &reply) != nil || ctx.Err() != nil || c.UsageSource() != source {
		return nil
	}
	// Older hosts report a single bucket without a limit ID.
	limits := reply.RateLimits
	if reply.RateLimitsByLimitID != nil {
		limits = reply.RateLimitsByLimitID.Codex
	}
	return limits.usage(time.Now().Unix())
}

func (limits rateLimits) usage(now int64) *device.Usage {
	if limits.LimitID != "" && limits.LimitID != "codex" {
		return nil
	}
	// Only known subscription plans, excluding free and metered accounts.
	switch limits.PlanType {
	case "go", "plus", "pro", "prolite", "promax", "team", "business",
		"self_serve_business_prolite", "enterprise", "ent26", "law", "finserv",
		"edu", "edu_plus", "edu_pro", "sci", "sci_plus":
	default:
		return nil
	}
	var out device.Usage
	for _, w := range [...]rateLimitWindow{limits.Primary, limits.Secondary} {
		if w.UsedPercent == nil || w.ResetsAt <= now {
			continue
		}
		window := device.UsageWindow{WindowMinutes: w.WindowDurationMins, Remaining: 100 - *w.UsedPercent, ResetsAt: w.ResetsAt}
		if window.Valid() && (len(out.Windows) == 0 || out.Windows[0].WindowMinutes != window.WindowMinutes) {
			out.Windows = append(out.Windows, window)
		}
	}
	if len(out.Windows) == 0 {
		return nil
	}
	return &out
}
