package codex

import (
	"encoding/base64"
	"net/http"
	"path/filepath"
	"strings"
)

// Only read imageGeneration.result. Tool output, file links and image paths
// in ordinary assistant text have no authority here.
type generatedImage struct {
	Result, SavedPath string
	Failure           *string
}

func (h *historyImages) generatedBytes(id string, v generatedImage, limit int) []byte {
	if v.Failure != nil || limit <= 0 {
		return nil
	}
	if v.Result != "" {
		if strings.HasPrefix(v.Result, "data:image/") {
			return inlineImage(v.Result, limit)
		}
		if len(v.Result) > base64.StdEncoding.EncodedLen(limit) {
			return nil
		}
		b, err := base64.StdEncoding.DecodeString(v.Result)
		if err != nil || len(b) > limit || imageSuffix(http.DetectContentType(b)) == "" {
			return nil
		}
		return b
	}
	// When the host elides bytes, accept only its own file for the exact
	// thread/item. Never use the supplied path as an arbitrary filename.
	home := h.client.serverHome
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || filepath.Dir(home) == home ||
		nativeID(prefix+h.threadID) == "" || id == "" || strings.ContainsAny(id, "/\\:") || id == "." || id == ".." {
		return nil
	}
	dir := filepath.Join(home, "generated_images", h.threadID)
	name := id + ".png"
	if v.SavedPath != filepath.Join(dir, name) {
		return nil
	}
	return localImageBytes(dir, name, ".png", limit)
}
