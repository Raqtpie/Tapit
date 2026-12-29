package cli

import (
	"github.com/spf13/cobra"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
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

func (o *options) dockHandoff() *cobra.Command {
	return &cobra.Command{Use: "__codex-handoff", Hidden: true, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		return codex.RunHandoff(cmd.Context(), home)
	}}
}
