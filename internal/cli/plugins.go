package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/lifecycle"
	"tapit/internal/release"
)

type component struct {
	Name      string `json:"name"`
	Bundled   string `json:"bundled"`
	Installed string `json:"installed,omitempty"`
	Running   string `json:"running,omitempty"`
	State     string `json:"state"`
	Projects  int    `json:"projects,omitempty"`
	Handoff   string `json:"handoff,omitempty"`
}

func (o *options) plugins() *cobra.Command {
	list := func(ctx context.Context) error { return o.components(ctx, "") }
	cmd := simple("plugins", "Inspect installed and bundled Tapit Agent components", list)
	cmd.AddCommand(simple("list", "Show bundled, installed and active versions (Codex reports the login helper)", list))
	var all bool
	upgrade := &cobra.Command{Use: "upgrade [agy|cc|codex]", Short: "Upgrade an existing component in place without expanding grants", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if all && len(args) == 0 {
			return o.components(c.Context(), "all")
		}
		if all || len(args) != 1 || args[0] != "agy" && args[0] != "cc" && args[0] != "codex" {
			return errors.New("select agy, cc, codex or --all")
		}
		return o.components(c.Context(), args[0])
	}}
	upgrade.Long = upgrade.Short + ". For managed Codex, this stages the login helper without restarting Desktop. " + codexUpgradeHelp
	upgrade.Flags().BoolVar(&all, "all", false, "upgrade all connected components")
	cmd.AddCommand(upgrade, o.restartPlugin())
	return cmd
}

func (o *options) components(ctx context.Context, target string) error {
	home, err := config.Home(o.root)
	if err != nil {
		return err
	}
	if target != "" {
		unlock, err := lifecycle.Lock(home)
		if err != nil {
			return err
		}
		defer unlock()
		// A Codex-only update never restarts the shared device daemon or
		// modifies CC/AGY. Activation requires an explicit helper restart.
		if target != "codex" {
			if e := busyCheck(ctx, home); e != nil {
				return e
			}
		}
	}
	reports := []component{}
	for _, name := range []string{"agy", "cc", "codex"} {
		if target != "" && target != "all" && name != target {
			continue
		}
		r := component{Name: name, State: "not-installed"}
		switch name {
		case "agy":
			r.Bundled = release.AGY
			link := &agy.Adapter{Home: home}
			r.Installed, r.Running, err = link.Plugin(ctx, target != "")
			if err == nil && r.Running != "" && r.Running != "offline" {
				if rt, e := link.Open(ctx); e == nil {
					r.Projects = rt.(*agy.Client).ProjectCount
					rt.Close()
				}
			}
		case "cc":
			r.Bundled = release.CC
			r.Installed, r.Projects, err = (&cc.Adapter{Home: home}).Plugin(ctx, target != "")
		case "codex":
			r.Bundled = o.version
			if exists(filepath.Join(home, "codex.json")) {
				err = o.dockComponent(ctx, home, target != "", &r)
				if err == nil && target == "" {
					r.Projects, _ = (&codex.Adapter{Home: home}).ProjectCount(ctx)
				}
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if r.Installed != "" {
			switch {
			case r.Installed == "external":
				r.State = "external"
			case r.Installed != r.Bundled:
				r.State = "update-available"
			case name == "agy" && r.Running != r.Installed:
				r.State = "reload-required"
			case name == "codex" && r.Handoff != "" && r.Handoff != "completed":
				r.State = r.Handoff
			case name == "codex" && r.Running != r.Installed:
				r.State = "next-login"
			default:
				r.State = "current"
			}
		} else if target == name {
			return fmt.Errorf("%s is not connected", name)
		}
		reports = append(reports, r)
	}
	if o.json {
		return o.emit(reports, "")
	}
	w := tabwriter.NewWriter(o.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "AGENT\tBUNDLED\tINSTALLED\tRUNNING\tSTATE\tPROJECTS")
	for _, r := range reports {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\n", r.Name, r.Bundled, r.Installed, r.Running, r.State, r.Projects)
	}
	if err = w.Flush(); err != nil {
		return err
	}
	for _, r := range reports {
		if r.Name == "codex" && r.Installed != "" && r.State != "external" {
			fmt.Fprintln(o.out, "Codex versions refer to the login helper. Run tapit status to check Desktop access.")
			if hint := codexStatusHint("", r.Handoff); hint != "" {
				fmt.Fprintln(o.out, hint)
			}
		}
	}
	if target == "cc" || target == "all" {
		fmt.Fprintln(o.out, "Reload existing Claude sessions with /reload-plugins after updating the Mod.")
	}
	return nil
}
func (o *options) dockComponent(ctx context.Context, home string, upgrade bool, r *component) error {
	path, active, err := codex.Worker(ctx, home, false)
	if err != nil {
		return err
	}
	if path == "" {
		r.Installed = "external"
		return nil
	}
	r.Running = active
	src, e := os.Executable()
	if e != nil {
		return e
	}
	hash, e := lifecycle.Digest(src)
	if e != nil {
		return e
	}
	change, diff, e := managedChange(&lifecycle.Install{Source: src, Hash: hash}, path)
	if e != nil {
		return e
	}
	r.Installed = o.version
	if !diff {
		if upgrade {
			r.Handoff, e = codex.StageWorker(home, hash, false)
			return e
		}
		r.Handoff = codex.HandoffStatus(home, hash)
		return nil
	}
	r.Installed = active
	if active == o.version || active == "offline" {
		r.Installed = "different-build"
	}
	if !upgrade {
		return nil
	}
	if active != "offline" {
		if e = release.CheckUpgrade(active, o.version); e != nil {
			return e
		}
	}
	// Staging is independent of the foreground restart command.
	if e = lifecycle.Apply([]lifecycle.Change{change}, nil, nil); e != nil {
		return e
	}
	r.Installed = o.version
	r.Handoff, e = codex.StageWorker(home, hash, true)
	return e
}
