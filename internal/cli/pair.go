package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"

	"tapit/internal/config"
	"tapit/internal/pairing"
	"tapit/internal/platform"
	"tapit/internal/security"
	"tapit/internal/storage"
	"tapit/internal/transport/relay"
)

func (o *options) pair() *cobra.Command {
	var dest, addr string
	var ttl time.Duration
	cmd := simple("pair", "Offer a one-time pairing QR code for a nearby phone", func(ctx context.Context) error {
		return o.withStore(ctx, false, func(cfg config.Config, db storage.Store) error {
			if addr == "" {
				addr = cfg.Daemon.Relay
			}
			if _, err := relay.Endpoint(addr); err != nil {
				return err
			}
			home, err := config.Home(o.root)
			if err != nil {
				return err
			}
			key, err := security.Identity(home)
			if err != nil {
				return err
			}
			inv, err := pairing.New(key, addr, ttl)
			if err != nil {
				return err
			}
			code, err := qrcode.New(inv.URI(), qrcode.Medium)
			if err != nil {
				return errors.New("could not encode invitation")
			}
			if dest != "" {
				if _, statErr := os.Lstat(dest); statErr == nil {
					return os.ErrExist
				} else if !os.IsNotExist(statErr) {
					return statErr
				}
			}
			var cleanup func()
			defer func() {
				if cleanup != nil {
					cleanup()
				}
			}()
			show := func() error {
				if dest != "" {
					png, err := code.PNG(768)
					if err != nil {
						return err
					}
					f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
					if err != nil {
						return err
					}
					info, statErr := f.Stat()
					if statErr == nil {
						cleanup = func() {
							if cur, e := os.Lstat(dest); e == nil && os.SameFile(info, cur) {
								os.Remove(dest)
							}
						}
					}
					_, err = f.Write(png)
					if err = errors.Join(err, statErr, f.Close()); err != nil {
						return err
					}
					if err = o.emit(map[string]any{"state": "waiting", "qr_file": dest, "ttl_seconds": ttl.Seconds()}, "Private invitation saved to %s for %s. Do not share.", dest, ttl); err != nil {
						return err
					}
				} else {
					if err = o.emit(map[string]any{"state": "waiting", "invite": inv.URI(), "ttl_seconds": ttl.Seconds()}, "Scan privately within %s. This code grants device access.\n%s", ttl, code.ToSmallString(true)); err != nil {
						return err
					}
				}
				return nil
			}
			peer, err := inv.RunWithRelay(ctx, key, db, relay.Client{Home: home}, show)
			if errors.Is(err, context.DeadlineExceeded) {
				return errors.New("invitation expired. Check the relay and run tapit pair again")
			}
			if err != nil {
				return err
			}
			return o.emit(map[string]any{"state": "paired", "device": peer}, "Paired %q (%s)", peer.Name, peer.ID)
		})
	})
	cmd.Flags().StringVar(&dest, "qr-file", "", "write a temporary private PNG instead of displaying the invitation")
	cmd.Flags().StringVar(&addr, "relay", "", "loopback host:port or WSS address saved with the device (defaults to daemon.relay)")
	cmd.Flags().DurationVar(&ttl, "ttl", 2*time.Minute, "single-use invitation lifetime (1s to 5m)")
	return cmd
}

func (o *options) daemonCommand() *cobra.Command {
	cmd := simple("daemon", "Accept authenticated Tapit device connections in the foreground", o.serve)
	for _, op := range []string{"install", "restart", "uninstall", "status"} {
		cmd.AddCommand(simple(op, op+" the current user’s daemon service", func(ctx context.Context) error {
			if op == "status" {
				return o.status(ctx)
			}
			home, err := config.Home(o.root)
			if err != nil {
				return err
			}
			if op == "uninstall" {
				err = platform.NewServiceManager().Uninstall(ctx, home)
			} else {
				var listen string
				if e := o.withStore(ctx, true, func(c config.Config, s storage.Store) error { listen = c.Daemon.Listen; return s.Ping(ctx) }); e != nil {
					return e
				}
				if op == "install" {
					_, err = platform.NewServiceManager().Install(ctx, home, listen)
				} else {
					err = platform.NewServiceManager().Restart(ctx, home, listen)
				}
			}
			if err != nil {
				return err
			}
			state := platform.DaemonStatus(ctx, home)
			return o.emit(map[string]string{"daemon_service": state}, "Login service  %s", state)
		}))
	}
	cmd.AddCommand(simple("logs", "Show recent daemon service logs", func(ctx context.Context) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		return platform.NewServiceManager().Logs(ctx, home, o.out)
	}))
	return cmd
}
