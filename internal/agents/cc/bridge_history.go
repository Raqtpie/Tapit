package cc

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

// One read per engine can run alongside an independent write. Readers
// wait on release only: neither a Page nor its device-specific projection
// is cached or shared between callers.
type historySlot struct {
	command
	images   historyImages
	released chan struct{}
}

func (e *engine) releaseHistory(r *historySlot) {
	if e.history == r {
		e.history = nil
		close(r.released)
	}
}

func (e *engine) invalidateHistory() {
	if r := e.history; r != nil {
		r.reply <- event{}
		e.releaseHistory(r)
	}
}

func (b *bridge) MayReadFile(ctx context.Context, sid, path string) bool {
	v, err := b.queryTranscript(ctx, session.History{SessionID: sid}, path)
	return err == nil && v.OK && v.Path == path
}

func (b *bridge) queryTranscript(ctx context.Context, q session.History, path string) (event, error) {
	cmd := command{Op: "history", Process: q.IncludeProcess, SteerPosition: q.IncludeSteerPosition, InputImages: true, Limit: q.Limit, Before: q.Before}
	if path != "" {
		cmd = command{Op: "fileAccess", Text: path}
	}
	return b.queryRead(ctx, q.SessionID, "", cmd)
}

// queryRead is the per-engine read slot. Never wake a session or take the write
// slot for a read. Bind both registration and project before queuing it.
func (b *bridge) queryRead(ctx context.Context, sessionID, projectID string, cmd command) (event, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(sessionID)
	if e == nil || (projectID != "" && e.project != projectID) || ctx.Err() != nil {
		return event{}, errInactive
	}
	sid, project, epoch, pid := e.sid, e.project, e.startEpoch, e.native.pid
	current := func() bool {
		return ctx.Err() == nil && b.live(sessionID) == e && e.sid == sid &&
			e.project == project && e.startEpoch == epoch && e.native.pid == pid
	}
	for e.history != nil {
		released := e.history.released
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-released:
		}
		b.mu.Lock()
		if !current() {
			return event{}, errInactive
		}
	}
	if run := b.cli.running[sessionID]; run != nil {
		run.used = time.Now()
	}
	cmd.ID, cmd.SID, cmd.Key = sessionID, sid, uuid.NewString()
	cmd.reply = make(chan event, 1)
	r := &historySlot{command: cmd, released: make(chan struct{})}
	e.history = r
	b.mu.Unlock()
	var result event
	select {
	case <-ctx.Done():
	case result = <-r.reply:
	}
	b.mu.Lock()
	e.releaseHistory(r)
	if !result.OK || result.Key != r.Key || !current() {
		return event{}, errInactive
	}
	return result, nil
}

func (b *bridge) History(ctx context.Context, q session.History) (session.Page, error) {
	if ctx.Err() != nil || !q.Valid() {
		return session.Page{}, errInactive
	}
	if err := b.wake(ctx, q.SessionID, q.Wake && q.Before == 0); err != nil {
		return session.Page{}, err
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4800*time.Millisecond)
		defer cancel()
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	v, err := b.queryTranscript(ctx, q, "")
	if err != nil || v.Page == nil || v.Page.SessionID != q.SessionID {
		return session.Page{}, errInactive
	}
	page := *v.Page
	// The Mod supplies correlation hints only. Native queue membership
	// and currently permitted actions are checked below on this computer.
	for _, entry := range page.Entries {
		if entry.Process != nil && !q.IncludeProcess || entry.Steer != nil && !q.IncludeSteerPosition {
			return session.Page{}, errInactive
		}
		if entry.Progress != nil && len(entry.Progress.Tasks) != 0 {
			return session.Page{}, errInactive
		}
	}
	if len(v.historyImages) > 0 || len(v.Delivered) > 0 || len(v.Widgets) > 0 {
		page.Entries = slices.Clone(page.Entries)
		for i := range page.Entries {
			entry := &page.Entries[i]
			if entry.Role == "user" {
				entry.InputImages = v.historyImages[entry.Step]
			} else if entry.Role == "assistant" && entry.Process != nil && entry.Process.Kind == "view" {
				for _, image := range v.historyImages[entry.Step] {
					entry.Outputs = append(entry.Outputs, session.Output{Data: image.Data})
				}
			} else if entry.Role == "assistant" && !isCLI(q.SessionID) {
				for _, code := range v.Widgets[entry.Step] {
					if len(entry.Outputs) == 128 {
						break
					}
					if code != "" {
						entry.Outputs = append(entry.Outputs, session.Output{Data: []byte(code), Widget: true})
					}
				}
				for _, path := range v.Delivered[entry.Step] {
					if len(entry.DeliveredFiles) == 128 {
						break
					}
					if len(path) <= 4096 && visibleSource(path) {
						entry.DeliveredFiles = append(entry.DeliveredFiles, hostInstallPath(path))
					}
				}
			}
		}
	}
	if !page.Valid() {
		return session.Page{}, errInactive
	}
	filtered := make([]session.Entry, 0, len(page.Entries))
	for _, item := range page.Entries {
		if v, ok := visible(item); ok {
			if v.Model != "" && !safeModelID(v.Model) {
				v.Model = ""
			}
			filtered = append(filtered, v)
		}
	}
	if len(filtered) == 0 && page.More {
		// If the whole page consisted of host notices, continue before its first raw step.
		first := page.Entries[0].Step
		if first <= 0 || (q.Before > 0 && first >= q.Before) {
			return session.Page{}, errInactive
		}
		q.Before = first
		q.Wake = false
		return b.History(ctx, q)
	}
	page.Entries = filtered
	if len(v.TaskReports) > 0 {
		b.attachSuggested(ctx, &page, v)
	}
	// Keep room for the enclosing frame and Android's 64 KiB record limit.
	for len(page.Entries) > 0 {
		raw, _ := json.Marshal(page)
		if len(raw) < 60000 {
			break
		}
		if len(page.Entries) == 1 {
			entry := &page.Entries[0]
			runes := []rune(entry.Text)
			if len(runes) < 2 {
				return session.Page{}, errInactive
			}
			entry.Text = string(runes[:len(runes)/2])
			entry.Truncated = true
		} else {
			page.Entries = page.Entries[1:]
			page.More = true
		}
	}
	return page, nil
}
