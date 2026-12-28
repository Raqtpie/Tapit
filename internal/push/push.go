// Package push sends anonymous wake notifications to desktop-configured endpoints.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"tapit/protocol"
)

// PushProvider delivers one wake. The daemon owns event selection and throttling.
type PushProvider interface {
	Send(context.Context, Destination, protocol.Wake) error
}

// Destination is a gateway delivery address. Desktop webhooks ignore it.
type Destination struct {
	Platform, Token string
}

func (d Destination) Valid() bool {
	return visibleToken(d.Token) && (protocol.PushUnregister{Platform: d.Platform, Token: d.Token}).Valid()
}

func visibleToken(s string) bool {
	if len(s) == 0 || len(s) > 4096 {
		return false
	}
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}

type provider struct {
	endpoint string
	kind     string
	bearer   string
	client   *http.Client
}

// FromEnv reads the daemon's configuration once. Each unconfigured provider
// is nil. Reject partial configurations before enabling either provider.
func FromEnv() (gateway PushProvider, webhook PushProvider, err error) {
	endpoint, token := os.Getenv("TAPIT_PUSH_GATEWAY_URL"), os.Getenv("TAPIT_PUSH_GATEWAY_TOKEN")
	if endpoint != "" || token != "" {
		if !validEndpoint(endpoint) || strings.Contains(endpoint, "?") || len(token) < 32 || !visibleToken(token) {
			return nil, nil, errors.New("push: invalid TAPIT_PUSH_GATEWAY_URL or TAPIT_PUSH_GATEWAY_TOKEN")
		}
		// The gateway has its own ten-second budget for forwarding to FCM/APNs.
		gateway = &provider{endpoint: endpoint, kind: "gateway", bearer: token, client: directClient(12 * time.Second)}
	}

	endpoint, kind := os.Getenv("TAPIT_PUSH_WEBHOOK_URL"), os.Getenv("TAPIT_PUSH_WEBHOOK_TYPE")
	if endpoint != "" || kind != "" {
		if !validEndpoint(endpoint) {
			return nil, nil, errors.New("push: invalid TAPIT_PUSH_WEBHOOK_URL")
		}
		switch kind {
		case "":
			kind = "generic"
		case "generic", "bark", "ntfy":
		default:
			return nil, nil, errors.New("push: invalid TAPIT_PUSH_WEBHOOK_TYPE")
		}
		webhook = &provider{endpoint: endpoint, kind: kind, client: directClient(5 * time.Second)}
	}
	return gateway, webhook, nil
}

func validEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, " #") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	addr, _ := netip.ParseAddr(u.Hostname())
	return u.Scheme == "https" || u.Scheme == "http" && addr.IsLoopback()
}

// Use a direct transport even when the caller's environment defines a proxy.
// A configured webhook path may itself be a secret. Never follow redirects
// or propagate raw HTTP errors, remote status text, or response bodies.
func directClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 16 << 10,
		},
	}
}

func (p *provider) Send(ctx context.Context, d Destination, wake protocol.Wake) error {
	if !wake.Valid() {
		return protocol.ErrInvalid
	}
	var body []byte
	var err error
	contentType := "application/json"
	switch p.kind {
	case "gateway":
		if !d.Valid() {
			return protocol.ErrInvalid
		}
		body, err = json.Marshal(struct {
			Platform string        `json:"platform"`
			Token    string        `json:"token"`
			Wake     protocol.Wake `json:"wake"`
		}{d.Platform, d.Token, wake})
	case "generic":
		body, err = json.Marshal(wake)
	case "bark":
		body, err = json.Marshal(struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}{"Tapit", wake.Event + "\n" + wake.Route})
	case "ntfy":
		body = []byte(wake.Event + "\n" + wake.Route)
		contentType = "text/plain; charset=utf-8"
	default:
		return protocol.ErrInvalid
	}
	if err != nil {
		return protocol.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("push: invalid request")
	}
	req.Header.Set("Content-Type", contentType)
	if p.kind == "gateway" {
		req.Header.Set("Authorization", "Bearer "+p.bearer)
	} else if p.kind == "ntfy" {
		req.Header.Set("Title", "Tapit")
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return errors.New("push: delivery failed")
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("push: HTTP %d", resp.StatusCode)
	}
	return nil
}
