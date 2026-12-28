package security

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestStableIdentity(t *testing.T) {
	home := t.TempDir()
	var wg sync.WaitGroup
	pins := make(chan string, 6)
	for range cap(pins) {
		wg.Go(func() {
			c, err := Identity(home)
			if err != nil {
				t.Error(err)
				return
			}
			pins <- Pin(c.Leaf)
		})
	}
	wg.Wait()
	close(pins)
	first := <-pins
	if len(first) != 64 {
		t.Fatal("no identity")
	}
	for pin := range pins {
		if pin != first {
			t.Fatal("identity changed")
		}
	}
	p := filepath.Join(home, "identity.pem")
	if err := os.WriteFile(p, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Identity(home); err == nil {
		t.Fatal("silently replaced invalid identity")
	}
}
func TestBounds(t *testing.T) {
	for _, n := range []int{0, 1, MaxPacket, MaxPacket + 1} {
		var b bytes.Buffer
		err := Write(&b, make([]byte, n))
		if n == 0 || n > MaxPacket {
			if err == nil {
				t.Fatal("accepted invalid packet")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := Read(&b)
		if err != nil || len(data) != n {
			t.Fatal("failed round trip")
		}
	}
	for _, v := range [][]byte{{0, 0, 0, 0}, {255, 255, 255, 255}, {0, 0, 0, 2, 1}} {
		if _, err := Read(bytes.NewReader(v)); err == nil {
			t.Fatal("invalid length")
		}
	}
}
