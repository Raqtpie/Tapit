package codex

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"tapit/protocol/session"
	"testing"
	"time"
)

func TestGeneralScopeIsExplicit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := t.TempDir()
	dir := t.TempDir()
	normal := t.TempDir()
	a := Adapter{Home: home, GeneralDir: dir, Projects: []string{normal}, NativeCreate: true}
	s, e := a.plan()
	if e != nil || len(s.Projects) != 2 {
		t.Fatal(e)
	}
	general, ok := s.byID(session.GeneralProject)
	if !ok || !general.general() || !general.creatable() {
		t.Fatal("missing general target")
	}
	a.GeneralDir = normal
	a.Projects = []string{dir}
	alt, e := a.plan()
	if e != nil || sameScope(s, alt) {
		t.Fatal("general scope changed invisibly", e)
	}
	a.GeneralDir = ""
	named, e := a.plan()
	if _, found := named.byID(session.GeneralProject); e != nil || found {
		t.Fatal(e)
	}
	for _, v := range []string{dir, home, filepath.Dir(home), os.Getenv("HOME"), "not-absolute"} {
		a.GeneralDir = v
		if _, e := a.plan(); e == nil {
			t.Fatalf("unexpected directory %s", v)
		}
	}
	a.Projects = nil
	a.GeneralDir = dir
	a.WriteRoot = dir
	if _, e := a.plan(); e == nil {
		t.Fatal("general implicitly acquired write approval scope")
	}
}

// Count native operations at a private socket. A general request never carries
// projectId, and reassignment of a directory invalidates the target.
func TestGeneralStartAndScopeChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket fixture")
	}
	root, e := os.MkdirTemp("/tmp", "tapit-start-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(root)
	dir, e := filepath.EvalSymlinks(root)
	if e != nil {
		t.Fatal(e)
	}
	socketPath := filepath.Join(dir, "app.sock")
	ln, e := net.Listen("unix", socketPath)
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	if e = os.Chmod(socketPath, 0600); e != nil {
		t.Fatal(e)
	}
	p := project{ID: session.GeneralProject, Name: "普通对话", Dir: dir}
	var moved, wrong atomic.Bool
	var started, sent, indexReads atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var req packet
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			out := object{}
			switch req.Method {
			case "initialize":
			case "initialized":
				continue
			case "model/list":
				out = object{"data": []any{}}
			case "project/list":
				out = object{"data": []any{}}
				if moved.Load() {
					out = object{"data": []any{object{"id": "moved", "roots": []any{object{"path": dir}}}}}
				}
			case "thread/list":
				if sent.Load() != 0 && indexReads.Add(1) < 3 {
					out = object{"data": []thread{}}
					break
				}
				out = object{"data": []thread{{ID: tid, Cwd: dir}, {ID: foreign, Cwd: dir, ProjectID: "named"}}}
			case "thread/start":
				started.Add(1)
				var params object
				if json.Unmarshal(req.Params, &params) != nil || params["cwd"] != dir {
					t.Error("missing exact cwd")
				}
				if _, ok := params["projectId"]; ok {
					t.Error("general target sent as project")
				}
				row := thread{ID: tid, Cwd: dir}
				if wrong.Load() {
					row.ProjectID = "other"
				}
				out = object{"thread": row}
			case "turn/start":
				sent.Add(1)
				out = object{"turn": turn{ID: "t1", Status: "inProgress"}}
			default:
				t.Errorf("unexpected call %s", req.Method)
				return
			}
			reply, _ := json.Marshal(object{"id": req.ID, "result": out})
			if ws.Write(r.Context(), websocket.MessageText, reply) != nil {
				return
			}
		}
	})}
	go server.Serve(ln)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 9*time.Second)
	defer cancel()
	c, e := dial(ctx, settings{Socket: socketPath, Projects: []project{p}, Create: true})
	if e != nil {
		t.Fatal(e)
	}
	defer c.shutdown()
	snapshot, e := c.List(ctx, session.List{Agent: "codex"})
	if e != nil || len(snapshot.Sessions) != 1 || snapshot.Sessions[0].Project != session.GeneralProject || !snapshot.Projects[0].CanCreate {
		t.Fatal("bad catalog", e)
	}
	q := session.Start{Agent: "codex", Project: p.ID, Text: "明天\n  再会"}
	for _, s := range []session.Start{{Agent: "codex", Project: "unknown", Text: "hi"}, {Agent: "codex", Project: p.ID, Text: "   "}} {
		if _, e = c.Start(ctx, s); e == nil {
			t.Fatal("invalid scope or blank accepted")
		}
	}
	moved.Store(true)
	if _, e = c.Start(ctx, q); e == nil || started.Load() != 0 {
		t.Fatal("folder reassigned")
	}
	moved.Store(false)
	wrong.Store(true)
	if _, e = c.Start(ctx, q); e == nil || sent.Load() != 0 {
		t.Fatal("prompt sent to wrong project")
	}
	wrong.Store(false)
	info, e := c.Start(ctx, q)
	if indexReads.Load() != 3 {
		t.Fatal("did not wait for the delayed index")
	}
	if e != nil || info.Title != "明天 再会" || info.Project != p.ID || !info.Created || sent.Load() != 1 || started.Load() != 2 {
		t.Fatal(info, e)
	}
}
