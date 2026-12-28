package pushgateway

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/push"
	"tapit/protocol"
)

type environment map[string]string

func (e environment) get(key string) string { return e[key] }

func keyPEM(t *testing.T, key any) []byte {
	t.Helper()
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b})
}

func credential(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "synthetic-credential")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func apnsEnvironment(t *testing.T) (environment, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return environment{
		"TAPIT_PUSH_GATEWAY_TOKEN": testToken,
		"TAPIT_APNS_KEY_FILE":      credential(t, keyPEM(t, key)),
		"TAPIT_APNS_TEAM_ID":       "TEAM123456",
		"TAPIT_APNS_KEY_ID":        "KEY1234567",
		"TAPIT_APNS_BUNDLE_ID":     "test.example.Synthetic",
	}, key
}

func TestOptInOnly(t *testing.T) {
	relay := http.NewServeMux()
	relay.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	h, err := Mount(relay, environment{}.get)
	if err != nil || h != relay {
		t.Fatal("disabled gateway changed relay")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, gatewayRequest(fcmBody))
	if w.Code != 404 {
		t.Fatal("gateway exposed without configuration")
	}

	env, _ := apnsEnvironment(t)
	h, err = Mount(relay, env.get)
	if err != nil {
		t.Fatal(err)
	}
	r := gatewayRequest(apnsBody)
	r.Header.Del("Authorization")
	checkResponse(t, h, r, 401)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != 200 {
		t.Fatal("health route unavailable")
	}

	for _, e := range []environment{
		{"TAPIT_PUSH_GATEWAY_TOKEN": testToken},
		{"TAPIT_APNS_KEY_FILE": env["TAPIT_APNS_KEY_FILE"]},
		{"TAPIT_APNS_KEY_FILE": "secret-path", "TAPIT_PUSH_GATEWAY_TOKEN": testToken},
		{"TAPIT_FCM_SERVICE_ACCOUNT_FILE": credential(t, []byte(`{"type":"authorized_user"}`)), "TAPIT_PUSH_GATEWAY_TOKEN": testToken},
		{"TAPIT_FCM_SERVICE_ACCOUNT_FILE": "secret-path", "TAPIT_PUSH_GATEWAY_TOKEN": testToken},
	} {
		if h, err := Mount(relay, e.get); h != nil || err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "synthetic") {
			t.Fatal("partial configuration accepted or leaked")
		}
	}
	for field, value := range map[string]string{
		"TAPIT_APNS_SANDBOX":       "tru",
		"TAPIT_APNS_KEY_FILE":      credential(t, []byte("synthetic")),
		"TAPIT_APNS_BUNDLE_ID":     "x\nBad: header",
		"TAPIT_APNS_TEAM_ID":       "",
		"TAPIT_APNS_KEY_ID":        "bad",
		"TAPIT_PUSH_GATEWAY_TOKEN": testToken + " ",
	} {
		original := env[field]
		env[field] = value
		if h, err := Mount(relay, env.get); h != nil || err == nil {
			t.Fatalf("accepted invalid %s", field)
		}
		env[field] = original
	}
}

// Keep the real provider URLs, TLS checks and HTTP/2 transport. Every dial
// goes directly to this process, including any unexpected redirect.
func localProvider(t *testing.T, handle http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.TLS == nil || r.Method != "POST" || r.URL.RawQuery != "" {
			t.Error("expected a direct HTTP/2 POST over TLS")
		}
		handle(w, r)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	client := providerClient()
	t.Cleanup(client.CloseIdleConnections)
	tr := client.Transport.(*http.Transport)
	if tr.Proxy != nil {
		t.Fatal("unexpected proxy")
	}
	addr := server.Listener.Addr().String()
	host, _, _ := net.SplitHostPort(addr)
	tr.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = host
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	return client
}

func exactJSON(t *testing.T, raw []byte, want string) {
	t.Helper()
	var actual, expected any
	if json.Unmarshal(raw, &actual) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(actual, expected) {
		t.Fatal("unexpected provider JSON")
	}
}

func verifyJWT(t *testing.T, token string, public any) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("missing JWT")
	}
	var decoded [3][]byte
	for i, p := range parts {
		raw, err := base64.RawURLEncoding.DecodeString(p)
		if err != nil {
			t.Fatal("malformed JWT")
		}
		decoded[i] = raw
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig := decoded[2]
	var claims map[string]any
	if json.Unmarshal(decoded[1], &claims) != nil {
		t.Fatal("invalid claims")
	}
	iat, ok := claims["iat"].(float64)
	if !ok || iat > float64(time.Now().Unix()) || iat < float64(time.Now().Add(-time.Minute).Unix()) {
		t.Fatal("wrong issued-at")
	}
	switch key := public.(type) {
	case *rsa.PublicKey:
		exactJSON(t, decoded[0], `{"alg":"RS256","typ":"JWT","kid":"test-id"}`)
		if len(claims) != 5 || claims["iss"] != "service@example.test" || claims["scope"] != "https://www.googleapis.com/auth/firebase.messaging" ||
			claims["aud"] != "https://oauth2.googleapis.com/token" || claims["exp"] != iat+3600 ||
			rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
			t.Fatal("invalid FCM assertion")
		}
	case *ecdsa.PublicKey:
		exactJSON(t, decoded[0], `{"alg":"ES256","kid":"KEY1234567"}`)
		if len(claims) != 2 || claims["iss"] != "TEAM123456" || len(sig) != 64 || !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			t.Fatal("invalid APNs provider token")
		}
	default:
		t.Fatal("unexpected key")
	}
}

func TestFCMDataOnlyAndOAuth(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	account := map[string]string{
		"type": "service_account", "project_id": "test-project", "client_email": "service@example.test",
		"private_key": string(keyPEM(t, key)), "private_key_id": "test-id", "token_uri": "https://oauth2.googleapis.com/token",
	}
	raw, _ := json.Marshal(account)
	env := environment{"TAPIT_PUSH_GATEWAY_TOKEN": testToken, "TAPIT_FCM_SERVICE_ACCOUNT_FILE": credential(t, raw)}
	type call struct {
		endpoint, auth, media string
		body                  []byte
	}
	calls := make(chan call, 8)
	client := localProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- call{r.Host + r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), body}
		if r.Host == "oauth2.googleapis.com" {
			io.WriteString(w, `{"access_token":"synthetic-access","token_type":"Bearer","expires_in":3600}`)
			return
		}
		io.WriteString(w, `{"name":"synthetic-receipt"}`)
	})
	g, err := configure(env.get, client)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		checkResponse(t, g, gatewayRequest(fcmBody), 204)
	}
	if len(calls) != 3 {
		t.Fatal("OAuth token not reused")
	}
	oauth := <-calls
	form, err := url.ParseQuery(string(oauth.body))
	if err != nil || oauth.endpoint != "oauth2.googleapis.com/token" || oauth.auth != "" ||
		oauth.media != "application/x-www-form-urlencoded" || len(form) != 2 || form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Fatal("wrong OAuth exchange")
	}
	verifyJWT(t, form.Get("assertion"), &key.PublicKey)
	for range 2 {
		r := <-calls
		if r.endpoint != "fcm.googleapis.com/v1/projects/test-project/messages:send" || r.auth != "Bearer synthetic-access" || r.media != "application/json" {
			t.Fatal("unexpected FCM request")
		}
		exactJSON(t, r.body, `{"message":{"token":"synthetic-device","data":{"event":"approval","route":"`+testRoute+`"},"android":{"priority":"HIGH","ttl":"86400s"}}}`)
	}
	for name, value := range map[string]string{"project_id": "../test", "token_uri": "https://unexpected.test/token", "private_key": "bad"} {
		original := account[name]
		account[name] = value
		b, _ := json.Marshal(account)
		env["TAPIT_FCM_SERVICE_ACCOUNT_FILE"] = credential(t, b)
		if _, err := configure(env.get, client); err == nil {
			t.Fatalf("invalid %s accepted", name)
		}
		account[name] = original
	}
}

func TestAPNsGenericAlertAndProviderToken(t *testing.T) {
	env, key := apnsEnvironment(t)
	for sandbox, host := range map[string]string{"true": "api.sandbox.push.apple.com", "false": "api.push.apple.com"} {
		t.Run(sandbox, func(t *testing.T) {
			env["TAPIT_APNS_SANDBOX"] = sandbox
			type call struct {
				headers http.Header
				body    []byte
			}
			calls := make(chan call, 4)
			client := localProvider(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Host != host || r.URL.Path != "/3/device/abcdef1234" {
					t.Error("wrong APNs endpoint")
				}
				body, _ := io.ReadAll(r.Body)
				calls <- call{r.Header.Clone(), body}
				w.WriteHeader(200)
			})
			g, err := configure(env.get, client)
			if err != nil {
				t.Fatal(err)
			}
			var previous string
			for range 2 {
				earliest := time.Now().Add(24 * time.Hour).Unix()
				checkResponse(t, g, gatewayRequest(apnsBody), 204)
				r := <-calls
				expiry, err := strconv.ParseInt(r.headers.Get("apns-expiration"), 10, 64)
				if err != nil || expiry < earliest || expiry > time.Now().Add(24*time.Hour).Unix() {
					t.Fatal("expected one day notification lifetime")
				}
				for name, value := range map[string]string{"Content-Type": "application/json", "apns-topic": "test.example.Synthetic",
					"apns-push-type": "alert", "apns-priority": "10"} {
					if r.headers.Get(name) != value {
						t.Fatalf("wrong %s", name)
					}
				}
				exactJSON(t, r.body, `{"aps":{"alert":"Open Tapit to view the update.","sound":"default"},"event":"done","route":"`+testRoute+`"}`)
				token, ok := strings.CutPrefix(r.headers.Get("Authorization"), "bearer ")
				if !ok || previous != "" && previous != token {
					t.Fatal("missing or needlessly reissued token")
				}
				verifyJWT(t, token, &key.PublicKey)
				previous = token
			}
		})
	}
}

func TestDoesNotFollowProviderRedirectsOrEchoErrors(t *testing.T) {
	env, _ := apnsEnvironment(t)
	var count atomic.Int32
	client := localProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			w.Header().Set("Location", "https://example.test/redirect")
			w.WriteHeader(307)
		} else {
			w.WriteHeader(403)
		}
		io.WriteString(w, "synthetic-private-reason")
	})
	g, err := configure(env.get, client)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		checkResponse(t, g, gatewayRequest(apnsBody), 502)
	}
	if count.Load() != 2 {
		t.Fatal("provider error retried or redirect followed")
	}
}

func TestConcurrentCredentialRefresh(t *testing.T) {
	var calls atomic.Int32
	var cache tokenCache
	issue := func(_ context.Context, now time.Time) (string, time.Time, error) {
		calls.Add(1)
		return "synthetic", now.Add(time.Hour), nil
	}
	for i := 1; i <= 2; i++ {
		var group sync.WaitGroup
		for range 10 {
			group.Go(func() {
				value, err := cache.get(t.Context(), issue)
				if err != nil || value != "synthetic" {
					t.Error("cache failure")
				}
			})
		}
		group.Wait()
		if int(calls.Load()) != i {
			t.Fatal("credential refresh count")
		}
		cache.refresh = time.Now().Add(-time.Second)
	}
}

func TestDaemonProviderToGateway(t *testing.T) {
	env, _ := apnsEnvironment(t)
	var calls atomic.Int32
	client := localProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/device/abcdef1234" {
			t.Error("wrong device")
		}
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	g, err := configure(env.get, client)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(g)
	defer server.Close()
	t.Setenv("TAPIT_PUSH_GATEWAY_URL", server.URL+path)
	t.Setenv("TAPIT_PUSH_GATEWAY_TOKEN", testToken)
	t.Setenv("TAPIT_PUSH_WEBHOOK_URL", "")
	t.Setenv("TAPIT_PUSH_WEBHOOK_TYPE", "")
	provider, _, err := push.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	dst := push.Destination{Platform: "apns", Token: "abcdef1234"}
	wake := protocol.Wake{Event: "done", Route: testRoute}
	if err := provider.Send(t.Context(), dst, wake); err != nil || calls.Load() != 1 {
		t.Fatalf("daemon handoff failed: %v", err)
	}
}
