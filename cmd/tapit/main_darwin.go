//go:build darwin && cgo

package main

import "runtime"

// NSWorkspace and its run loop are driven synchronously by the CLI or
// LaunchAgent entry point. HTTP, storage and relay workers use other threads.
func init() { runtime.LockOSThread() }
