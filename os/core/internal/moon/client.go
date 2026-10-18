// Package moon is a Moonraker JSON-RPC websocket client that identifies as an agent.
// It reconnects forever with backoff, answers requests Moonraker relays to the agent
// (server.extensions.request and Klipper remote method calls), and passes notifications on.
package moon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Error is a JSON-RPC error. Handlers return it to pick the code the caller sees.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("%d: %s", e.Code, e.Message) }

// Errf builds an *Error.
func Errf(code int, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// ErrNotConnected is returned by Call while the websocket is down.
var ErrNotConnected = errors.New("moonraker not connected")

// Handler serves one agent method. params is the raw "params" value (may be null).
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

type Options struct {
	URL          string
	APIKey       string
	Name         string
	Version      string
	ProjectURL   string
	ReconnectMax time.Duration
	Log          *log.Logger
	// OnConnect runs after identify and method registration, in its own goroutine.
	OnConnect func(ctx context.Context)
	// OnNotify gets every notification that is not a registered method.
	OnNotify func(method string, params json.RawMessage)
	// OnDisconnect runs after the socket drops.
	OnDisconnect func()
}

type Client struct {
	opt      Options
	log      *log.Logger
	handlers map[string]Handler

	mu      sync.Mutex // guards conn writes and pending
	conn    *websocket.Conn
	pending map[int64]chan rpcMsg
	nextID  atomic.Int64
	up      atomic.Bool
	// remote is true when Moonraker accepted connection.register_remote_method. Only the
	// Klipper hook needs it; agent calls through server.extensions.request work without it.
	remote atomic.Bool
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func New(opt Options) *Client {
	if opt.Log == nil {
		opt.Log = log.Default()
	}
	if opt.ReconnectMax <= 0 {
		opt.ReconnectMax = 30 * time.Second
	}
	return &Client{opt: opt, log: opt.Log, handlers: map[string]Handler{}, pending: map[int64]chan rpcMsg{}}
}

// Handle registers an agent method. Call before Run.
func (c *Client) Handle(name string, h Handler) { c.handlers[name] = h }

// Methods lists the registered method names.
func (c *Client) Methods() []string {
	out := make([]string, 0, len(c.handlers))
	for k := range c.handlers {
		out = append(out, k)
	}
	return out
}

// Connected reports whether the websocket is up and identified.
func (c *Client) Connected() bool { return c.up.Load() }

// Run connects and serves until ctx ends. Reconnects with backoff 1 s doubling to ReconnectMax.
func (c *Client) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		c.log.Printf("moonraker: %v, reconnect in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > c.opt.ReconnectMax {
			backoff = c.opt.ReconnectMax
		}
	}
}

func (c *Client) session(ctx context.Context) error {
	hdr := http.Header{}
	if c.opt.APIKey != "" {
		hdr.Set("X-Api-Key", c.opt.APIKey)
	}
	d := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := d.DialContext(ctx, c.opt.URL, hdr)
	if err != nil {
		return err
	}
	conn.SetReadLimit(16 << 20)
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	readErr := make(chan error, 1)
	go func() { readErr <- c.readLoop(sctx, conn) }()
	go func() {
		<-sctx.Done()
		conn.Close()
	}()

	if err := c.handshake(sctx); err != nil {
		cancel()
		<-readErr
		c.drop()
		return fmt.Errorf("identify: %w", err)
	}
	c.up.Store(true)
	c.log.Printf("moonraker: connected as agent %s", c.opt.Name)
	if c.opt.OnConnect != nil {
		go c.opt.OnConnect(sctx)
	}
	err = <-readErr
	c.drop()
	return err
}

func (c *Client) drop() {
	c.up.Store(false)
	c.remote.Store(false)
	c.mu.Lock()
	if c.conn != nil {
		c.conn.Close()
	}
	c.conn = nil
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if c.opt.OnDisconnect != nil {
		c.opt.OnDisconnect()
	}
}

func (c *Client) handshake(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	params := map[string]any{
		"client_name": c.opt.Name,
		"version":     c.opt.Version,
		"type":        "agent",
		"url":         c.opt.ProjectURL,
	}
	if c.opt.APIKey != "" {
		params["api_key"] = c.opt.APIKey
	}
	if err := c.call(cctx, "server.connection.identify", params, nil, true); err != nil {
		return err
	}
	// Registration is optional. The stock K2 Moonraker has the extensions component (agent
	// calls arrive as requests on this socket) but not connection.register_remote_method, and
	// answers -32601. Never drop the connection for it.
	c.remote.Store(false)
	for name := range c.handlers {
		if err := c.call(cctx, "connection.register_remote_method", map[string]any{"method_name": name}, nil, true); err != nil {
			c.log.Printf("moonraker: register_remote_method not available (%s: %v). Staying connected: "+
				"agent calls via server.extensions.request work, Klipper action_call_remote_method (hook) does not.", name, err)
			return nil
		}
	}
	c.remote.Store(len(c.handlers) > 0)
	return nil
}

// RemoteMethods reports whether Klipper can call the agent's methods (register_remote_method
// was accepted on this connection).
func (c *Client) RemoteMethods() bool { return c.remote.Load() }

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var m rpcMsg
		if err := json.Unmarshal(data, &m); err != nil {
			c.log.Printf("moonraker: bad message: %v", err)
			continue
		}
		switch {
		case m.Method == "" && len(m.ID) > 0:
			var id int64
			if json.Unmarshal(m.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.Method != "":
			if h, ok := c.handlers[m.Method]; ok {
				go c.serve(ctx, h, m)
			} else if len(m.ID) > 0 && string(m.ID) != "null" {
				// a request (it has an id) for a method this agent does not have: answer it, or
				// Moonraker waits for ever and the caller (the screen) never hears back
				c.log.Printf("moonraker: request for unknown method %s", m.Method)
				go c.write(map[string]any{"jsonrpc": "2.0", "id": m.ID,
					"error": &Error{Code: -32601, Message: "Method not found: " + m.Method}})
			} else if c.opt.OnNotify != nil {
				c.opt.OnNotify(m.Method, m.Params)
			}
		}
	}
}

// serve runs a handler and replies when the request had an id.
func (c *Client) serve(ctx context.Context, h Handler, m rpcMsg) {
	params := unwrapParams(m.Params)
	res, err := h(ctx, params)
	if len(m.ID) == 0 || string(m.ID) == "null" {
		if err != nil {
			c.log.Printf("moonraker: %s (no reply expected): %v", m.Method, err)
		}
		return
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": m.ID}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: 500, Message: err.Error()}
		}
		reply["error"] = e
	} else {
		if res == nil {
			res = "ok"
		}
		reply["result"] = res
	}
	if werr := c.write(reply); werr != nil {
		c.log.Printf("moonraker: reply %s: %v", m.Method, werr)
	}
}

// unwrapParams accepts params as an object, or as a one-element list holding an object
// (some relays wrap arguments that way).
func unwrapParams(p json.RawMessage) json.RawMessage {
	if len(p) > 0 && p[0] == '[' {
		var arr []json.RawMessage
		if json.Unmarshal(p, &arr) == nil && len(arr) == 1 {
			return arr[0]
		}
	}
	return p
}

func (c *Client) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return ErrNotConnected
	}
	c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, b)
}

// Call sends a request and decodes the result into out (may be nil).
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	return c.call(ctx, method, params, out, false)
}

func (c *Client) call(ctx context.Context, method string, params any, out any, during bool) error {
	if !during && !c.up.Load() {
		return ErrNotConnected
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcMsg, 1)
	c.mu.Lock()
	if c.conn == nil {
		c.mu.Unlock()
		return ErrNotConnected
	}
	c.pending[id] = ch
	c.mu.Unlock()
	req := map[string]any{"jsonrpc": "2.0", "method": method, "id": id}
	if params != nil {
		req["params"] = params
	}
	if err := c.write(req); err != nil {
		c.forget(id)
		return err
	}
	select {
	case <-ctx.Done():
		c.forget(id)
		return ctx.Err()
	case m, ok := <-ch:
		if !ok {
			return ErrNotConnected
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	}
}

func (c *Client) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// SendEvent pushes an agent event. Moonraker turns it into notify_agent_event for clients.
func (c *Client) SendEvent(event string, data any) error {
	if !c.up.Load() {
		return ErrNotConnected
	}
	return c.write(map[string]any{
		"jsonrpc": "2.0",
		"method":  "connection.send_event",
		"params":  map[string]any{"event": event, "data": data},
	})
}

// Script runs gcode through Moonraker and waits until Klipper finishes it.
func (c *Client) Script(ctx context.Context, gcode string) error {
	return c.Call(ctx, "printer.gcode.script", map[string]any{"script": gcode}, nil)
}
