package daemon

import (
	"bytes"
	"image"
	"image/jpeg"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"tapit/protocol/session"
)

// Views have no local path. Generate at most a page-sized number of
// thumbnails and cap decoded pixels independently of compressed bytes.
func (t *fileTable) registerViews(agent, sid string, e *session.Entry, extra, left, pixels *int) {
	if agent != "cc" && agent != "codex" && agent != "agy" {
		return
	}
	for _, o := range e.Outputs {
		b := o.Data
		if o.Widget || len(b) == 0 || len(b) > min(*left, maxInputImage) || *extra < 256 {
			continue
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16_000_000/cfg.Height {
			continue
		}
		if format == "jpeg" {
			format = "jpg"
		}
		switch format {
		case "jpg", "png", "webp", "gif":
		default:
			continue
		}
		thumb := t.inlineOutput(agent, sid, "tapit-thumb:///", "preview", "jpg", b, nil)
		if thumb.ID == "" && cfg.Width*cfg.Height <= *pixels {
			*pixels -= cfg.Width * cfg.Height
			preview := viewThumbnail(b, cfg)
			if len(preview) == 0 {
				continue
			}
			thumb = t.inlineOutput(agent, sid, "tapit-thumb:///", "preview", "jpg", b, preview)
		}
		original := t.inlineOutput(agent, sid, "tapit-view:///", "view", format, b, b)
		if thumb.ID == "" {
			thumb = original
		}
		e.Files = append(e.Files, original)
		e.Process.Previews = append(e.Process.Previews, thumb)
		*extra -= 256
		*left -= len(b)
	}
}

func viewThumbnail(b []byte, c image.Config) []byte {
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	const edge = 256
	scale := max(c.Width, c.Height, edge)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, c.Width*edge/scale), max(1, c.Height*edge/scale)))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}) != nil {
		return nil
	}
	return out.Bytes()
}
