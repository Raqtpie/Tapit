package agy

import (
	"errors"
	"os/exec"
	"runtime"
	"testing"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

func TestAGYPanelFixture(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Link")
	}
	cmd := exec.CommandContext(t.Context(), "/usr/bin/python3", "-IB", "testdata/panel.py")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Desktop panel fixture: %v\n%s", err, out)
	}
}

func TestAGYPanelScope(t *testing.T) {
	q := session.PanelRead{SessionID: uuid.NewString(), Project: uuid.NewString()}
	c := &Client{sessionID: "projects", ReadPanel: true}
	for _, restricted := range []*Client{{sessionID: "projects"}, {sessionID: uuid.NewString(), ReadPanel: true}} {
		if _, err := restricted.Panel(t.Context(), q); !errors.Is(err, ErrUnavailable) {
			t.Fatal("panel unavailable or wrong single-chat target", err)
		}
	}
	side := session.PanelItem{Kind: "side", ID: "q", Title: "question", SessionID: uuid.NewString(),
		Project: q.Project, CanOpen: true}
	fork := session.PanelItem{Kind: "fork", ID: "f", Title: "fork", SessionID: uuid.NewString(),
		Project: q.Project, CanOpen: true, CanSend: true}
	p := session.Panel{SessionID: q.SessionID, Project: q.Project, Items: []session.PanelItem{side, fork,
		{Kind: "agent", ID: "a", Title: "running"},
		{Kind: "task", ID: "t", Title: "password=DO_NOT_EXPORT"}}}
	got, err := c.panelResult(q, &p)
	if err != nil || !got.Incomplete || len(got.Items) != 3 || got.Items[0].CanSend || !got.Items[1].CanSend {
		t.Fatal("direct target grants or unsafe title", got, err)
	}
	if _, err := (&Client{sessionID: q.SessionID}).panelResult(q, &got); !errors.Is(err, ErrUnavailable) {
		t.Fatal("single-chat grant expanded to a child")
	}
	for _, change := range []func(*session.Panel){
		func(p *session.Panel) { p.Project = uuid.NewString() },
		func(p *session.Panel) { p.SessionID = uuid.NewString() },
		func(p *session.Panel) { p.Items[0].Project = uuid.NewString() },
		func(p *session.Panel) { p.Items[0].SessionID = q.SessionID },
		func(p *session.Panel) { p.Items[0].CanSend = true },
		func(p *session.Panel) { p.Items[0].Kind = "agent" },
		func(p *session.Panel) { p.Items[0].Kind = "child" },
		func(p *session.Panel) { p.Items[0].URL = "https://example.org/fake" },
		func(p *session.Panel) { p.Items = nil },
	} {
		bad := session.Panel{SessionID: q.SessionID, Project: q.Project, Items: []session.PanelItem{side}}
		change(&bad)
		if _, err := c.panelResult(q, &bad); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("stale or unsafe panel accepted: %+v", bad)
		}
	}
}
