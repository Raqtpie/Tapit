package pushgateway

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tapit/protocol"
)

const (
	testToken = "synthetic-gateway-secret-for-tests-only"
	testRoute = "0123456789abcdef0123456789abcdef"
	fcmBody   = `{"platform":"fcm","token":"synthetic-device","wake":{"event":"approval","route":"` + testRoute + `"}}`
	apnsBody  = `{"platform":"apns","token":"abcdef1234","wake":{"event":"done","route":"` + testRoute + `"}}`
)

func gatewayRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	return r
}

func checkResponse(t *testing.T, h http.Handler, r *http.Request, status int) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got HTTP %d and %d bytes, want %d and no body", w.Code, w.Body.Len(), status)
	}
}

func fakeGateway(send sender) *gateway {
	return &gateway{
		auth: sha256.Sum256([]byte("Bearer " + testToken)),
		send: map[string]sender{"fcm": send},
	}
}

func TestStrictEnvelopeAndWake(t *testing.T) {
	for name, bad := range map[string]string{
		"empty":         "",
		"array":         "[" + fcmBody + "]",
		"trailing":      fcmBody + "{}",
		"truncated":     fcmBody[:len(fcmBody)-1],
		"unknown":       strings.Replace(fcmBody, "fcm", "other", 1),
		"missing":       strings.Replace(fcmBody, `"platform":"fcm",`, "", 1),
		"case":          strings.Replace(fcmBody, "token", "TOKEN", 1),
		"duplicate":     strings.Replace(fcmBody, `"platform":`, `"platform":"apns","pl\u0061tform":`, 1),
		"extra":         strings.Replace(fcmBody, `"wake":`, `"message":"test","wake":`, 1),
		"mixed":         strings.Replace(fcmBody, `"wake":`, `"Wake":null,"wake":`, 1),
		"duplicateWake": strings.Replace(fcmBody, `"event":`, `"event":"done","event":`, 1),
		"nestedExtra":   strings.Replace(fcmBody, `"event":`, `"session_id":"x","event":`, 1),
		"nestedCase":    strings.Replace(fcmBody, "route", "Route", 1),
		"invalidEvent":  strings.Replace(fcmBody, "approval", "message", 1),
		"realSession":   strings.Replace(fcmBody, testRoute, "thread-id", 1),
		"uppercaseHex":  strings.Replace(fcmBody, testRoute, strings.ToUpper(testRoute), 1),
		"null":          strings.Replace(fcmBody, `"synthetic-device"`, "null", 1),
		"space":         strings.Replace(fcmBody, "synthetic-device", "hello world", 1),
		"nonASCII":      strings.Replace(fcmBody, "synthetic-device", "中文", 1),
		"tooLong":       strings.Replace(fcmBody, "synthetic-device", strings.Repeat("a", 4097), 1),
		"apnsNonHex":    strings.Replace(fcmBody, "fcm", "apns", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, valid := parse([]byte(bad)); valid {
				t.Fatal("invalid push accepted")
			}
		})
	}
	long := strings.Replace(fcmBody, "synthetic-device", strings.Repeat(`\u003c`, 4096), 1)
	for _, valid := range []string{fcmBody, apnsBody, long} {
		if _, _, ok := parse([]byte(valid)); !ok || len(valid) > maxRequest {
			t.Fatal("valid push rejected")
		}
	}
}

func TestRequestGateAndSafeErrors(t *testing.T) {
	sent := 0
	g := fakeGateway(func(ctx context.Context, token string, wake protocol.Wake) error {
		if _, ok := ctx.Deadline(); !ok || token != "synthetic-device" || wake.Route != testRoute || wake.Event != "approval" {
			t.Fatal("invalid handoff")
		}
		sent++
		return errors.New("private provider response")
	})
	for _, auth := range []string{"", testToken, "Bearer wrong", "Bearer " + testToken + " "} {
		r := gatewayRequest(fcmBody)
		r.Header.Set("Authorization", auth)
		checkResponse(t, g, r, 401)
	}
	r := gatewayRequest(fcmBody)
	r.Header.Add("Authorization", "Bearer "+testToken)
	checkResponse(t, g, r, 401)
	r = gatewayRequest(fcmBody)
	r.Method = http.MethodGet
	checkResponse(t, g, r, 405)
	r = gatewayRequest(fcmBody)
	r.URL.RawQuery = "token=unexpected"
	checkResponse(t, g, r, 400)
	for key, value := range map[string]string{"Origin": "https://example.test", "Content-Type": "text/plain", "Content-Encoding": "gzip"} {
		r := gatewayRequest(fcmBody)
		r.Header.Set(key, value)
		want := 415
		if key == "Origin" {
			want = 400
		}
		checkResponse(t, g, r, want)
	}
	checkResponse(t, g, gatewayRequest(strings.Repeat(" ", maxRequest+1)), 413)
	checkResponse(t, g, gatewayRequest(apnsBody), 400) // no APNs provider
	checkResponse(t, g, gatewayRequest(fcmBody+"{}"), 400)
	if sent != 0 {
		t.Fatal("invalid request reached provider")
	}
	checkResponse(t, g, gatewayRequest(fcmBody), 502)
	if sent != 1 {
		t.Fatal("delivery skipped or retried")
	}
}

func TestPerProcessRateAndConcurrency(t *testing.T) {
	g := fakeGateway(func(context.Context, string, protocol.Wake) error { return nil })
	at := time.Now().Add(time.Minute)
	for range maxConcurrent {
		if !g.acquire(at) {
			t.Fatal("early concurrency limit")
		}
	}
	if g.acquire(at) {
		t.Fatal("concurrency limit absent")
	}
	for range maxConcurrent {
		g.release()
	}
	for range burst - maxConcurrent {
		r := gatewayRequest(fcmBody)
		r.Header.Del("Authorization")
		checkResponse(t, g, r, 401)
		checkResponse(t, g, gatewayRequest(fcmBody), 204)
	}
	checkResponse(t, g, gatewayRequest(fcmBody), 429)
	if g.acquire(at.Add(time.Second/2)) || !g.acquire(at.Add(time.Second)) || g.acquire(at.Add(time.Second)) {
		t.Fatal("wrong refill rate")
	}
	g.release()
}
