// Package daemon serves local health and authenticated device connections.
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"tapit/internal/release"
	"tapit/internal/storage"
	"tapit/internal/transport"
)

type health struct {
	Version  string `json:"version,omitempty"`
	Busy     bool   `json:"busy,omitempty"`
	Service  string `json:"service"`
	Status   string `json:"status"`
	Instance string `json:"instance"`
}

// Instance is a public liveness marker, never an authorization mechanism.
// A responder on the same loopback port may belong to another Tapit profile.
func Serve(ctx context.Context, db storage.Store, home, addr string, ready func(string)) error {
	return ServeWithState(ctx, db, home, addr, nil, ready)
}

func ServeWithState(ctx context.Context, db storage.Store, home, addr string, busy func() bool, ready func(string)) error {
	if err := db.Ping(ctx); err != nil {
		return err
	}
	ln, err := transport.Listen(addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	var b [16]byte
	rand.Read(b[:])
	instance := hex.EncodeToString(b[:])
	path := filepath.Join(home, "daemon.instance")
	f, err := os.CreateTemp(home, ".instance-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(instance)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	defer func() {
		if ownsInstance(home, instance) {
			_ = os.Remove(path)
		}
	}()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		timeout, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if db.Ping(timeout) != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(health{Service: "tapit-daemon", Status: "ok", Instance: instance, Version: release.Version, Busy: busy != nil && busy()})
	})
	if ready != nil {
		ready(ln.Addr().String())
	}
	return transport.Serve(ctx, ln, mux)
}

func ownsInstance(home, instance string) bool {
	if len(instance) != 32 {
		return false
	}
	path := filepath.Join(home, "daemon.instance")
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != 32 {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && string(b) == instance
}

// An empty home checks liveness without asserting ownership of a profile.
func Reachable(ctx context.Context, home, addr string) bool {
	_, _, ok := Probe(ctx, home, addr)
	return ok
}

func Probe(ctx context.Context, home, addr string) (version string, busy, ok bool) {
	if transport.CheckLoopback(addr) != nil {
		return "", false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return "", false, false
	}
	client := http.Client{Timeout: 700 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", false, false
	}
	defer res.Body.Close()
	var v health
	ok = res.StatusCode == 200 && json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&v) == nil && v.Service == "tapit-daemon" && v.Status == "ok" && (home == "" || ownsInstance(home, v.Instance))
	return v.Version, v.Busy, ok
}
