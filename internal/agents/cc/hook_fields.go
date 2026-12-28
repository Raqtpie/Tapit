package cc

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// Tapit's private request and receipt envelopes have a closed schema.
func planHookFields(r io.Reader, limit int64, allowed ...string) map[string]json.RawMessage {
	return hookFields(r, limit, false, allowed...)
}

// Claude can add metadata to host events without changing the tool. Project
// only the fields we understand. Callers must list semantic exclusions too.
func hostHookFields(r io.Reader, limit int64, known ...string) map[string]json.RawMessage {
	return hookFields(r, limit, true, known...)
}

// The host can attach e.g. model and context-window metadata. They are not
// part of the binding. Explicit subagent/MCP attribution or a supplied change
// of input/permissions must never become a main-thread user confirmation.
func hostHookEnvelope(r io.Reader, limit int64, extra ...string) map[string]json.RawMessage {
	excluded := []string{"agent_id", "agentId", "mcp_server", "mcp_tool", "mcp_tool_name",
		"updatedInput", "updatedPermissions"}
	known := []string{"hook_event_name", "permission_mode", "session_id", "prompt_id", "tool_name",
		"tool_input", "tool_use_id", "cwd", "session_root_dir", "permission_suggestions"}
	known = append(known, extra...)
	f := hostHookFields(r, limit, append(known, excluded...)...)
	for _, name := range excluded {
		if f[name] != nil {
			return nil
		}
	}
	return f
}

// Reject duplicate names even for ignored extensions and escaped spellings.
// A case variant of a consumed field must never be treated as an extension.
func hookFields(r io.Reader, limit int64, extensible bool, allowed ...string) map[string]json.RawMessage {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	seen := make(map[string]bool)
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || seen[key] {
			return nil
		}
		seen[key] = true
		known := slices.Contains(allowed, key)
		if !known && (!extensible || slices.ContainsFunc(allowed, func(k string) bool { return strings.EqualFold(k, key) })) {
			return nil
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil
		}
		if known {
			fields[key] = v
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	return fields
}
