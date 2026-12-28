//go:build tapit_p2p

// Package p2p is a source-only, opt-in WebRTC transport. There is no runtime
// registration, automatic upgrade, public ICE service or default CLI caller.
// The caller must supply an authenticated signaling session and run Tapit
// mutual TLS over the resulting stream before sending application frames.
package p2p
