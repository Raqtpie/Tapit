//go:build !windows

package cc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestDaemonAcceptsDesktopBeforeAPhone(t *testing.T) {
	a, b, v := isolated(t)
	cfg := b.cfg
	cfg.Entry = ""
	cfg.Projects[0].Installed = true
	a.Shutdown()
	if err := save(filepath.Join(a.root(), "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	stop := a.KeepListening(t.Context())
	defer stop()
	deadline := time.Now().Add(3 * time.Second)
	var warm *bridge
	for time.Now().Before(deadline) {
		a.mu.Lock()
		warm = a.live
		a.mu.Unlock()
		if warm != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if warm == nil {
		t.Fatal("listener missing until phone opens")
	}
	result := make(chan session.Snapshot, 1)
	go func() { s, _ := warm.List(t.Context(), session.List{Agent: "cc"}); result <- s }()
	select {
	case <-result:
		t.Fatal("sent empty catalog during handshake")
	case <-time.After(60 * time.Millisecond):
	}
	warm.mu.Lock()
	warm.replace([]session.Info{{ID: chatID, Project: v.Project, Title: "test"}})
	warm.mu.Unlock()
	select {
	case page := <-result:
		if len(page.Sessions) != 1 || page.Sessions[0].ID != chatID {
			t.Fatal("lost initial row")
		}
	case <-time.After(time.Second):
		t.Fatal("ready catalog blocked")
	}
	if err := os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) {
		a.mu.Lock()
		revoked := a.live == nil
		a.mu.Unlock()
		if revoked {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("stale listener still active")
}
