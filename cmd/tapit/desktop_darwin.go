//go:build darwin && cgo

package main

import "tapit/internal/agents/codex"

func desktopCLI() (bool, error) { return codex.DesktopCLI() }
