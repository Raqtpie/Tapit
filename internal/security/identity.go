// Package security manages a dedicated Tapit identity. No agent credentials
// or operating-system trust stores are used to authenticate a paired phone.
package security

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Identity returns the same private key across CLI and daemon restarts.
// A concurrent first launch cannot replace a key already installed by a peer.
func Identity(home string) (tls.Certificate, error) {
	path := filepath.Join(home, "identity.pem")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return tls.Certificate{}, err
		}
		temp, err := os.CreateTemp(home, ".identity-*")
		if err != nil {
			return tls.Certificate{}, err
		}
		defer os.Remove(temp.Name())
		err = pem.Encode(temp, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
		if err = errors.Join(err, temp.Sync(), temp.Close()); err != nil {
			return tls.Certificate{}, err
		}
		if err = os.Link(temp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return tls.Certificate{}, err
		}
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4096 || (runtime.GOOS != "windows" && fi.Mode().Perm()&0077 != 0) {
		return tls.Certificate{}, errors.New("expected a private, regular Tapit identity.pem (0600)")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	b, rest := pem.Decode(raw)
	if b == nil || b.Type != "PRIVATE KEY" || len(rest) != 0 {
		return tls.Certificate{}, errors.New("invalid Tapit identity file")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return tls.Certificate{}, errors.New("invalid Tapit identity key")
	}
	return issue(key)
}

// The pinned identity is the public key, not the short-lived certificate.
func issue(key *ecdsa.PrivateKey) (tls.Certificate, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	t := &x509.Certificate{SerialNumber: n.Add(n, big.NewInt(1)), Subject: pkix.Name{CommonName: "Tapit"},
		DNSNames: []string{"tapit.local"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

func Pin(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}
