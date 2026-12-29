//go:build !unix

package codex

func privateScreenshot(string) bool { return false }
