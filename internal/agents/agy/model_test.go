package agy

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"tapit/protocol/model"
)

func TestReadOnlyRestoredModel(t *testing.T) {
	ctx := t.Context()
	q := model.Read{SessionID: "one"}
	basic := &Client{sessionID: q.SessionID, CreateEnabled: true}
	if slices.Contains(basic.Capabilities(), "model.read") || slices.Contains(basic.Capabilities(), "message.start-default") {
		t.Fatal("installation without delegation advertised model settings")
	}
	if _, err := basic.ModelSettings(ctx, q); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("AGY Unix sidecar")
	}
	home, err := os.MkdirTemp("/tmp", "tapit-model-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	a := &Adapter{Home: home}
	if err := os.Mkdir(a.root(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.root(), "enabled"), []byte(q.SessionID), 0600); err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("unix", filepath.Join(a.root(), "bridge.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	good := model.Snapshot{SessionID: "one", Model: "neon", Effort: "low"}
	cases := []model.Snapshot{
		good, {SessionID: "other", Model: "neon"}, {SessionID: "one"},
		{SessionID: "one", Model: "neon", Revision: "a", Writable: true},
	}
	done := make(chan error, 1)
	go func() {
		for i := -1; i < len(cases); i++ {
			conn, err := socket.Accept()
			if err != nil {
				done <- err
				return
			}
			var request struct {
				Op   string
				Body model.Read
			}
			var response reply
			response.OK = true
			err = json.NewDecoder(conn).Decode(&request)
			switch {
			case err != nil:
			case i < 0 && request.Op == "capabilities":
				response.Data.ID, response.Data.ReadModels = "one", true
			case i >= 0 && request.Op == "model.read" && request.Body == q:
				response.Data.Selection = &cases[i]
			default:
				err = errors.New("unexpected session or operation")
			}
			if err == nil {
				err = json.NewEncoder(conn).Encode(response)
			}
			conn.Close()
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	r, err := a.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := r.(*Client)
	caps := c.Capabilities()
	if !slices.Contains(caps, "model.read") || slices.Contains(caps, "model.set") || slices.Contains(caps, "message.start-default") {
		t.Fatal("unexpected capabilities", caps)
	}
	c.CreateEnabled = true
	if !slices.Contains(c.Capabilities(), "message.start-default") {
		t.Fatal("missing draft capability")
	}
	if _, err = c.ModelSettings(ctx, model.Read{SessionID: "other"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("foreign read reached the sidecar")
	}
	for i := range cases {
		got, err := c.ModelSettings(ctx, q)
		if i == 0 {
			if err != nil || got.Model != good.Model || got.Effort != good.Effort || got.Writable {
				t.Fatal("read", got, err)
			}
		} else if !errors.Is(err, ErrUnavailable) {
			t.Fatal("invalid snapshot accepted", i)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
