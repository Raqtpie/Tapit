package pushgateway

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
)

func configure(getenv func(string) string, client *http.Client) (*gateway, error) {
	token := getenv("TAPIT_PUSH_GATEWAY_TOKEN")
	file := getenv("TAPIT_FCM_SERVICE_ACCOUNT_FILE")
	apns := apnsConfig{
		file:    getenv("TAPIT_APNS_KEY_FILE"),
		team:    getenv("TAPIT_APNS_TEAM_ID"),
		key:     getenv("TAPIT_APNS_KEY_ID"),
		bundle:  getenv("TAPIT_APNS_BUNDLE_ID"),
		sandbox: getenv("TAPIT_APNS_SANDBOX"),
	}
	if file == "" && apns == (apnsConfig{}) {
		if token != "" {
			return nil, errors.New("push gateway requires FCM or APNs configuration")
		}
		return nil, nil
	}
	if len(token) < 32 || len(token) > 4096 || !visible(token) {
		return nil, errors.New("TAPIT_PUSH_GATEWAY_TOKEN must contain 32 to 4096 visible ASCII characters")
	}
	g := &gateway{auth: sha256.Sum256([]byte("Bearer " + token)), send: make(map[string]sender)}
	if file != "" {
		send, err := fcmSender(client, file)
		if err != nil {
			return nil, errors.New("invalid or unreadable TAPIT_FCM_SERVICE_ACCOUNT_FILE")
		}
		g.send["fcm"] = send
	}
	if apns != (apnsConfig{}) {
		send, err := apns.sender(client)
		if err != nil {
			return nil, errors.New("invalid TAPIT_APNS configuration or unreadable signing key")
		}
		g.send["apns"] = send
	}
	return g, nil
}

func readCredential(path string) ([]byte, error) {
	const maxSize = 64 << 10
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return nil, errors.New("invalid credential file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(b) > maxSize {
		return nil, errors.New("could not read credential file")
	}
	return b, nil
}

func privateKey(data []byte) (any, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("expected a PKCS#8 key")
	}
	return x509.ParsePKCS8PrivateKey(block.Bytes)
}
