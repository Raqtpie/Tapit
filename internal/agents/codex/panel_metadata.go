package codex

import (
	"cmp"
	"encoding/json"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tapit/internal/display"
	"tapit/protocol/session"
	"tapit/protocol/textsafe"
)

// Only the documented display fields enter the panel. In particular raw
// attachment keys, tool arguments, source paths and connection IDs never leave
// the computer, and an attachment cannot grant access to another directory.
type panelAttachment struct {
	ID, AttachmentType, IdentityKey string
	Payload                         json.RawMessage
}

var panelHost = regexp.MustCompile("^[a-z0-9_-]+([.][a-z0-9_-]+)*[.]?$")
var githubPullPath = regexp.MustCompile("^/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9_.-]{1,100})/pull/([1-9][0-9]{0,15})/?$")

func panelLink(raw string) (string, string) {
	if len(raw) > 4096 || strings.ContainsAny(raw, "\\\r\n\t") {
		return "", ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", ""
	}
	// Keep links in the subset understood by the phone's isWebLink.
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if port := u.Port(); port != "" {
		n, e := strconv.ParseUint(port, 10, 16)
		if e != nil || n == 0 || len(port) > 5 {
			return "", ""
		}
	}
	if !panelHost.MatchString(host) || strings.HasSuffix(u.Host, ":") || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return "", ""
	}
	if ip := net.ParseIP(host); ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate()) {
		return "", ""
	}
	// Never expose signed query parameters, credentials, or fragment tokens.
	u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
	u.Host = strings.ToLower(u.Host)
	link := u.String()
	if len(link) > 2048 || len(host) > 253 || strings.ContainsFunc(u.Path, textsafe.Unsafe) || strings.Contains(u.Path, "\\") ||
		!display.SafeText(link) || !display.SafeText(u.Path) || display.PrivateFile(u.Path) {
		return "", ""
	}
	return link, host
}

func (b *panelBuilder) attachment(a panelAttachment) {
	key := cmp.Or(a.IdentityKey, a.ID)
	if key == "" || len(key) > 4096 {
		b.Incomplete = true
		return
	}
	var v struct{ URL, Root, WorkspaceRoot, HeadBranch, HostID string }
	if json.Unmarshal(a.Payload, &v) != nil {
		b.Incomplete = true
		return
	}
	switch a.AttachmentType {
	case "worktree":
		// A linked workspace may have disappeared. Its basename is a label,
		// not evidence that a checkout or even a branch still exists.
		if b.currentTree != "" && v.Root == b.currentTree && v.HostID == "local" {
			return
		}
		title := "关联工作树"
		if !filepath.IsAbs(v.Root) || filepath.Clean(v.Root) != v.Root || filepath.Dir(v.Root) == v.Root {
			b.Incomplete = true
			return
		}
		if name := filepath.Base(v.Root); !b.redact && display.SafePath(name) && panelText(name) != "" {
			title = panelText(name)
		}
		detail := ""
		if !b.redact && filepath.IsAbs(v.WorkspaceRoot) && filepath.Clean(v.WorkspaceRoot) == v.WorkspaceRoot && v.WorkspaceRoot != v.Root {
			if name := filepath.Base(v.WorkspaceRoot); display.SafePath(name) && name != title {
				detail = panelText(name)
			}
		}
		b.add("worktree", key, title, detail, "attached", "")
	case "pull_request":
		link, host := panelLink(v.URL)
		if host != "github.com" || !strings.HasPrefix(link, "https://github.com/") {
			b.Incomplete = true
			return
		}
		m := githubPullPath.FindStringSubmatch(strings.TrimPrefix(link, "https://github.com"))
		if m == nil || m[2] == "." || m[2] == ".." {
			b.Incomplete = true
			return
		}
		path := m[1] + "/" + m[2] + "#" + m[3]
		title, branch := path, ""
		if b.redact {
			title = "GitHub PR #" + m[3]
			link = ""
		} else if len(v.HeadBranch) <= 256 && display.SafePath(v.HeadBranch) {
			branch = v.HeadBranch
		}
		b.append(session.PanelItem{Kind: "pr", ID: stepKey("github.com/" + strings.ToLower(path)), Title: title, URL: link, Branch: branch})
	case "browser_preview":
		link, host := panelLink(v.URL)
		if b.redact {
			link, host = "", ""
		}
		b.add("source", key, "浏览器预览", host, "", link)
	}
}

// Metadata entries are independent of persisted thread attachments. There
// may be multiple records for a single item, especially for a web search.
type panelMetadata struct {
	TurnID, SourceItemID string
	FirstSeenOrdinal     int
	Record               struct {
		Type, ViewedURL, Path, Status string
		Failure                       json.RawMessage
		Links                         []struct{ URL, Title string }
		Resources                     []struct {
			URL, Title string
			Activities []string
		}
		HasExplicitResourceActivities bool
		Card                          struct {
			Type, Title, PageID, Activity, PageURL string
			URLs                                   []string
			Receipt                                struct {
				Title, URL        string
				CurrentLiveURL    string `json:"current_live_url"`
				CurrentPreviewURL string `json:"current_preview_url"`
			}
		}
	}
}

func (b *panelBuilder) resource(kind, raw, title string) {
	if b.redact || len(b.Items) >= 256 {
		b.Incomplete = true
		return
	}
	link, host := panelLink(raw)
	if link == "" {
		return
	}
	title = panelText(title)
	detail := host
	if title == "" || title == host {
		title, detail = host, ""
	}
	b.add(kind, link, title, detail, "", link)
}

func (b *panelBuilder) metadata(m panelMetadata) {
	if m.TurnID == "" {
		b.Incomplete = true
		return
	}
	r := m.Record
	switch r.Type {
	case "webSearch":
		for _, v := range r.Links {
			b.resource("source", v.URL, v.Title)
		}
		b.resource("source", r.ViewedURL, "")
	case "attachment":
		// An input referenced by the host is a source, never a delivery.
		if base := filepath.Base(r.Path); !b.redact && display.SafePath(base) && panelText(base) != "" {
			b.add("source", "attachment:"+r.Path, panelText(base), "文件", "", "")
		}
	case "generatedImage":
		if r.Status == "completed" && (len(r.Failure) == 0 || string(r.Failure) == "null") {
			b.add("artifact", m.TurnID+":"+cmp.Or(m.SourceItemID, strconv.Itoa(m.FirstSeenOrdinal)), "生成的图像", "", "", "")
		}
	case "mcpToolCall":
		for _, v := range r.Resources {
			for _, act := range v.Activities {
				switch act {
				case "read":
					b.resource("source", v.URL, v.Title)
				case "created", "updated":
					b.resource("artifact", v.URL, v.Title)
				}
			}
		}
		if r.HasExplicitResourceActivities {
			return
		}
		fallthrough
	case "toolCard":
		card := r.Card
		switch card.Type {
		case "browserTool":
			b.resource("source", card.PageURL, card.Title)
		case "page":
			if card.PageID == "" || b.redact {
				return
			}
			kind := "source"
			if card.Activity == "created" || card.Activity == "updated" {
				kind = "artifact"
			} else if card.Activity != "read" {
				return
			}
			b.add(kind, "page:"+card.PageID, cmp.Or(panelText(card.Title), "页面"), "", "", "")
		case "drive":
			for _, link := range card.URLs {
				b.resource("source", link, card.Title)
			}
		case "site":
			b.resource("artifact", cmp.Or(card.Receipt.CurrentLiveURL, card.Receipt.CurrentPreviewURL, card.Receipt.URL), card.Receipt.Title)
		}
	}
}
