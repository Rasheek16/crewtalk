package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// rpcClient speaks the Codex app-server JSON-RPC protocol over stdio.
type rpcClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan rpcResponse
	notes   chan rpcNotification
	done    chan struct{}
	err     error
	// onRequest answers server-initiated requests (approvals, user input).
	onRequest func(method string, params json.RawMessage) (any, *rpcError)
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("app-server error %d: %s", e.Code, e.Message) }

type rpcResponse struct {
	Result json.RawMessage
	Err    *rpcError
}

type rpcNotification struct {
	Method string
	Params json.RawMessage
}

type wireMsg struct {
	ID     *json.RawMessage `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *rpcError        `json:"error,omitempty"`
}

// startAppServer launches `codex app-server` with config overrides and env.
func startAppServer(ctx context.Context, exe, cwd string, overrides []string, env []string, onRequest func(string, json.RawMessage) (any, *rpcError)) (*rpcClient, error) {
	args := []string{"app-server"}
	for _, o := range overrides {
		args = append(args, "-c", o)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = io.Discard
	sysx.Background(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &rpcClient{cmd: cmd, stdin: stdin, pending: map[int64]chan rpcResponse{}, notes: make(chan rpcNotification, 1024), done: make(chan struct{}), onRequest: onRequest}
	go c.readLoop(stdout)
	if _, err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "peerchirp", "title": "PeerChirp", "version": "0.1"},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		c.close()
		return nil, fmt.Errorf("codex app-server initialize: %w", err)
	}
	if err := c.notify("initialized", nil); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *rpcClient) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 128*1024*1024)
	for sc.Scan() {
		var m wireMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		switch {
		case m.ID != nil && m.Method != "":
			go c.answer(*m.ID, m.Method, m.Params)
		case m.ID != nil:
			var id int64
			if json.Unmarshal(*m.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- rpcResponse{Result: m.Result, Err: m.Error}
			}
		case m.Method != "":
			select {
			case c.notes <- rpcNotification{Method: m.Method, Params: m.Params}:
			default: // never block the reader; drop if nobody is listening
			}
		}
	}
	c.mu.Lock()
	c.err = sc.Err()
	if c.err == nil {
		c.err = io.EOF
	}
	for id, ch := range c.pending {
		ch <- rpcResponse{Err: &rpcError{Code: -1, Message: "app-server exited"}}
		delete(c.pending, id)
	}
	c.mu.Unlock()
	close(c.done)
}

func (c *rpcClient) answer(id json.RawMessage, method string, params json.RawMessage) {
	var result any
	var rerr *rpcError
	if c.onRequest != nil {
		result, rerr = c.onRequest(method, params)
	} else {
		rerr = &rpcError{Code: -32601, Message: "PeerChirp does not handle " + method}
	}
	msg := map[string]any{"id": id}
	if rerr != nil {
		msg["error"] = rerr
	} else {
		msg["result"] = result
	}
	_ = c.write(msg)
}

func (c *rpcClient) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(append(b, '\n'))
	return err
}

func (c *rpcClient) notify(method string, params any) error {
	msg := map[string]any{"method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.write(msg)
}

func (c *rpcClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, errors.New("codex app-server is not running")
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		if r.Err != nil {
			return nil, r.Err
		}
		return r.Result, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *rpcClient) close() {
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		select {
		case <-c.done:
		default:
			_ = c.cmd.Process.Kill()
		}
	}
	_ = c.cmd.Wait()
}

func (c *rpcClient) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// tomlString quotes a string as a TOML basic string.
func tomlString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}
