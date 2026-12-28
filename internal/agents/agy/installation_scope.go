package agy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/google/uuid"

	"tapit/internal/lifecycle"
	"tapit/protocol/session"
)

// The owner, selected session and absolute state path bind it to this install.
type installationScope struct {
	Schema     int    `json:"schema"`
	Owner      string `json:"owner"`
	Session    string `json:"session"`
	Root       string `json:"root"`
	WriteRoot  string `json:"write_root"`
	NativeStop bool   `json:"native_stop"`
}

func newInstallation(root, owner, id, write string, stop bool) *installationScope {
	return &installationScope{Schema: 1, Owner: owner, Session: id, Root: root, WriteRoot: write, NativeStop: stop}
}

func stateData(root, name string) ([]byte, error) {
	path, err := lifecycle.File(root, name)
	if err != nil {
		return nil, lifecycle.ErrForeign
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, lifecycle.ErrForeign
	}
	return b, nil
}

// Reject ambiguous keys rather than choosing a different value from the Python permission reader.
func scopeObject(raw []byte) (map[string]json.RawMessage, error) {
	if !json.Valid(raw) {
		return nil, lifecycle.ErrForeign
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, lifecycle.ErrForeign
	}
	values := make(map[string]json.RawMessage)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var value json.RawMessage
		if err != nil || !ok || values[key] != nil || d.Decode(&value) != nil {
			return nil, lifecycle.ErrForeign
		}
		values[key] = value
	}
	return values, nil
}

// savedOptions reads only structured metadata. No executable plugin code
// is needed to recover or validate the original installation settings.
func savedOptions(root string) (*installationScope, error) {
	ownerData, oe := stateData(root, "owner")
	idData, ie := stateData(root, "enabled")
	raw, se := stateData(root, "scope.json")
	owner, id := string(ownerData), string(idData)
	var scope access
	fields, err := scopeObject(raw)
	if oe != nil || ie != nil || se != nil || err != nil || uuid.Validate(owner) != nil ||
		id != "projects" && uuid.Validate(id) != nil || json.Unmarshal(raw, &scope) != nil ||
		id == "projects" && len(scope.Projects) == 0 && scope.General == nil && !scope.DiscoverProjects ||
		scope.DiscoverProjects && (id != "projects" || len(scope.Projects) != 0) ||
		scope.DiscoverCreate && !scope.DiscoverProjects ||
		scope.General != nil && (id != "projects" || scope.General.ID != session.GeneralProject) {
		return nil, lifecycle.ErrForeign
	}
	if data, ok := fields["installation"]; ok {
		options, e := scopeObject(data)
		v := scope.Installation
		if e != nil || v == nil || v.Schema != 1 || v.Session != id || v.Root != root || v.Owner != owner ||
			v.WriteRoot != "" && !filepath.IsAbs(v.WriteRoot) || len(options["write_root"]) == 0 ||
			options["write_root"][0] != '"' || string(options["native_stop"]) != "true" && string(options["native_stop"]) != "false" {
			return nil, lifecycle.ErrForeign
		}
		return v, nil
	}
	return nil, lifecycle.ErrForeign
}
