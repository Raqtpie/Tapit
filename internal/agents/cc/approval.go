package cc

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/internal/platform/filelock"
	"tapit/internal/platform/fsutil"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

type challenge struct {
	nativeBinding      string
	nativeScope        nativeProposal
	nativeMode         uint64
	suspended          bool
	deciding           bool
	req                approval.Request
	done               chan struct{}
	choice             string
	path, content, old string
	target             reviewTarget
	lease              time.Time
	observed           bool
	delivered          bool
	recovery           *reviewGuard
	control            *cliPending
}

// Only the Mod holds Token across a bridge restart. A fresh approval.Ref
// is issued to phones; no choice or authority is ever read from disk.
type reviewReport struct {
	Token    string
	Received string
}

type reviewGuard struct {
	owner                                 *bridge
	token, path                           string
	marker                                os.FileInfo
	armed, consumed, confirmed, abandoned bool
	receipt                               chan struct{}
}

const pendingPrefix = ".pending-"

var pendingToken = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.[0-9a-f]{64}$`)

func (b *bridge) pendingPath(token string) string {
	return filepath.Join(filepath.Dir(b.cfg.Socket), pendingPrefix+token)
}

func withPendingDir(path string, work func(*os.Root, *os.File) error) error {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || !pendingOwner(st) {
		return errInactive
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := openSource(root, ".")
	if err != nil {
		return err
	}
	defer dir.Close()
	release, err := filelock.LockDir(dir, 200*time.Millisecond)
	if err != nil {
		return err
	}
	defer release()
	if held, err := dir.Stat(); err != nil || !os.SameFile(st, held) {
		return errInactive
	}
	return work(root, dir)
}

// A request admitted before disconnect must not publish a new marker after
// cleanup, or touch the marker directory of a replacement registration.
func (b *bridge) pendingEnabled(root *os.Root) bool {
	f, err := openSource(root, "enabled")
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	var cfg settings
	if err != nil || st.Mode() != 0600 || !singleLink(st) || !pendingOwner(st) ||
		json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&cfg) != nil || cfg.Socket != b.cfg.Socket {
		return false
	}
	return !b.cfg.hasApprovalScopes() || reflect.DeepEqual(cfg, b.cfg)
}

func markerFile(st os.FileInfo) bool {
	return st.Mode() == 0600 && st.Size() == 0 && singleLink(st) && pendingOwner(st)
}

func unlinkMarker(root *os.Root, name string, prior os.FileInfo) error {
	token, ok := strings.CutPrefix(name, pendingPrefix)
	if !ok || !pendingToken.MatchString(token) {
		return errInactive
	}
	st, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !markerFile(st) || prior != nil && !os.SameFile(st, prior) {
		return errInactive
	}
	return root.Remove(name)
}

// Ignore unrelated files. Preserve a suspicious lookalike and the install
// journal so disconnect remains retryable without deleting unknown data.
func removePending(root string) error {
	return withPendingDir(root, func(r *os.Root, dir *os.File) error {
		if _, err := r.Lstat("enabled"); !os.IsNotExist(err) {
			return errInactive
		}
		for _, name := range []string{desktopHintsFile, desktopHintsFile + ".new", desktopProjectsFile, desktopProjectsFile + ".new"} {
			if err := removeHintFile(r, name); err != nil {
				return err
			}
		}
		files, err := dir.ReadDir(-1)
		if err != nil {
			return err
		}
		for _, f := range files {
			if continuationFile.MatchString(f.Name()) {
				if err := removeContinuation(r, f.Name()); err != nil {
					return err
				}
			}
			if strings.HasPrefix(f.Name(), pendingPrefix) {
				if err := unlinkMarker(r, f.Name(), nil); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
		return nil
	})
}

func (b *bridge) discardGuard(token string, prior os.FileInfo) error {
	return withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		return unlinkMarker(root, pendingPrefix+token, prior)
	})
}

// An empty, private marker means only "this exact call had no decision".
// Bind the name to both the call and the original target, so a replacement
// directory, file or edit base cannot acquire a fresh approval on restart.
func (b *bridge) prepareGuard(v event, target reviewTarget) (*reviewGuard, error) {
	nonce, _, _ := strings.Cut(v.Review.Token, ".")
	fresh := v.Review.Token == ""
	if fresh {
		nonce = uuid.NewString()
	} else if !pendingToken.MatchString(v.Review.Token) {
		return nil, errInactive
	}
	fields := []any{nonce, b.cfg.Socket, v.Project, v.ID, v.SID, v.TID, v.Call, v.Command, v.Edit, v.Path, v.Old, v.Content,
		target.op, fileID(target.dir), target.digest}
	if v.nativeBinding != "" {
		fields = append(fields, "native", v.nativeBinding)
		if v.nativeScope != (nativeProposal{}) {
			fields = append(fields, v.nativeScope, target.policy)
		}
	}
	if fileID(target.dir) == "" {
		return nil, errInactive
	}
	if f := target.file; f != nil {
		identity, ok := fsutil.Identity(f)
		if !ok {
			return nil, errInactive
		}
		fields = append(fields, identity)
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, errInactive
	}
	token := fmt.Sprintf("%s.%x", nonce, sha256.Sum256(raw))
	if !fresh && token != v.Review.Token {
		_ = b.discardGuard(v.Review.Token, nil)
		return nil, errInactive
	}
	g := &reviewGuard{owner: b, token: token, path: b.pendingPath(token), armed: !fresh, receipt: make(chan struct{})}
	err = withPendingDir(filepath.Dir(g.path), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		name := pendingPrefix + token
		if fresh {
			f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			g.marker, err = f.Stat()
			if err = errors.Join(err, f.Close()); err != nil {
				if g.marker != nil {
					_ = unlinkMarker(root, name, g.marker)
				}
				return err
			}
		}
		info, err := root.Lstat(name)
		if err != nil || !markerFile(info) || fresh && !os.SameFile(info, g.marker) {
			return errInactive
		}
		g.marker = info
		return nil
	})
	if err != nil {
		return nil, errInactive
	}
	return g, nil
}

// The host, not the phone connection, owns a tool.check. Only that exact
// callback renews the lease, even if the engine keeps polling after it exits.
func (a *challenge) live() bool {
	now := time.Now()
	return a.req.HostManaged && a.req.ActiveAt(now.UnixMilli()) && now.Before(a.lease)
}
func (a *challenge) open() bool {
	return !a.suspended && a.choice == "" && a.live() && (a.recovery == nil || a.recovery.armed)
}
func (a *challenge) renew() { a.lease = time.Now().Add(8 * time.Second) }
func (a *challenge) finish(choice string) {
	if a.choice == "" {
		if g := a.recovery; g != nil {
			if g.owner.stopped && g.armed && a.live() {
				choice = "retry"
			} else if !g.consumed {
				g.owner.retireGuard(g)
			}
		}
		a.choice = choice
		close(a.done)
	}
}
func (e *engine) reject() {
	e.reviewGeneration++
	if e.ask != nil {
		e.ask.finish("deny")
		e.ask = nil
	}
}

// Both checks run under bridge.mu. The original native binding also includes
// the hook process, its parent and nonce, checked by matches on every echo.
func (e *engine) matchesNativeReview(a *challenge) bool {
	return e.native.pid > 1 && e.native.pending == a.req.CallID && e.native.tid == a.req.TurnID &&
		e.current.State == "running" && e.current.TID == a.req.TurnID && !e.hasQuestion() &&
		e.mode.available && e.mode.value == "default" && e.mode.version == a.nativeMode
}

func (b *bridge) suspendNativeReview(e *engine) bool {
	a := e.ask
	if a == nil || a.nativeBinding == "" || !b.nativeReviewsEnabled() || !a.req.HostManaged || a.choice != "" || a.delivered ||
		a.recovery == nil || a.recovery.owner != b || !a.recovery.armed || a.recovery.consumed ||
		a.recovery.abandoned || a.recovery.confirmed || !e.matchesNativeReview(a) {
		return false
	}
	// While the Mod is offline the original hook receives retry, which
	// deliberately cannot renew its lease. It must have been live when
	// the engine stopped being verifiable.
	if !a.lease.After(e.seen.Add(engineTTL)) {
		return false
	}
	a.suspended = true
	return true
}

// A heartbeat cannot reopen a card. Only the original hook can rejoin
// after a fresh heartbeat, with an unchanged target and pending marker.
func (b *bridge) resumeNativeReview(e *engine, v event) *challenge {
	a := e.ask
	if !a.matches(v) || a.choice != "" || a.delivered {
		return nil
	}
	ref := a.req.Ref
	b.mu.Unlock()
	valid := b.unchanged(a, v.Project)
	var marker os.FileInfo
	if valid {
		if g, err := b.prepareGuard(v, a.target); err == nil {
			marker = g.marker
		}
	}
	b.mu.Lock()
	if !b.reviewCurrent(e, a, ref) || !a.suspended || a.choice != "" || a.delivered {
		return nil
	}
	if time.Since(e.seen) <= modeTTL && marker != nil && os.SameFile(marker, a.recovery.marker) {
		a.req.InstanceID, a.req.ApprovalID = uuid.NewString(), uuid.NewString()
		a.suspended = false
		a.renew()
		return a
	}
	// Keep the closed challenge attached until the operation ends. A late
	// callback must not treat a replacement marker as a new installation.
	a.finish("deny")
	a.delivered = true
	return nil
}

var leaf = regexp.MustCompile(`^[a-zA-Z0-9][A-Za-z0-9_-]{0,63}\.(txt|md)$`)
var simpleCommand = regexp.MustCompile(`^[A-Za-z0-9_./+-]+( +[A-Za-z0-9_./:+@%,=-]+)*$`)

// Desktop owns the command. A phone can answer an exact, single-line
// PermissionRequest without parsing or reconstituting shell syntax.
// Pattern-based grants and the independent CLI keep their own checks.
func nativeCommandLine(line string) bool {
	return len(line) <= 5000 && strings.TrimSpace(line) != "" && visibleSource(line) && !strings.ContainsAny(line, "\n\t")
}

type reviewTarget struct {
	op        string
	policy    string
	dir, file os.FileInfo
	digest    [32]byte
	diff      string
}

func (b *bridge) review(projectID, path, content string, command bool) reviewTarget {
	return b.reviewInput(projectID, path, content, command, false)
}

func (b *bridge) reviewInput(projectID, path, content string, command, native bool) reviewTarget {
	root := b.cfg.WriteRoot
	if command {
		root = b.cfg.CommandRoot
	}
	p, ok := b.project(projectID)
	if !ok && b.cfg.CLITools {
		p, ok = b.cliProject(projectID)
	}
	if !ok || p.ID == session.GeneralProject || root == "" || p.Path != root {
		return reviewTarget{}
	}
	if real, err := existingDir(root); err != nil || real != root {
		return reviewTarget{}
	}
	dir, err := os.Lstat(root)
	if err != nil || !dir.IsDir() {
		return reviewTarget{}
	}
	if command {
		if path != root || !nativeCommandLine(content) || !native && !simpleCommand.MatchString(content) {
			return reviewTarget{}
		}
		return reviewTarget{op: "command", dir: dir}
	}
	return reviewWriteAt(root, path, dir)
}

func reviewWriteAt(root, path string, dir os.FileInfo) reviewTarget {
	return reviewWriteFile(root, path, dir, false)
}
func reviewWriteFile(root, path string, dir os.FileInfo, dynamic bool) reviewTarget {
	if !dynamic && !leaf.MatchString(filepath.Base(path)) {
		return reviewTarget{}
	}
	full := filepath.Join(root, filepath.Base(path))
	if path != full && !(strings.HasPrefix(root, "/private/tmp/") && path == strings.TrimPrefix(full, "/private")) {
		return reviewTarget{}
	}
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return reviewTarget{op: "create", dir: dir}
	}
	if err == nil && info.Mode().IsRegular() && singleLink(info) {
		return reviewTarget{op: "overwrite", dir: dir, file: info}
	}
	return reviewTarget{}
}
func sameReviewFile(a, b os.FileInfo) bool {
	x, ok := fsutil.Identity(a)
	y, found := fsutil.Identity(b)
	return ok && found && x == y
}

func (b *bridge) unchanged(a *challenge, projectID string) bool {
	if a.nativeScope != (nativeProposal{}) {
		target := b.scopedReview(projectID, a.path, a.old, a.content, a.nativeScope)
		if target.op == "" || target.op != a.target.op || target.policy != a.target.policy || !os.SameFile(target.dir, a.target.dir) ||
			target.digest != a.target.digest || target.diff != a.target.diff {
			return false
		}
		if target.file == nil || a.target.file == nil {
			return target.file == a.target.file
		}
		return sameReviewFile(target.file, a.target.file)
	}
	if a.target.op == "replace" {
		cur := b.reviewEdit(projectID, a.path, a.old, a.content)
		return cur.op == "replace" && os.SameFile(cur.dir, a.target.dir) && sameReviewFile(cur.file, a.target.file) &&
			cur.digest == a.target.digest && cur.diff == a.target.diff
	}
	cur := b.reviewInput(projectID, a.path, a.content, a.target.op == "command", a.nativeBinding != "")
	// Refuse changes to the selected directory or an existing destination,
	// including replacement by a different file of the same size and name.
	return cur.op != "" && cur.op == a.target.op && os.SameFile(cur.dir, a.target.dir) &&
		(cur.file == nil || sameReviewFile(cur.file, a.target.file))
}
func (a *challenge) matches(v event) bool {
	if a.nativeBinding != v.nativeBinding || a.nativeScope != v.nativeScope {
		return false
	}
	if a.recovery != nil {
		if v.Review == nil || a.recovery.token != v.Review.Token {
			return false
		}
	} else if v.Review != nil {
		return false
	}
	return a.req.SessionID == v.ID && a.req.TurnID == v.TID && a.req.CallID == v.Call &&
		a.content == v.Content && a.path == v.Path && (a.target.op == "command") == v.Command &&
		(a.target.op == "replace") == v.Edit && a.old == v.Old && a.req.HostManaged == v.HostManaged
}

func (b *bridge) challenge(v event) *challenge {
	b.mu.Lock()
	defer b.unlockReviews()
	if isCLI(v.ID) {
		return nil
	}
	return b.challengeLocked(v)
}
func (b *bridge) challengeLocked(v event) *challenge {
	e := b.live(v.ID)
	if v.Project == session.GeneralProject || b.desktopCheckout(v.ID) || !v.HostManaged || (v.Read || v.WebFetch || v.OutsideSandbox) && v.nativeBinding == "" || e == nil || e.sid != v.SID || e.project != v.Project || e.current.TID != v.TID || e.current.State != "running" || v.Call == "" || len(v.Content) > 16384 ||
		v.Edit && (v.Command || len(v.Old) > 16384) || !v.Edit && v.Old != "" ||
		e.preparingReview || v.Review != nil && (v.Review.Received != "" || b.retiring[v.Review.Token] != nil) {
		return nil
	}
	if a := e.ask; a != nil {
		if a.suspended {
			return b.resumeNativeReview(e, v)
		}
		if a.req.CallID == v.Call {
			if !a.matches(v) || !a.live() || a.delivered || a.recovery == nil && a.choice != "" || !b.recheckReview(e, a) ||
				a.delivered || !a.live() {
				a.finish("deny")
				a.delivered = true
				return nil
			}
			if a.recovery != nil {
				a.recovery.armed = true
			}
			a.renew()
			return a
		}
		if a.open() {
			return nil
		}
		e.reject()
	}
	// Reserve this engine only. A second callback must not create a
	// parallel pending marker while the target is being hashed.
	epoch, generation := e.startEpoch, e.reviewGeneration
	pid, mode := e.native.pid, e.mode.version
	pre, stage := e.native.pre, e.native.stage
	e.preparingReview = true
	b.mu.Unlock()
	a := b.prepareChallenge(v, mode)
	b.mu.Lock()
	e.preparingReview = false
	if a == nil {
		return nil
	}
	if b.live(v.ID) != e || e.sid != v.SID || e.project != v.Project || e.current.TID != v.TID ||
		e.current.State != "running" || e.ask != nil || e.startEpoch != epoch || e.reviewGeneration != generation ||
		v.nativeBinding != "" && (e.native.pid != pid || e.native.pre != pre || e.native.stage != stage ||
			e.native.blocked || !e.matchesNativeReview(a) || b.planEngine(v.SID) != e) {
		a.finish("deny")
		return nil
	}
	e.desktopWait = desktopWaitState{}
	e.ask = a
	return a
}

// Only immutable settings, independently synchronized discovery and the
// supplied event are used here. No engine state is accessed during I/O.
func (b *bridge) prepareChallenge(v event, modeVersion uint64) *challenge {
	var target reviewTarget
	content := v.Content
	if v.nativeScope != (nativeProposal{}) {
		if v.nativeBinding == "" || v.Review == nil || !v.HostManaged {
			return nil
		}
		target = b.scopedReview(v.Project, v.Path, v.Old, v.Content, v.nativeScope)
		if v.Edit {
			content = target.diff
		}
	} else if v.Edit {
		target = b.reviewEdit(v.Project, v.Path, v.Old, v.Content)
		content = target.diff
	} else {
		target = b.reviewInput(v.Project, v.Path, v.Content, v.Command, v.nativeBinding != "")
	}
	if target.op == "" {
		if v.Review != nil && pendingToken.MatchString(v.Review.Token) {
			_ = b.discardGuard(v.Review.Token, nil)
		}
		return nil
	}
	ref := approval.Ref{SessionID: v.ID, TurnID: v.TID, InstanceID: uuid.NewString(), ApprovalID: uuid.NewString(), CallID: v.Call}
	a := &challenge{req: approval.Request{Ref: ref, HostManaged: true}, done: make(chan struct{}),
		path: v.Path, content: v.Content, old: v.Old, target: target, nativeScope: v.nativeScope}
	d, ok := a.reviewDetails(content)
	if !ok {
		return nil
	}
	a.req.Details = d
	if v.Review != nil {
		guard, err := b.prepareGuard(v, target)
		if err != nil {
			return nil
		}
		a.recovery = guard
		a.nativeBinding = v.nativeBinding
		if v.nativeBinding != "" {
			a.nativeMode = modeVersion
		}
	}
	a.renew()
	return a
}
