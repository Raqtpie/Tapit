package codex

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"tapit/protocol/attachment"
)

// Only the daemon can supply LocalImages. It has already verified upload
// ownership and image formats and included file references in text. Never
// interpret that text, a phone-supplied name or an upload ID as a local path.
func turnInput(text string, localImages []string) ([]object, error) {
	if len(localImages) > attachment.MaxAttachments {
		return nil, errUnavailable
	}
	input := make([]object, 0, 1+len(localImages))
	input = append(input, object{"type": "text", "text": text, "text_elements": []any{}})
	for i, path := range localImages {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) ||
			!utf8.ValidString(path) || slices.Contains(localImages[:i], path) {
			return nil, errUnavailable
		}
		file, err := os.Lstat(path)
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 {
			return nil, errUnavailable
		}
		input = append(input, object{"type": "localImage", "path": path})
	}
	return input, nil
}
