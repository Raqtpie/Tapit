package cc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

type navigationLog struct {
	mu       sync.Mutex
	links    []string
	instance string
}

func (l *navigationLog) navigation() desktopNavigation {
	return desktopNavigation{
		instance: func(context.Context) string {
			l.mu.Lock()
			defer l.mu.Unlock()
			return l.instance
		},
		open: func(_ context.Context, link string) error {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.links = append(l.links, link)
			return nil
		},
	}
}

func (l *navigationLog) check(t *testing.T, want ...string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if !slices.Equal(l.links, want) {
		t.Fatalf("links %q, want %q", l.links, want)
	}
}

// These tests never navigate the real desktop or depend on a local installation.
func TestDesktopHistoryColdRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := recoveryFixture(t)
		log := navigationLog{instance: "A"}
		nav := log.navigation()
		// The selected conversation differs from the registered draft entry.
		ctx, cancel := context.WithCancel(t.Context())
		_, err := b.History(ctx, session.History{SessionID: otherID, Before: 4, Wake: true})
		if err == nil || len(b.opening) != 0 {
			t.Fatal("older page tried to navigate")
		}
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				if err := b.wakeDesktop(ctx, otherID, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
					t.Errorf("unexpected status: %v", err)
				}
			})
		}
		wg.Wait()
		cancel()
		synctest.Wait()
		direct := desktopSessionPrefix + otherID
		log.check(t, direct)
		if b.prepareWith(t.Context(), "target", nav) == nil {
			t.Fatal("draft displaced explicit history wake")
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		log.check(t, direct, "claude://code/new")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		log.check(t, direct, "claude://code/new", direct)
		if b.recovery.flight != nil || b.live(otherID) != nil {
			t.Fatal("navigation reported a live session")
		}
		if err := b.wakeDesktop(t.Context(), otherID, false, nav); !errors.Is(err, errInactive) {
			t.Fatal("passive read gained authority", err)
		}
		time.Sleep(6 * time.Second)
		if err := b.wakeDesktop(t.Context(), otherID, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
			t.Fatal("explicit retry blocked", err)
		}
		log.check(t, direct, "claude://code/new", direct, direct)
		b.mu.Lock()
		b.stopDesktopRecovery()
		b.mu.Unlock()
	})
}

func TestDesktopHistoryDirectOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, v := recoveryFixture(t)
		if b.handle("/poll", v) == nil {
			t.Fatal("missing live peer")
		}
		log := navigationLog{instance: "A"}
		nav := log.navigation()
		if err := b.wakeDesktop(t.Context(), chatID, true, nav); err != nil {
			t.Fatal("navigated an active session", err)
		}
		if err := b.wakeDesktop(t.Context(), otherID, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
			t.Fatal(err)
		}
		time.Sleep(22 * time.Second)
		synctest.Wait()
		log.check(t, desktopSessionPrefix+otherID)
	})
}

func TestDesktopHistoryRejectsUnreadyAndChangedApp(t *testing.T) {
	for _, scenario := range []string{"absent", "restarted", "cancel", "open-failed", "passive", "unregistered", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			b, _ := recoveryFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			attempts, probes := 0, 0
			nav := desktopNavigation{instance: func(context.Context) string {
				probes++
				if scenario == "absent" {
					return ""
				}
				if scenario == "restarted" && probes > 1 {
					return "B"
				}
				if scenario == "cancel" {
					cancel()
				}
				return "A"
			}, open: func(context.Context, string) error { attempts++; return errInactive }}
			id := otherID
			if scenario == "unknown" {
				delete(b.index, id)
			}
			if scenario == "unregistered" {
				b.cfg.Projects[0].Installed = false
			}
			err := b.wakeDesktop(ctx, id, scenario != "passive", nav)
			if err == nil || b.recovery.flight != nil || len(b.opening) != 0 {
				t.Fatal("invalid wake or blocked retry", err)
			}
			if (scenario == "absent" || scenario == "restarted") && !errors.Is(err, agents.ErrDesktopOffline) {
				t.Fatal(err)
			}
			if (scenario == "passive" || scenario == "unknown" || scenario == "unregistered") && probes != 0 {
				t.Fatal("unexpected process query")
			}
			if (scenario == "open-failed") != (attempts == 1) || attempts > 1 {
				t.Fatal("unexpected navigation", attempts)
			}
		})
	}
}

func TestDesktopHistoryStopsWhenSessionOrAppChanges(t *testing.T) {
	for _, scenario := range []string{"bound", "exit", "restart", "withdraw", "project", "registration", "switch", "shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, v := recoveryFixture(t)
				log := navigationLog{instance: "A"}
				nav := log.navigation()
				if err := b.wakeDesktop(t.Context(), chatID, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
					t.Fatal(err)
				}
				synctest.Wait()
				switch scenario {
				case "bound":
					if b.handle("/poll", v) == nil {
						t.Fatal("engine didn't attach")
					}
				case "exit", "restart":
					log.mu.Lock()
					log.instance = ""
					if scenario == "restart" {
						log.instance = "B"
					}
					log.mu.Unlock()
				case "withdraw":
					b.mu.Lock()
					delete(b.index, chatID)
					b.mu.Unlock()
				case "project":
					dir := b.cfg.Projects[0].Path
					if err := os.Rename(dir, dir+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
				case "registration":
					if err := os.Remove(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled")); err != nil {
						t.Fatal(err)
					}
				case "switch":
					if err := b.wakeDesktop(t.Context(), otherID, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
						t.Fatal(err)
					}
				case "shutdown":
					b.mu.Lock()
					b.stopped = true
					b.stopDesktopRecovery()
					b.mu.Unlock()
				}
				time.Sleep(25 * time.Second)
				synctest.Wait()
				want := []string{desktopSessionPrefix + chatID}
				if scenario == "switch" {
					want = append(want, desktopSessionPrefix+otherID, "claude://code/new", desktopSessionPrefix+otherID)
				}
				log.check(t, want...)
				if b.recovery.flight != nil {
					t.Fatal("stale recovery continued")
				}
			})
		})
	}
}

func TestDesktopWakeCanReturnToCancelledSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := recoveryFixture(t)
		log := navigationLog{instance: "A"}
		nav := log.navigation()
		for _, id := range []string{chatID, otherID, chatID} {
			if err := b.wakeDesktop(t.Context(), id, true, nav); !errors.Is(err, agents.ErrDesktopWaking) {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond)
		}
		time.Sleep(21 * time.Second)
		synctest.Wait()
		log.check(t, desktopSessionPrefix+chatID, desktopSessionPrefix+otherID, desktopSessionPrefix+chatID, "claude://code/new", desktopSessionPrefix+chatID)
	})
}
