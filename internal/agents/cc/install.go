package cc

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/internal/release"
	"tapit/protocol/session"
)

//go:embed mod/register.js
var source string

//go:embed mod/index.d.ts
var stateContract []byte
var localID = regexp.MustCompile("^local_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var marketName = regexp.MustCompile("^tapit-cc-[0-9a-f]{12}$")

type project struct {
	ID            string `json:"id"`
	ScopeIdentity string `json:"scopeIdentity,omitempty"`
	CLIIdentity   string `json:"cliIdentity,omitempty"`
	Path          string `json:"path"`
	Market        string `json:"market"`
	Registered    bool   `json:"registered,omitempty"`
	Installed     bool   `json:"installed,omitempty"`
}
type settings struct {
	DynamicDirectories bool   `json:"dynamicDirectories,omitempty"`
	Socket             string `json:"socket"`
	ModelOrigin        string `json:"modelOrigin,omitempty"`
	CLIBinaryID        string `json:"cliBinaryID,omitempty"`
	UserPlugin         bool   `json:"userPlugin,omitempty"`
	DiscoverProjects   bool   `json:"discoverProjects,omitempty"`
	// A user installation may have no preselected projects. Its marketplace
	// registration is not a project and never appears in the phone catalog.
	Registration         *project    `json:"registration,omitempty"`
	CLITools             bool        `json:"cliTools,omitempty"`
	CLIPath              string      `json:"cliPath,omitempty"`
	Launch               *launchSpec `json:"launch,omitempty"`
	Projects             []project   `json:"projects"`
	Local                string      `json:"local,omitempty"`
	WriteRoot            string      `json:"writeRoot,omitempty"`
	EditRoot             string      `json:"editRoot,omitempty"`
	EditIdentity         string      `json:"editIdentity,omitempty"`
	SessionReadRoot      string      `json:"sessionReadRoot,omitempty"`
	SessionWriteRoot     string      `json:"sessionWriteRoot,omitempty"`
	SessionReadIdentity  string      `json:"sessionReadIdentity,omitempty"`
	SessionWriteIdentity string      `json:"sessionWriteIdentity,omitempty"`
	SessionApprovals     bool        `json:"sessionApprovals,omitempty"`
	PersistentApprovals  bool        `json:"persistentApprovals,omitempty"`
	OutsideSandbox       bool        `json:"outsideSandbox,omitempty"`
	WebFetchApprovals    bool        `json:"webFetchApprovals,omitempty"`
	CommandRoot          string      `json:"commandRoot,omitempty"`
	Entry                string      `json:"entry,omitempty"`
	Redact               bool        `json:"redact"`
	Create               bool        `json:"create"`
	PermissionSwitch     bool        `json:"permissionSwitch,omitempty"`
	DesktopModes         bool        `json:"desktopModes,omitempty"`
	StopAll              bool        `json:"stopAll,omitempty"`
}

func (a *Adapter) root() string { return filepath.Join(a.Home, "cc") }
func (cfg settings) owner() (project, bool) {
	if cfg.Registration != nil {
		return *cfg.Registration, true
	}
	if len(cfg.Projects) == 0 {
		return project{}, false
	}
	return cfg.Projects[0], true
}
func (cfg *settings) installations() []*project {
	if cfg.Registration != nil {
		return []*project{cfg.Registration}
	}
	var targets []*project
	for i := range cfg.Projects {
		targets = append(targets, &cfg.Projects[i])
		if cfg.UserPlugin {
			break
		}
	}
	return targets
}
func (a *Adapter) readConfig(name string) (settings, error) {
	var cfg settings
	data, err := os.ReadFile(filepath.Join(a.root(), name))
	if err != nil || json.Unmarshal(data, &cfg) != nil || filepath.Dir(cfg.Socket) != a.root() || !strings.HasSuffix(cfg.Socket, ".sock") {
		return cfg, errInactive
	}
	if len(cfg.Projects) == 0 || cfg.Registration != nil {
		if len(cfg.Projects) != 0 || cfg.Registration == nil || !marketName.MatchString(cfg.Registration.Market) ||
			!cfg.UserPlugin || !cfg.DiscoverProjects || cfg.Entry != "" || cfg.Registration.Path != "" || cfg.Registration.ID != "" || cfg.CLIPath != "" {
			return cfg, errInactive
		}
	}
	if name == "enabled" && cfg.DiscoverProjects && (!cfg.UserPlugin || cfg.Launch != nil) {
		return cfg, errInactive
	}
	if name == "enabled" && cfg.ModelOrigin != "" && !ValidModelOrigin(cfg.ModelOrigin) {
		return cfg, errInactive
	}
	ids, paths := map[string]bool{}, map[string]bool{}
	for _, p := range cfg.Projects {
		if !marketName.MatchString(p.Market) || !filepath.IsAbs(p.Path) || p.ID == "" || ids[p.ID] || paths[p.Path] {
			return cfg, errInactive
		}
		ids[p.ID], paths[p.Path] = true, true
		// Disconnect must still be able to revoke access if the directory moved.
		if name == "enabled" && p.ID == session.GeneralProject && (cfg.WriteRoot == p.Path || cfg.CommandRoot == p.Path || cfg.EditRoot == p.Path || p.checkDir(a.Home) != nil) {
			return cfg, errInactive
		}
	}
	if name == "enabled" && cfg.CommandRoot != "" && !paths[cfg.CommandRoot] {
		return cfg, errInactive
	}
	if name == "enabled" && cfg.EditRoot != "" && (!paths[cfg.EditRoot] || cfg.EditIdentity == "" || cfg.EditIdentity != editRootID(cfg.EditRoot, a.Home)) {
		return cfg, errInactive
	}
	if name == "enabled" && cfg.hasApprovalScopes() && !cfg.validApprovalScopes(a.Home) {
		return cfg, errInactive
	}
	return cfg, nil
}

func existingDir(dir string) (string, error) {
	if !filepath.IsAbs(dir) || strings.TrimSpace(dir) != dir {
		return "", errors.New("specify absolute CC project directories")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errors.New("CC project unavailable")
	}
	stat, err := os.Stat(real)
	if err != nil || !stat.IsDir() || filepath.Dir(real) == real {
		return "", errors.New("expected a local project folder")
	}
	return real, nil
}

func (p project) checkDir(home string) error {
	real, err := existingDir(p.Path)
	if err != nil || real != p.Path {
		return errInactive
	}
	if p.ID == session.GeneralProject {
		return agents.ValidateGeneralDir(real, home)
	}
	return nil
}

func (a *Adapter) prepare() (settings, error) {
	cfg := settings{UserPlugin: a.UserPlugin, Redact: a.Redact, Create: a.NativeCreate, Entry: a.Session, PermissionSwitch: a.PermissionSwitch, DesktopModes: a.DesktopModes, StopAll: a.StopAll}
	if a.DiscoverProjects && !a.UserPlugin {
		return cfg, errors.New("CC project discovery requires the user plugin")
	}
	cfg.DiscoverProjects = a.DiscoverProjects
	if a.ModelOrigin != "" && !ValidModelOrigin(a.ModelOrigin) {
		return cfg, errors.New("invalid CC model origin")
	}
	cfg.ModelOrigin = a.ModelOrigin
	// Keep --session bound to the first named project when both are selected.
	dirs := slices.Clone(a.Projects)
	if a.GeneralDir != "" {
		dirs = append(dirs, a.GeneralDir)
	}
	if len(dirs) == 0 && cfg.DiscoverProjects {
		if cfg.Entry != "" {
			return cfg, errors.New("--session needs a preselected CC project")
		}
		cfg.Registration = &project{Market: "tapit-cc-" + uuid.NewString()[24:]}
		cfg.Projects = []project{}
	} else if len(dirs) == 0 {
		return cfg, errors.New("select at least one existing CC directory with --project or --general-dir")
	}
	if cfg.Entry != "" && !localID.MatchString(cfg.Entry) {
		return cfg, errors.New("--session expects a Claude Desktop local_ UUID for the first project")
	}
	cfg.Socket = filepath.Join(a.root(), uuid.NewString()[:8]+".sock")
	if len(cfg.Socket) > 102 {
		return cfg, errors.New("choose a shorter Tapit home for the private CC socket")
	}
	var selected []os.FileInfo
	for i, dir := range dirs {
		real, err := existingDir(dir)
		if err != nil {
			return cfg, err
		}
		// EvalSymlinks can still leave case aliases on a macOS volume.
		info, err := os.Stat(real)
		if err != nil {
			return cfg, err
		}
		if slices.ContainsFunc(selected, func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
			return cfg, errors.New("select distinct CC directories for --project and --general-dir")
		}
		selected = append(selected, info)
		id := uuid.NewString()
		if i == len(a.Projects) {
			if err := agents.ValidateGeneralDir(real, a.Home); err != nil {
				return cfg, err
			}
			id = session.GeneralProject
		}
		cfg.Projects = append(cfg.Projects, project{ID: id, Path: real, Market: "tapit-cc-" + uuid.NewString()[24:]})
	}
	if a.WriteRoot != "" {
		root, err := existingDir(a.WriteRoot)
		if err != nil || !slices.ContainsFunc(cfg.Projects, func(p project) bool { return p.ID != session.GeneralProject && p.Path == root }) {
			return cfg, errors.New("CC --write-root must match a selected --project")
		}
		cfg.WriteRoot = root
	}
	if a.EditRoot != "" {
		root, err := existingDir(a.EditRoot)
		if err != nil || !slices.ContainsFunc(cfg.Projects, func(p project) bool { return p.ID != session.GeneralProject && p.Path == root }) ||
			(root != a.EditRoot && root != hostInstallPath(a.EditRoot)) {
			return cfg, errors.New("CC --edit-root must match a selected --project without symlinks")
		}
		cfg.EditIdentity = editRootID(root, a.Home)
		if cfg.EditIdentity == "" {
			return cfg, errors.New("CC --edit-root requires a dedicated project without hidden components")
		}
		cfg.EditRoot = root
	}
	if a.CommandRoot != "" {
		root, err := existingDir(a.CommandRoot)
		if err != nil || !slices.ContainsFunc(cfg.Projects, func(p project) bool { return p.ID != session.GeneralProject && p.Path == root }) {
			return cfg, errors.New("CC --command-root must match a selected --project")
		}
		cfg.CommandRoot = root
	}
	if err := a.prepareApprovalScopes(&cfg); err != nil {
		return cfg, err
	}
	if a.UserPlugin && a.CLICreate {
		return cfg, errors.New("CC user plugin cannot be combined with an inline CLI Mod")
	}
	if a.CLITools && (!a.CLICreate || cfg.WriteRoot == "" && cfg.CommandRoot == "") {
		return cfg, errors.New("CC --cli-tools requires --cli-create and a write or command root")
	}
	cfg.CLITools = a.CLITools
	if a.CLICreate {
		if err := configureCLI(&cfg, a.Home); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

func save(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = os.WriteFile(name+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(name+".tmp", name)
}

// Use the native exec form. Neither the CLI path nor the socket is a shell
// command. Claude still substitutes plugin placeholders inside individual
// arguments, so reject those in either path before installing the hook.
func hookArgument(name string) bool {
	return filepath.IsAbs(name) && filepath.Clean(name) == name && utf8.ValidString(name) &&
		strings.IndexFunc(name, unicode.IsControl) < 0 && !strings.Contains(name, "${")
}

func planCommands(exe, socket string) (map[string]any, error) {
	if !hookArgument(exe) || !hookArgument(socket) {
		return nil, errors.New("invalid path for the Claude Desktop plan hook")
	}
	event := func(seconds int) []any {
		return []any{map[string]any{
			"matcher": "ExitPlanMode",
			"hooks": []any{map[string]any{
				"type": "command", "command": exe, "args": []string{"cc-plan-hook", "--socket", socket},
				"timeout": seconds, "onFailure": "continue",
			}},
		}}
	}
	// Give the two-hour bridge wait time to return its final decision.
	return map[string]any{
		"PreToolUse":        event(5),
		"PermissionRequest": event(int(planExitLifetime/time.Second) + 15),
	}, nil
}

// Each user-level hook receives its configured root or selected-project filter.
// With no approval roots, an installation only registers the existing
// ExitPlanMode hooks (if enabled). Inline CLI workers never use this path.
func desktopCommands(cfg settings) (map[string]any, error) {
	native := checkDesktopHost() == nil && (cfg.WriteRoot != "" || cfg.EditRoot != "" || cfg.CommandRoot != "" || cfg.hasApprovalScopes())
	if !cfg.UserPlugin || cfg.Launch != nil || !cfg.DesktopModes && !native {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	hooks := map[string]any{}
	if cfg.DesktopModes {
		hooks, err = planCommands(exe, cfg.Socket)
		if err != nil {
			return nil, err
		}
	}
	if !native {
		return hooks, nil
	}
	for _, target := range cfg.approvalHookTargets() {
		if target.root == "" {
			continue
		}
		group := (target.tool == "Read" || target.tool == "WebFetch") && strings.HasPrefix(target.root, selectedProjects)
		if target.root != liveProject && !group && !hookArgument(target.root) || !hookArgument(exe) || !hookArgument(cfg.Socket) {
			return nil, errors.New("invalid path for the Claude Desktop native approval hook")
		}
		args := []string{"cc-native-hook", "--socket", cfg.Socket, "--root", target.root}
		if target.scope != "" {
			args = append(args, "--scope", target.scope)
		}
		for _, phase := range []string{"PreToolUse", "PermissionRequest", "PostToolUse", "PostToolUseFailure"} {
			seconds := 5
			if phase == "PermissionRequest" {
				// The host owns this prompt. Do not expire it at 20 minutes
				// or impose a shorter deadline when the phone goes offline.
				seconds = 24 * 60 * 60
			}
			rules, _ := hooks[phase].([]any)
			hooks[phase] = append(rules, map[string]any{
				"matcher": target.tool,
				"hooks": []any{map[string]any{
					"type": "command", "command": exe,
					"args":    args,
					"timeout": seconds, "onFailure": "continue",
				}},
			})
		}
	}
	return hooks, nil
}

func stage(dir string, cfg settings, p project) error {
	cfg.Registration = nil
	cfg.Local = p.ID
	cfg.CLIPath, cfg.CLIBinaryID = "", ""
	cfg.Entry = ""
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	mod := filepath.Join(dir, "tapit-cc")
	for _, target := range []string{filepath.Join(dir, ".claude-plugin"), filepath.Join(mod, ".claude-plugin"), filepath.Join(mod, "hooks")} {
		if err = os.MkdirAll(target, 0700); err != nil {
			return err
		}
	}
	plugin := map[string]any{"name": "tapit-cc", "description": "Tapit project-scoped Claude Desktop Code control", "version": release.CC}
	if err = os.MkdirAll(filepath.Join(mod, "types"), 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(mod, "types", "index.d.ts"), stateContract, 0600); err != nil {
		return err
	}
	plugin["types"] = "./types/index.d.ts"
	if err = save(filepath.Join(mod, ".claude-plugin", "plugin.json"), plugin); err != nil {
		return err
	}
	delete(plugin, "types")
	plugin["source"] = "./tapit-cc"
	if err = save(filepath.Join(dir, ".claude-plugin", "marketplace.json"), map[string]any{"name": p.Market, "owner": map[string]string{"name": "Tapit"}, "plugins": []any{plugin}}); err != nil {
		return err
	}
	hooks := map[string]any{"modules": []string{"./register.js"}}
	if cfg.Launch == nil {
		if err = stageTurnSkills(mod); err != nil {
			return err
		}
		// connect and plugins upgrade run from the CLI. Managed CLI
		// upgrades replace that file in place, independently of the Mod.
		commands, err := desktopCommands(cfg)
		if err != nil {
			return err
		}
		if commands != nil {
			hooks["hooks"] = commands
		}
	}
	if err = save(filepath.Join(mod, "hooks", "hooks.json"), hooks); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(mod, "hooks", "register.js"), []byte(strings.Replace(source, "__TAPIT_SETTINGS__", string(data), 1)), 0600)
}

// Keep a small per-project registration journal for retryable disconnects.
func (a *Adapter) Install(ctx context.Context) (err error) {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	if err := checkDesktopHost(); err != nil {
		return err
	}
	cfg, err := a.prepare()
	if err != nil {
		return err
	}
	root := a.root()
	if err = os.Mkdir(root, 0700); err != nil {
		return fmt.Errorf("cannot create CC install directory (already connected?): %w", err)
	}
	journal := filepath.Join(root, "install.json")
	defer func() {
		if err != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 45*time.Second)
			defer stop()
			err = errors.Join(err, a.remove(cleanup, &cfg))
		}
	}()
	if err = save(journal, cfg); err != nil {
		return err
	}
	for _, p := range cfg.installations() {
		dir := filepath.Join(root, p.Market)
		if err = stage(dir, cfg, *p); err != nil {
			return err
		}
		if err = a.plugin(ctx, *p, cfg.UserPlugin, "marketplace", "add", dir); err != nil {
			return err
		}
		p.Registered = true
		if err = save(journal, cfg); err != nil {
			return err
		}
		if err = a.plugin(ctx, *p, cfg.UserPlugin, "install", "tapit-cc@"+p.Market); err != nil {
			return err
		}
		p.Installed = true
		if err = save(journal, cfg); err != nil {
			return err
		}
	}
	return save(filepath.Join(root, "enabled"), cfg)
}
func (a *Adapter) remove(ctx context.Context, cfg *settings) error {
	root := a.root()
	journal := filepath.Join(root, "install.json")
	var failures []error
	for _, p := range cfg.installations() {
		if p.Installed {
			if err := a.plugin(ctx, *p, cfg.UserPlugin, "uninstall", "tapit-cc@"+p.Market); err != nil {
				failures = append(failures, err)
				continue
			}
			p.Installed = false
			if err := save(journal, cfg); err != nil {
				return err
			}
		}
		if p.Registered {
			if err := a.plugin(ctx, *p, cfg.UserPlugin, "marketplace", "remove", p.Market); err != nil {
				failures = append(failures, err)
				continue
			}
			p.Registered = false
			if err := save(journal, cfg); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(filepath.Join(root, p.Market)); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return errors.Join(failures...)
	}
	if info, err := os.Lstat(cfg.Socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(cfg.Socket)
	}
	if err := removePending(root); err != nil {
		return err
	}
	if cfg.CLIPath != "" {
		if err := removeIndex(root); err != nil {
			return err
		}
	}
	if err := os.Remove(journal); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(root)
}
func (a *Adapter) Uninstall(ctx context.Context) error {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	cfg, err := a.readConfig("install.json")
	if err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(a.root(), "enabled")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return a.remove(ctx, &cfg)
}
