package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"tapit/internal/localipc"
	"tapit/internal/release"
)

type object = map[string]any
type packet struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}
type pendingCall struct {
	reply chan packet
	mark  func()
}
type client struct {
	cfg        settings
	instance   string
	management bool
	serverHome string // Server-reported base for validating Desktop-generated workspace roots.
	file       os.FileInfo
	ws         *websocket.Conn
	done       chan struct{}

	mu            sync.Mutex
	usageSource   string
	requests      map[string]pendingCall
	states        map[string]*state
	worktrees     map[string]worktreeBinding
	relations     map[string]project // untrusted navigation hints, revalidated on every target lookup
	commandNonces map[string]string  // one outstanding slash menu per thread

	// Serialize paired devices only when operating on the same thread.
	sessions sessionLocks
}

func socket(name string) (os.FileInfo, error) {
	info, err := localipc.PrivateSocket(name)
	if err != nil {
		return nil, errors.New("expected a private shared Codex Unix socket")
	}
	return info, nil
}
func (c *client) connected() bool {
	select {
	case <-c.done:
		return false
	default:
	}
	f, err := socket(c.cfg.Socket)
	return err == nil && os.SameFile(f, c.file) && (c.cfg.attached == nil || c.cfg.attached())
}
func dial(ctx context.Context, s settings) (*client, error) {
	return dialSocket(ctx, s, localipc.DialContext)
}
func dialSocket(ctx context.Context, s settings, open func(context.Context, string) (net.Conn, error)) (*client, error) {
	info, err := socket(s.Socket)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return open(ctx, s.Socket)
	}}
	httpClient := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/rpc", &websocket.DialOptions{HTTPClient: httpClient})
	if err != nil {
		return nil, errUnavailable
	}
	conn.SetReadLimit(16 << 20)
	c := &client{instance: uuid.NewString(), cfg: s, file: info, ws: conn, done: make(chan struct{}), requests: map[string]pendingCall{}, states: map[string]*state{}}
	c.worktrees = s.loadWorktrees()
	go c.receive()
	init := object{"clientInfo": object{"name": "tapit", "title": "Tapit", "version": release.Version}, "capabilities": object{"experimentalApi": true}}
	var hello struct{ CodexHome, UserAgent string }
	if c.call(ctx, "initialize", init, &hello) != nil || c.write(ctx, object{"method": "initialized"}) != nil || !c.connected() {
		c.shutdown()
		return nil, errUnavailable
	}
	c.serverHome = hello.CodexHome
	c.management = supportsManagement(hello.UserAgent)
	return c, nil
}
func (c *client) shutdown() { _ = c.ws.CloseNow() }
func (c *client) write(ctx context.Context, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return errUnavailable
	}
	t, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	if c.ws.Write(t, websocket.MessageText, data) != nil {
		return errUnavailable
	}
	return nil
}
func (c *client) call(ctx context.Context, method string, params any, out any) error {
	return c.callMarked(ctx, method, params, out, nil)
}

// mark records the stream position at the exact wire boundary of a reply.
// It runs under c.mu and must not decode the reply, block or do I/O.
func (c *client) callMarked(ctx context.Context, method string, params any, out any, mark func()) error {
	if !c.connected() {
		return errUnavailable
	}
	if c.cfg.Managed {
		switch method {
		case "thread/start", "thread/resume", "thread/settings/update", "turn/start", "turn/steer", "thread/name/set", "thread/archive", "thread/delete",
			"thread/compact/start", "review/start":
			unlock, err := lockDispatch(c.cfg.Socket)
			if err != nil {
				return errUnavailable
			}
			defer unlock()
		}
	}
	// A follow can be superseded while checking membership. Preserve
	// cancellation only for catalog reads, separately from host failures.
	catalog := method == "project/list" || method == "thread/list"
	if catalog && ctx.Err() != nil {
		return ctx.Err()
	}
	id := uuid.NewString()
	reply := make(chan packet, 1)
	c.mu.Lock()
	c.requests[id] = pendingCall{reply: reply, mark: mark}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.requests, id); c.mu.Unlock() }()
	t, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	writeCtx := t
	if method == usageMethod {
		// Canceling a WebSocket write closes the shared connection. Let
		// an ongoing quota write finish under c.write's own timeout.
		if err := ctx.Err(); err != nil {
			return err
		}
		writeCtx = context.WithoutCancel(ctx)
	}
	if err := c.write(writeCtx, object{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case <-t.Done():
		if catalog && ctx.Err() != nil {
			return ctx.Err()
		}
		return errUnavailable
	case <-c.done:
		return errUnavailable
	case p := <-reply:
		if len(p.Error) > 0 || len(p.Result) == 0 || (out != nil && json.Unmarshal(p.Result, out) != nil) {
			return errUnavailable
		}
		return nil
	}
}
func (c *client) receive() {
	defer close(c.done)
	defer c.ws.CloseNow()
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			return
		}
		var p packet
		if json.Unmarshal(data, &p) != nil {
			continue
		}
		if p.Method != "" {
			if work := c.event(p); work != nil {
				go work()
			}
			continue
		}
		var id string
		if json.Unmarshal(p.ID, &id) != nil {
			continue
		}
		c.mu.Lock()
		if req, ok := c.requests[id]; ok {
			delete(c.requests, id)
			if req.mark != nil {
				req.mark()
			}
			req.reply <- p
		}
		c.mu.Unlock()
	}
}
