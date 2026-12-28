package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"tapit/internal/localipc"
)

const (
	planHookInLimit    = 32 << 10
	planHookReplyLimit = 1024
	planHookPass       = "{}\n"
	planHookExit       = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{}}}}` + "\n"
	planHookDeny       = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny"}}}` + "\n"
)

// Deliberately separate from the native event. The desktop's plan, transcript,
// model, settings and unrecognized fields must never be forwarded to the bridge.
type planHookNote struct {
	SID    string `json:"sid"`
	Path   string `json:"path"`
	Phase  string `json:"phase"`
	Prompt string `json:"prompt,omitempty"`
	Call   string `json:"call,omitempty"`
	Parent int    `json:"ppid"`
	Nonce  string `json:"nonce,omitempty"`
}

func planHookString(raw json.RawMessage) string {
	var v string
	if json.Unmarshal(raw, &v) != nil || strings.ContainsRune(v, utf8.RuneError) {
		return ""
	}
	return v
}

func planHookUUID(id string) bool {
	v, err := uuid.Parse(id)
	return err == nil && v != uuid.Nil && v.String() == id
}

// The observed plugin-call format is only a filter. The bridge must still
// associate this exact call with the owning plugin's pending user action.
var planHookCall = regexp.MustCompile(`^toolu_plugin_[0-9a-f]{32}$`)

func readPlanHook(in io.Reader) (planHookNote, bool) {
	// A real plan (including an explicitly empty plan field) always stays
	// on Desktop. Metadata alone does not authorize an exit. The Mod and
	// bridge independently check their matching exit intent and hasPlan.
	planKeys := []string{"plan", "planFilePath", "plan_file_path", "allowedPrompts", "allowed_prompts", "hasPlan"}
	f := hostHookEnvelope(in, planHookInLimit, planKeys...)
	if planHookString(f["tool_name"]) != "ExitPlanMode" || planHookString(f["permission_mode"]) != "plan" {
		return planHookNote{}, false
	}
	for _, key := range planKeys {
		if f[key] != nil {
			return planHookNote{}, false
		}
	}
	input := hostHookFields(bytes.NewReader(f["tool_input"]), planHookInLimit,
		append(planKeys, "updatedInput", "updatedPermissions", "permission_suggestions")...)
	if input == nil || len(input) != 0 {
		return planHookNote{}, false
	}
	if suggestions := f["permission_suggestions"]; suggestions != nil {
		var entries []json.RawMessage
		if json.Unmarshal(suggestions, &entries) != nil || entries == nil || len(entries) != 0 {
			return planHookNote{}, false
		}
	}
	v := planHookNote{SID: planHookString(f["session_id"]), Prompt: planHookString(f["prompt_id"]), Path: planHookString(f["cwd"])}
	// A restored Desktop engine may have no current prompt until the first
	// turn. Only absence is valid here, never an empty or malformed value.
	if !planHookUUID(v.SID) || f["prompt_id"] != nil && !planHookUUID(v.Prompt) || !filepath.IsAbs(v.Path) ||
		filepath.Clean(v.Path) != v.Path || strings.IndexFunc(v.Path, unicode.IsControl) >= 0 ||
		f["session_root_dir"] != nil && planHookString(f["session_root_dir"]) != v.Path {
		return planHookNote{}, false
	}
	switch planHookString(f["hook_event_name"]) {
	case "PreToolUse":
		v.Phase, v.Call = "pre", planHookString(f["tool_use_id"])
		return v, planHookCall.MatchString(v.Call)
	case "PermissionRequest":
		v.Phase = "request"
		return v, f["tool_use_id"] == nil
	}
	return planHookNote{}, false
}

// RunPlanHook passes control back to Desktop on every missing, stale or
// uncertain decision. Only the owning bridge can verify the active engine,
// its pending exit intent, absence of a plan and explicit user confirmation.
// An empty native tool_input alone is not evidence that no plan exists.
func RunPlanHook(ctx context.Context, socket string, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	reply := planHookPass
	if ctx.Err() == nil && filepath.IsAbs(socket) && filepath.Clean(socket) == socket {
		// Hook stdin is a dedicated pipe. A cancelled caller must not wait for
		// the host to finish writing a partially emitted input.
		stop := context.AfterFunc(ctx, func() {
			if pipe, ok := in.(io.ReadCloser); ok {
				_ = pipe.Close()
			}
		})
		v, ok := readPlanHook(in)
		stop()
		if ok && ctx.Err() == nil {
			reply = v.request(ctx, socket)
		}
	}
	if ctx.Err() != nil {
		reply = planHookPass
	}
	n, err := io.WriteString(out, reply)
	if err == nil && n != len(reply) {
		return io.ErrShortWrite
	}
	return err
}

func (v planHookNote) request(ctx context.Context, socket string) string {
	root, err := os.Lstat(filepath.Dir(socket))
	if err != nil || !root.IsDir() || root.Mode().Perm()&0077 != 0 {
		return planHookPass
	}
	st, err := os.Lstat(socket)
	if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm()&0077 != 0 {
		return planHookPass
	}
	v.Parent = os.Getppid()
	if v.Parent <= 1 {
		return planHookPass
	}
	if v.Prompt == "" && v.Phase == "request" {
		v.Nonce = uuid.NewString()
	}
	body, err := json.Marshal(v)
	if err != nil {
		return planHookPass
	}
	if v.Phase == "pre" {
		// PreToolUse only announces the call. Do not hold up the native dialog.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/plan/native", bytes.NewReader(body))
	if err != nil {
		return planHookPass
	}
	req.Header.Set("Content-Type", "application/json")
	tr := &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			dial, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			return localipc.DialContext(dial, socket)
		},
	}
	// A single RoundTrip never follows redirects or consults HTTP proxies.
	res, err := tr.RoundTrip(req)
	if err != nil {
		return planHookPass
	}
	defer res.Body.Close()
	if v.Phase != "request" || res.StatusCode != http.StatusOK {
		return planHookPass
	}
	fields := planHookFields(res.Body, planHookReplyLimit, "sid", "prompt", "nonce", "decision")
	if ctx.Err() != nil || planHookString(fields["sid"]) != v.SID ||
		v.Prompt != "" && (planHookString(fields["prompt"]) != v.Prompt || fields["nonce"] != nil) ||
		v.Prompt == "" && (fields["prompt"] != nil || planHookString(fields["nonce"]) != v.Nonce) {
		return planHookPass
	}
	switch planHookString(fields["decision"]) {
	case "exit":
		return planHookExit
	case "deny":
		return planHookDeny
	}
	return planHookPass
}
