package agy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

type access struct {
	DiscoverProjects     bool               `json:"discover_projects,omitempty"`
	DiscoverCreate       bool               `json:"discover_create,omitempty"`
	Installation         *installationScope `json:"installation,omitempty"`
	PersistentRead       bool               `json:"persistent_read,omitempty"`
	DynamicDirectories   bool               `json:"dynamic_directories,omitempty"`
	SessionReadRoot      string             `json:"session_read_root,omitempty"`
	SessionReadIdentity  string             `json:"session_read_identity,omitempty"`
	SessionWriteRoot     string             `json:"session_write_root,omitempty"`
	SessionWriteIdentity string             `json:"session_write_identity,omitempty"`
	CommandRoot          string             `json:"command_root,omitempty"`
	CommandIdentity      string             `json:"command_identity,omitempty"`
	NativeCommand        bool               `json:"native_command,omitempty"`
	SessionApprovals     bool               `json:"session_approvals,omitempty"`
	OutsideSandbox       bool               `json:"outside_sandbox,omitempty"`
	EditRoot             string             `json:"edit_root,omitempty"`
	EditIdentity         string             `json:"edit_identity,omitempty"`
	StopAll              bool               `json:"stop_all,omitempty"`
	PermissionSwitch     bool               `json:"permission_switch,omitempty"`
	PermissionModes      []string           `json:"permission_modes,omitempty"`
	Projects             []session.Project  `json:"projects"`
	// A distinct opt-in, never inferred from a project name or an empty selector.
	General *session.Project `json:"general,omitempty"`
	Redact  bool             `json:"redact"`
}

// Only local project descriptors are considered. Never export their resources,
// account data, or filesystem paths. A duplicate name requires an exact ID.
func resolveProjects(base string, selectors []string, create bool) ([]session.Project, error) {
	if len(selectors) == 0 {
		return nil, errors.New("select at least one existing project")
	}
	dir := filepath.Join(base, "config", "projects")
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var projects []session.Project
	for _, entry := range files {
		name := entry.Name()
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || uuid.Validate(id) != nil || !entry.Type().IsRegular() {
			continue
		}
		var d struct {
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Archived bool            `json:"archived"`
			Sidecar  json.RawMessage `json:"sidecar"`
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || json.Unmarshal(b, &d) != nil || d.ID != id || d.Archived || len(d.Sidecar) > 0 && string(d.Sidecar) != "null" || d.Name == "" {
			continue
		}
		projects = append(projects, session.Project{ID: id, Name: d.Name, CanCreate: create})
	}
	selected := make([]session.Project, 0, len(selectors))
	seen := map[string]bool{}
	for _, sel := range selectors {
		var matches []session.Project
		for _, p := range projects {
			if sel == p.ID || sel == p.Name {
				matches = append(matches, p)
			}
		}
		if len(matches) != 1 {
			return nil, errors.New("select an existing, unique AGY desktop project name or ID")
		}
		p := matches[0]
		if !seen[p.ID] {
			selected = append(selected, p)
			seen[p.ID] = true
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Name < selected[j].Name })
	return selected, nil
}
