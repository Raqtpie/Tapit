package relay

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"testing"
)

func TestHostKeysAreScoped(t *testing.T) {
	c := Client{Home: t.TempDir()}
	const url = "wss://relay.example"
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for range cap(ids) {
		wg.Go(func() {
			id, err := c.RegisterKey(url)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- id
		})
	}
	wg.Wait()
	close(ids)
	current, err := c.RegisterKey(url + Path)
	if err != nil {
		t.Fatal(err)
	}
	for id := range ids {
		if id != current {
			t.Fatal("overwrote private key")
		}
	}
	if _, err = ParseHostID(current); err != nil {
		t.Fatal(err)
	}
	other, err := c.RegisterKey(url + "/other" + Path)
	if err != nil || other == current {
		t.Fatal("shared key across destinations")
	}
	if _, err = c.RegisterKey("ws://remote.example"); err == nil {
		t.Fatal("invalid scheme")
	}
	if runtime.GOOS != "windows" {
		path := c.keyPath(url + Path)
		if err = os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err = c.RegisterKey(url); !errors.Is(err, ErrKey) {
			t.Fatal("unsafe file accepted")
		}
	}
}
