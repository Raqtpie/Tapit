package pushgateway

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// Let an offline phone receive a generic reminder later. Opening a reminder
// always revalidates the current host state, never extends an approval.
const wakeTTL = 24 * time.Hour

var errProvider = errors.New("push provider unavailable")

// Never forward a provider token to a redirect target or an ambient proxy.
// APNs requires HTTP/2. Requests also have a shared per-wake deadline.
func providerClient() *http.Client {
	var protocols http.Protocols
	protocols.SetHTTP2(true)
	return &http.Client{
		Transport: &http.Transport{
			Protocols:              &protocols,
			DisableCompression:     true,
			IdleConnTimeout:        90 * time.Second,
			MaxResponseHeaderBytes: 32 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       8 * time.Second,
	}
}

// Neither transport errors (which can include the device URL) nor provider
// response bodies should reach callers. Only OAuth needs a response payload.
func post(ctx context.Context, client *http.Client, endpoint string, headers http.Header, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errProvider
	}
	req.Header = headers
	res, err := client.Do(req)
	if err != nil {
		return errProvider
	}
	defer res.Body.Close()
	const limit = 16 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit || res.StatusCode != http.StatusOK || result != nil && json.Unmarshal(data, result) != nil {
		return errProvider
	}
	return nil
}

type tokenCache struct {
	mu      sync.Mutex
	value   string
	refresh time.Time
}

func (c *tokenCache) get(ctx context.Context, issue func(context.Context, time.Time) (string, time.Time, error)) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return "", errProvider
	}
	now := time.Now()
	if now.Before(c.refresh) {
		return c.value, nil
	}
	token, refresh, err := issue(ctx, now)
	if err != nil {
		return "", errProvider
	}
	c.value, c.refresh = token, refresh
	return token, nil
}

// JWT uses the provider's key type to select the only permitted algorithm.
// ES256 encodes the two zero-padded signature values directly, without ASN.1.
func signedJWT(key any, id string, claims map[string]any) (string, error) {
	header := map[string]string{}
	switch key.(type) {
	case *rsa.PrivateKey:
		header["alg"], header["typ"] = "RS256", "JWT"
	case *ecdsa.PrivateKey:
		header["alg"] = "ES256"
	default:
		return "", errProvider
	}
	if id != "" {
		header["kid"] = id
	}
	h, _ := json.Marshal(header)
	b, err := json.Marshal(claims)
	if err != nil {
		return "", errProvider
	}
	encode := base64.RawURLEncoding.EncodeToString
	input := encode(h) + "." + encode(b)
	digest := sha256.Sum256([]byte(input))
	var sig []byte
	switch k := key.(type) {
	case *rsa.PrivateKey:
		sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:])
	case *ecdsa.PrivateKey:
		r, s, e := ecdsa.Sign(rand.Reader, k, digest[:])
		if e != nil {
			return "", errProvider
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	}
	if err != nil {
		return "", errProvider
	}
	return input + "." + encode(sig), nil
}
