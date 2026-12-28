package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/session"
)

type fileStreamAdapter struct {
	agents.Scaffold
	agents.Runtime
	mu          sync.Mutex
	allowedPath string
	authChecks  atomic.Int32
	pageText    string
}

func (a *fileStreamAdapter) Open(context.Context) (agents.Runtime, error) { return a, nil }
func (a *fileStreamAdapter) Close() error                                 { return nil }
func (a *fileStreamAdapter) Capabilities() []string {
	return []string{"session.list", "session.history", "session.read"}
}
func (a *fileStreamAdapter) History(_ context.Context, q session.History) (session.Page, error) {
	a.mu.Lock()
	text := a.pageText
	a.mu.Unlock()
	return session.Page{
		SessionID: q.SessionID,
		Entries:   []session.Entry{{Step: 1, Role: "assistant", Text: text}},
	}, nil
}
func (a *fileStreamAdapter) MayReadFile(_ context.Context, sid, path string) bool {
	a.authChecks.Add(1)
	a.mu.Lock()
	defer a.mu.Unlock()
	return sid == "s1" && path == a.allowedPath
}

func TestBinaryFileStreamDownloadAndKeepalive(t *testing.T) {
	oldInterval := keepaliveInterval.Swap(int64(25 * time.Millisecond))
	t.Cleanup(func() { keepaliveInterval.Store(oldInterval) })

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(dir, "bundle.apk")
	bigData := make([]byte, (2<<20)+(300<<10)+17) // ~2.3 MiB => 3 batches of 1 MiB
	if _, err := rand.Read(bigData); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigPath, bigData, 0600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0600); err != nil {
		t.Fatal(err)
	}

	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, addr, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { _, e := offer.Run(ctx, host, db); done <- e }()
	b, err := pair(offer.URI(), "file-stream-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	adapter := &fileStreamAdapter{
		Scaffold:    agents.Scaffold{ID: "sample"},
		allowedPath: bigPath,
		pageText:    "[apk](" + bigPath + ") [empty](" + emptyPath + ")",
	}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, agents.Registry{adapter}); done <- nil }()
	t.Cleanup(func() { cancel(); <-done })

	l, snap, err := b.connect()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(l.close)
	if len(snap.Agents) != 1 || !slices.Contains(snap.Agents[0].Capabilities, "session.file.stream") {
		t.Fatalf("missing session.file.stream capability: %+v", snap.Agents)
	}

	// Let several keepalive packets pass while idle and verify the link stays healthy.
	time.Sleep(90 * time.Millisecond)

	histFrame, err := l.exchange(protocol.Frame{
		ID:    "hist-1",
		Agent: "sample",
		Body:  &protocol.SessionHistory{SessionID: "s1"},
	})
	if err != nil {
		t.Fatalf("history failed after keepalive: %v", err)
	}
	page := histFrame.Body.(*session.Page)
	if len(page.Entries) != 1 || len(page.Entries[0].Files) != 2 {
		t.Fatalf("unexpected file refs: %+v", page.Entries)
	}
	bigRef := page.Entries[0].Files[0]
	emptyRef := page.Entries[0].Files[1]

	// 1. Multi-batch binary download of 2.3 MiB file.
	dest := filepath.Join(t.TempDir(), "bundle.apk")
	var offset int64
	var version string
	batches := 0
	for {
		res, err := l.downloadBatch(downloadRequest{
			Agent:     "sample",
			SessionID: "s1",
			Ref:       bigRef.ID,
			Name:      "bundle.apk",
			Dest:      dest,
			Offset:    offset,
			Version:   version,
			Limit:     1 << 20,
		})
		if err != nil {
			t.Fatalf("batch %d failed: %v", batches, err)
		}
		batches++
		version = res.Version
		offset = res.Offset
		if res.Done {
			break
		}
	}
	if batches != 3 {
		t.Fatalf("expected 3 batches of 1 MiB, got %d", batches)
	}
	if checks := adapter.authChecks.Load(); checks != 3 {
		t.Fatalf("expected 1 MayReadFile per batch (3), got %d", checks)
	}
	gotData, err := os.ReadFile(dest)
	if err != nil || sha256.Sum256(gotData) != sha256.Sum256(bigData) {
		t.Fatalf("downloaded file content mismatch: err=%v len=%d want=%d", err, len(gotData), len(bigData))
	}

	// 2. MaxBytes exceeded drains stream cleanly without breaking TLS link.
	tooBigDest := filepath.Join(t.TempDir(), "toobig.apk")
	if _, err := l.downloadBatch(downloadRequest{
		Agent:     "sample",
		SessionID: "s1",
		Ref:       bigRef.ID,
		Name:      "bundle.apk",
		Dest:      tooBigDest,
		Offset:    0,
		Limit:     1 << 20,
		MaxBytes:  1024,
	}); err != errStorage {
		t.Fatalf("expected errStorage, got %v", err)
	}

	// 3. 0-byte file succeeds cleanly on the same link.
	adapter.mu.Lock()
	adapter.allowedPath = emptyPath
	adapter.mu.Unlock()
	emptyDest := filepath.Join(t.TempDir(), "empty.txt")
	res, err := l.downloadBatch(downloadRequest{
		Agent:     "sample",
		SessionID: "s1",
		Ref:       emptyRef.ID,
		Name:      "empty.txt",
		Dest:      emptyDest,
		Offset:    0,
		Limit:     1 << 20,
	})
	if err != nil || !res.Done || res.Size != 0 {
		t.Fatalf("empty file failed: %+v %v", res, err)
	}
	if b, err := os.ReadFile(emptyDest); err != nil || len(b) != 0 {
		t.Fatalf("empty file bytes mismatch: %v %d", err, len(b))
	}

	// 4. Unauthorized/modified file returns errFileUnavailable and keeps link alive.
	adapter.mu.Lock()
	adapter.allowedPath = ""
	adapter.mu.Unlock()
	if _, err := l.downloadBatch(downloadRequest{
		Agent:     "sample",
		SessionID: "s1",
		Ref:       bigRef.ID,
		Name:      "bundle.apk",
		Dest:      filepath.Join(t.TempDir(), "denied.apk"),
		Offset:    0,
		Limit:     1 << 20,
	}); err != errFileUnavailable {
		t.Fatalf("expected errFileUnavailable, got %v", err)
	}
	// Verify link is still alive for subsequent normal RPCs.
	if _, err := l.exchange(protocol.Frame{
		ID:    "hist-2",
		Agent: "sample",
		Body:  &protocol.SessionHistory{SessionID: "s1"},
	}); err != nil {
		t.Fatalf("link broken after file error: %v", err)
	}
	_ = bytes.Equal
}
