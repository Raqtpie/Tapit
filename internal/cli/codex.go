package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/lifecycle"
)

// The login helper registers the CLI path for Dock launches. Desktop owns
// its App Server and the independent device daemon serves all agents.
func (o *options) dockWorker() *cobra.Command {
	return &cobra.Command{Use: "__codex-dock", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		return codex.RunDock(cmd.Context(), home)
	}}
}

const (
	codexRestartHint = "Finish active work, fully quit Codex Desktop and run tapit plugins restart codex in Terminal. After it succeeds, open Codex Desktop from the Dock."
	codexUpgradeHelp = "Tapit reports restart-required when the new helper needs activation.\n\n" + codexRestartHint
	codexOpenHint    = "Open Codex Desktop from the Dock to start its App Server and enable phone access."
)

func codexStatusHint(dock, handoff string) string {
	// A pending upgrade needs Desktop closed, even when the helper would
	// otherwise invite the user to launch it.
	switch handoff {
	case "restart-required", "restart-failed":
		return codexRestartHint
	case "restarting":
		return "Wait for tapit plugins restart codex to finish before opening Codex Desktop."
	}
	switch dock {
	case "restart-required":
		// A legacy service can still be running before an upgrade is staged.
		return "Run tapit plugins upgrade codex to stage the login helper. " + codexRestartHint
	case "waiting-for-desktop":
		return codexOpenHint
	case "unsupported-flag":
		return "Codex Desktop supplied an unrecognized App Server option. Desktop is running privately. Check for a compatible Tapit update."
	case "private":
		return "Tapit could not verify the shared App Server. Finish active work, fully quit Codex Desktop and reopen it from the Dock."
	case "offline":
		return "Check that macOS allows the Tapit login helper (dev.tapit.codex) to run in the background."
	case "conflict":
		return "Check for another Tapit profile or conflicting Codex startup settings."
	}
	return ""
}

func (o *options) restartPlugin() *cobra.Command {
	cmd := &cobra.Command{
		Use:       "restart codex",
		Short:     "Activate the staged Codex login helper with Desktop closed",
		Long:      "Activate the login helper staged by tapit upgrade or tapit plugins upgrade codex. Fully quit Codex Desktop first. After activation, open Codex Desktop from the Dock to start its App Server.",
		ValidArgs: []string{"codex"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		unlock, err := lifecycle.Lock(home)
		if err != nil {
			return err
		}
		defer unlock()
		path, _, err := codex.Worker(cmd.Context(), home, false)
		if err != nil {
			return err
		}
		if path == "" {
			return errors.New("an external Codex App Server has no Tapit login helper to restart")
		}
		src, err := os.Executable()
		if err != nil {
			return err
		}
		build, err := lifecycle.Digest(src)
		if err != nil {
			return err
		}
		if err = codex.RestartWorker(cmd.Context(), home, build); err != nil {
			return err
		}
		return o.emit(map[string]string{"name": "codex", "running": o.version, "state": "current", "handoff": "completed"},
			"Codex login helper %s is active. %s Run tapit status to confirm Desktop is ready.", o.version, codexOpenHint)
	}
	return cmd
}
