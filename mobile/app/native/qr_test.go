package main

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/skip2/go-qrcode"
)

// Run after building the Android library. Never use real pairing invitations.
// The generator and PNG size match the CLI. Every result is byte-compared.
func TestAndroidQrImages(t *testing.T) {
	cp := os.Getenv("TAPIT_QR_CLASSPATH")
	if cp == "" {
		t.Skip("requires compiled QrReader, ZXing core and kotlin-stdlib")
	}
	dir := t.TempDir()
	random := rand.New(rand.NewPCG(23, 2026))
	for i := 0; i < 512; i++ {
		text := "test-only-qr-image/"
		for len(text) < 205+i%47 {
			text += fmt.Sprintf("%016x", random.Uint64())
		}
		base := filepath.Join(dir, fmt.Sprintf("%03d", i))
		if err := qrcode.WriteFile(text, qrcode.Medium, 768, base+".png"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(base+".txt", []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "java", "-Djava.awt.headless=true", "-cp", cp, "../tool/CheckQr.java", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	} else {
		t.Logf("%s", out)
	}
}
