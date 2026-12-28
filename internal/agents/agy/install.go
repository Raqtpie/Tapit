package agy

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"tapit/internal/agents"
	"tapit/internal/platform/fsutil"
	"tapit/internal/release"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

//go:embed plugin/*.py
var files embed.FS

const pluginName = "tapit-link"

func agyDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gemini"), nil
}

func selectChat(ctx context.Context, root, selector string) (string, error) {
	if selector == "" {
		return "", errors.New("specify --session with the exact AGY chat title or ID")
	}
	path := filepath.Join(root, "antigravity", "conversation_summaries.db")
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return "", err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT conversation_id FROM conversation_summaries
 WHERE nesting_depth=0 AND COALESCE(source,'')='' AND (conversation_id=? OR title=?) LIMIT 2`, selector, selector)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var id string
	if !rows.Next() || rows.Scan(&id) != nil || uuid.Validate(id) != nil || rows.Next() {
		return "", errors.New("select exactly one existing AGY app conversation")
	}
	return id, rows.Err()
}

func plugin(ctx context.Context, op, arg string) error {
	timeout, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(timeout, "agy", "plugin", op, arg)
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir(), "LANG=en_US.UTF-8"}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("agy plugin %s: %w", op, err)
	}
	return nil
}

func installedAt(base string) string { return filepath.Join(base, "config/plugins", pluginName) }

func isOwner(base, root string) bool {
	owner, err := os.ReadFile(filepath.Join(root, "owner"))
	if err != nil || len(owner) != 36 {
		return false
	}
	installed, err := os.ReadFile(filepath.Join(installedAt(base), "tapit-owner"))
	return err == nil && string(installed) == string(owner)
}

func save(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func quote(v string) string { data, _ := json.Marshal(v); return string(data) }

func scopedDirectory(dir string, excluded ...string) string {
	if len(dir) > 4096 || !utf8.ValidString(dir) || !filepath.IsAbs(dir) || dir == "/" ||
		filepath.Clean(dir) != dir || strings.IndexFunc(dir, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0 {
		return ""
	}
	for _, part := range strings.Split(dir, "/") {
		if strings.TrimSpace(part) != part {
			return ""
		}
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return ""
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return ""
	}
	for _, path := range excluded {
		if path == "" {
			continue
		}
		// macOS may resolve different spellings to the same directory.
		if other, err := os.Stat(path); dir == path || (err == nil && os.SameFile(st, other)) {
			return ""
		}
	}
	identity, ok := fsutil.IdentityAt(dir, st)
	if !ok {
		return ""
	}
	return identity.ID()
}

func literalSessionDirectory(dir string) bool {
	// AGY parses read_file(DIR) and write_file(DIR) as rules. Only a literal, displayable
	// directory can be conveyed safely as the operand of that rule.
	return approval.ValidSessionDirectory(dir) && !strings.ContainsAny(dir, "*?[](){},|") &&
		strings.IndexFunc(dir, func(r rune) bool { return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) < 0
}

func overlaps(dir, other string) bool {
	if other == "" {
		return false
	}
	abs, err := filepath.Abs(other)
	if err != nil {
		return true
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return true
	}
	root, err := os.Stat(dir)
	if err != nil {
		return true
	}
	check, err := os.Stat(resolved)
	if err != nil || os.SameFile(root, check) {
		return true
	}
	// Match ancestors by identity as well as spelling (case-insensitive volumes).
	for _, pair := range []struct {
		path  string
		match os.FileInfo
	}{{dir, check}, {resolved, root}} {
		for p := filepath.Dir(pair.path); p != filepath.Dir(p); p = filepath.Dir(p) {
			st, err := os.Stat(p)
			if err != nil || os.SameFile(st, pair.match) {
				return true
			}
		}
	}
	return false
}

func (a Adapter) installScope(ctx context.Context, base string) (string, access, error) {
	// Normalize only supported OS aliases on a copy. The helpers below still
	// reject traversal segments, symlinks and overlapping registrations.
	a.CommandRoot = fsutil.RegistrationPath(a.CommandRoot)
	a.EditRoot = fsutil.RegistrationPath(a.EditRoot)
	a.SessionReadRoot = fsutil.RegistrationPath(a.SessionReadRoot)
	a.SessionWriteRoot = fsutil.RegistrationPath(a.SessionWriteRoot)
	if a.StopAll && !a.NativeStop {
		return "", access{}, errors.New("AGY --stop-all requires --native-stop")
	}
	if a.NativeCommand && a.CommandRoot == "" {
		return "", access{}, errors.New("AGY --native-command requires --command-root DIR")
	}
	if (a.SessionApprovals || a.OutsideSandbox) && !a.NativeCommand {
		return "", access{}, errors.New("AGY command approval options require --native-command and --command-root DIR")
	}
	scope := access{DynamicDirectories: a.DynamicDirectories, Redact: a.Redact, PermissionSwitch: a.PermissionSwitch, StopAll: a.StopAll}
	if dir := a.SessionReadRoot; dir != "" {
		scope.SessionReadIdentity = scopedDirectory(dir, filepath.Dir(base), base, a.Home, a.root())
		if !literalSessionDirectory(dir) || scope.SessionReadIdentity == "" ||
			overlaps(dir, a.SessionWriteRoot) || overlaps(dir, a.WriteRoot) || overlaps(dir, a.EditRoot) ||
			a.Home != "" && overlaps(dir, a.Home) || strings.HasPrefix(filepath.Dir(base), dir+"/") {
			return "", access{}, errors.New("--session-read-root requires a dedicated absolute directory separate from write, edit and Tapit directories")
		}
		scope.SessionReadRoot = dir
		scope.PersistentRead = a.PersistentApprovals
	}
	if dir := a.SessionWriteRoot; dir != "" {
		scope.SessionWriteIdentity = scopedDirectory(dir, filepath.Dir(base), base, a.Home, a.root())
		if !literalSessionDirectory(dir) ||
			scope.SessionWriteIdentity == "" || overlaps(dir, a.WriteRoot) || overlaps(dir, a.EditRoot) ||
			a.Home != "" && overlaps(dir, a.Home) || strings.HasPrefix(filepath.Dir(base), dir+"/") {
			return "", access{}, errors.New("--session-write-root requires a dedicated absolute directory separate from write, edit and Tapit directories")
		}
		scope.SessionWriteRoot = dir
	}
	if dir := a.CommandRoot; dir != "" {
		scope.CommandIdentity = scopedDirectory(dir, filepath.Dir(base), base, a.Home, a.root())
		if scope.CommandIdentity == "" {
			return "", access{}, errors.New("--command-root requires an absolute dedicated working directory without symlinks")
		}
		scope.CommandRoot = dir
		scope.NativeCommand = a.NativeCommand
		scope.SessionApprovals = a.SessionApprovals
		scope.OutsideSandbox = a.OutsideSandbox
	}
	if dir := a.EditRoot; dir != "" {
		scope.EditIdentity = scopedDirectory(dir, filepath.Dir(base), base, a.Home, a.root())
		if scope.EditIdentity == "" || strings.Contains(dir, "/.") {
			return "", access{}, errors.New("--edit-root requires an absolute dedicated directory without hidden components or symlinks")
		}
		scope.EditRoot = dir
	}
	if a.PermissionSwitch {
		scope.PermissionModes = []string{"review", "auto", "turbo"}
	}
	if a.DiscoverProjects {
		if len(a.Projects) != 0 || a.Session != "" {
			return "", access{}, errors.New("AGY project discovery cannot be combined with --project or --session")
		}
		scope.DiscoverProjects, scope.DiscoverCreate = true, a.NativeCreate
	}
	if len(a.Projects) == 0 && !a.General && !a.DiscoverProjects {
		if a.NativeCreate {
			return "", access{}, errors.New("--native-create requires --project or --general")
		}
		id, err := selectChat(ctx, base, a.Session)
		return id, scope, err
	}
	if a.Session != "" {
		return "", access{}, errors.New("--session cannot be combined with --project or --general")
	}
	if len(a.Projects) > 0 {
		projects, err := resolveProjects(base, a.Projects, a.NativeCreate)
		if err != nil {
			return "", access{}, err
		}
		scope.Projects = projects
	}
	if a.General {
		scope.General = &session.Project{ID: session.GeneralProject, Name: "普通对话", CanCreate: a.NativeCreate}
	}
	return "projects", scope, nil
}

func (a *Adapter) Install(ctx context.Context) (failure error) {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	root := a.root()
	if err := checkHost(root); err != nil {
		return err
	}
	base, err := agyDir()
	if err != nil {
		return err
	}
	id, scope, err := a.installScope(ctx, base)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(installedAt(base)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("tapit-link exists, refusing to overwrite it")
	}
	allowed := ""
	if a.WriteRoot != "" {
		v, err := filepath.Abs(a.WriteRoot)
		if err != nil {
			return err
		}
		allowed, err = filepath.EvalSymlinks(v)
		if err != nil {
			return err
		}
		fi, err := os.Stat(allowed)
		if err != nil || !fi.IsDir() || allowed == "/" || allowed == filepath.Dir(base) || allowed == a.Home {
			return errors.New("specify a dedicated directory for file approvals")
		}
	}
	if err = os.Mkdir(root, 0700); err != nil {
		return fmt.Errorf("create private AGY state: %w", err)
	}
	defer func() {
		if failure == nil {
			return
		}
		// An install can fail after copying the plugin. Never touch a different owner's plugin.
		if isOwner(base, root) {
			cleanup, stop := context.WithTimeout(context.Background(), 35*time.Second)
			defer stop()
			failure = errors.Join(failure, a.Uninstall(cleanup))
			return
		}
		os.Remove(filepath.Join(root, "enabled"))
		failure = errors.Join(failure, os.Rename(root, root+".incomplete-"+uuid.NewString()))
	}()
	owner := uuid.NewString()
	scope.Installation = newInstallation(root, owner, id, allowed, a.NativeStop)
	scoped, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	if err = save(filepath.Join(root, "scope.json"), scoped); err != nil {
		return err
	}
	source := filepath.Join(root, "plugin")
	if err = renderPlugin(root, source, owner, id, allowed, a.NativeStop); err != nil {
		return err
	}
	if err = save(filepath.Join(root, "owner"), []byte(owner)); err != nil {
		return err
	}
	if err = save(filepath.Join(root, "enabled"), []byte(id)); err != nil {
		return err
	}
	if err = plugin(ctx, "install", source); err != nil {
		return err
	}
	if !isOwner(base, root) {
		return errors.New("could not verify plugin ownership")
	}
	if err = plugin(ctx, "enable", pluginName); err != nil {
		return err
	}
	for range 50 {
		if c, err := a.Open(ctx); err == nil {
			return c.Close()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("AGY did not start Tapit Link. Check that the app is running")
}

func (a *Adapter) Uninstall(ctx context.Context) error {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	base, err := agyDir()
	if err != nil {
		return err
	}
	root := a.root()
	if !isOwner(base, root) {
		return errors.New("refusing to uninstall an unrecognized plugin")
	}
	if err = os.Remove(filepath.Join(root, "enabled")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = plugin(ctx, "disable", pluginName); err != nil {
		return err
	}
	if err = plugin(ctx, "uninstall", pluginName); err != nil {
		return err
	}
	if _, err = os.Lstat(installedAt(base)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("plugin still present")
	}
	// Retain the private state for any pending hooks to observe the disconnection.
	return os.Rename(root, root+".disconnected-"+uuid.NewString())
}

func steeringHooks(root string) string {
	// Keep the ordinary path free of extra Python processes. Only the
	// private, empty rendezvous marker is inspected by the shell.
	marker := strings.ReplaceAll(filepath.Join(root, "steer-ready"), "'", "'\\''")
	command := "/bin/sh -c 'if [ -f \"$1\" ]; then exec /usr/bin/python3 -I -B ./hook.py --steer; else echo \"{}\"; fi' sh '" + marker + "'"
	return `{"type":"command","command":` + quote(command) + `,"timeout":3}`
}

func renderPlugin(root, source, owner, id, allowed string, nativeStop bool) error {
	flag := "False"
	if nativeStop {
		flag = "True"
	}
	worker, err := files.ReadFile("plugin/worker.py")
	if err != nil {
		return err
	}
	hook, err := files.ReadFile("plugin/hook.py")
	if err != nil {
		return err
	}
	rendered := strings.NewReplacer("@@VERSION@@", release.AGY, "@@ROOT@@", quote(root), "@@SESSION@@", quote(id), "@@WRITE_ROOT@@", quote(allowed), "@@NATIVE_STOP@@", flag).Replace(string(worker))
	data := map[string]string{
		"plugin.json":                `{"name":"tapit-link","displayName":"Tapit Link","version":"` + release.AGY + `","description":"Explicitly scoped conversation bridge to a paired Tapit device."}`,
		"sidecars/link/sidecar.json": `{"command":"/usr/bin/python3","args":["-I","-B","worker.py"],"display_name":"Tapit Link","restart_policy":"on-failure"}`,
		"hooks.json":                 `{"tapit":{"enabled":true,"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"/usr/bin/python3 -I -B ./hook.py","timeout":3}]}],"PostToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"/usr/bin/python3 -I -B ./hook.py --post","timeout":2}]}],"PreInvocation":[` + steeringHooks(root) + `],"PostInvocation":[` + steeringHooks(root) + `]}}`,
		workerPath:                   rendered, "hook.py": string(hook), "tapit-owner": owner,
	}
	// Render and validate exactly the same set of sidecar modules.
	for _, name := range fullBundle {
		if !strings.HasSuffix(name, ".py") || name == workerPath || name == "hook.py" {
			continue
		}
		raw, err := files.ReadFile("plugin/" + filepath.Base(name))
		if err != nil {
			return err
		}
		data[name] = string(raw)
	}
	for k, v := range data {
		if err = save(filepath.Join(source, k), []byte(v)); err != nil {
			return err
		}
	}

	return nil
}
