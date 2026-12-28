// Package cc exposes local Claude Desktop Code sessions through project-scoped Mods.
package cc

import (
	"context"
	"errors"
	"sync"

	"tapit/internal/agents"
)

var errInactive = errors.New("Claude Desktop session unavailable or not authorized")

type Adapter struct {
	DynamicDirectories                    bool
	Home, Session, WriteRoot              string
	ModelOrigin                           string
	GeneralDir                            string
	CommandRoot                           string
	SessionReadRoot, SessionWriteRoot     string
	SessionApprovals, PersistentApprovals bool
	OutsideSandbox, WebFetchApprovals     bool
	EditRoot                              string
	Projects                              []string
	Redact, NativeCreate, CLICreate       bool
	CLITools, UserPlugin                  bool
	DiscoverProjects                      bool
	PermissionSwitch                      bool
	DesktopModes                          bool
	StopAll                               bool
	mu                                    sync.Mutex
	live                                  *bridge
}

func New() agents.Adapter     { return &Adapter{} }
func (*Adapter) Name() string { return "cc" }
func (*Adapter) Detect() agents.Detection {
	d := (agents.Scaffold{ID: "cc", Executable: "claude", Integration: "desktop-mod"}).Detect()
	d.Implemented = true
	return d
}

func (a *Adapter) Open(ctx context.Context) (agents.Runtime, error) {
	if a.Home == "" {
		return nil, agents.ErrNotImplemented
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg, err := a.readConfig("enabled")
	if a.live != nil && (err != nil || a.live.cfg.Socket != cfg.Socket) {
		a.live.shutdown()
		a.live = nil
	}
	if err != nil {
		return nil, err
	}
	if a.live == nil {
		b, e := listen(cfg)
		if e != nil {
			return nil, e
		}
		a.live = b
	}
	return a.live, nil
}
func (a *Adapter) Shutdown() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live != nil {
		a.live.shutdown()
		a.live = nil
	}
}

// Busy reports only whether a live local engine has outstanding work. It
// neither enumerates transcripts nor wakes an inactive Desktop engine.
func (a *Adapter) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.live
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.cli.running {
		if r.first {
			return true
		}
	}
	for id, e := range b.engines {
		if e.job != nil || e.history != nil || e.preparingReview || e.ask != nil && e.ask.open() || b.live(id) != nil && e.current.State == "running" {
			return true
		}
	}
	return false
}
