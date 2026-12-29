// Optional operations for the conversation sidebar and composer. Discovery
// supplies display data, never authority to send to a different conversation.
package session

import (
	"encoding/hex"
	"net/url"
	"strings"
	"unicode"
)

type PanelRead struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
}

func (PanelRead) Kind() string  { return "session.panel.read" }
func (v PanelRead) Valid() bool { return taskField(v.SessionID, 256) && taskField(v.Project, 256) }

type Panel struct {
	SessionID  string      `json:"session_id"`
	Project    string      `json:"project"`
	Items      []PanelItem `json:"items"`
	Incomplete bool        `json:"incomplete,omitempty"`
}
type PanelItem struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	Status    string `json:"status,omitempty"`
	URL       string `json:"url,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Project   string `json:"project,omitempty"`
	Branch    string `json:"branch,omitempty"`
	CanOpen   bool   `json:"can_open,omitempty"`
	CanSend   bool   `json:"can_send,omitempty"`
}

func (Panel) Kind() string { return "session.panel" }
func (v Panel) Valid() bool {
	if !(PanelRead{v.SessionID, v.Project}).Valid() || v.Items == nil || len(v.Items) > 256 {
		return false
	}
	seen := make(map[[2]string]bool, len(v.Items))
	for _, it := range v.Items {
		k := [2]string{it.Kind, it.ID}
		if !it.Valid() || seen[k] || it.SessionID == v.SessionID {
			return false
		}
		seen[k] = true
	}
	return true
}

func (v PanelItem) Valid() bool {
	if !taskField(v.ID, 512) || !taskField(v.Title, 512) || v.Detail != "" && !displayText(v.Detail, 1024) ||
		v.Status != "" && !taskField(v.Status, 128) || v.Branch != "" && !taskField(v.Branch, 512) {
		return false
	}
	if v.URL != "" {
		u, e := url.Parse(v.URL)
		if e != nil || !taskField(v.URL, 2048) || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.Contains(v.URL, "\\") {
			return false
		}
	}
	switch v.Kind {
	case "side", "child", "agent", "parent", "fork":
		if v.CanSend && (!v.CanOpen || v.Kind == "agent") {
			return false
		}
		if v.CanOpen {
			return taskField(v.SessionID, 256) && taskField(v.Project, 256)
		}
	case "worktree", "branch", "pr", "source", "artifact", "task", "goal", "environment", "skill", "terminal":
		if v.CanOpen || v.CanSend {
			return false
		}
	default:
		return false
	}
	return v.SessionID == "" && v.Project == ""
}

type CommandsRead PanelRead

func (CommandsRead) Kind() string  { return "session.commands.read" }
func (v CommandsRead) Valid() bool { return PanelRead(v).Valid() }

type Commands struct {
	SessionID  string    `json:"session_id"`
	Project    string    `json:"project"`
	Items      []Command `json:"items"`
	Incomplete bool      `json:"incomplete,omitempty"`
}
type Command struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	Args        bool   `json:"args,omitempty"`
}

func (Commands) Kind() string { return "session.commands" }
func (v Commands) Valid() bool {
	if !(CommandsRead{v.SessionID, v.Project}).Valid() || v.Items == nil || len(v.Items) > 192 {
		return false
	}
	seen := map[string]bool{}
	for _, c := range v.Items {
		if !c.Valid() || seen[c.ID] {
			return false
		}
		seen[c.ID] = true
	}
	return true
}
func (c Command) Valid() bool {
	return taskField(c.ID, 256) && taskField(c.Name, 128) && !strings.ContainsAny(c.Name, "/／\\") && !strings.ContainsFunc(c.Name, unicode.IsSpace) &&
		taskField(c.Source, 80) && (c.Description == "" || displayText(c.Description, 512))
}

type RunCommand struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	ID        string `json:"id"`
	Args      string `json:"args,omitempty"`
	Confirmed bool   `json:"confirmed"`
}

func (RunCommand) Kind() string { return "session.command" }
func (v RunCommand) Valid() bool {
	return v.Confirmed && (CommandsRead{v.SessionID, v.Project}).Valid() && taskField(v.ID, 256) && (v.Args == "" || displayText(v.Args, 4096))
}

type CommandResult struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	ID        string `json:"id"`
	Text      string `json:"text,omitempty"`
	Started   bool   `json:"started,omitempty"`
}

func (CommandResult) Kind() string { return "session.command.result" }
func (v CommandResult) Valid() bool {
	return (CommandsRead{v.SessionID, v.Project}).Valid() && taskField(v.ID, 256) && (v.Started && v.Text == "" || displayText(v.Text, 4096))
}

type Predict struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	TurnID    string `json:"turn_id"`
}

func (Predict) Kind() string { return "session.predict" }
func (v Predict) Valid() bool {
	return (PanelRead{v.SessionID, v.Project}).Valid() && taskField(v.TurnID, 256) && v.TurnID != "idle"
}

type Prediction struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	TurnID    string `json:"turn_id"`
	Text      string `json:"text,omitempty"`
}

func (Prediction) Kind() string { return "session.prediction" }
func (v Prediction) Valid() bool {
	return (Predict{v.SessionID, v.Project, v.TurnID}).Valid() && (v.Text == "" ||
		taskField(v.Text, 512) && !strings.HasPrefix(v.Text, "/") && !strings.HasPrefix(v.Text, "／"))
}

// A selected branch is pinned to the advertised commit. No paths, arbitrary
// Git revisions or command line arguments are accepted from the phone.
type Worktree struct {
	Base     string `json:"base"`
	Revision string `json:"revision"`
}
type Branch struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
}

func (b Branch) Valid() bool { return (Worktree{b.Name, b.Revision}).Valid() }
func (w Worktree) Valid() bool {
	s := w.Base
	if !taskField(s, 512) || s == "HEAD" || s == "@" || strings.HasPrefix(s, "-") || strings.HasSuffix(s, ".") ||
		strings.ContainsAny(s, " ~^:?*[\\") || strings.Contains(s, "..") || strings.Contains(s, "@{") ||
		len(w.Revision) != 40 && len(w.Revision) != 64 {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	_, err := hex.DecodeString(w.Revision)
	return err == nil && strings.Trim(w.Revision, "0") != "" && w.Revision == strings.ToLower(w.Revision)
}

type WorkspaceRead struct {
	Agent   string `json:"agent"`
	Project string `json:"project"`
}

func (WorkspaceRead) Kind() string { return "session.workspace.read" }
func (v WorkspaceRead) Valid() bool {
	return (v.Agent == "codex" || v.Agent == "cc" || v.Agent == "agy") && taskField(v.Project, 256) && v.Project != GeneralProject
}

type Workspace struct {
	Agent    string   `json:"agent"`
	Project  string   `json:"project"`
	Current  string   `json:"current,omitempty"`
	Branches []Branch `json:"branches"`
}

func (Workspace) Kind() string { return "session.workspace" }
func (v Workspace) Valid() bool {
	if !(WorkspaceRead{v.Agent, v.Project}).Valid() || v.Current != "" && !taskField(v.Current, 512) || v.Branches == nil || len(v.Branches) > 128 {
		return false
	}
	seen := map[string]bool{}
	for _, b := range v.Branches {
		if !b.Valid() || seen[b.Name] {
			return false
		}
		seen[b.Name] = true
	}
	return true
}
