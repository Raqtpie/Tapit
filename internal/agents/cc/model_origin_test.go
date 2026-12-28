package cc

import "testing"

func TestModelOrigin(t *testing.T) {
	for _, value := range []string{
		"https://example.invalid", "https://gateway.example:8443", "http://127.0.0.1:54935",
		"http://localhost", "http://[::1]:8090", "https://[::1]",
	} {
		if !ValidModelOrigin(value) {
			t.Errorf("rejected %q", value)
		}
	}
	for _, value := range []string{
		"", "http://gateway.example", "http://localhost.example", "https://user@example.org",
		"https://gateway.example/token", "https://gateway.example/", "https://gateway.example?x=y",
		"https://gateway.example#", "https://gateway.example%", "file:///tmp/test",
		"https://gateway.example:0", "https://gateway.example:88888", "https://api.anthropic.com",
		"http://[localhost]", "https://[foo.example]", "https://bad.example\n", "https://host:",
	} {
		if ValidModelOrigin(value) {
			t.Errorf("accepted %q", value)
		}
	}
}
