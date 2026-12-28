package cc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"tapit/protocol/session"
)

// Hints come only from completed, main-loop start_session responses. The
// public task reference never carries an executable prompt, path or tool ID.
type taskReport struct {
	Step                    int
	ID, Call, Title, Prompt string
	Start, Dismiss          bool
}

type taskReceipt struct {
	ID     string `json:"id"`
	Call   string `json:"call"`
	Action string `json:"action"`
	Child  string `json:"child,omitempty"`
}

type taskSource struct {
	id, sid, project, epoch, root, identity string
}

type taskOffer struct {
	source               taskSource
	task, call           string
	start, dismiss, here bool
	expires              int64
}

type taskDispatch struct {
	query    session.Task
	offer    taskOffer
	deadline time.Time
	done     <-chan struct{}
	armed    bool
}

var proposedTaskID = regexp.MustCompile("^task_[0-9a-f]{8}$")
var proposedTaskCall = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,256}$")

func (b *bridge) taskSource(id string, e *engine) (taskSource, bool) {
	if checkDesktopHost() != nil || e == nil || !localID.MatchString(id) || !planHookUUID(e.sid) ||
		b.live(id) != e || e.startEpoch == "" || b.managing[id] != nil {
		return taskSource{}, false
	}
	root, ok := b.desktopRoot(id, e.project)
	if !ok {
		return taskSource{}, false
	}
	s := taskSource{id, e.sid, e.project, e.startEpoch, root, hintIdentity(project{Path: root})}
	return s, s.identity != "" && (e.observations.rootID == "" || e.observations.rootID == s.identity)
}

// Bind the exact host record, including edits to fields not displayed on
// the phone, and the original tool use. No task or transcript is persisted.
func (s taskSource) ref(call string, native desktopSuggestion) string {
	raw, _ := json.Marshal([]string{s.id, s.sid, s.project, s.epoch, s.identity, call, native.ID, native.digest})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (o taskOffer) key() string { return o.source.id + "/" + o.task }
func (o taskOffer) allows(action string) bool {
	return action == "start" && o.start || action == "here" && o.here || action == "dismiss" && o.dismiss
}

func (b *bridge) attachSuggested(ctx context.Context, page *session.Page, v event) {
	if v.ID != page.SessionID || len(v.TaskReports) > 50*session.MaxSuggestedTasks || ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	e := b.live(v.ID)
	source, ok := b.taskSource(v.ID, e)
	b.mu.Unlock()
	if !ok || source.sid != v.SID || source.project != v.Project {
		return
	}
	active := activeDesktopSuggestions(ctx, source)
	if len(active) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if now, valid := b.taskSource(v.ID, e); !valid || now != source || ctx.Err() != nil {
		return
	}
	idle := managementIdle(e) && e.job == nil
	for ref, offer := range e.taskOffers {
		if item, ok := active[offer.task]; !ok || source.ref(offer.call, item) != ref {
			delete(e.taskOffers, ref)
		}
	}
	ids, calls := map[string]int{}, map[string]int{}
	for _, r := range v.TaskReports {
		ids[r.ID]++
		calls[r.Call]++
	}
	for i := range page.Entries {
		entry := &page.Entries[i]
		if entry.Role != "assistant" {
			continue
		}
		var progress session.Progress
		if entry.Progress != nil {
			progress = *entry.Progress
		}
		for _, r := range v.TaskReports {
			if r.Step != entry.Step || ids[r.ID] != 1 || calls[r.Call] != 1 || !proposedTaskCall.MatchString(r.Call) {
				continue
			}
			row, found := active[r.ID]
			if !found || row.Title != r.Title || row.Tldr != r.Prompt {
				continue
			}
			ref := source.ref(r.Call, row)
			o := taskOffer{source: source, task: r.ID, call: r.Call, expires: row.ExpiresAt}
			if time.Now().UnixMilli() >= o.expires || b.taskClaims[o.key()] != 0 {
				continue
			}
			task := session.SuggestedTask{ID: ref, Title: row.Title, Prompt: row.Tldr}
			if idle {
				o.start = b.cfg.Create && r.Start
				o.dismiss = r.Dismiss
				o.here = r.Dismiss && !strings.ContainsAny(row.Tldr[:1], "!/<")
				for _, action := range []string{"here", "start", "dismiss"} {
					if o.allows(action) {
						task.Actions = append(task.Actions, action)
					}
				}
			}
			if !task.Valid() || len(progress.Tasks) >= session.MaxSuggestedTasks {
				continue
			}
			progress.Tasks = append(progress.Tasks, task)
			// Reserve room for a normal assistant entry in the local 60 KiB
			// history page. Never shorten a task the user could accept.
			if buf, _ := json.Marshal(progress); len(buf) > 48<<10 {
				progress.Tasks = progress.Tasks[:len(progress.Tasks)-1]
				continue
			}
			if e.taskOffers == nil {
				e.taskOffers = make(map[string]taskOffer)
			}
			e.taskOffers[ref] = o
		}
		if len(progress.Tasks) > 0 {
			entry.Progress = &progress
		}
	}
}

func (b *bridge) Task(ctx context.Context, q session.Task) error {
	if !q.Valid() || !localID.MatchString(q.SessionID) {
		return errInactive
	}
	_, err := b.call(ctx, q.SessionID, command{Op: "task", suggested: &taskDispatch{query: q}})
	return err
}

func (b *bridge) reserveSuggested(ctx context.Context, e *engine, id string, c *command) bool {
	t := c.suggested
	if t == nil || !managementIdle(e) || e.job != nil || ctx.Err() != nil || !t.query.Valid() || t.query.SessionID != id {
		return false
	}
	o, ok := e.taskOffers[t.query.ID]
	if !ok || !o.allows(t.query.Action) {
		return false
	}
	t.offer, t.deadline, t.done = o, time.Now().Add(commandTimeout), ctx.Done()
	c.Task = &taskReceipt{ID: o.task, Call: o.call, Action: t.query.Action}
	c.ID, c.SID = id, e.sid
	return b.currentSuggested(e, c)
}

func (b *bridge) currentSuggested(e *engine, c *command) bool {
	t := c.suggested
	if t == nil || t.armed || !managementIdle(e) || time.Now().After(t.deadline) ||
		t.offer.expires <= time.Now().UnixMilli() || e.taskOffers[t.query.ID] != t.offer ||
		b.taskClaims[t.offer.key()] != 0 || t.query.Action == "start" && !b.cfg.Create {
		return false
	}
	select {
	case <-t.done:
		return false
	default:
	}
	s, ok := b.taskSource(c.ID, e)
	return ok && s == t.offer.source
}

// The Mod has just re-read the source session, its native tool and policy.
// Re-open the desktop queue outside the bridge lock immediately before the
// only mutation. An uncertain receipt must not allow an automatic replay.
func (b *bridge) armSuggested(e *engine, v event) any {
	c := e.job
	if c == nil || c.Op != "task" || !c.taken || v.Key != c.Key || v.TaskReceipt == nil || c.Task == nil ||
		*v.TaskReceipt != *c.Task || !b.currentSuggested(e, c) {
		return nil
	}
	o := c.suggested.offer
	b.mu.Unlock()
	ctx, cancel := context.WithDeadline(context.Background(), c.suggested.deadline)
	row, ok := activeDesktopSuggestions(ctx, o.source)[o.task]
	cancel()
	b.mu.Lock()
	if e.job != c || !ok || len(v.TaskReports) != 1 || o.source.ref(o.call, row) != c.suggested.query.ID || !b.currentSuggested(e, c) {
		return nil
	}
	if report := v.TaskReports[0]; report.ID != o.task || report.Call != o.call || report.Title != row.Title || report.Prompt != row.Tldr {
		return nil
	}
	if b.taskClaims == nil {
		b.taskClaims = make(map[string]int64)
	}
	now := time.Now().UnixMilli()
	for key, end := range b.taskClaims {
		if end <= now {
			delete(b.taskClaims, key)
		}
	}
	b.taskClaims[o.key()] = o.expires
	c.suggested.armed = true
	delete(e.taskOffers, c.suggested.query.ID)
	return map[string]bool{"armed": true}
}

func matchedTaskReceipt(c *command, v event) bool {
	if c.suggested == nil || !c.suggested.armed || c.Task == nil || v.TaskReceipt == nil {
		return false
	}
	actual := *v.TaskReceipt
	id := actual.Child
	actual.Child = ""
	if actual != *c.Task {
		return false
	}
	if actual.Action == "start" {
		return localID.MatchString(id) && id != c.ID
	}
	return id == "" && slices.Contains([]string{"here", "dismiss"}, actual.Action)
}
