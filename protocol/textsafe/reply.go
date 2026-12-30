package textsafe

// ReplyKey is an opaque 96-bit display identifier, never an action target.
func ReplyKey(s string) bool {
	if len(s) != 24 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
