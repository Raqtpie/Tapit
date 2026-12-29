package agy

import (
	"fmt"
	"io"
	"net/http"

	"tapit/protocol/session"
)

// Image bytes follow the Link's JSON line on the same local socket. This
// avoids base64 expansion and preserves the existing 256 KiB JSON limit.
type imageHeader struct {
	Step *int `json:"step"`
	Size int  `json:"size"`
}

func readImages(src io.Reader, page *session.Page, headers []imageHeader) error {
	if len(headers) > 128 || len(page.Entries) > 50 {
		return ErrUnavailable
	}
	var newline [1]byte
	if _, err := io.ReadFull(src, newline[:]); err != nil || newline[0] != '\n' {
		return ErrUnavailable
	}
	byStep := make(map[int]*session.Entry, len(page.Entries))
	for i := range page.Entries {
		e := &page.Entries[i]
		if e.Role == "user" || (e.Role == "assistant" && e.Process != nil && e.Process.Kind == "view") {
			byStep[e.Step] = e
		}
	}
	remaining := 32 << 20
	for _, h := range headers {
		if h.Step == nil || byStep[*h.Step] == nil || h.Size <= 0 || h.Size > 16<<20 || h.Size > remaining {
			return ErrUnavailable
		}
		remaining -= h.Size
		raw := make([]byte, h.Size)
		if _, err := io.ReadFull(src, raw); err != nil {
			return err
		}
		var ext string
		switch http.DetectContentType(raw) {
		case "image/jpeg":
			ext = "jpg"
		case "image/png":
			ext = "png"
		case "image/gif":
			ext = "gif"
		case "image/webp":
			ext = "webp"
		default:
			return ErrUnavailable
		}
		e := byStep[*h.Step]
		if e.Role == "assistant" {
			e.Outputs = append(e.Outputs, session.Output{Data: raw})
			continue
		}
		e.InputImages = append(e.InputImages, session.InputImage{
			Name: fmt.Sprintf("image-%d.%s", len(e.InputImages)+1, ext),
			Data: raw,
		})
	}
	return nil
}
