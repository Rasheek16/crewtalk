// Package client talks to the local PeerChirp daemon and establishes the
// caller's identity from runtime evidence.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/daemon"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// Client is a daemon RPC client.
type Client struct {
	info daemon.Info
	http *http.Client
}

// Connect finds a running daemon, starting one if autostart is set.
func Connect(ctx context.Context, autostart bool) (*Client, error) {
	if c, err := tryConnect(ctx); err == nil {
		return c, nil
	}
	if !autostart {
		return nil, protocol.Errorf(protocol.CodeDaemonUnavailable, "the PeerChirp daemon is not running (start it with `peerchirp start`)")
	}
	if err := StartDetached(); err != nil {
		return nil, protocol.Errorf(protocol.CodeDaemonUnavailable, "could not start the PeerChirp daemon: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := tryConnect(ctx); err == nil {
			return c, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil, protocol.Errorf(protocol.CodeDaemonUnavailable, "the PeerChirp daemon did not start; see %s", config.Path("logs", "daemon.log"))
}

func tryConnect(ctx context.Context) (*Client, error) {
	info, err := daemon.ReadInfo()
	if err != nil {
		return nil, err
	}
	if !sysx.Alive(info.PID) {
		return nil, fmt.Errorf("stale daemon.json")
	}
	c := &Client{info: info, http: &http.Client{}}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+info.Addr+"/health", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return c, nil
}

// StartDetached launches `peerchirp daemon` in the background.
func StartDetached() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(config.Path("logs"), 0o700); err != nil {
		return err
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = adapter.CleanEnv(os.Environ())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	sysx.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Info returns the connected daemon's info.
func (c *Client) Info() daemon.Info { return c.info }

// Call invokes a daemon method and decodes the result into out.
func (c *Client) Call(ctx context.Context, method string, params any, caller protocol.Caller, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(daemon.Request{Method: method, Params: raw, Caller: caller})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.info.Addr+"/rpc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.info.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return protocol.Errorf(protocol.CodeDaemonUnavailable, "daemon request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return protocol.Errorf(protocol.CodeDaemonUnavailable, "daemon returned HTTP %d", resp.StatusCode)
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return err
	}
	if r.Error != nil {
		return r.Error
	}
	if out != nil && len(r.Result) > 0 {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// envValue returns an environment variable, ignoring `${NAME}` placeholders
// that an agent's config interpolation left unresolved.
func envValue(name string) string {
	v := strings.TrimSpace(os.Getenv(name))
	if strings.HasPrefix(v, "${") {
		return ""
	}
	return v
}

// DetectCaller establishes the identity of the agent session this process
// runs under, from evidence the native runtime provides. The language model
// cannot set any of it.
func DetectCaller() protocol.Caller {
	c := protocol.Caller{}
	if wd, err := os.Getwd(); err == nil {
		c.Cwd = wd
	}
	// Agents export their session id to child processes, and those variables
	// leak into anything started from that agent's terminal, including other
	// agents. A variable counts only when the nearest agent process above
	// this one is the agent that sets it. The daemon applies the same rule
	// to launch tokens, which it can match to the agent it launched.
	near, haveNear := AgentAncestor()
	if haveNear {
		c.AncestorProvider = near.provider
	}
	trust := func(provider string) bool { return !haveNear || near.provider == provider }
	if tok := envValue("PEERCHIRP_LAUNCH_TOKEN"); tok != "" {
		c.LaunchToken = tok
		c.Source = "peerchirp launch token"
	}
	// The remaining evidence is collected even with a token, so the daemon
	// can fall back to it when the token belongs to a different agent.
	src := ""
	switch {
	// Hermes passes only configured variables to MCP servers; PeerChirp's entry
	// in its config.yaml maps HERMES_SESSION_ID, which Hermes sets for the
	// running agent, to this name.
	case envValue("PEERCHIRP_HERMES_SESSION") != "" && trust("hermes"):
		c.Provider, c.Session, src = "hermes", envValue("PEERCHIRP_HERMES_SESSION"), "HERMES_SESSION_ID set by Hermes Agent"
	case os.Getenv("CLAUDE_CODE_SESSION_ID") != "" && trust("claude"):
		c.Provider, c.Session, src = "claude", os.Getenv("CLAUDE_CODE_SESSION_ID"), "CLAUDE_CODE_SESSION_ID set by Claude Code"
	case os.Getenv("CODEX_THREAD_ID") != "" && trust("codex"):
		c.Provider, c.Session, src = "codex", os.Getenv("CODEX_THREAD_ID"), "CODEX_THREAD_ID set by Codex"
	case haveNear && near.provider == "antigravity":
		// One Antigravity process holds every conversation: only an MCP
		// request's own metadata says which one is calling.
		c.Provider, src = near.provider, "ancestor process "+near.name
	case haveNear:
		c.Provider, c.AgentPID, src = near.provider, near.pid, "ancestor process "+near.name
	}
	if c.Source == "" {
		c.Source = src
	}
	return c
}

type ancestor struct {
	provider string
	pid      int
	name     string
}

// Provider is the agent provider of the ancestor process.
func (a ancestor) Provider() string { return a.provider }

// PID is the ancestor's process id.
func (a ancestor) PID() int { return a.pid }

// AgentAncestor finds the nearest agent process (Claude Code, Codex, Hermes,
// Antigravity's language server or the Antigravity CLI) above this one.
func AgentAncestor() (ancestor, bool) {
	anc := sysx.Ancestors(os.Getpid(), 12)
	for _, a := range anc {
		switch base := strings.TrimSuffix(filepath.Base(a.Name), ".exe"); base {
		case "claude", "codex", "hermes":
			return ancestor{base, a.PID, a.Name}, true
		case "language_server":
			// Antigravity's language server runs its hooks and MCP servers.
			return ancestor{"antigravity", a.PID, a.Name}, true
		case "agy":
			// The Antigravity CLI runs its own, one process per window.
			return ancestor{"antigravity", a.PID, a.Name}, true
		}
	}
	// Claude Code installed through npm runs as node; CLAUDE_PID identifies
	// it, but only when that process really is an ancestor of this one.
	var p int
	if _, err := fmt.Sscanf(os.Getenv("CLAUDE_PID"), "%d", &p); err == nil && p > 0 {
		for _, a := range anc {
			if a.PID == p {
				return ancestor{"claude", p, a.Name}, true
			}
		}
	}
	return ancestor{}, false
}
