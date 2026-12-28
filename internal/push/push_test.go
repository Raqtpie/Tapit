package push

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/protocol"
)

const (
	testBearer = "0123456789abcdef0123456789abcdef"
	testRoute  = "0123456789abcdeffedcba9876543210"
)

func setEnv(t *testing.T, gateway, token, webhook, kind string) {
	t.Helper()
	t.Setenv("TAPIT_PUSH_GATEWAY_URL", gateway)
	t.Setenv("TAPIT_PUSH_GATEWAY_TOKEN", token)
	t.Setenv("TAPIT_PUSH_WEBHOOK_URL", webhook)
	t.Setenv("TAPIT_PUSH_WEBHOOK_TYPE", kind)
}

func TestConfiguration(t *testing.T) {
	setEnv(t, "", "", "", "")
	if g, h, err := FromEnv(); g != nil || h != nil || err != nil {
		t.Fatal("unconfigured providers must both be nil")
	}
	setEnv(t, "https://gateway.example.test/v1/push", strings.Repeat("a", 4096), "", "")
	if g, h, err := FromEnv(); g == nil || h != nil || err != nil {
		t.Fatal("gateway alone should be valid")
	}
	setEnv(t, "", "", "http://[::1]:8000/wake", "ntfy")
	if g, h, err := FromEnv(); g != nil || h == nil || err != nil {
		t.Fatal("loopback webhook alone should be valid")
	}

	const endpoint = "https://example.test/secret"
	for _, tc := range []struct{ gateway, token, webhook, kind string }{
		{endpoint, "", "", ""},
		{"", testBearer, "", ""},
		{endpoint + "?auth=secret", testBearer, "", ""},
		{endpoint + "?", testBearer, "", ""},
		{endpoint, testBearer[:31], "", ""},
		{endpoint, strings.Repeat("x", 4097), "", ""},
		{endpoint, testBearer + " ", "", ""},
		{endpoint, testBearer + "中", "", ""},
		{endpoint, testBearer + "\r\nsecret", "", ""},
		{endpoint, testBearer, "", "bark"},
		{endpoint, testBearer, endpoint, "gateway"},
		{endpoint, testBearer, endpoint, "secret"},
	} {
		setEnv(t, tc.gateway, tc.token, tc.webhook, tc.kind)
		assertRejected(t)
	}
	for _, raw := range []string{
		"/secret", "ftp://127.0.0.1/secret", "http://example.test/secret", "http://127.0.0.1.example.test/secret",
		"http://192.168.0.1/secret", "https:///secret", "https://secret@host/", "https://host/#secret",
		"https://host/secret#", "https://host:/secret", "https://host:0/secret", "https://host:70000/secret",
		"https://host/secret bad", "https://host/secret%zz",
	} {
		setEnv(t, raw, testBearer, endpoint, "generic")
		assertRejected(t)
		setEnv(t, endpoint, testBearer, raw, "generic")
		assertRejected(t)
	}
}

func assertRejected(t *testing.T) {
	t.Helper()
	g, h, err := FromEnv()
	if err == nil || g != nil || h != nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), testBearer) {
		t.Fatal("invalid settings accepted, partially applied or exposed")
	}
}

func TestExactDeliveryEnvelopes(t *testing.T) {
	const wakeJSON = `{"event":"approval","route":"` + testRoute + `"}`
	const gatewayJSON = `{"platform":"fcm","token":"device-only","wake":` + wakeJSON + `}`
	const barkJSON = `{"title":"Tapit","body":"approval\n` + testRoute + `"}`
	for _, tc := range []struct {
		name, kind, path, contentType, auth, title, body string
	}{
		{"gateway", "", "/v1/push", "application/json", "Bearer " + testBearer, "", gatewayJSON},
		{"default", "", "/private-hook", "application/json", "", "", wakeJSON},
		{"generic", "generic", "/private-hook", "application/json", "", "", wakeJSON},
		{"bark", "bark", "/private-hook", "application/json", "", "", barkJSON},
		{"ntfy", "ntfy", "/private-hook", "text/plain; charset=utf-8", "", "Tapit", "approval\n" + testRoute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if r.Method != "POST" || r.RequestURI != tc.path || r.Header.Get("Content-Type") != tc.contentType ||
					r.Header.Get("Authorization") != tc.auth || r.Header.Get("Title") != tc.title {
					t.Error("unexpected request envelope")
				}
				for key, values := range r.Header {
					switch key {
					case "Content-Type", "Authorization", "Title", "Content-Length", "User-Agent", "Connection":
					default:
						t.Errorf("unexpected header %q", key)
					}
					if len(values) != 1 || strings.Contains(values[0], "device-only") ||
						(key != "Authorization" && strings.Contains(values[0], testBearer)) {
						t.Error("repeated header or misplaced token")
					}
				}
				if b, err := io.ReadAll(r.Body); err != nil || string(b) != tc.body {
					t.Errorf("incorrect body %q", b)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			setEnv(t, srv.URL+"/v1/push", testBearer, srv.URL+"/private-hook", tc.kind)
			gateway, webhook, err := FromEnv()
			if err != nil {
				t.Fatal(err)
			}
			p := webhook
			if tc.name == "gateway" {
				p = gateway
			}
			// Deliberately pass a real-looking destination to each webhook.
			err = p.Send(t.Context(), Destination{"fcm", "device-only"}, protocol.Wake{Event: "approval", Route: testRoute})
			if err != nil || count.Load() != 1 {
				t.Fatalf("expected one accepted POST, got %d, err %v", count.Load(), err)
			}
		})
	}
}

func TestInvalidWakeAndDestinationDoNotSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("sent invalid payload")
	}))
	defer srv.Close()
	for _, kind := range []string{"generic", "bark", "ntfy"} {
		setEnv(t, srv.URL, testBearer, srv.URL, kind)
		g, h, err := FromEnv()
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []protocol.Wake{
			{Event: "private message", Route: testRoute}, {Event: "done", Route: "thread-name"},
			{Event: "approval", Route: strings.ToUpper(testRoute)},
		} {
			for _, p := range []PushProvider{g, h} {
				if !errors.Is(p.Send(t.Context(), Destination{"apns", "0123ab"}, bad), protocol.ErrInvalid) {
					t.Error("invalid wake accepted")
				}
			}
		}
		for _, d := range []Destination{
			{}, {"other", "token"}, {"apns", "nothex"}, {"fcm", "token\n"},
			{"fcm", "token with spaces"}, {"fcm", "文字"}, {"fcm", strings.Repeat("x", 4097)},
		} {
			if !errors.Is(g.Send(t.Context(), d, protocol.Wake{Event: "done", Route: testRoute}), protocol.ErrInvalid) {
				t.Error("invalid destination accepted")
			}
		}
	}
}

func TestNoRedirectRetryOrErrorDisclosure(t *testing.T) {
	for _, code := range []int{302, 307, 308, 401, 429, 502} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if count.Add(1) > 1 {
					t.Error("retried or followed redirect")
					return
				}
				w.Header().Set("Location", "/secret-redirect")
				http.Error(w, "secret response", code)
			}))
			defer srv.Close()
			setEnv(t, srv.URL+"/secret-path", testBearer, "", "")
			gateway, _, err := FromEnv()
			if err != nil {
				t.Fatal(err)
			}
			err = gateway.Send(t.Context(), Destination{"apns", "abcdef"}, protocol.Wake{Event: "done", Route: testRoute})
			if count.Load() != 1 || err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), testBearer) {
				t.Fatal("unexpected requests, result or error disclosure")
			}
		})
	}
}

func TestTimeoutCancellationAndTransportErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer srv.Close()
	setEnv(t, srv.URL+"/v1/push", testBearer, srv.URL+"/secret", "generic")
	gateway, hook, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if gateway.(*provider).client.Timeout != 12*time.Second || hook.(*provider).client.Timeout != 5*time.Second {
		t.Fatal("unexpected request time limits")
	}
	wake := protocol.Wake{Event: "done", Route: testRoute}
	gateway.(*provider).client.Timeout = 100 * time.Millisecond
	if err := gateway.Send(t.Context(), Destination{"apns", "abcdef"}, wake); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("did not respect provider deadline")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := hook.Send(ctx, Destination{}, wake); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("did not respect caller deadline")
	}
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if err := hook.Send(ctx, Destination{}, wake); !errors.Is(err, context.Canceled) {
		t.Fatal("did not respect cancellation")
	}
	srv.Close()
	if err := hook.Send(t.Context(), Destination{}, wake); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("unexpected transport error or exposed URL")
	}
}
