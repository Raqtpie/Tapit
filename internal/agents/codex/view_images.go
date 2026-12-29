package codex

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"tapit/internal/platform/fsutil"
	"tapit/protocol/attachment"

	"tapit/protocol/session"
)

// Inspect only typed host events, never free-form output, arguments,
// reasoning, user input or image generation. The latter is a deliverable.
func viewedImages(raw []byte, it item) []imageSource {
	var views []imageSource
	switch it.Type {
	case "imageView":
		var v struct{ Path string }
		if (it.Status == "" || it.Status == "completed") && json.Unmarshal(raw, &v) == nil {
			if path := viewPath(v.Path); path != "" {
				return []imageSource{{path: path}}
			}
		}
	case "dynamicToolCall":
		var v struct {
			Success      *bool
			ContentItems []struct{ Type, ImageURL string }
		}
		if it.Status != "completed" || json.Unmarshal(raw, &v) != nil || v.Success != nil && !*v.Success {
			return nil
		}
		for _, c := range v.ContentItems {
			if c.Type == "inputImage" && strings.HasPrefix(c.ImageURL, "data:image/") {
				views = append(views, imageSource{url: c.ImageURL})
				if len(views) == 128 {
					break
				}
			}
		}
	case "mcpToolCall":
		var v struct {
			Error  any
			Result struct {
				IsError bool
				Content []struct{ Type, Data, MimeType string }
			}
		}
		if it.Status != "completed" || json.Unmarshal(raw, &v) != nil || v.Error != nil || v.Result.IsError {
			return nil
		}
		for _, c := range v.Result.Content {
			if c.Type == "image" && imageSuffix(c.MimeType) != "" && len(c.Data) > 0 && len(c.Data) <= maxInputImage*4/3+4 {
				views = append(views, imageSource{url: "data:" + c.MimeType + ";base64," + c.Data})
				if len(views) == 128 {
					break
				}
			}
		}
	}
	return views
}

func viewPath(path string) string {
	if strings.HasPrefix(path, "file:///") {
		u, err := url.Parse(path)
		if err != nil || u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return ""
		}
		path = u.Path
		if runtime.GOOS == "windows" && len(path) > 3 && path[2] == ':' {
			path = path[1:]
		}
		path = filepath.FromSlash(path)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !attachment.InputName(filepath.Base(path)) {
		return ""
	}
	return fsutil.RegistrationPath(path)
}

// Native imageView is evidence of a view, never permission to open a
// different file. A private temporary screenshot also needs the current
// thread's read grant, a private owned directory and an unchanged file.
func (h *historyImages) localView(ctx context.Context, path string, limit int) []byte {
	if dir, _ := imageRoot(h.project, path); dir != "" {
		return h.localInputImage(ctx, path, limit)
	}
	if !privateScreenshot(path) || !h.client.mayReadBoundFile(ctx, h.threadID, path) {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	switch ext {
	case ".png", ".jpg", ".webp", ".gif":
		return localImageBytes(filepath.Dir(path), filepath.Base(path), ext, limit)
	}
	return nil
}

func (h *historyImages) processTurn(ctx context.Context, t turn) {
	if t.ID == "" {
		return
	}
	turnID, after := stepKey(t.ID), ""
	for n := range t.Items {
		it := &t.Items[n]
		if it.Type == "agentMessage" {
			if it.Delivery != "" || len(it.Questions) > 0 {
				continue
			}
			kind := ""
			switch it.Phase {
			case "commentary":
				kind = "note"
			case "final_answer", "":
				if t.Status == "completed" {
					kind = "answer"
				}
			}
			if kind != "" {
				it.process = &session.Process{Turn: turnID, Kind: kind, After: after}
			}
			continue
		}
		if it.ID == "" {
			continue
		}
		if tool, _ := h.project.toolStep(*it); tool != "" || it.Type == "reasoning" && len(it.Summary) > 0 {
			after = stepKey(it.ID)
		}
		if len(it.views) == 0 {
			continue
		}
		it.process = &session.Process{Kind: "view", Turn: turnID, After: after, Viewed: len(it.views)}
		for _, v := range it.views {
			limit := min(h.left, maxInputImage)
			if limit <= 0 || ctx.Err() != nil {
				break
			}
			var data []byte
			if v.path != "" {
				data = h.localView(ctx, v.path, limit)
			} else {
				data = inlineImage(v.url, limit)
			}
			if len(data) > 0 {
				h.left -= len(data)
				it.viewOutputs = append(it.viewOutputs, session.Output{Data: data})
			}
		}
	}
}
