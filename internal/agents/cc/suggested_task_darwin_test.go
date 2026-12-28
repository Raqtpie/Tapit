//go:build darwin

package cc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"tapit/protocol/session"
)

// Only synthetic Desktop metadata in a test HOME. Nothing is launched.
type proposalFixture struct {
	*nativeFixture
	report       taskReport
	file         string
	record, item map[string]any
}

func proposalSample(t *testing.T) *proposalFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	f := newNativeFixture(t, "Write")
	f.b.cfg.Create = true
	f.mod.Turn.State = "completed"
	if f.b.dispatch("/end", f.mod) == nil {
		t.Fatal("missing idle source")
	}
	dir := filepath.Join(os.Getenv("HOME"), "Library", "Application Support", "Claude-3p", "claude-code-sessions", "sample", "local")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	r := taskReport{ID: "task_1234abcd", Call: "toolu_1", Title: "Example in Tapit/Claude", Prompt: "Build a small example.", Step: 3, Start: true, Dismiss: true}
	now := time.Now()
	item := map[string]any{"id": r.ID, "title": r.Title, "tldr": r.Prompt, "prompt": "hidden desktop context", "context": "fresh", "createdAt": now.UnixMilli(), "expiresAt": now.Add(time.Hour).UnixMilli()}
	record := map[string]any{"sessionId": f.mod.ID, "cliSessionId": f.mod.SID, "cwd": f.request.Path, "isArchived": false,
		"backgroundTaskSuggestions": []any{item}}
	p := &proposalFixture{f, r, filepath.Join(dir, chatID+".json"), record, item}
	p.save()
	return p
}
func (p *proposalFixture) save() {
	p.t.Helper()
	data, err := json.Marshal(p.record)
	if err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(p.file, data, 0600); err != nil {
		p.t.Fatal(err)
	}
}
func (p *proposalFixture) cards(rs ...taskReport) []session.SuggestedTask {
	p.t.Helper()
	page := session.Page{SessionID: chatID, Entries: []session.Entry{{Step: 3, Role: "assistant", Text: "Done", Progress: &session.Progress{Recap: "Summary"}}}}
	v := p.mod
	v.TaskReports = rs
	p.b.attachSuggested(p.t.Context(), &page, v)
	body, _ := json.Marshal(page)
	if !page.Valid() || strings.Contains(string(body), "hidden desktop") || strings.Contains(string(body), "task_1234") ||
		strings.Contains(string(body), "toolu_1") || page.Entries[0].Progress.Recap != "Summary" {
		p.t.Fatal("invalid projection")
	}
	return page.Entries[0].Progress.Tasks
}
func (p *proposalFixture) query(action string) session.Task {
	p.t.Helper()
	tasks := p.cards(p.report)
	if len(tasks) != 1 || tasks[0].Title != p.report.Title || tasks[0].Prompt != p.report.Prompt ||
		!slices.Contains(tasks[0].Actions, action) {
		p.t.Fatalf("unexpected projection %+v", tasks)
	}
	return session.Task{SessionID: chatID, ID: tasks[0].ID, Action: action}
}
func (p *proposalFixture) take(q session.Task) (event, <-chan error) {
	p.t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.b.Task(p.t.Context(), q) }()
	synctest.Wait()
	c, ok := p.b.dispatch("/poll", p.mod).(command)
	if !ok || c.Op != "task" || c.SID != p.mod.SID || c.ID != p.mod.ID || c.Task == nil ||
		c.Task.ID != p.report.ID || c.Task.Call != p.report.Call || c.Task.Action != q.Action || c.Text != "" {
		p.t.Fatal("task dispatch")
	}
	v := p.mod
	receipt := *c.Task
	v.Key, v.TaskReceipt, v.TaskReports = c.Key, &receipt, []taskReport{p.report}
	return v, done
}

func TestSuggestedTaskQueue(t *testing.T) {
	p := proposalSample(t)
	r := p.report
	if tasks := p.cards(r); len(tasks) != 1 || !slices.Equal(tasks[0].Actions, []string{"here", "start", "dismiss"}) {
		t.Fatalf("actions %+v", tasks)
	}
	if len(p.cards(r, r)) != 0 {
		t.Fatal("duplicate proposal")
	}
	bad := r
	bad.Prompt += " changed"
	if len(p.cards(bad)) != 0 {
		t.Fatal("prompt mismatch")
	}
	p.b.cfg.Create = false
	r.Dismiss = false
	if tasks := p.cards(r); len(tasks) != 1 || len(tasks[0].Actions) != 0 {
		t.Fatal("missing grants")
	}
	p.b.cfg.Create = true
	p.b.engines[chatID].current.State = "running"
	if tasks := p.cards(p.report); len(tasks) != 1 || len(tasks[0].Actions) != 0 {
		t.Fatal("busy source")
	}
	p.b.engines[chatID].current.State = "completed"
	for _, bad := range []string{"!run", "<internal>"} {
		p.item["tldr"], r.Prompt, r.Dismiss = bad, bad, true
		p.save()
		for _, item := range p.cards(r) {
			if slices.Contains(item.Actions, "here") {
				t.Fatal("unsafe action")
			}
		}
	}
	withPath := "In `/Users/synthetic/example`, build a CLI."
	p.item["tldr"], r.Prompt, r.Dismiss = withPath, withPath, true
	p.save()
	if tasks := p.cards(r); len(tasks) != 1 || tasks[0].Prompt != withPath || !slices.Equal(tasks[0].Actions, []string{"here", "start", "dismiss"}) {
		t.Fatalf("path prompt dropped %+v", tasks)
	}
}

func TestSuggestedTaskExclusions(t *testing.T) {
	for name, change := range map[string]func(*proposalFixture){
		"resolved": func(p *proposalFixture) {
			p.record["resolvedBackgroundTaskSuggestions"] = map[string]string{p.report.ID: "dismissed"}
		},
		"started":   func(p *proposalFixture) { p.record["spawningTaskIds"] = []string{p.report.ID} },
		"expired":   func(p *proposalFixture) { p.item["expiresAt"] = time.Now().UnixMilli() },
		"archived":  func(p *proposalFixture) { p.record["isArchived"] = true },
		"remote":    func(p *proposalFixture) { p.record["isRemote"] = true },
		"session":   func(p *proposalFixture) { p.record["sessionId"] = otherID },
		"engine":    func(p *proposalFixture) { p.record["cliSessionId"] = "other" },
		"project":   func(p *proposalFixture) { p.record["cwd"] = p.t.TempDir() },
		"edited":    func(p *proposalFixture) { p.item["edited"] = true },
		"override":  func(p *proposalFixture) { p.item["cwd"] = p.t.TempDir() },
		"cloud":     func(p *proposalFixture) { p.item["target"] = "cloud" },
		"duplicate": func(p *proposalFixture) { p.record["backgroundTaskSuggestions"] = []any{p.item, p.item} },
		"missing":   func(p *proposalFixture) { delete(p.record, "backgroundTaskSuggestions") },
	} {
		t.Run(name, func(t *testing.T) {
			p := proposalSample(t)
			change(p)
			p.save()
			if len(p.cards(p.report)) != 0 {
				t.Fatal("unsafe suggestion")
			}
		})
	}
	t.Run("linked", func(t *testing.T) {
		p := proposalSample(t)
		if err := os.Rename(p.file, p.file+".tmp"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p.file+".tmp", p.file); err != nil {
			t.Fatal(err)
		}
		if len(p.cards(p.report)) != 0 {
			t.Fatal("followed link")
		}
	})
}

func TestSuggestedTaskOnce(t *testing.T) {
	for _, a := range []string{"start", "here", "dismiss", "started-uncertain"} {
		t.Run(a, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := proposalSample(t)
				action := a
				if a == "started-uncertain" {
					action = "start"
				}
				q := p.query(action)
				v, done := p.take(q)
				if p.b.Task(t.Context(), q) == nil {
					t.Fatal("parallel click")
				}
				if p.b.dispatch("/task/arm", v) == nil || p.b.dispatch("/task/arm", v) != nil {
					t.Fatal("wrong number of claims")
				}
				if a == "start" {
					v.TaskReceipt.Child = otherID
				}
				v.OK = true
				p.b.dispatch("/ack", v)
				if err := <-done; (err == nil) != (a != "started-uncertain") {
					t.Fatalf("receipt %v", err)
				}
				if len(p.cards(p.report)) != 0 || p.b.Task(t.Context(), q) == nil {
					t.Fatal("reused original task")
				}
			})
		})
	}
}

func TestSuggestedTaskRecheckAtDispatch(t *testing.T) {
	for _, name := range []string{"withdrawn", "hidden-edit", "source-busy", "different-receipt", "wrong-key", "grant-revoked", "other-report"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := proposalSample(t)
				v, done := p.take(p.query("start"))
				switch name {
				case "withdrawn":
					delete(p.record, "backgroundTaskSuggestions")
					p.save()
				case "hidden-edit":
					p.item["prompt"] = "changed desktop context"
					p.save()
				case "source-busy":
					p.b.engines[chatID].current.State = "running"
				case "different-receipt":
					v.TaskReceipt.Action = "dismiss"
				case "wrong-key":
					v.Key = "different"
				case "grant-revoked":
					p.b.cfg.Create = false
				case "other-report":
					v.TaskReports[0].Call = "other"
				}
				if p.b.dispatch("/task/arm", v) != nil {
					t.Fatal("armed stale task")
				}
				v.Key = p.b.engines[chatID].job.Key
				v.OK = true
				v.TaskReceipt.Child = otherID
				p.b.dispatch("/ack", v)
				if <-done == nil {
					t.Fatal("accepted unarmed receipt")
				}
			})
		})
	}
}
