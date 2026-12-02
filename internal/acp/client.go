// Package acp is a minimal Agent Client Protocol client: JSON-RPC 2.0 over a
// child process's stdin/stdout, one JSON object per line.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Message is any JSON-RPC frame.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

// Handlers receive frames the agent starts. OnRequest runs in its own
// goroutine and may block; its return value is sent as the response.
type Handlers struct {
	OnRequest func(method string, params json.RawMessage) (any, *RPCError)
	OnNotify  func(method string, params json.RawMessage)
	// OnFrame sees every frame, dir "in" or "out", for logging.
	OnFrame func(dir string, raw []byte)
	// OnStderr sees each stderr line of the agent.
	OnStderr func(line string)
}

// Client talks to one agent process.
type Client struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	h       Handlers
	wmu     sync.Mutex
	nextID  atomic.Int64
	pmu     sync.Mutex
	pending map[string]chan *Message
	done    chan struct{}
	waitErr error
}

// Start launches cmd (not yet started) and begins reading its output.
func Start(cmd *exec.Cmd, h Handlers) (*Client, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Client{cmd: cmd, stdin: stdin, h: h, pending: map[string]chan *Message{}, done: make(chan struct{})}
	readerDone := make(chan struct{})
	go func() { c.readLoop(stdout); close(readerDone) }()
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			if h.OnStderr != nil {
				h.OnStderr(sc.Text())
			}
		}
	}()
	go func() {
		// Done follows the agent process, not stdout: a child of the agent
		// (an MCP server, a shell) can keep the stdout pipe open after the
		// agent itself has exited. cmd.Wait would wait for that pipe, so the
		// process is waited on directly and the reader is given a moment to
		// drain what is left.
		st, err := cmd.Process.Wait()
		switch {
		case err != nil:
			c.waitErr = err
		case !st.Success():
			c.waitErr = fmt.Errorf("agent exited: %s", st)
		}
		select {
		case <-readerDone:
		case <-time.After(3 * time.Second):
			// a child still holds the pipe; stop waiting for it (the
			// reader goroutine is left to end when the pipe closes)
		}
		c.pmu.Lock()
		for k, ch := range c.pending {
			close(ch)
			delete(c.pending, k)
		}
		c.pmu.Unlock()
		close(c.done)
	}()
	return c, nil
}

// PID of the agent process.
func (c *Client) PID() int { return c.cmd.Process.Pid }

// Done is closed when the agent process has exited.
func (c *Client) Done() <-chan struct{} { return c.done }

// ExitErr is the process's exit error, valid after Done.
func (c *Client) ExitErr() error { return c.waitErr }

// CloseStdin asks the agent to exit by closing its input.
func (c *Client) CloseStdin() error { return c.stdin.Close() }

func idKey(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if uq, err := strconv.Unquote(s); err == nil {
		return uq
	}
	return s
}

func (c *Client) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.h.OnFrame != nil {
		c.h.OnFrame("out", b)
	}
	_, err = c.stdin.Write(append(b, '\n'))
	return err
}

// Notify sends a notification (no response expected).
func (c *Client) Notify(method string, params any) error {
	return c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Call sends a request and waits for its response, decoding the result into
// out (which may be nil).
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	id := c.nextID.Add(1)
	key := strconv.FormatInt(id, 10)
	ch := make(chan *Message, 1)
	c.pmu.Lock()
	c.pending[key] = ch
	c.pmu.Unlock()
	if err := c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.pmu.Lock()
		delete(c.pending, key)
		c.pmu.Unlock()
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return errors.New("agent exited before answering " + method)
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.pmu.Lock()
		delete(c.pending, key)
		c.pmu.Unlock()
		return ctx.Err()
	}
}

func (c *Client) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			c.handleLine(line)
		}
		if err != nil {
			return
		}
	}
}

func (c *Client) handleLine(line []byte) {
	line = []byte(strings.TrimSpace(string(line)))
	if c.h.OnFrame != nil {
		c.h.OnFrame("in", line)
	}
	var m Message
	if err := json.Unmarshal(line, &m); err != nil {
		return
	}
	hasID := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method != "" && hasID:
		go func(m Message) {
			var res any
			var rerr *RPCError
			if c.h.OnRequest != nil {
				res, rerr = c.h.OnRequest(m.Method, m.Params)
			} else {
				rerr = &RPCError{Code: -32601, Message: "method not found"}
			}
			resp := map[string]any{"jsonrpc": "2.0", "id": m.ID}
			if rerr != nil {
				resp["error"] = rerr
			} else {
				resp["result"] = res
			}
			_ = c.write(resp)
		}(m)
	case m.Method != "":
		if c.h.OnNotify != nil {
			c.h.OnNotify(m.Method, m.Params)
		}
	case hasID:
		key := idKey(m.ID)
		c.pmu.Lock()
		ch := c.pending[key]
		delete(c.pending, key)
		c.pmu.Unlock()
		if ch != nil {
			ch <- &m
		}
	}
}
