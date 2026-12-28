package relay_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/transport/relay"
)

func TestEndpoint(t *testing.T) {
	for addr, want := range map[string]string{
		"127.0.0.1:7788":       "ws://127.0.0.1:7788/v1/relay",
		"[::1]:9000":           "ws://[::1]:9000/v1/relay",
		"wss://relay.example":  "wss://relay.example/v1/relay",
		"wss://relay.example/": "wss://relay.example/v1/relay",
		"wss://[::1]:9443":     "wss://[::1]:9443/v1/relay",
		"wss://relay.example:443/lab_1/ab-c/v1/relay": "wss://relay.example:443/lab_1/ab-c/v1/relay",
	} {
		if got, err := relay.Endpoint(addr); err != nil || got != want {
			t.Errorf("%q => %q, %v", addr, got, err)
		}
	}
	for _, addr := range []string{"", "localhost:7788", "127.0.0.1:0", "[::1%eth0]:7788", "0.0.0.0:7788", "10.0.0.1:7788",
		"ws://relay.example", "http://relay.example", "https://relay.example", "wss://", "wss://bad host", "wss://.bad",
		"wss://relay.example:", "wss://relay.example:0", "wss://relay.example:65536", "wss://relay.example:abc",
		"wss://sensitive@relay.example/v1/relay", "wss://user:sensitive@host", "wss://host/#", "wss://host/?",
		"wss://relay.example/v1/relay?q=sensitive", "wss://host/v1/relay#secret", "wss://host//v1/relay",
		"wss://host/../v1/relay", "wss://host/a%2Fb/v1/relay", "wss://host/foo", "wss://host/v1/relay/", "wss://host/" + strings.Repeat("x", 513) + "/v1/relay"} {
		if got, err := relay.Endpoint(addr); got != "" || err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("expected sanitized rejection for %q", addr)
		}
	}
}

func TestUntrustedOuterCertificate(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n.Add(1) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	_, err := relay.Dial(ctx, "wss://"+server.Listener.Addr().String(), relay.NewChannel(), relay.Daemon)
	var certErr *tls.CertificateVerificationError
	if !errors.As(err, &certErr) || n.Load() != 0 {
		t.Fatalf("expected certificate failure before request, got %v (%d requests)", err, n.Load())
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var forwarded atomic.Bool
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { forwarded.Store(true) }))
	defer dst.Close()
	src := httptest.NewServer(http.RedirectHandler(dst.URL+relay.Path, http.StatusTemporaryRedirect))
	defer src.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := relay.Dial(ctx, src.Listener.Addr().String(), relay.NewChannel(), relay.Mobile); err == nil || forwarded.Load() {
		t.Fatal("followed redirect")
	}
}
