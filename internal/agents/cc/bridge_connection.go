package cc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"tapit/internal/localipc"
	"tapit/protocol/session"
)

func listen(cfg settings) (*bridge, error) {
	if err := localipc.PrivateDirectory(filepath.Dir(cfg.Socket)); err != nil {
		return nil, errInactive
	}
	if stat, e := os.Lstat(cfg.Socket); e == nil {
		if stat.Mode()&os.ModeSocket == 0 {
			return nil, errInactive
		}
		probe, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		con, e := localipc.DialContext(probe, cfg.Socket)
		cancel()
		if e == nil {
			con.Close()
			return nil, errInactive
		}
		if !errors.Is(e, syscall.ECONNREFUSED) {
			return nil, errInactive
		}
		same, err := os.Lstat(cfg.Socket)
		if err != nil || !os.SameFile(same, stat) || os.Remove(cfg.Socket) != nil {
			return nil, errInactive
		}
	} else if !os.IsNotExist(e) {
		return nil, errInactive
	}
	l, err := localipc.Listen(cfg.Socket)
	if err != nil {
		return nil, errInactive
	}
	b := &bridge{cfg: cfg, dormant: map[string]string{}, engines: map[string]*engine{}, index: map[string]session.Info{}, opening: map[string]time.Time{}, created: map[string]string{}}
	if localID.MatchString(cfg.Entry) && len(cfg.Projects) > 0 {
		b.insert(session.Info{Project: cfg.Projects[0].ID, ID: cfg.Entry, Title: "Claude Desktop · 已绑定会话"})
	}
	if cfg.Registration != nil && cfg.Registration.Installed || slices.ContainsFunc(cfg.Projects, func(p project) bool { return p.Installed }) {
		b.initial = initialIndex{ready: make(chan struct{}), deadline: time.Now().Add(1800 * time.Millisecond)}
	}
	b.restoreDesktopProjects()
	b.restoreDesktopHints()
	b.readIndex()
	b.srv = &http.Server{Handler: b, ReadTimeout: 3 * time.Second, WriteTimeout: 7 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	if b.planExitEnabled() || b.nativeReviewsEnabled() || b.desktopWaitEnabled() {
		b.srv.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, planPeerKey{}, planPeerPID(conn))
		}
	}
	b.serveDone = make(chan struct{})
	go func() { defer close(b.serveDone); _ = b.srv.Serve(l) }()
	return b, nil
}
func (b *bridge) shutdown() {
	b.mu.Lock()
	b.stopped = true
	b.stopDesktopRecovery()
	b.signalIndex()
	var pending []<-chan struct{}
	for id, run := range b.cli.running {
		pending = append(pending, run.done)
		if run.finishCompleted(b.engines[id]) {
			continue
		}
		// A just-emitted first request can precede the CLI's async transcript
		// flush. Leave only an undecided, stopped bridge this brief grace period.
		// No response is written; no extension applies to the approval lifetime.
		if p := run.control.pending; p != nil && time.Since(p.created) < 1500*time.Millisecond {
			time.AfterFunc(1500*time.Millisecond-time.Since(p.created), run.cancel)
		} else {
			run.cancel()
		}
	}
	for _, e := range b.engines {
		e.clear()
	}
	b.unlockReviews()
	_ = b.srv.Close()
	// Close can race with Serve before net/http registers the listener.
	// Don't let the old Unix listener unlink a newly started bridge's socket.
	if b.serveDone != nil {
		<-b.serveDone
	}
	if len(pending) == 0 {
		return
	}
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timeout.C:
			return
		}
	}
}

func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.Host == "localhost" && r.URL.Path == "/review/native" {
		b.serveNativeReview(w, r)
		return
	}
	if r.Method == http.MethodPost && r.Host == "localhost" && r.URL.Path == "/plan/native" {
		b.servePlanHook(w, r)
		return
	}
	if r.Method == http.MethodGet && r.Host == "localhost" && r.URL.Path == "/creation-status" {
		if _, err := os.Stat(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled")); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(b.creationReport())
		return
	}
	var v event
	if r.Method != "POST" || r.Host != "localhost" || json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBridgeBody)).Decode(&v) != nil || v.SID == "" || len(v.SID) > 128 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	v.peerPID, _ = r.Context().Value(planPeerKey{}).(int)
	if _, err := os.Stat(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled")); err != nil {
		_ = json.NewEncoder(w).Encode(map[string]bool{"retire": true})
		return
	}
	if r.URL.Path != "/desktop/projects" && !isCLI(v.ID) {
		if _, ok := b.project(v.Project); !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	} else if isCLI(v.ID) && (r.URL.Path == "/ask" || r.URL.Path == "/desktop/projects") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var result any
	if r.URL.Path == "/ask" {
		result = b.request(r.Context(), v)
	} else {
		result = b.dispatch(r.URL.Path, v)
	}
	if result == nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	// The first observed permission version can be zero. Preserve it on
	// the wire for ExitPlanMode without changing unrelated Mod commands.
	if c, ok := result.(command); ok && c.Op == "exitPlan" {
		result = struct {
			command
			Version uint64 `json:"version"`
		}{c, c.Version}
	}
	_ = json.NewEncoder(w).Encode(result)
}
