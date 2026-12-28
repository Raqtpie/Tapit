package codex

import (
	"strings"

	"tapit/protocol/attachment"
	"tapit/protocol/session"
)

// Missing bytes keep the filename visible. A pasted image may be the
// entire request. A real image must stay attached to that same user row.
func userEntry(text string, images []session.InputImage) (string, []session.InputImage) {
	body, files := attachment.DesktopRequest(text)
	var shown []session.InputImage
	var hints []string
	add := func(img session.InputImage, name string) {
		if name == "" {
			name = img.Name
		}
		if len(img.Data) == 0 {
			hints = append(hints, strings.TrimSpace("[Image] "+name))
			return
		}
		if name != "" {
			img.Name = name
		}
		shown = append(shown, img)
	}
	for _, f := range files {
		if !f.Image {
			hints = append(hints, "[File] "+f.Name)
			continue
		}
		var img session.InputImage
		if len(images) > 0 {
			img, images = images[0], images[1:]
		}
		add(img, f.Name)
	}
	for _, img := range images {
		add(img, "")
	}
	if len(hints) > 0 {
		note := strings.Join(hints, "\n")
		if body == "" {
			body = note
		} else {
			body = note + "\n\n" + body
		}
	}
	return body, shown
}
