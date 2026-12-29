package cli

import (
	"errors"
	"os"

	"github.com/spf13/cobra"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/lifecycle"
)

// The Dock job owns only the bundled App Server and desktop handoff. The
// independent device daemon serves all installed agents and has its own lifetime.
func (o *options) dockWorker() *cobra.Command {
	return &cobra.Command{Use: "__codex-dock", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		return codex.RunDock(cmd.Context(), home)
	}}
}

const codexRestartHint = "When ready, quit Codex Desktop and run tapit plugins restart codex in Terminal. Reopen Desktop once the service is ready."

func (o *options) restartPlugin() *cobra.Command {
	return &cobra.Command{Use: "restart codex", Short: "Restart the managed Codex worker and App Server after you quit Desktop", ValidArgs: []string{"codex"}, Args: cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs), RunE: func(cmd *cobra.Command, _ []string) error {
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
			return errors.New("Tapit cannot restart an external Codex App Server")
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
		return o.emit(map[string]string{"name": "codex", "running": o.version, "state": "current", "handoff": "completed"}, "Codex worker %s and App Server are ready. You can reopen Codex Desktop.", o.version)
	}}
}
