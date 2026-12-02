package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// frame is one line of the Agent Client Protocol, either way: JSON-RPC 2.0,
// one object per line. Its shape says what it is:
//
//	method + id   a request from agy, which must be answered
//	method        a notification (session/update)
//	id + result   the answer to one of ours
//	id + error    the refusal of one of ours
type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is JSON-RPC's error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = fmt.Sprintf("agy error %d", e.Code)
	}
	if d := errorDetail(e.Data); d != "" && !strings.Contains(msg, d) {
		msg += ": " + d
	}
	return msg
}

// errorDetail is what an error's data says in words: a string, or the
// message, details or error field of an object.
func errorDetail(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	for _, key := range []string{"message", "details", "detail", "error"} {
		if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// errClosed is a call made to an agy that is gone.
var errClosed = errors.New("the Antigravity CLI is not running")

// conn is the JSON-RPC conversation with one `agy acp`: our requests and
// their answers, and agy's notifications and requests handed to a handler on
// the one reading goroutine, in the order they arrived.
type conn struct {
	w   io.Writer
	wmu sync.Mutex

	mu      sync.Mutex
	next    int64
	pending map[int64]chan *frame
	err     error
}

func newConn(w io.Writer) *conn { return &conn{w: w, pending: map[int64]chan *frame{}} }

// call sends a request and waits for its answer, or for ctx.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.next++
	id := c.next
	ch := make(chan *frame, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if params == nil {
		params = struct{}{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := c.write(frame{ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw}); err != nil {
		return err
	}
	select {
	case fr := <-ch:
		if fr == nil {
			c.mu.Lock()
			err := c.err
			c.mu.Unlock()
			return err
		}
		if fr.Error != nil {
			return fr.Error
		}
		if result != nil && len(fr.Result) > 0 && string(fr.Result) != "null" {
			if err := json.Unmarshal(fr.Result, result); err != nil {
				return fmt.Errorf("agy answered %s with something unreadable: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// notify sends a notification.
func (c *conn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(frame{Method: method, Params: raw})
}

// reply answers a request of agy's.
func (c *conn) reply(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.write(frame{ID: id, Result: raw})
}

// refuse answers a request of agy's with an error.
func (c *conn) refuse(id json.RawMessage, code int, msg string) error {
	return c.write(frame{ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (c *conn) write(f frame) error {
	f.JSONRPC = "2.0"
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.mu.Lock()
	err = c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	_, err = c.w.Write(append(b, '\n'))
	return err
}

// maxLine is the longest line agy may write: an update can carry a whole
// file's diff or a command's output.
var maxLine = 64 << 20

// read is the reading loop: answers go to the calls waiting for them, the
// rest to handle, in order. It returns at the end of r, or with the error that
// stopped it (a line longer than maxLine).
func (c *conn) read(r io.Reader, handle func(*frame)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var fr frame
		if json.Unmarshal(line, &fr) != nil {
			continue
		}
		if fr.Method == "" && len(fr.ID) > 0 {
			c.deliver(&fr)
			continue
		}
		handle(&fr)
	}
	return sc.Err()
}

func (c *conn) deliver(fr *frame) {
	raw := strings.Trim(string(fr.ID), `"`)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return
	}
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch != nil {
		ch <- fr
	}
}

// close fails every call in flight and every later one with err.
func (c *conn) close(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	c.err = err
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
}

// tail keeps the end of what is written to it: a dead process's last words.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 16 << 10

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-tailSize:]...)
	}
	return len(p), nil
}

// last is the last non-empty line written.
func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
