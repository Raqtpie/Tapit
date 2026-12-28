package pushgateway

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tapit/protocol"
)

const oauthURL = "https://oauth2.googleapis.com/token"

var projectID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

type fcm struct {
	client                 *http.Client
	endpoint, email, keyID string
	key                    *rsa.PrivateKey
	auth                   tokenCache
}

func fcmSender(client *http.Client, file string) (sender, error) {
	b, err := readCredential(file)
	if err != nil {
		return nil, err
	}
	var account struct {
		Type       string `json:"type"`
		Project    string `json:"project_id"`
		Email      string `json:"client_email"`
		PrivateKey string `json:"private_key"`
		KeyID      string `json:"private_key_id"`
		TokenURI   string `json:"token_uri"`
	}
	if json.Unmarshal(b, &account) != nil || account.Type != "service_account" ||
		!projectID.MatchString(account.Project) || !visible(account.Email) || !strings.Contains(account.Email, "@") ||
		account.TokenURI != "" && account.TokenURI != oauthURL {
		return nil, errProvider
	}
	raw, err := privateKey([]byte(account.PrivateKey))
	key, ok := raw.(*rsa.PrivateKey)
	if err != nil || !ok || key.N.BitLen() < 2048 {
		return nil, errProvider
	}
	f := &fcm{
		client: client, key: key, email: account.Email, keyID: account.KeyID,
		endpoint: "https://fcm.googleapis.com/v1/projects/" + account.Project + "/messages:send",
	}
	return f.send, nil
}

func (f *fcm) issue(ctx context.Context, now time.Time) (string, time.Time, error) {
	assertion, err := signedJWT(f.key, f.keyID, map[string]any{
		"iss": f.email, "scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud": oauthURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", time.Time{}, errProvider
	}
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	headers := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	var result struct {
		Token string `json:"access_token"`
		Type  string `json:"token_type"`
		TTL   int    `json:"expires_in"`
	}
	if post(ctx, f.client, oauthURL, headers, []byte(form.Encode()), &result) != nil ||
		!strings.EqualFold(result.Type, "Bearer") || result.Token == "" || !visible(result.Token) || result.TTL <= 0 {
		return "", time.Time{}, errProvider
	}
	refresh := now.Add(time.Duration(min(result.TTL, 3600))*time.Second - time.Minute)
	return result.Token, refresh, nil
}

func (f *fcm) send(ctx context.Context, token string, wake protocol.Wake) error {
	auth, err := f.auth.get(ctx, f.issue)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"message": map[string]any{
		"token": token, "data": wake, "android": map[string]string{"priority": "HIGH", "ttl": strconv.Itoa(int(wakeTTL/time.Second)) + "s"},
	}})
	if err != nil {
		return errProvider
	}
	headers := http.Header{"Authorization": {"Bearer " + auth}, "Content-Type": {"application/json"}}
	return post(ctx, f.client, f.endpoint, headers, body, nil)
}
