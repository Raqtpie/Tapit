package agy

import (
	"strings"
	"testing"

	"tapit/protocol/session"
)

func TestImageTailBounds(t *testing.T) {
	zero, one := 0, 1
	for _, test := range []struct {
		h       imageHeader
		payload string
	}{
		{imageHeader{nil, 6}, "\nGIF89a"},
		{imageHeader{&one, 6}, "\nGIF89a"},
		{imageHeader{&zero, 6}, "XGIF89a"},
		{imageHeader{&zero, 6}, "\nGIF89"},
		{imageHeader{&zero, 6}, "\nSECRET"},
		{imageHeader{&zero, -1}, "\n"},
		{imageHeader{&zero, 16<<20 + 1}, "\n"},
	} {
		page := session.Page{Entries: []session.Entry{{Step: 0, Role: "user"}, {Step: 1, Role: "assistant"}}}
		if readImages(strings.NewReader(test.payload), &page, []imageHeader{test.h}) == nil || len(page.Entries[0].InputImages) > 0 {
			t.Fatal("invalid image accepted")
		}
	}
}
