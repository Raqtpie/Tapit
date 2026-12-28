package pushgateway

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"tapit/protocol"
)

var (
	appleID  = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	bundleID = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*$`)
)

type apnsConfig struct {
	file, team, key, bundle, sandbox string
}

func (a apnsConfig) sender(client *http.Client) (sender, error) {
	if !appleID.MatchString(a.team) || !appleID.MatchString(a.key) ||
		!bundleID.MatchString(a.bundle) || len(a.bundle) > 255 {
		return nil, errProvider
	}
	endpoint := "https://api.push.apple.com/3/device/"
	switch a.sandbox {
	case "", "false":
	case "true":
		endpoint = "https://api.sandbox.push.apple.com/3/device/"
	default:
		return nil, errProvider
	}
	data, err := readCredential(a.file)
	if err != nil {
		return nil, err
	}
	raw, err := privateKey(data)
	key, ok := raw.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return nil, errProvider
	}
	var cache tokenCache
	issue := func(_ context.Context, now time.Time) (string, time.Time, error) {
		token, err := signedJWT(key, a.key, map[string]any{"iss": a.team, "iat": now.Unix()})
		return token, now.Add(50 * time.Minute), err
	}
	return func(ctx context.Context, device string, wake protocol.Wake) error {
		token, err := cache.get(ctx, issue)
		if err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{
			"aps":   map[string]string{"alert": "Open Tapit to view the update.", "sound": "default"},
			"event": wake.Event, "route": wake.Route,
		})
		if err != nil {
			return errProvider
		}
		headers := http.Header{
			"Authorization": {"bearer " + token}, "Content-Type": {"application/json"},
			"Apns-Topic": {a.bundle}, "Apns-Push-Type": {"alert"},
			"Apns-Priority": {"10"}, "Apns-Expiration": {strconv.FormatInt(time.Now().Add(wakeTTL).Unix(), 10)},
		}
		return post(ctx, client, endpoint+device, headers, body, nil)
	}, nil
}
