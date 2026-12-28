package textsafe

import (
	"testing"
	"unicode"
)

func TestDisplayClassifications(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		bidi := r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
		unsafe := unicode.IsControl(r) || bidi
		multi := unsafe && r != '\n' && r != '\r' && r != '\t'
		if Bidi(r) != bidi || Unsafe(r) != unsafe || UnsafeMultiline(r) != multi {
			t.Fatalf("changed display classification for %U", r)
		}
	}
}
