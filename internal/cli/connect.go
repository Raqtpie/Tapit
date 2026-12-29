package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"tapit/internal/agents"
	"tapit/internal/agents/agy"
	"tapit/internal/agents/cc"
	"tapit/internal/agents/codex"
	"tapit/internal/config"
	"tapit/internal/daemon"
	"tapit/internal/lifecycle"
	"tapit/internal/platform"
	"tapit/internal/storage"
)

type connectionFlags struct {
	sessionReadRoot                                        string
	persistentApprovals, outsideSandbox, webFetchApprovals bool
	discoverProjects                                       bool
	modelOrigin                                            string
	networkApprovals, nativeCommand                        bool
	desktopModes, cliCreate, cliTools, userPlugin          bool
	fullAccess, sessionApprovals                           bool
	editRoot, commandFileRoot, sessionWriteRoot            string
	all, native, commands, stopAll, permissionSwitch       bool
	socket, selector, dir, generalDir, commandRoot         string
	general, create, redact                                bool
	projects, envArgs                                      []string
}

// Validate the complete combination before touching a profile or starting
// a service. A grant for one agent must never be silently reused by another.
func (f connectionFlags) adapter(home, name string) (agents.Adapter, error) {
	if f.dir != "" && (!filepath.IsAbs(f.dir) || name == "cc" && len(f.projects) == 0) {
		return nil, errors.New("--write-root requires an absolute directory and an explicit --project for cc")
	}
	if f.modelOrigin != "" && (name != "cc" || !cc.ValidModelOrigin(f.modelOrigin)) {
		return nil, errors.New("--model-origin requires connect cc and a bare HTTPS origin or HTTP loopback origin without credentials, path or query")
	}
	if err := f.checkApprovalScopes(name); err != nil {
		return nil, err
	}
	if f.commandFileRoot != "" && (name != "codex" || !f.commands || (len(f.projects) == 0 && !f.discoverProjects) || !filepath.IsAbs(f.commandFileRoot)) {
		return nil, errors.New("--command-file-root requires Codex --command-approval and --discover-projects or a matching --project")
	}
	if f.editRoot != "" && (!filepath.IsAbs(f.editRoot) || name == "cc" && len(f.projects) == 0) {
		return nil, errors.New("--edit-root requires an absolute directory and an explicit --project for cc")
	}
	if f.nativeCommand && (name != "agy" || !filepath.IsAbs(f.commandRoot)) {
		return nil, errors.New("--native-command requires connect agy with an absolute --command-root")
	}
	if name == "codex" && f.discoverProjects && len(f.projects) > 0 {
		return nil, errors.New("use either --discover-projects or explicit --project filters for Codex")
	}
	if f.discoverProjects && name != "codex" && name != "agy" && (name != "cc" || !f.userPlugin) {
		return nil, errors.New("--discover-projects requires connect agy, connect codex or connect cc --user-plugin")
	}
	if f.userPlugin && name != "cc" {
		return nil, errors.New("--user-plugin requires connect cc")
	}
	if f.userPlugin && f.cliCreate {
		return nil, errors.New("do not register both the shared user plugin and an inline CLI plugin")
	}
	if f.cliCreate && (name != "cc" || len(f.projects) == 0) {
		return nil, errors.New("--cli-create requires connect cc and an explicit --project")
	}
	if f.cliTools && (!f.cliCreate || f.dir == "" && f.commandRoot == "") {
		return nil, errors.New("--cli-tools requires --cli-create and at least one of --write-root or --command-root")
	}
	if f.desktopModes && name != "cc" {
		return nil, errors.New("--desktop-modes requires connect cc")
	}
	if f.fullAccess && (name != "codex" || !f.permissionSwitch) {
		return nil, errors.New("--allow-full-access requires connect codex --permission-switch")
	}
	if f.networkApprovals && name != "codex" {
		return nil, errors.New("--network-approval requires connect codex")
	}
	if f.commandRoot != "" && ((name != "agy" && name != "cc") || !filepath.IsAbs(f.commandRoot)) {
		return nil, errors.New("--command-root requires connect agy or cc and an absolute directory")
	}
	if f.permissionSwitch && name != "cc" && name != "agy" && name != "codex" {
		return nil, errors.New("--permission-switch requires connect codex, agy or cc")
	}
	if f.general && (name != "agy" || f.selector != "") {
		return nil, errors.New("--general requires connect agy and cannot be used with --session")
	}
	if f.generalDir != "" && ((name != "cc" && name != "codex") || !filepath.IsAbs(f.generalDir)) {
		return nil, errors.New("--general-dir requires a dedicated absolute directory for cc or codex")
	}
	if len(f.envArgs) != 0 && (name != "codex" || f.socket != "") {
		return nil, errors.New("--env requires Tapit-managed Codex Desktop and cannot be used with --all or --socket")
	}
	if name != "codex" && (f.socket != "" || f.commands) {
		return nil, errors.New("--socket and --command-approval are specific to Codex")
	}
	switch name {
	case "agy":
		if f.stopAll && !f.native {
			return nil, errors.New("AGY --stop-all requires --native-stop")
		}
		if f.discoverProjects && (len(f.projects) > 0 || f.selector != "") {
			return nil, errors.New("--discover-projects cannot be combined with an AGY --project or --session filter")
		}
		unfiltered := len(f.projects) == 0 && f.selector == "" && !f.general
		return &agy.Adapter{
			DiscoverProjects:   f.discoverProjects || unfiltered,
			DynamicDirectories: true,
			SessionReadRoot:    f.sessionReadRoot, SessionApprovals: f.sessionApprovals,
			PersistentApprovals: f.persistentApprovals, OutsideSandbox: f.outsideSandbox,
			Home: home, SessionWriteRoot: f.sessionWriteRoot, NativeCommand: f.nativeCommand, EditRoot: f.editRoot, General: f.general || unfiltered, Session: f.selector, Projects: f.projects,
			NativeCreate: f.create, Redact: f.redact, WriteRoot: f.dir, CommandRoot: f.commandRoot,
			NativeStop: f.native, StopAll: f.stopAll, PermissionSwitch: f.permissionSwitch,
		}, nil
	case "cc":
		if f.native {
			return nil, errors.New("CC uses native turn interruption by default")
		}
		if f.commandRoot != "" && len(f.projects) == 0 {
			return nil, errors.New("CC --command-root requires an explicitly selected --project")
		}
		return &cc.Adapter{
			DynamicDirectories: f.userPlugin && (len(f.projects) > 0 || f.discoverProjects || f.generalDir == ""),
			SessionReadRoot:    f.sessionReadRoot, SessionWriteRoot: f.sessionWriteRoot, SessionApprovals: f.sessionApprovals,
			PersistentApprovals: f.persistentApprovals, OutsideSandbox: f.outsideSandbox, WebFetchApprovals: f.webFetchApprovals,
			DiscoverProjects: f.discoverProjects || (f.userPlugin && len(f.projects) == 0 && f.generalDir == ""),
			ModelOrigin:      f.modelOrigin,
			Home:             home, UserPlugin: f.userPlugin, CLITools: f.cliTools, CLICreate: f.cliCreate, DesktopModes: f.desktopModes, EditRoot: f.editRoot, GeneralDir: f.generalDir, Session: f.selector, Projects: f.projects,
			NativeCreate: f.create, Redact: f.redact, WriteRoot: f.dir, CommandRoot: f.commandRoot,
			PermissionSwitch: f.permissionSwitch, StopAll: f.stopAll,
		}, nil
	case "codex":
		if f.selector != "" || f.native {
			return nil, errors.New("select Codex by project (native interruption is enabled)")
		}
		env, err := agents.ParseLaunchEnv(f.envArgs)
		if err != nil {
			return nil, err
		}
		return &codex.Adapter{
			DiscoverProjects:   f.discoverProjects || len(f.projects) == 0 && f.generalDir == "",
			DynamicDirectories: true,
			SessionReadRoot:    f.sessionReadRoot, SessionWriteRoot: f.sessionWriteRoot,
			PersistentApprovals: f.persistentApprovals, OutsideSandbox: f.outsideSandbox,
			Home: home, GeneralDir: f.generalDir, Env: env, Socket: f.socket, Projects: f.projects,
			NativeCreate: f.create, Redact: f.redact, WriteRoot: f.dir, EditRoot: f.editRoot, Commands: f.commands, CommandFileRoot: f.commandFileRoot,
			NetworkApprovals: f.networkApprovals, FullAccess: f.fullAccess, SessionApprovals: f.sessionApprovals,
			StopAll: f.stopAll, PermissionSwitch: f.permissionSwitch,
		}, nil
	default:
		return nil, fmt.Errorf("unknown agent %q", name)
	}
}

func (o *options) connector(remove bool) *cobra.Command {
	var f connectionFlags
	verb := "connect"
	if remove {
		verb = "disconnect"
	}
	cmd := &cobra.Command{Use: verb + " [agy|cc|codex]", Short: verb + " agent adapters", Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, args []string) error {
		if c.Flags().Changed("model-origin") && (f.all || f.modelOrigin == "") {
			return errors.New("--model-origin requires an explicit origin and connect cc")
		}
		for _, key := range []string{"general-dir", "write-root", "command-root", "command-file-root", "session-write-root", "session-read-root", "edit-root"} {
			if c.Flags().Changed(key) && strings.TrimSpace(c.Flags().Lookup(key).Value.String()) == "" {
				return fmt.Errorf("--%s requires a nonempty directory", key)
			}
		}
		if f.all {
			var first string
			// Cobra rebuilds this flag set, so its Visit history is empty.
			c.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
				if first == "" && flag.Changed && flag.Name != "all" {
					first = flag.Name
				}
			})
			if first != "" {
				return fmt.Errorf("--%s requires one agent, cannot use --all: %w", first, agents.ErrNotImplemented)
			}
			return fmt.Errorf("%s --all: choose agy, cc or codex individually with its own scope: %w", verb, agents.ErrNotImplemented)
		}
		if len(args) != 1 {
			return errors.New("specify one agent: agy, cc or codex")
		}
		name := args[0]
		if c.Flags().Changed("reopen") {
			return errors.New("--reopen is no longer supported. For managed connections, fully quit Codex Desktop before running tapit connect codex")
		}
		if name == "codex" && c.Flags().Changed("socket") && !filepath.IsAbs(f.socket) {
			return errors.New("--socket requires an absolute path to an external Codex App Server socket")
		}
		if name == "agy" && !remove {
			if c.Flags().Changed("session") && strings.TrimSpace(f.selector) == "" {
				return errors.New("--session requires a nonempty AGY chat title or ID")
			}
			if c.Flags().Changed("discover-projects") && !f.discoverProjects && len(f.projects) == 0 && !f.general && f.selector == "" {
				return errors.New("specify --project, --general or --session with --discover-projects=false")
			}
		}
		home, err := config.Home(o.root)
		if err != nil {
			return err
		}
		a, err := f.adapter(home, name)
		if err != nil {
			return err
		}
		if remove {
			_, err = config.Load(home)
		} else {
			err = o.withStore(c.Context(), true, func(_ config.Config, store storage.Store) error { return store.Ping(c.Context()) })
		}
		if err != nil {
			return err
		}
		unlock, err := lifecycle.Lock(home)
		if err != nil {
			return err
		}
		defer unlock()
		action := "connected"
		if remove {
			action = "disconnected"
			err = a.Uninstall(c.Context())
		} else {
			err = installAdapter(c.Context(), home, a, f.socket != "")
		}
		if err != nil {
			return err
		}
		if !remove && name == "agy" && f.persistentApprovals && f.sessionReadRoot == "" {
			fmt.Fprintln(o.stderr, "AGY persistent approvals apply only to a single file under --session-read-root. No persistent command rule was enabled.")
		}
		if desktop, ok := a.(*agy.Adapter); ok && !remove && desktop.DiscoverProjects {
			return o.emit(map[string]any{"agent": name, "state": action, "discover_projects": true, "general": desktop.General},
				"agy %s, discovering local Desktop projects and ordinary conversations", action)
		}
		if desktop, ok := a.(*codex.Adapter); ok && !remove {
			label := "managed Dock"
			hint := "\nKeep Codex Desktop open for phone access. Next time, open it from the Dock."
			if f.socket != "" {
				label = "external socket"
				hint = ""
			}
			named := append([]string{}, desktop.Projects...)
			res := map[string]any{"agent": name, "state": action, "mode": label, "projects": named}
			if desktop.DiscoverProjects {
				res["discover_projects"] = true
				return o.emit(res, "codex %s (%s), discovering local Desktop projects%s", action, label, hint)
			}
			if f.generalDir != "" {
				res["general_dir"] = f.generalDir
				return o.emit(res, "codex %s (%s) %v, general %s%s", action, label, named, f.generalDir, hint)
			}
			return o.emit(res, "codex %s (%s) %v%s", action, label, named, hint)
		}
		if f.generalDir != "" {
			return o.emit(map[string]string{"agent": name, "state": action, "general_dir": f.generalDir}, "%s %s, general %s", name, action, f.generalDir)
		}
		if f.general {
			return o.emit(map[string]any{"agent": name, "state": action, "general": true}, "%s %s, general enabled", name, action)
		}
		return o.emit(map[string]string{"agent": name, "state": action}, "%s %s", name, action)
	}}
	if !remove {
		f.bindConnect(cmd)
	} else {
		cmd.Long = "Disconnect the selected agent. For managed Codex, fully quit Codex Desktop first. Tapit removes its login helper and leaves Desktop closed. External App Servers keep running."
	}
	cmd.Flags().BoolVar(&f.all, "all", false, "reserved, connect or disconnect each agent by name")
	_ = cmd.Flags().MarkHidden("all")
	return cmd
}

func (f *connectionFlags) bindConnect(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&f.envArgs, "env", nil, "persist KEY=VALUE for the Codex App Server and the Desktop instance opened by connect (repeatable, HTTP_PROXY, HTTPS_PROXY, ALL_PROXY, NO_PROXY, TZ only, no credentials)")
	cmd.Flags().StringVar(&f.socket, "socket", "", "attach to an external Codex App Server using an absolute socket path (no Dock integration)")
	cmd.Flags().Bool("reopen", false, "")
	_ = cmd.Flags().MarkHidden("reopen")
	cmd.Long = `Connect the selected agent to Tapit. On macOS managed connections start a shared login service when no foreground daemon is running.

Fully quit Codex Desktop before connecting on macOS. Tapit registers a login helper that sets CODEX_CLI_PATH in your GUI session for Dock launches, then opens the official app. Desktop runs its App Server only while open. Use --socket to attach to an existing external App Server without changing startup.

Without filters AGY includes local Desktop projects and ordinary conversations. Codex discovers all local Desktop projects unless you specify --project or --general-dir.`
	cmd.Flags().StringVar(&f.editRoot, "edit-root", "", "allow review of source edits under this authorized directory (Codex also supports atomic multi-file patches)")
	cmd.Flags().BoolVar(&f.userPlugin, "user-plugin", false, "CC: install one user plugin. Without a project list, include verified local Desktop projects as they open")
	cmd.Flags().BoolVar(&f.discoverProjects, "discover-projects", false, "AGY and Codex: discover all local Desktop projects (default without filters). CC: include newly verified projects alongside --project (requires --user-plugin)")
	cmd.Flags().StringVar(&f.modelOrigin, "model-origin", "", "CC Desktop: add Claude routes from the matching gateway's public /v1/models (bare HTTPS origin, no credentials)")
	cmd.Flags().BoolVar(&f.cliTools, "cli-tools", false, "CC: enable scoped Write or Bash for --cli-create and forward eligible native permission requests")
	cmd.Flags().BoolVar(&f.cliCreate, "cli-create", false, "CC: offer a separate Claude Code CLI target (text by default) for named projects, independent of Claude Desktop sessions")
	cmd.Flags().BoolVar(&f.desktopModes, "desktop-modes", false, "CC: request Desktop mode changes. With --user-plugin, register ExitPlanMode hooks for phone confirmation of empty plans (may change terminal /plan behavior)")
	cmd.Flags().BoolVar(&f.fullAccess, "allow-full-access", false, "Codex: allow paired phones to switch eligible threads to Full Access (requires --permission-switch)")
	cmd.Flags().BoolVar(&f.networkApprovals, "network-approval", false, "Codex: review host-provided managed network access requests")
	cmd.Flags().BoolVar(&f.sessionApprovals, "allow-session-approvals", false, "offer session decisions for eligible native commands or Codex managed network requests")
	cmd.Flags().BoolVar(&f.persistentApprovals, "allow-persistent-approvals", false, "offer a separately confirmed command rule, CC WebFetch domain, or AGY single-file read across projects under --session-read-root")
	cmd.Flags().BoolVar(&f.outsideSandbox, "outside-sandbox-approval", false, "CC/AGY: review eligible requests outside the sandbox. AGY with --allow-session-approvals follows Desktop policy for these requests, so existing grants may run without a prompt. Codex: warn for all ordinary commands because the host does not identify sandbox status")
	cmd.Flags().BoolVar(&f.webFetchApprovals, "web-fetch-approval", false, "CC: review WebFetch domain requests in selected Desktop projects (not Bash network requests)")
	cmd.Flags().BoolVar(&f.nativeCommand, "native-command", false, "AGY: forward eligible Antigravity command prompts in the selected --command-root")
	cmd.Flags().StringVar(&f.sessionReadRoot, "session-read-root", "", "pin the read-only approval option to this exact directory instead of following the native request")
	cmd.Flags().StringVar(&f.sessionWriteRoot, "session-write-root", "", "pin the read/write approval option to this exact directory instead of following the native request")
	cmd.Flags().StringVar(&f.commandFileRoot, "command-file-root", "", "Codex: show native command requests for an existing .txt or .md file in the selected project")
	cmd.Flags().StringVar(&f.commandRoot, "command-root", "", "AGY and CC: scope native command prompts to this directory (AGY also requires --native-command)")
	cmd.Flags().BoolVar(&f.stopAll, "stop-all", false, "allow stopping associated tasks (AGY requires --native-stop, CC requires a live turn)")
	cmd.Flags().BoolVar(&f.permissionSwitch, "permission-switch", false, "allow paired phones to switch idle conversations (AGY: Request Review, Auto or Turbo; Codex: reviewer by default; CC: host-provided choices)")
	cmd.Flags().BoolVar(&f.commands, "command-approval", false, "forward native Codex command prompts in selected projects. Commands may run outside the sandbox even without --outside-sandbox-approval")
	cmd.Flags().StringArrayVar(&f.projects, "project", nil, "AGY project name or ID, or absolute CC or Codex project directory (repeatable)")
	cmd.Flags().BoolVar(&f.create, "native-create", false, "allow creation in explicitly selected scopes")
	cmd.Flags().BoolVar(&f.general, "general", false, "AGY: include native Desktop ordinary conversations (add --native-create to create new ones)")
	cmd.Flags().StringVar(&f.generalDir, "general-dir", "", "CC or Codex: use this dedicated absolute directory for ordinary conversations")
	cmd.Flags().BoolVar(&f.redact, "redact-titles", false, "hide existing thread titles in the list")
	cmd.Flags().StringVar(&f.selector, "session", "", "AGY conversation ID or title, or an existing local_ Desktop ID for the first CC project")
	cmd.Flags().StringVar(&f.dir, "write-root", "", "enable approvals only for .txt or .md files directly in this directory")
	cmd.Flags().BoolVar(&f.native, "native-stop", false, "enable the AGY plugin's host-local cancellation operation")
}

func installAdapter(ctx context.Context, home string, a agents.Adapter, external bool) error {
	var fresh bool
	if platform.AutoInstallDaemon() && !external {
		cfg, err := config.Load(home)
		if err != nil {
			return err
		}
		if platform.DaemonStatus(ctx, home) == "different-profile" {
			return errors.New("another profile owns the login service")
		}
		if !daemon.Reachable(ctx, home, cfg.Daemon.Listen) {
			fresh, err = platform.NewServiceManager().Install(ctx, home, cfg.Daemon.Listen)
			if err != nil {
				return err
			}
		}
	}
	err := a.Install(ctx)
	if err != nil && fresh {
		return errors.Join(err, platform.NewServiceManager().Uninstall(context.WithoutCancel(ctx), home))
	}
	return err
}
