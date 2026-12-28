package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"

	"tapit/internal/localipc"
)

const (
	nativeHookInLimit = 128 << 10
	// The daemon allows up to three seconds for the Mod/Hook rendezvous.
	// This budget applies only before we have a confirmed pending marker.
	nativeAttachTimeout = 4 * time.Second
	nativeHookOnce      = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}` + "\n"
)

// Only the fields needed to correlate a single native tool call may leave
// the hook. In particular, no transcript or permission rules are forwarded.
type nativeHookNote struct {
	Scope          string `json:"scope,omitempty"`
	Offer          string `json:"offer,omitempty"`
	OutsideSandbox bool   `json:"outsideSandbox,omitempty"`
	SID            string `json:"sid"`
	Path           string `json:"path"`
	Phase          string `json:"phase"`
	Prompt         string `json:"prompt,omitempty"`
	Call           string `json:"call,omitempty"`
	Parent         int    `json:"ppid"`
	Nonce          string `json:"nonce,omitempty"`
	Tool           string `json:"tool"`
	File           string `json:"file,omitempty"`
	Content        string `json:"content"`
	Old            string `json:"old,omitempty"`
	Token          string `json:"token,omitempty"`
	Received       string `json:"received,omitempty"`
}

var nativeCallID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_:.-]{0,255}$`)

func readNativeHook(in io.Reader, root string, encoded ...string) (nativeHookNote, bool) {
	var scope hookScope
	if len(encoded) != 0 {
		var ok bool
		scope, ok = parseHookScope(encoded[0])
		if !ok || len(encoded) != 1 {
			return nativeHookNote{}, false
		}
	}
	f := hostHookEnvelope(in, nativeHookInLimit, "tool_response", "duration_ms", "error", "is_interrupt")
	n := nativeHookNote{
		SID: planHookString(f["session_id"]), Path: planHookString(f["cwd"]),
		Prompt: planHookString(f["prompt_id"]), Tool: planHookString(f["tool_name"]),
		Call: planHookString(f["tool_use_id"]),
	}
	cwd := discoveryPath(n.Path)
	if root == liveProject && scope.Dynamic || !scope.Dynamic &&
		(scope.Tool == "Read" || scope.Tool == "WebFetch") && matchesHookProject(root, cwd) {
		root = cwd
	}
	if !planHookUUID(n.SID) || f["prompt_id"] != nil && !planHookUUID(n.Prompt) ||
		f["tool_use_id"] != nil && !nativeCallID.MatchString(n.Call) ||
		root == "" || cwd != root ||
		f["session_root_dir"] != nil && discoveryPath(planHookString(f["session_root_dir"])) != root {
		return nativeHookNote{}, false
	}
	switch planHookString(f["hook_event_name"]) {
	case "PreToolUse":
		n.Phase = "pre"
	case "PermissionRequest":
		n.Phase, n.Nonce = "request", uuid.NewString()
	case "PostToolUse":
		n.Phase = "post"
	case "PostToolUseFailure":
		n.Phase = "failure"
	default:
		return nativeHookNote{}, false
	}
	if n.Phase != "request" && n.Call == "" {
		return nativeHookNote{}, false
	}
	if n.Phase == "pre" || n.Phase == "request" {
		if planHookString(f["permission_mode"]) != "default" || f["tool_response"] != nil ||
			f["duration_ms"] != nil || f["error"] != nil || f["is_interrupt"] != nil {
			return nativeHookNote{}, false
		}
	}
	if scope.Tool != "" && scope.Tool != n.Tool || !n.readInput(f["tool_input"], root, scope) {
		return nativeHookNote{}, false
	}
	n.Scope = scope.encode()
	n.Offer = n.nativeOffer(f["permission_suggestions"], scope.forFile(n.File))
	return n, true
}

// Distinguish an explicit empty replacement from null or an invalid string.
// Match the Mod's UTF-16 length limit even for supplementary code points.
func nativeText(raw json.RawMessage) (string, bool) {
	s := planHookString(raw)
	if s == "" && !bytes.Equal(raw, []byte(`""`)) {
		return "", false
	}
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
	}
	return s, units <= 4096
}

func (n *nativeHookNote) readInput(raw json.RawMessage, root string, scope hookScope) bool {
	fields := func(keys ...string) map[string]json.RawMessage {
		return hostHookFields(bytes.NewReader(raw), nativeHookInLimit, keys...)
	}
	off := func(v json.RawMessage) bool { return v == nil || string(v) == "false" }
	switch n.Tool {
	case "Read":
		// A range or a page selection changes what the user is reviewing.
		f := fields("file_path", "offset", "limit", "pages")
		n.File = planHookString(f["file_path"])
		return len(f) == 1 && scope.Tool == "Read" && discoveryPath(n.File) == n.File && scope.forFile(n.File).matchesFile(n.File)
	case "WebFetch":
		f := fields("url", "prompt")
		n.File = planHookString(f["url"])
		_, _, ok := webTarget(n.File)
		var valid bool
		n.Content, valid = nativeText(f["prompt"])
		return scope.Tool == "WebFetch" && ok && valid && visibleSource(n.Content) && strings.TrimSpace(n.Content) != ""
	case "Write", "Edit":
		var f map[string]json.RawMessage
		if n.Tool == "Write" {
			f = fields("file_path", "content", "append")
			if !off(f["append"]) {
				return false
			}
		} else {
			f = fields("file_path", "old_string", "new_string", "replace_all")
		}
		n.File = planHookString(f["file_path"])
		file := discoveryPath(n.File)
		extra := n.File == file && scope.forFile(file).matchesFile(file)
		if file == "" || filepath.Dir(file) != root && !extra {
			return false
		}
		name := filepath.Base(file)
		if n.Tool == "Write" {
			var ok bool
			n.Content, ok = nativeText(f["content"])
			return ok && (leaf.MatchString(name) || extra && scope.Dynamic) && strings.IndexFunc(n.Content, func(r rune) bool {
				return r < ' ' && r != '\t' && r != '\n' && r != '\r' ||
					r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
			}) < 0
		}
		old, a := nativeText(f["old_string"])
		replacement, b := nativeText(f["new_string"])
		n.Old, n.Content = old, replacement
		return a && b && off(f["replace_all"]) && old != "" && old != replacement &&
			visibleSource(old) && visibleSource(replacement) && (sourceLeaf.MatchString(name) || extra) &&
			!sensitiveName.MatchString(name) && !sensitiveSource.MatchString(name)
	case "Bash":
		f := fields("command", "description", "timeout", "run_in_background", "dangerouslyDisableSandbox", "extraPermission")
		n.OutsideSandbox = string(f["dangerouslyDisableSandbox"]) == "true"
		if !off(f["run_in_background"]) || !off(f["extraPermission"]) ||
			!off(f["dangerouslyDisableSandbox"]) && !(n.OutsideSandbox && scope.Outside) {
			return false
		}
		if v := f["timeout"]; v != nil {
			var ms int64
			if json.Unmarshal(v, &ms) != nil || ms <= 0 || ms > 1<<53-1 {
				return false
			}
		}
		if v := f["description"]; v != nil && (len(v) == 0 || v[0] != '"') {
			return false
		}
		n.Content = planHookString(f["command"])
		return nativeCommandLine(n.Content)
	}
	return false
}

// RunNativeHook does not open a Tapit profile or execute the tool. A missing
// or ambiguous response leaves the host's native prompt in charge.
func RunNativeHook(ctx context.Context, socket, root string, in io.Reader, out io.Writer, scope ...string) error {
	reply := planHookPass
	group := (root == liveProject || strings.HasPrefix(root, selectedProjects)) && len(scope) == 1
	if ctx.Err() == nil && filepath.IsAbs(socket) && filepath.Clean(socket) == socket &&
		(group || utf8.ValidString(root) && discoveryPath(root) == root && root != "" && filepath.Dir(root) != root) {
		initial, cancel := context.WithTimeout(ctx, nativeAttachTimeout)
		defer cancel()
		stop := context.AfterFunc(initial, func() {
			if pipe, ok := in.(io.ReadCloser); ok {
				_ = pipe.Close()
			}
		})
		note, ok := readNativeHook(in, root, scope...)
		stop()
		if ok && initial.Err() == nil {
			note.Parent = os.Getppid()
			reply = note.request(ctx, initial, socket)
			if ctx.Err() != nil || note.Parent != os.Getppid() {
				reply = planHookPass
			}
		}
	}
	n, err := io.WriteString(out, reply)
	if err == nil && n != len(reply) {
		return io.ErrShortWrite
	}
	return err
}

// Socket replacements are expected during a daemon restart. Directory
// replacement, loss of the native parent or cancellation retires this hook.
func (n nativeHookNote) request(ctx, initial context.Context, socket string) string {
	dir := filepath.Dir(socket)
	root, err := os.Lstat(dir)
	if err != nil || !root.IsDir() || !pendingOwner(root) || root.Mode().Perm()&0077 != 0 || n.Parent <= 1 {
		return planHookPass
	}
	tr := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			st, err := os.Lstat(socket)
			if err != nil {
				return nil, err
			}
			if st.Mode()&os.ModeSocket == 0 || !pendingOwner(st) || st.Mode().Perm()&0077 != 0 {
				return nil, os.ErrPermission
			}
			dial, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			return localipc.DialContext(dial, socket)
		},
	}
	for ctx.Err() == nil && n.Parent == os.Getppid() {
		current, err := os.Lstat(dir)
		if err != nil || !os.SameFile(root, current) || current.Mode().Perm()&0077 != 0 || !pendingOwner(current) {
			break
		}
		// Reading the event and reaching the bridge share one deadline.
		// Once bound, the native parent owns the approval lifetime.
		poll := ctx
		if n.Token == "" {
			poll = initial
		}
		choice, token := n.exchange(poll, tr)
		if n.Phase != "request" || ctx.Err() != nil || n.Parent != os.Getppid() {
			break
		}
		if n.Received != "" {
			// This is a one-shot receipt. A lost response cannot be retried.
			if choice != "received" {
				break
			}
			return n.finalReply(n.Received)
		}
		action, _ := directoryChoice(choice)
		switch action {
		case "wait":
			n.Token = token
		case "once", "deny", "session", "directory_session", "persistent":
			if n.Token == "" || n.finalReply(choice) == planHookPass {
				return planHookPass
			}
			n.Received = choice
		case "retry":
			// Only a live native callback that was already bound to the
			// original pending request can wait across daemon downtime.
			if n.Token == "" || !nativeRetryPending(dir, n.Token) {
				return planHookPass
			}
			select {
			case <-ctx.Done():
				return planHookPass
			case <-time.After(time.Second):
			}
		default:
			return planHookPass
		}
	}
	return planHookPass
}

// Retirement removes the empty marker, and disconnect removes enabled.
// Check metadata only. No request or decision may be recovered from disk.
func nativeRetryPending(dir, token string) bool {
	if !pendingToken.MatchString(token) {
		return false
	}
	marker, err := os.Lstat(filepath.Join(dir, pendingPrefix+token))
	if err != nil || !markerFile(marker) {
		return false
	}
	registration, err := os.Lstat(filepath.Join(dir, "enabled"))
	return err == nil && registration.Mode() == 0600 && singleLink(registration) && pendingOwner(registration)
}

func (n nativeHookNote) exchange(ctx context.Context, tr *http.Transport) (string, string) {
	budget := 2 * time.Second
	if n.Phase == "request" {
		budget = nativeAttachTimeout
		if n.Token != "" {
			budget = 6 * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	data, err := json.Marshal(n)
	if err != nil {
		return "", ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/review/native", bytes.NewReader(data))
	if err != nil {
		return "", ""
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := tr.RoundTrip(req)
	if err != nil {
		if n.Token == "" || n.Received != "" || errors.Is(err, os.ErrPermission) {
			return "", ""
		}
		return "retry", ""
	}
	defer res.Body.Close()
	if n.Phase != "request" || res.StatusCode != http.StatusOK {
		return "", ""
	}
	fields := planHookFields(res.Body, planHookReplyLimit, "nonce", "choice", "token")
	token := planHookString(fields["token"])
	if ctx.Err() != nil || n.Nonce == "" || planHookString(fields["nonce"]) != n.Nonce ||
		!pendingToken.MatchString(token) || n.Token != "" && n.Token != token {
		return "", ""
	}
	return planHookString(fields["choice"]), token
}
