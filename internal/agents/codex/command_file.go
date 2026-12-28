package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"

	"tapit/protocol/approval"
)

// This grant is an overlay for one command. Never infer it from a directory,
// a command string, a legacy write list alone, or a standalone permission
// request (which would grant at least the rest of the turn).
func commandFile(root string, raw json.RawMessage) (checkedFile, bool) {
	var none checkedFile
	if len(raw) > 8192 {
		return none, false
	}
	profile := permissionFields(raw, "network", "fileSystem")
	fs := permissionFields(profile["fileSystem"], "read", "write", "entries")
	var write []string
	var entries []json.RawMessage
	if string(profile["network"]) != "null" || string(fs["read"]) != "null" ||
		json.Unmarshal(fs["write"], &write) != nil || len(write) != 1 ||
		json.Unmarshal(fs["entries"], &entries) != nil || len(entries) != 1 {
		return none, false
	}
	entry := permissionFields(entries[0], "access", "path")
	path := permissionFields(entry["path"], "type", "path")
	var absolute string
	if string(entry["access"]) != `"write"` || string(path["type"]) != `"path"` ||
		json.Unmarshal(path["path"], &absolute) != nil || absolute != write[0] {
		return none, false
	}
	name := filepath.Base(absolute)
	if !approval.PlainTextFileName(name) || filepath.Join(root, name) != absolute {
		return none, false
	}
	file, _, ok := inspectFile(root, name, false)
	if !ok || file.file.Mode().Perm()&0111 != 0 {
		return none, false
	}
	return file, true
}

// RawMessage members come from an already decoded notification. Reject
// unknown and duplicate keys, including different casing of known keys.
func permissionFields(raw json.RawMessage, keys ...string) map[string]json.RawMessage {
	fields := permissionSubset(raw, keys...)
	if len(fields) != len(keys) {
		return nil
	}
	return fields
}

// Some request envelopes have optional members. Keep an exact allowlist
// without relying on encoding/json's case-insensitive struct matching.
func permissionSubset(raw json.RawMessage, keys ...string) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok || fields[key] != nil || !slices.Contains(keys, key) {
			return nil
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return nil
		}
		fields[key] = v
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || dec.InputOffset() != int64(len(raw)) {
		return nil
	}
	return fields
}
