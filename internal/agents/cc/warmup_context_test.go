package cc

import (
	"context"
	"testing"
	"time"
)

func TestInitialIndexWaitHonorsCancellation(t *testing.T) {
	b := bridge{initial: initialIndex{ready: make(chan struct{}), deadline: time.Now().Add(time.Minute)}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() { b.awaitIndex(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("waiting after cancellation")
	}
}
