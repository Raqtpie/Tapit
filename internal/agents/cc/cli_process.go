package cc

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

type launchSpec struct {
	Session     string `json:"session"`
	Instance    string `json:"instance"`
	Probe       bool   `json:"probe,omitempty"`
	Interrupted string `json:"interrupted,omitempty"`
}
type cliRun struct {
	started, used time.Time
	closed, first bool
	spec          launchSpec
	project       string
	cancel        context.CancelFunc
	done          chan struct{}
	catalog       chan []session.Model
	inputMu       sync.Mutex // owns all stdin writes and the closing transition
	input         io.WriteCloser
	denyOnce      sync.Once
	denials       chan string
	control       cliControl
	interrupted   os.FileInfo
}

// Called under b.mu. Even a stale Mod kept alive by an earlier worker is
// not permitted to announce sessions or update a newly launched worker.
func (b *bridge) validChild(e event) bool {
	r := b.cli.running[e.ID]
	return r != nil && r.spec.Session == e.SID && r.spec.Instance == e.Launch && r.project == e.Project && b.isCLIBound(e.ID)
}
func (b *bridge) launch(ctx context.Context, p project, info session.Info, probe, resume bool) (*cliRun, error) {
	if ctx.Err() != nil || !isCLI(info.ID) || !b.cliValid(p) || info.Project != p.ID {
		return nil, errInactive
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errInactive
	}
	proc, cancel := context.WithCancel(context.Background())
	spec := launchSpec{Session: info.ID[4:], Instance: uuid.NewString(), Probe: probe}
	r := &cliRun{started: time.Now(), used: time.Now(), first: !probe && !resume, spec: spec, project: p.ID, cancel: cancel, done: make(chan struct{}), catalog: make(chan []session.Model, 1)}
	if resume && b.cfg.CLITools {
		r.interrupted, err = b.cliMarker(info.ID, false)
		if err != nil {
			cancel()
			return nil, errInactive
		}
		if r.interrupted != nil {
			spec.Interrupted = uuid.NewString()
			r.spec = spec
		}
	}
	b.mu.Lock()
	saved, known := b.cli.saved[info.ID]
	if b.stopped || len(b.cli.running) >= 8 || b.cli.running[info.ID] != nil || known != resume || known && saved.Project != p.ID {
		b.mu.Unlock()
		cancel()
		return nil, errInactive
	}
	b.cli.running[info.ID] = r
	if !probe && !resume {
		b.cli.saved[info.ID] = info
	}
	b.mu.Unlock()
	dir, err := os.MkdirTemp("", "tapit-cc-worker-")
	created, _ := os.Lstat(dir)
	clean := func() {
		cancel()
		if now, e := os.Lstat(dir); e == nil && created != nil && now.IsDir() && os.SameFile(created, now) {
			_ = os.RemoveAll(dir)
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.cli.running[info.ID] == r {
			delete(b.cli.running, info.ID)
			if e := b.engines[info.ID]; e != nil {
				e.clear()
				delete(b.engines, info.ID)
			}
			if b.created[info.ID] == "" {
				b.forgetCLI(info.ID)
			}
		}
		close(r.done)
	}
	if err != nil || created == nil || !created.IsDir() {
		clean()
		return nil, errInactive
	}
	// No inherited API keys, provider URLs, account data or Desktop handles.
	// Claude Code loads its own user settings (including any user hooks).
	// No project or user MCP servers. Tools require a separate local grant.
	opt := settings{Socket: b.cfg.Socket, Projects: []project{p}, Launch: &spec}
	tools := b.cliTools(p, &opt)
	if err = stage(dir, opt, p); err != nil {
		clean()
		return nil, errInactive
	}
	flags := []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--strict-mcp-config", "--setting-sources", "user", "--disable-slash-commands", "--tools", tools, "--plugin-dir", filepath.Join(dir, "tapit-cc")}
	if !probe {
		flags = append(flags, "--permission-prompt-tool", "stdio")
	}
	if probe {
		flags = append(flags, "--no-session-persistence")
	}
	if resume {
		flags = append(flags, "--resume", spec.Session)
	} else {
		flags = append(flags, "--session-id", spec.Session)
		if !probe {
			// A short display name for native /resume. Never expose the prompt in argv.
			flags = append(flags, "--name", "Tapit "+info.ID[len(info.ID)-6:])
		}
	}
	if info.Model != "" {
		flags = append(flags, "--model", info.Model)
	}
	if info.Effort != "" {
		flags = append(flags, "--effort", info.Effort)
	}
	cmd := cliCommand(proc, b.cfg.CLIPath, flags...)
	if !probe {
		cmd.Stdout = &cliStream{b: b, id: info.ID, r: r}
		cmd.WaitDelay = 2 * time.Second
	}
	cmd.Dir = p.Path
	cmd.Env = cliEnvironment(home, b.cfg.CLIPath)
	// StdinPipe lets Cmd.Wait close its writer concurrently with a reply.
	// Own both ends until Start, then keep only the serialized writer.
	reader, writer, err := os.Pipe()
	if err != nil {
		clean()
		return nil, errInactive
	}
	cmd.Stdin, r.input = reader, writer
	stopGroup, err := startCLIProcess(cmd)
	_ = reader.Close()
	if err != nil {
		r.closeInput()
		clean()
		return nil, errInactive
	}
	go func() {
		_ = cmd.Wait()
		stopGroup()
		r.closeInput()
		clean()
	}()
	if !probe {
		go b.watchCLI(proc, info.ID, r)
	}
	return r, nil
}

// Called under the bridge lock, only during shutdown. The Mod may already
// expose the final message while the CLI is still flushing its transcript.
// EOF lets an idle child finish naturally. Never wait on stdin under b.mu.
func (r *cliRun) finishCompleted(e *engine) bool {
	if e == nil || r.first || r.closed || r.spec.Probe || r.control.pending != nil ||
		e.current.State != "completed" || e.job != nil || e.ask != nil || e.hasQuestion() {
		return false
	}
	r.closed = true
	go func() {
		timeout := time.AfterFunc(1500*time.Millisecond, r.cancel)
		r.closeInput()
		<-r.done
		timeout.Stop()
	}()
	return true
}

func (r *cliRun) closeInput() {
	r.inputMu.Lock()
	defer r.inputMu.Unlock()
	if r.input != nil {
		_ = r.input.Close()
		r.input = nil
	}
}

// One complete stream-json line per write. The budget includes waiting for a
// previous reply. On pipes without deadline support, cancelling the worker
// closes the other end. Never replay an ambiguous partial frame.
func (r *cliRun) writeInput(ctx context.Context, line []byte) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, r.cancel)
	defer stop()
	r.inputMu.Lock()
	defer r.inputMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r.input == nil {
		return 0, io.ErrClosedPipe
	}
	if pipe, ok := r.input.(*os.File); ok {
		deadline, _ := ctx.Deadline()
		_ = pipe.SetWriteDeadline(deadline)
	}
	n, err := r.input.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// After a partial frame no later reply may complete the broken line.
		_ = r.input.Close()
		r.input = nil
		r.cancel()
	}
	return n, err
}
func (b *bridge) forgetCLI(id string) {
	delete(b.cli.saved, id)
	delete(b.index, id)
	b.order = slices.DeleteFunc(b.order, func(v string) bool { return v == id })
}
func (b *bridge) readyCLI(ctx context.Context, id string, r *cliRun, info session.Info) bool {
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.done:
			return false
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
		b.mu.Lock()
		e := b.live(id)
		ready := e != nil && b.cli.running[id] == r && e.sid == r.spec.Session
		match := ready && e.allows(info.Model, info.Effort) && matchesCLI(info.Model, e.selection.Model)
		b.mu.Unlock()
		if ready {
			return match
		}
	}
}

// isCLIBound runs with b.mu held. A process is valid only for the original
// launch and directory. A new folder at the same path isn't the same grant.
func (b *bridge) isCLIBound(id string) bool {
	r := b.cli.running[id]
	if r == nil || r.closed {
		return false
	}
	p, ok := b.cliProject(r.project)
	st, err := os.Lstat(filepath.Join(filepath.Dir(b.cfg.Socket), "enabled"))
	dir, dirErr := os.Lstat(p.Path)
	if !ok || err != nil || b.cli.registration == nil || !os.SameFile(st, b.cli.registration) || dirErr != nil || !dir.IsDir() || fileID(dir) != p.CLIIdentity {
		r.closed = true
		r.cancel()
		return false
	}
	return true
}

func (b *bridge) watchCLI(ctx context.Context, id string, r *cliRun) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		b.mu.Lock()
		if b.cli.running[id] != r || !b.isCLIBound(id) {
			b.mu.Unlock()
			return
		}
		e := b.engines[id]
		idle := e == nil || e.job == nil && e.current.State != "running" && !e.hasQuestion()
		stale := e == nil || time.Since(e.seen) > 15*time.Second
		if stale && time.Since(r.started) > 20*time.Second || r.first && time.Since(r.started) > 45*time.Second || idle && time.Since(r.used) > 5*time.Minute {
			r.closed = true
			r.cancel()
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
	}
}

func matchesCLI(wanted, actual string) bool {
	if wanted == "" || wanted == actual {
		return true
	}
	if strings.HasSuffix(wanted, "[1m]") != strings.HasSuffix(actual, "[1m]") {
		return false
	}
	alias := strings.TrimSuffix(wanted, "[1m]")
	return slices.Contains([]string{"sonnet", "haiku", "opus", "fable"}, alias) && fixedModel.MatchString(actual) && firstFamily(actual) == alias
}
