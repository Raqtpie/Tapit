// Package pushgateway forwards anonymous wake-ups without keeping device,
// session or message records. The relay itself remains protocol-agnostic.
package pushgateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tapit/protocol"
)

const (
	path          = "/v1/push"
	maxRequest    = 32 << 10
	maxConcurrent = 8
	burst         = 16
)

type sender func(context.Context, string, protocol.Wake) error

type gateway struct {
	auth   [sha256.Size]byte
	send   map[string]sender
	mu     sync.Mutex
	last   time.Time
	budget float64
	active int
}

// Mount leaves the existing listener untouched unless explicitly configured.
// A partial configuration fails startup before accepting any connections.
func Mount(relay http.Handler, getenv func(string) string) (http.Handler, error) {
	g, err := configure(getenv, providerClient())
	if err != nil {
		return nil, err
	}
	if g == nil {
		return relay, nil
	}
	mux := http.NewServeMux()
	mux.Handle(path, g)
	mux.Handle("/", relay)
	return mux, nil
}

// Only authenticated requests consume capacity. One shared bucket refills at
// one request per second. No IP, route or device is used as a limiter key.
func (g *gateway) acquire(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.After(g.last) {
		g.budget = min(burst, g.budget+now.Sub(g.last).Seconds())
		g.last = now
	}
	if g.budget < 1 || g.active >= maxConcurrent {
		return false
	}
	g.budget--
	g.active++
	return true
}

func (g *gateway) release() {
	g.mu.Lock()
	g.active--
	g.mu.Unlock()
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Bound draining a slow request body even on an early rejection.
	controller := http.NewResponseController(w)
	controller.SetReadDeadline(time.Now().Add(5 * time.Second))
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	auth := sha256.Sum256([]byte(r.Header.Get("Authorization")))
	if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(auth[:], g.auth[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if !g.acquire(time.Now()) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	defer g.release()
	if r.URL.EscapedPath() != path || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Origin")) != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 || len(r.Header.Values("Content-Encoding")) != 0 {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	if err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	controller.SetReadDeadline(time.Time{})
	dst, wake, ok := parse(data)
	if !ok || g.send[dst.Platform] == nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if g.send[dst.Platform](ctx, dst.Token, wake) != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func visible(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < '!' || r > '~' })
}

// Consume each exact envelope key once. A struct decoder alone accepts case
// aliases and duplicate keys. Wake has its own strict JSON decoder.
func parse(data []byte) (dst protocol.PushUnregister, wake protocol.Wake, ok bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') || !utf8.Valid(data) {
		return
	}
	fields := map[string]any{"platform": &dst.Platform, "token": &dst.Token, "wake": &wake}
	for d.More() {
		k, err := d.Token()
		name, valid := k.(string)
		if err != nil || !valid || fields[name] == nil || d.Decode(fields[name]) != nil {
			return
		}
		delete(fields, name)
	}
	end, err := d.Token()
	ok = err == nil && end == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF &&
		len(dst.Token) <= 4096 && visible(dst.Token) && dst.Valid() && wake.Valid()
	return
}
