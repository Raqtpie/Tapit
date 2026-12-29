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

func TestViewImageTail(t *testing.T) {
	index := 4
	page := session.Page{SessionID: "s", Entries: []session.Entry{{Step: index, Role: "assistant", Process: &session.Process{Kind: "view", Viewed: 1}}}}
	if err := readImages(strings.NewReader("\nGIF89a"), &page, []imageHeader{{&index, 6}}); err != nil || !page.Valid() || len(page.Entries[0].Outputs) != 1 || len(page.Entries[0].InputImages) != 0 {
		t.Fatal("missing viewed image", err)
	}
}
