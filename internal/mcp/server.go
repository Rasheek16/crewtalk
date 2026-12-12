// Package mcp is PeerChirp's stdio MCP server. Each agent session launches its
// own instance; the instance establishes the caller's identity from the
// runtime environment and forwards tool calls to the local daemon.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/Rasheek16/peerchirp/internal/client"
	"github.com/Rasheek16/peerchirp/internal/guide"
	"github.com/Rasheek16/peerchirp/internal/protocol"
)

// Instructions are sent to the agent in the MCP initialize result.
var Instructions = guide.Instructions

// Serve runs the MCP server over stdin/stdout until stdin closes.
func Serve(in io.Reader, out io.Writer) error {
	s := &server{out: out, caller: client.DetectCaller(), cancels: map[string]context.CancelFunc{}}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var wg sync.WaitGroup
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		if req.Method == "tools/call" {
			wg.Add(1)
			go func() { defer wg.Done(); s.handle(req.ID, req.Method, req.Params) }()
			continue
		}
		s.handle(req.ID, req.Method, req.Params)
	}
	wg.Wait()
	return sc.Err()
}

type server struct {
	out     io.Writer
	wmu     sync.Mutex
	caller  protocol.Caller
	cmu     sync.Mutex
	cancels map[string]context.CancelFunc
}

func (s *server) send(v any) {
	b, _ := json.Marshal(v)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.out.Write(append(b, '\n'))
}

func (s *server) result(id json.RawMessage, r any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": r})
}

func (s *server) rpcError(id json.RawMessage, code int, msg string) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (s *server) handle(id json.RawMessage, method string, params json.RawMessage) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		version := p.ProtocolVersion
		if version == "" {
			version = "2025-06-18"
		}
		s.result(id, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "peerchirp", "version": "0.2.0"},
			"instructions":    Instructions,
		})
	case "ping":
		s.result(id, map[string]any{})
	case "tools/list":
		s.result(id, map[string]any{"tools": Tools()})
	case "tools/call":
		s.call(id, params)
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.cmu.Lock()
			if c := s.cancels[string(p.RequestID)]; c != nil {
				c()
			}
			s.cmu.Unlock()
		}
	default:
		if len(id) > 0 && string(id) != "null" {
			s.rpcError(id, -32601, "method not found: "+method)
		}
	}
}

func (s *server) call(id json.RawMessage, params json.RawMessage) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		s.rpcError(id, -32602, "invalid params")
		return
	}
	if path := os.Getenv("PEERCHIRP_MCP_DEBUG"); path != "" {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%s tool=%s meta=%s\n", time.Now().UTC().Format(time.RFC3339), p.Name, string(p.Meta))
			f.Close()
		}
	}
	if _, ok := toolByName(p.Name); !ok {
		s.rpcError(id, -32602, "unknown tool "+p.Name)
		return
	}
	timeout := 2 * time.Minute
	if p.Name == "wait_for_messages" {
		timeout = 11 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	s.cmu.Lock()
	s.cancels[string(id)] = cancel
	s.cmu.Unlock()
	defer func() {
		cancel()
		s.cmu.Lock()
		delete(s.cancels, string(id))
		s.cmu.Unlock()
	}()
	text, obj, err := CallTool(ctx, p.Name, p.Arguments, callerFor(s.caller, p.Meta))
	if err != nil {
		s.toolError(id, err)
		return
	}
	res := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	if obj != nil {
		res["structuredContent"] = obj
	}
	s.result(id, res)
}

// CallTool runs one PeerChirp tool for a caller and returns its result as
// indented JSON text, plus the object form when the result is an object.
// The MCP server and `peerchirp tool` (used by the Hermes plugin) share it.
func CallTool(ctx context.Context, name string, args json.RawMessage, caller protocol.Caller) (string, map[string]any, error) {
	tool, ok := toolByName(name)
	if !ok {
		return "", nil, protocol.Errorf(protocol.CodeInvalidOption, "unknown tool %q", name)
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	c, err := client.Connect(ctx, true)
	if err != nil {
		return "", nil, err
	}
	var out json.RawMessage
	if err := c.Call(ctx, tool.method, args, caller, &out); err != nil {
		return "", nil, err
	}
	text := string(out)
	var pretty any
	if json.Unmarshal(out, &pretty) == nil {
		if b, err := json.MarshalIndent(pretty, "", "  "); err == nil {
			text = string(b)
		}
	}
	obj, _ := pretty.(map[string]any)
	return text, obj, nil
}

// callerFor refines the process-level identity with per-request metadata the
// agent runtime attaches to MCP calls. Codex sends the calling thread id in
// _meta (threadId and x-codex-turn-metadata.thread_id), Antigravity the
// conversation id (antigravity.google/conversation_id); the model cannot set
// either. A launch token is kept alongside: the daemon prefers it when it was
// issued to this agent and ignores it when it leaked in from another one.
func callerFor(base protocol.Caller, meta json.RawMessage) protocol.Caller {
	if len(meta) == 0 {
		return base
	}
	var m struct {
		ThreadID string `json:"threadId"`
		Turn     struct {
			ThreadID string `json:"thread_id"`
		} `json:"x-codex-turn-metadata"`
		// Antigravity names the calling conversation in every tools/call.
		Conversation string `json:"antigravity.google/conversation_id"`
	}
	if json.Unmarshal(meta, &m) != nil {
		return base
	}
	if id := m.Conversation; id != "" && protocol.ValidateNativeID(id) == nil && (base.Session == "" || base.Provider == "antigravity") && (base.AncestorProvider == "" || base.AncestorProvider == "antigravity") {
		c := base
		// One server serves every conversation, from a folder Antigravity
		// picks (the plugin's), so its folder is not the conversation's.
		c.Provider, c.Session, c.AgentPID, c.Cwd = "antigravity", id, 0, ""
		c.Source = "Antigravity MCP request metadata (antigravity.google/conversation_id)"
		return c
	}
	id := m.Turn.ThreadID
	if id == "" {
		id = m.ThreadID
	}
	if id == "" || protocol.ValidateNativeID(id) != nil {
		return base
	}
	if base.Session != "" && base.Provider != "codex" {
		return base
	}
	c := base
	c.Provider, c.Session, c.AgentPID = "codex", id, 0
	c.Source = "Codex MCP request metadata (x-codex-turn-metadata)"
	return c
}

func (s *server) toolError(id json.RawMessage, err error) {
	pe := protocol.AsError(err)
	b, _ := json.MarshalIndent(map[string]any{"error": pe}, "", "  ")
	s.result(id, map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": string(b)}}})
}

// Debug writes the detected caller to stderr (used by `peerchirp mcp --whoami`).
func Debug() {
	c := client.DetectCaller()
	b, _ := json.MarshalIndent(map[string]any{"provider": c.Provider, "session": c.Session, "agent_pid": c.AgentPID, "has_launch_token": c.LaunchToken != "", "source": c.Source}, "", "  ")
	fmt.Fprintln(os.Stderr, string(b))
}
