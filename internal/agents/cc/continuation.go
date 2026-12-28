package cc

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Only a negative fact survives a daemon restart. Both a refusal and an
// attempted continuation leave the same opaque marker. A marker never
// authorizes a new message, tool call, or decision.
var continuationFile = regexp.MustCompile(`^\.continuation-[0-9a-f]{64}(\.new)?$`)

// Only remove our own fixed-size digest or an interrupted empty write.
func removeContinuation(root *os.Root, name string) error {
	st, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || !safeHint(st) ||
		(st.Size() != sha256.Size && !(strings.HasSuffix(name, ".new") && st.Size() == 0)) {
		return errInactive
	}
	return root.Remove(name)
}

// Called under b.mu at handoff, after the last heartbeat. A queued request
// cancelled before this point has not consumed the opportunity to continue.
func (b *bridge) consumeContinuation(e *engine, v event) bool {
	if !e.canContinue(e.job.TID) {
		return false
	}
	if isCLI(v.ID) {
		// CLI restores use the separate CLI interruption marker below the poll.
		e.current.ApprovalExpired = false
		e.current.ExpiredCall = ""
		return true
	}
	t := v.Turn
	if t != nil && t.TID == e.current.TID && t.ContinuationBlocked {
		b.blockContinuation(v.ID, e)
		return false
	}
	if t == nil || t.TID != e.current.TID || t.State != e.current.State ||
		v.NativePending || v.PendingCall != "" || v.Question != nil ||
		t.ApprovalExpired != e.current.ApprovalExpired || t.ExpiredCall != e.current.ExpiredCall {
		return false
	}
	return b.blockContinuation(v.ID, e)
}

func (b *bridge) continuationName(id string) string {
	return fmt.Sprintf(".continuation-%x", sha256.Sum256([]byte(b.cfg.Socket+"\x00"+id)))
}

// No marker or a marker belonging to another turn means there is no
// known refusal for this turn. A damaged marker cannot authorize a retry.
func checkContinuation(root *os.Root, name string, turnID [sha256.Size]byte) error {
	f, err := openSource(root, name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !safeHint(st) || st.Size() != sha256.Size {
		return errInactive
	}
	var last [sha256.Size]byte
	if _, err = io.ReadFull(f, last[:]); err != nil || last == turnID {
		return errInactive
	}
	return nil
}

// A restarted daemon may learn the terminal state for the first time
// through either /poll or /end. Reconcile once, not on every phone read.
func (b *bridge) restoreContinuation(v *event) bool {
	t := v.Turn
	if t == nil || t.State != "cancelled" || t.ContinuationBlocked || t.TID == "" ||
		b.cfg.Socket == "" || !localID.MatchString(v.ID) {
		return true
	}
	e := b.engines[v.ID]
	if e != nil && e.sid == v.SID && e.current.TID != "" {
		return true
	}
	report := *t
	b.mu.Unlock()
	err := withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		return checkContinuation(root, b.continuationName(v.ID), sha256.Sum256([]byte(report.TID)))
	})
	b.mu.Lock()
	if b.engines[v.ID] != e || e != nil && e.sid == v.SID && e.current.TID != "" {
		return false
	}
	report.ContinuationBlocked = err != nil
	v.Turn = &report
	return true
}

// Called under b.mu. Even a lost acknowledgement must not send a second
// message on another device. Retain only the last turn digest per chat.
func (b *bridge) blockContinuation(id string, e *engine) bool {
	if e.current.ContinuationBlocked || e.current.TID == "" || !localID.MatchString(id) {
		return false
	}
	e.current.ContinuationBlocked = true
	e.current.ApprovalExpired = false
	e.current.ExpiredCall = ""
	// Reserve this exact turn before releasing the state lock. A second
	// poll or device can neither take the job nor replay its continuation.
	reserved, epoch := e.current, e.startEpoch
	b.mu.Unlock()
	err := b.persistContinuation(id, reserved.TID)
	b.mu.Lock()
	return err == nil && b.live(id) == e && e.startEpoch == epoch && e.current == reserved
}

func (b *bridge) persistContinuation(id, tid string) error {
	name := b.continuationName(id)
	turnID := sha256.Sum256([]byte(tid))
	return withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		if err := checkContinuation(root, name, turnID); err != nil {
			return err
		}
		tmp := name + ".new"
		if err := removeContinuation(root, tmp); err != nil {
			return err
		}
		f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer root.Remove(tmp)
		if _, err = f.Write(turnID[:]); err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		return root.Rename(tmp, name)
	})
}

func (e *engine) update(t turn) {
	if t.TID == "" {
		return
	}
	switch t.State {
	case "running", "completed", "failed", "cancelled":
	default:
		return
	}
	// Replayed events cannot undo a decision or re-arm a dispatched request.
	if e.current.TID == t.TID && e.current.ContinuationBlocked {
		t.ContinuationBlocked = true
	}
	if t.ContinuationBlocked {
		t.ApprovalExpired = false
	}
	if t.ApprovalExpired {
		a := e.ask
		pending := a != nil && a.recovery != nil && a.recovery.armed && !a.recovery.consumed &&
			a.req.CallID == t.ExpiredCall && a.req.TurnID == t.TID
		replayed := e.current.ApprovalExpired && e.current.TID == t.TID && e.current.ExpiredCall == t.ExpiredCall
		t.ApprovalExpired = t.State == "completed" && t.ExpiredCall != "" && (pending || replayed)
	}
	if !t.ApprovalExpired {
		t.ExpiredCall = ""
	}
	if e.current.TID != t.TID || t.State != "running" {
		e.desktopWait = desktopWaitState{}
		e.reject()
		e.question = nil
	}
	if t.State == "running" {
		e.clearPlanExit()
		e.mode.ticket = ""
		e.modelTicket = ""
	}
	if e.current.TID != t.TID {
		e.replyText = replyText{}
	}
	e.current = t
}
func (e *engine) canContinue(tid string) bool {
	return tid != "" && tid != "idle" && tid == e.current.TID && !e.current.ContinuationBlocked &&
		e.ask == nil && e.question == nil && (!e.current.Snapshot || e.finalized) &&
		(e.current.State == "cancelled" ||
			e.current.State == "completed" && e.current.ApprovalExpired && e.current.ExpiredCall != "")
}
