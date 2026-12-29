package agy

import (
	"context"
	"time"

	"tapit/protocol/device"
)

// UsageSource stays stable across Open calls until the Link process changes.
// Legacy sidecars have no generation and receive no usage requests.
func (c *Client) UsageSource() string { return c.usageSource }

func (c *Client) Usage(ctx context.Context) *device.Usage {
	if ctx.Err() != nil || c.usageSource == "" {
		return nil
	}
	r, err := c.call(ctx, "usage.read", map[string]string{"usage_source": c.usageSource})
	if err != nil || ctx.Err() != nil || r.Data.UsageSource != c.usageSource || !r.Data.Usage.ValidFor("agy") {
		return nil
	}
	return r.Data.Usage.Current(time.Now().Unix())
}
