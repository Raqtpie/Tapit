package main

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestDropDoesNotWaitForAnInFlightExchange(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := &link{raw: a, cancel: cancel}
	links.Store("blocked", l)
	defer links.Delete("blocked")
	l.mu.Lock() // held by an exchange blocked on network I/O
	defer l.mu.Unlock()
	done := make(chan struct{})
	go func() { drop("blocked"); drop("blocked"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close queued behind the blocked request")
	}
	if ctx.Err() == nil {
		t.Fatal("connection context still active")
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	if _, e := b.Read(make([]byte, 1)); e == nil {
		t.Fatal("peer still open")
	} else if n, ok := e.(net.Error); ok && n.Timeout() {
		t.Fatal("raw connection still open")
	}
}
