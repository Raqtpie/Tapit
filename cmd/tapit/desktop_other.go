//go:build !darwin || !cgo

package main

func desktopCLI() (bool, error) { return false, nil }
