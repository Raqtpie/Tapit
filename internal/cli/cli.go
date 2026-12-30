// Package cli implements the Tapit desktop command line.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"tapit/internal/agents"
	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/daemon"
	"tapit/internal/platform"
	"tapit/internal/security"
	"tapit/internal/storage"
	"tapit/internal/transport/relay"
)

type options struct {
	root     string
	version  string
	stderr   io.Writer
	json     bool
	out      io.Writer
	adapters agents.Registry
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer, version string) error {
	o := &options{version: version, stderr: stderr, out: stdout, adapters: agents.Registry{agy.New(), cc.New(), codex.New()}}
	app := &cobra.Command{
		Use: "tapit", Short: "Local control plane for coding agents", Version: version,
		SilenceErrors: true, SilenceUsage: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	app.SetArgs(args)
	app.SetOut(stdout)
	app.SetErr(stderr)
	app.CompletionOptions.DisableDefaultCmd = true
	app.PersistentFlags().StringVar(&o.root, "home", "", "Tapit data directory (default $TAPIT_HOME or ~/.tapit)")
	app.PersistentFlags().BoolVar(&o.json, "json", false, "emit JSON on success")
	app.AddCommand(
		o.initCommand(),
		simple("scan", "Find agent executables on PATH without running them", o.scan),
		simple("status", "Inspect local storage, daemon availability and Codex Desktop status", o.status),
		o.daemonCommand(), o.dockWorker(), ccPlanHook(), ccNativeHook(),
		o.doctor(), o.devices(), o.connector(false), o.connector(true),
		o.pair(), o.relayKey(),
		o.lifecycle("install"), o.lifecycle("upgrade"), o.lifecycle("uninstall"), o.plugins(),
	)
	return app.ExecuteContext(ctx)
}

// The installed Desktop hook uses a fixed argv. Never open a Tapit profile
// or print CLI diagnostics on the hook channel, even for stale arguments.
func ccPlanHook() *cobra.Command {
	return &cobra.Command{
		Use: "cc-plan-hook", Hidden: true, DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var socket string
			if len(args) == 2 && args[0] == "--socket" {
				socket = args[1]
			}
			return cc.RunPlanHook(cmd.Context(), socket, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}

func ccNativeHook() *cobra.Command {
	return &cobra.Command{
		Use: "cc-native-hook", Hidden: true, DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var socket, root string
			var scope []string
			if len(args) == 6 && args[4] == "--scope" && args[5] != "" {
				scope, args = args[5:], args[:4]
			}
			if len(args) == 4 && args[0] == "--socket" && args[2] == "--root" {
				socket, root = args[1], args[3]
			}
			return cc.RunNativeHook(cmd.Context(), socket, root, cmd.InOrStdin(), cmd.OutOrStdout(), scope...)
		},
	}
}

func simple(name, short string, run func(context.Context) error) *cobra.Command {
	return &cobra.Command{Use: name, Short: short, Args: cobra.NoArgs, RunE: func(c *cobra.Command, args []string) error { return run(c.Context()) }}
}

func (o *options) emit(v any, format string, args ...any) error {
	if o.json {
		return json.NewEncoder(o.out).Encode(v)
	}
	_, err := fmt.Fprintf(o.out, format+"\n", args...)
	return err
}

type action func(config.Config, storage.Store) error

func (o *options) withStore(ctx context.Context, init bool, fn action) error {
	home, err := config.Home(o.root)
	if err != nil {
		return err
	}
	var cfg config.Config
	if init {
		cfg, err = config.Init(home)
	} else {
		cfg, err = config.Load(home)
	}
	if err != nil {
		return err
	}
	if !init && cfg.Storage.Driver == "sqlite" {
		if _, err = os.Stat(cfg.Storage.SQLite.Path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return errors.New("database is missing. Run tapit init to create it")
			}
			return err
		}
	}
	store, err := storage.Open(ctx, cfg.Storage)
	if err != nil {
		return err
	}
	defer store.Close()
	return fn(cfg, store)
}

func (o *options) initCommand() *cobra.Command {
	var addr string
	cmd := simple("init", "Create local configuration and migrate storage", func(ctx context.Context) error {
		if addr != "" {
			home, err := config.Home(o.root)
			if err != nil {
				return err
			}
			if _, err = config.InitWithRelay(home, addr); err != nil {
				return err
			}
		}
		return o.init(ctx)
	})
	cmd.Flags().StringVar(&addr, "relay", "", "default relay for a new profile (loopback host:port or wss://host)")
	return cmd
}

func (o *options) init(ctx context.Context) error {
	return o.withStore(ctx, true, func(c config.Config, s storage.Store) error {
		if err := s.Ping(ctx); err != nil {
			return err
		}
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		return o.emit(map[string]string{"config": config.Path(home), "driver": c.Storage.Driver, "database": c.Storage.SQLite.Path}, "Config    %s\nDatabase  %s (%s)", config.Path(home), c.Storage.SQLite.Path, c.Storage.Driver)
	})
}

func (o *options) scan(context.Context) error {
	rows := o.adapters.Scan()
	if o.json {
		return o.emit(rows, "")
	}
	w := tabwriter.NewWriter(o.out, 0, 2, 3, ' ', 0)
	fmt.Fprintln(w, "AGENT\tEXECUTABLE\tINTEGRATION\tADAPTER\tPATH")
	for _, v := range rows {
		path := v.Path
		if !v.Found {
			path = "not found"
		}
		state := "planned"
		if v.Implemented {
			state = "available"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", v.Name, v.Executable, v.Integration, state, path)
	}
	return w.Flush()
}

func (o *options) status(ctx context.Context) error {
	return o.withStore(ctx, false, func(c config.Config, s storage.Store) error {
		links, err := s.ActiveLinks(ctx)
		if err != nil {
			return err
		}
		count := len(links)
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		daemonVersion, busy, reachable := daemon.Probe(ctx, home, c.Daemon.Listen)
		r := map[string]any{"driver": c.Storage.Driver, "active_devices": count, "daemon_reachable": reachable, "listen": c.Daemon.Listen}
		r["cli_version"] = o.version
		r["daemon_version"] = daemonVersion
		if busy {
			r["cc_busy"] = true
		}
		r["daemon_service"] = platform.DaemonStatus(ctx, home)
		mode := fmt.Sprintf("\nLogin service  %s", r["daemon_service"])
		if daemonVersion != "" {
			mode += "\nDaemon version " + daemonVersion
		}
		mode += codexSummary(home, r)
		return o.emit(r, "Storage       %s\nActive devices %d\nDaemon         %s (reachable: %t)%s", c.Storage.Driver, count, c.Daemon.Listen, reachable, mode)
	})
}

func codexSummary(home string, fields map[string]any) string {
	d := codex.DockStatus(home)
	if d == "" {
		return ""
	}
	fields["codex_dock"] = d
	summary := "\nCodex Dock     " + d
	phase := codex.HandoffStatus(home, "")
	if phase != "" {
		fields["codex_handoff"] = phase
		summary += "\nCodex handoff  " + phase
	}
	if hint := codexStatusHint(d, phase); hint != "" {
		summary += "\n" + hint
	}
	return summary
}

func (o *options) serve(ctx context.Context) error {
	return o.withStore(ctx, false, func(c config.Config, s storage.Store) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		key, err := security.Identity(home)
		if err != nil {
			return err
		}
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		var started bool
		defer func() {
			cancel()
			if started {
				<-done
			}
		}()
		desktop := &cc.Adapter{Home: home}
		return daemon.ServeWithState(ctx, s, home, c.Daemon.Listen, desktop.Busy, func(listen string) {
			started = true
			go func() {
				defer close(done)
				stopBridge := desktop.KeepListening(run)
				defer stopBridge()
				appServer := &codex.Adapter{Home: home}
				defer appServer.Shutdown()
				daemon.Manage(run, s, key, relay.Client{Home: home}, agents.Registry{&agy.Adapter{Home: home}, desktop, appServer})
			}()
			o.emit(map[string]string{"service": "tapit-daemon", "listen": listen}, "tapit-daemon listening on %s", listen)
		})
	})
}

func creationSummary(s *cc.CreationReport) string {
	labels := map[string]string{
		"disabled":    "native creation is off",
		"no_session":  "open an authorized Code conversation in Desktop",
		"busy":        "all connected conversations are busy",
		"unavailable": "local status unavailable, check the daemon and plugin versions",
		"ready":       "host preflight passed",
		"ask":         "host confirmation needed",
		"rule_ask":    "a permission rule requires confirmation",
		"denied":      "host refused creation",
		"restricted":  "host policy limits or cannot verify this request",
		"no_tool":     "the host did not offer start_session",
		"unknown":     "no current preflight result",
		"mixed":       "connected conversations report different restrictions",
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nClaude Desktop new chats  %d live, %d idle", s.Live, s.Idle)
	if s.Status != "checked" {
		fmt.Fprintf(&b, "\n  %s", labels[s.Status])
	}
	for i, state := range s.Projects {
		fmt.Fprintf(&b, "\n  Project %d  %s", i+1, labels[state])
	}
	return b.String()
}

func (o *options) doctor() *cobra.Command {
	var addr string
	cmd := simple("doctor", "Check storage, Codex Desktop, Claude Code readiness and an optional relay", func(ctx context.Context) error {
		return o.withStore(ctx, false, func(c config.Config, s storage.Store) error {
			if err := s.Ping(ctx); err != nil {
				return err
			}
			report := "not tested"
			if addr != "" {
				home, e := config.Home(o.root)
				if e != nil {
					return e
				}
				if err := (relay.Client{Home: home}).Probe(ctx, addr); err != nil {
					return fmt.Errorf("relay probe failed: %w", err)
				}
				report = "ok"
			}
			header := fmt.Sprintf("Storage  ok\nRelay    %s", report)
			out := map[string]any{"storage": "ok", "relay": report}
			home, err := config.Home(o.root)
			if err != nil {
				return err
			}
			header += codexSummary(home, out)
			if s := cc.CreationStatus(ctx, home); s != nil {
				out["cc_creation"] = s
				header += creationSummary(s)
			}
			return o.emit(out, "%s", header)
		})
	})
	cmd.Flags().StringVar(&addr, "relay", "", "check a loopback or WSS relay, e.g. wss://relay.example.com")
	return cmd
}

func (o *options) devices() *cobra.Command {
	cmd := simple("devices", "List local device registrations", func(ctx context.Context) error {
		return o.withStore(ctx, false, func(c config.Config, s storage.Store) error {
			rows, err := s.ListDevices(ctx)
			if err != nil {
				return err
			}
			if o.json {
				return o.emit(rows, "")
			}
			if len(rows) == 0 {
				return o.emit(rows, "No registered devices.")
			}
			for _, d := range rows {
				state := "active"
				if d.RevokedAt != nil {
					state = "revoked"
				}
				fmt.Fprintf(o.out, "%s  %q  %s\n", d.ID, d.Name, state)
			}
			return nil
		})
	})
	cmd.AddCommand(&cobra.Command{Use: "revoke <id>", Short: "Revoke a local device registration", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		return o.withStore(c.Context(), false, func(cfg config.Config, s storage.Store) error {
			if err := s.RevokeDevice(c.Context(), args[0], time.Now()); err != nil {
				return err
			}
			return o.emit(map[string]string{"revoked": args[0]}, "Revoked %s", args[0])
		})
	}})
	return cmd
}
