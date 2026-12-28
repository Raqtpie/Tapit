// Package textsafe shares display-character checks. Callers retain their
// field-specific length, encoding, whitespace and normalization rules.
package textsafe

import "unicode"

// Bidi reports explicit directional embeddings, overrides and isolates.
func Bidi(r rune) bool {
	return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

// Unsafe applies to single-line display values.
func Unsafe(r rune) bool { return unicode.IsControl(r) || Bidi(r) }

// UnsafeMultiline permits tabs and both styles of newline.
func UnsafeMultiline(r rune) bool {
	return r != '\t' && r != '\n' && r != '\r' && Unsafe(r)
}
