// Package attachment validates opaque upload references shared by first
// messages and subsequent turns. A reference never encodes a filename.
package attachment

import "slices"

const MaxAttachments = 16

func ID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Valid permits an omitted attachment list for ordinary text messages.
func Valid(ids []string) bool {
	if ids == nil {
		return true
	}
	if len(ids) == 0 || len(ids) > MaxAttachments {
		return false
	}
	for i, id := range ids {
		if !ID(id) || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}
