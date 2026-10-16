// Package klippy calls Klipper API server endpoints over its unix socket (/tmp/klippy_uds),
// framed as JSON objects each ended by byte 0x03 (Klipper docs/API_Server.md). k2core only
// uses it for endpoints Moonraker doesn't expose. One short connection per call.
package klippy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync/atomic"
	"time"
)

type Client struct {
	Path string
	id   atomic.Int64
}

func New(path string) *Client { return &Client{Path: path} }

// Error is an error reply from Klipper.
type Error struct {
	Endpoint string
	Message  string
}

func (e *Error) Error() string { return fmt.Sprintf("klipper %s: %s", e.Endpoint, e.Message) }

// Call sends one request and returns its "result" object.
func (c *Client) Call(ctx context.Context, method string, params any) (map[string]any, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Path)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	} else {
		conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	if params == nil {
		params = map[string]any{}
	}
	id := c.id.Add(1)
	b, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(b, 0x03)); err != nil {
		return nil, err
	}
	r := bufio.NewReader(conn)
	for {
		frame, err := r.ReadBytes(0x03)
		if err != nil {
			return nil, err
		}
		frame = frame[:len(frame)-1]
		var m struct {
			ID     *int64          `json:"id"`
			Result map[string]any  `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(frame, &m) != nil || m.ID == nil || *m.ID != id {
			continue
		}
		if len(m.Error) > 0 && string(m.Error) != "null" {
			var e struct {
				Message string `json:"message"`
				Error   string `json:"error"`
			}
			json.Unmarshal(m.Error, &e)
			msg := e.Message
			if msg == "" {
				msg = e.Error
			}
			if msg == "" {
				msg = string(m.Error)
			}
			return nil, &Error{Endpoint: method, Message: msg}
		}
		if m.Result == nil {
			m.Result = map[string]any{}
		}
		return m.Result, nil
	}
}
