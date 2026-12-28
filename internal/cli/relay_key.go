package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"tapit/internal/config"
	"tapit/internal/transport/relay"
)

func (o *options) relayKey() *cobra.Command {
	var addr string
	cmd := simple("relay-key", "Create or show this computer's public admission key for one relay", func(_ context.Context) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		cfg, err := config.Load(home)
		if err != nil {
			return err
		}
		if addr == "" {
			addr = cfg.Daemon.Relay
		}
		key, err := (relay.Client{Home: home}).RegisterKey(addr)
		if err != nil {
			return fmt.Errorf("relay key: %w", err)
		}
		return o.emit(map[string]string{"public_key": key}, "%s", key)
	})
	cmd.Flags().StringVar(&addr, "relay", "", "target relay URL (defaults to daemon.relay)")
	cmd.Long = "Create a dedicated relay admission key for this Tapit profile and URL. Print only the public key for tapit-server --allow-host. A registered relay must admit this key. Use the identical URL for doctor and pair."
	return cmd
}
