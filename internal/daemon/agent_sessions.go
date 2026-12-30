package daemon

import (
	"context"
	"errors"
	"slices"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/session"
)

// List and history may wake Claude Desktop. Treat those explicit requests
// as commands and claim them before entering the adapter.
func (c agentCall) sessionReply(ctx context.Context) protocol.Payload {
	a, f, name := c.agent, c.frame, c.frame.Agent
	denied := session.Result{Code: "not_available"}
	duplicate := session.Result{Code: "duplicate_or_revoked"}
	switch v := f.Body.(type) {
	case *session.List:
		if v.Agent != name {
			return denied
		}
		if v.PrepareStart {
			if name != "cc" || !hasCapability(a, "session.prepare-start") {
				return denied
			}
			if !c.claim(ctx) {
				return duplicate
			}
		}
		if res, err := a.List(ctx, *v); err == nil && res.Agent == name {
			if !v.IncludeStartDefault || v.Offset != 0 {
				res.StartDefault = nil
			}
			if !v.IncludeStartModels || !v.IncludeStartRecovery {
				res.Projects = slices.Clone(res.Projects)
				for i := range res.Projects {
					if !v.IncludeStartModels {
						res.Projects[i].StartModels = nil
					}
					if !v.IncludeStartRecovery {
						res.Projects[i].CanPrepare = false
					}
				}
			}
			res.Sessions = slices.Clone(res.Sessions)
			res.PrepareActivity(*v, time.Now().UnixMilli())
			if res.Valid() {
				return res
			}
		} else if v.PrepareStart && errors.Is(err, agents.ErrDesktopOffline) {
			return session.Result{Code: "desktop_offline"}
		}
	case *session.History:
		if v.Wake {
			if name != "cc" {
				return denied
			}
			if !c.claim(ctx) {
				return duplicate
			}
		}
		q := *v
		q.Reader = c.link.DeviceID
		if res, err := a.History(ctx, q); err == nil && res.SessionID == q.SessionID && res.Valid() {
			res.Entries = slices.Clone(res.Entries)
			res.PrepareTiming(q.IncludeTiming)
			f.files.register(name, &res)
			return res
		} else if q.Wake {
			switch {
			case errors.Is(err, agents.ErrDesktopOffline):
				return session.Result{Code: "desktop_offline"}
			case errors.Is(err, agents.ErrDesktopWaking):
				return session.Result{Code: "desktop_waking"}
			}
		}
	case *session.Start:
		if v.Agent != name || len(v.LocalImages) != 0 {
			return denied
		}
		if v.Worktree != nil {
			if _, ok := workspaceReader(a, liveCapabilities(a)); !ok {
				return session.Result{Code: "start_not_dispatched"}
			}
		}
		if v.Permission != "" && !hasCapability(a, "permission.start") {
			return session.Result{Code: "start_not_dispatched"}
		}
		q := *v
		var files uploadBatch
		if len(v.Attachments) != 0 {
			if !uploadAgent(name) || !hasCapability(a, "session.start") {
				return denied
			}
			files = f.uploads.take(ctx, name, "", v.Project, v.Attachments, v.Text)
			if files == nil {
				return denied
			}
			q.Attachments = nil
			q.Text, q.LocalImages = files.prompt(name, v.Text)
		}
		if !c.claim(ctx) {
			files.discard()
			return duplicate
		}
		result, e := a.Start(ctx, q)
		if errors.Is(e, agents.ErrStartNotDispatched) {
			files.discard()
			return session.Result{Code: "start_not_dispatched"}
		}
		if e == nil && result.Project == v.Project {
			res := session.Snapshot{Agent: name, Sessions: []session.Info{result}}
			if res.Valid() {
				files.retain(name, result.ID)
				return res
			}
		}
		files.retain(name, "")
		return session.Result{Code: "creation_not_confirmed"}
	case *session.Task:
		handler, ok := a.(agents.TaskHandler)
		if !ok || name != "cc" || !hasCapability(a, "session.task") {
			return denied
		}
		return c.run(ctx, func() error { return handler.Task(ctx, *v) })
	case *session.Manage:
		manager, ok := a.(agents.SessionManager)
		if !ok || !v.Valid() || !hasCapability(a, "session."+v.Action) {
			return denied
		}
		return c.run(ctx, func() error {
			if err := manager.Manage(ctx, *v); err != nil {
				return err
			}
			if v.Action != "rename" {
				f.files.forget(name, v.SessionID)
			}
			return nil
		})
	case *session.Stop:
		if v.All && name != "codex" && name != "agy" && name != "cc" {
			return denied
		}
		q := *v
		if q.FromList {
			target, ok := stopTarget(ctx, a, q.SessionID)
			if !ok || target.Target != q.Target {
				return session.Result{Code: "stop_unavailable"}
			}
			q.FromList = false
		}
		return c.run(ctx, func() error { return a.Stop(ctx, q) })
	case *session.Continue:
		return c.run(ctx, func() error { return a.Continue(ctx, *v) })
	}
	return denied
}
