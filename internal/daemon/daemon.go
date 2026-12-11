// Package daemon is Crewtalk's local communication daemon: an authenticated
// localhost RPC server, the provider-independent message router, the durable
// delivery engine and the hook pickup endpoint.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Rasheek16/crewtalk/internal/adapter"
	"github.com/Rasheek16/crewtalk/internal/config"
	"github.com/Rasheek16/crewtalk/internal/protocol"
	"github.com/Rasheek16/crewtalk/internal/store"
	"github.com/Rasheek16/crewtalk/internal/sysx"
)

// Version is set at build time.
var Version = "dev"

// Info is written to daemon.json so clients can find the daemon.
type Info struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	Version   string `json:"version"`
	StartedAt string `json:"started_at"`
	Instance  string `json:"instance"`
}

// InfoFile is the path of daemon.json.
func InfoFile() string { return config.Path("daemon.json") }

// Daemon is the running communication daemon.
type Daemon struct {
	cfgMu    sync.RWMutex
	cfg      config.Config
	store    *store.Store
	reg      *adapter.Registry
	exe      string
	home     string
	instance string
	token    string
	log      *log.Logger

	ctx      context.Context
	cancel   context.CancelFunc
	turns    chan struct{} // bounds concurrent native turns
	wake     chan struct{}
	wg       sync.WaitGroup
	busyMu   sync.Mutex
	busy     map[string]string // session uid / message id -> lease owner, for turns in flight
	waitMu   sync.Mutex
	waiters  map[string][]chan struct{}
	stopMu   sync.Mutex
	stopRuns map[string]int // consecutive Stop-hook deliveries per session
	idleMu   sync.Mutex
	idleGen  map[string]int // the newest wait hook per open session
	sweepMu  sync.Mutex
	sweptAt  time.Time // the last check for windows that closed unreported
	bellMu   sync.Mutex
	bells    map[string]string // session uid -> the message its last doorbell notice was for
}

// Options configures a daemon.
type Options struct {
	Registry *adapter.Registry
	// KeepSetUp, when set, brings the agents' Crewtalk setup up to date
	// (see install.Ensure). The daemon runs it soon after it starts and then
	// every SetupEvery, unless the configuration turns it off.
	KeepSetUp func(ctx context.Context, logf func(format string, args ...any))
}

// SetupEvery is how often the daemon checks the agents' setup.
var SetupEvery = 3 * time.Minute

// Run starts the daemon in the foreground and blocks until it stops.
func Run(opts Options) error {
	// The daemon may have been started from inside an agent's terminal; the
	// agents it launches must never inherit that agent's identity.
	for _, k := range protocol.IdentityEnv {
		_ = os.Unsetenv(k)
	}
	home := config.Home()
	if abs, err := filepath.Abs(home); err == nil && abs != home {
		// A relative CREWTALK_HOME would point elsewhere after the change of
		// folder below, for the daemon and for the turns it starts.
		home = abs
		_ = os.Setenv("CREWTALK_HOME", abs)
	}
	if err := os.MkdirAll(filepath.Join(home, "logs"), 0o700); err != nil {
		return err
	}
	// Work from Crewtalk's own folder rather than the one the daemon was
	// started from, often a project: on Windows a folder cannot be renamed
	// or deleted while a running process has it as its working folder.
	// Turns and tools always get their folder explicitly.
	_ = os.Chdir(home)
	lock, err := acquireLock()
	if err != nil {
		return err
	}
	defer releaseLock(lock)

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(config.Path("crewtalk.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	logf, err := os.OpenFile(filepath.Join(home, "logs", "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{
		cfg: cfg, store: st, reg: opts.Registry, exe: exe, home: home,
		instance: fmt.Sprintf("d%d-%s", os.Getpid(), protocol.NewToken()[:8]),
		token:    protocol.NewToken(),
		log:      log.New(&redactor{w: io.MultiWriter(logf)}, "", log.LstdFlags|log.LUTC),
		ctx:      ctx, cancel: cancel,
		wake:     make(chan struct{}, 1),
		busy:     map[string]string{},
		waiters:  map[string][]chan struct{}{},
		stopRuns: map[string]int{},
	}
	n := cfg.Limits.MaxConcurrentTurns
	if n <= 0 {
		n = 3
	}
	d.turns = make(chan struct{}, n)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	info := Info{PID: os.Getpid(), Addr: ln.Addr().String(), Token: d.token, Version: Version, StartedAt: time.Now().UTC().Format(time.RFC3339), Instance: d.instance}
	b, _ := json.MarshalIndent(info, "", "  ")
	if err := config.WriteFileAtomic(InfoFile(), b, 0o600); err != nil {
		return err
	}
	defer func() {
		if cur, err := ReadInfo(); err == nil && cur.Instance == d.instance {
			os.Remove(InfoFile())
		}
	}()

	d.log.Printf("crewtalk daemon %s starting (instance %s, schema v%d, %d workspace(s))", Version, d.instance, st.SchemaVersion(), len(cfg.Workspaces))
	d.recover()

	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", d.handleRPC)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	d.wg.Add(1)
	go d.dispatchLoop()
	d.wg.Add(1)
	go d.maintenanceLoop()
	if opts.KeepSetUp != nil {
		d.wg.Add(1)
		go d.setupLoop(opts.KeepSetUp)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-sig:
		d.log.Printf("signal received; shutting down")
	case <-ctx.Done():
		d.log.Printf("shutdown requested")
	case err := <-errCh:
		d.log.Printf("server error: %v", err)
	}
	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shCtx)
	shCancel()
	d.shutdownTurns()
	if closer, ok := interface{}(d.reg).(interface{ Close() }); ok {
		closer.Close()
	}
	for _, a := range d.reg.All() {
		if c, ok := a.(interface{ Close() }); ok {
			c.Close()
		}
	}
	d.log.Printf("stopped")
	return nil
}

// shutdownTurns waits briefly for in-flight turns, then cancels them. Messages
// whose outcome is unknown are reconciled on the next start.
func (d *Daemon) shutdownTurns() {
	done := make(chan struct{})
	go func() { d.wg.Wait(); close(done) }()
	d.cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		d.log.Printf("in-flight work did not finish within 30s; it will be reconciled on restart")
	}
}

func (d *Daemon) config() config.Config {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return d.cfg
}

func (d *Daemon) reloadConfig() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	d.cfgMu.Lock()
	d.cfg = cfg
	d.cfgMu.Unlock()
	return nil
}

func (d *Daemon) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// ReadInfo reads daemon.json.
func ReadInfo() (Info, error) {
	var info Info
	b, err := os.ReadFile(InfoFile())
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(b, &info)
	return info, err
}

// ---------- single-instance lock ----------

func acquireLock() (*os.File, error) {
	path := config.Path("daemon.lock")
	for i := 0; i < 2; i++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d", os.Getpid())
			return f, nil
		}
		b, rerr := os.ReadFile(path)
		if rerr == nil {
			pid, _ := strconv.Atoi(string(b))
			if pid > 0 && sysx.Alive(pid) && pid != os.Getpid() {
				return nil, fmt.Errorf("another crewtalk daemon is running (pid %d)", pid)
			}
		}
		os.Remove(path)
	}
	return nil, errors.New("could not acquire daemon lock")
}

func releaseLock(f *os.File) {
	name := f.Name()
	f.Close()
	os.Remove(name)
}

// ---------- RPC ----------

// Request is the RPC request body.
type Request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Caller protocol.Caller `json:"caller"`
}

// Response is the RPC response body.
type Response struct {
	Result any             `json:"result,omitempty"`
	Error  *protocol.Error `json:"error,omitempty"`
}

func (d *Daemon) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+d.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req Request
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, Response{Error: protocol.Errorf(protocol.CodeInvalidOption, "invalid request: %v", err)})
		return
	}
	res, err := d.dispatch(r.Context(), req)
	if err != nil {
		pe := protocol.AsError(err)
		writeJSON(w, Response{Error: pe})
		return
	}
	writeJSON(w, Response{Result: res})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, protocol.Errorf(protocol.CodeInvalidOption, "invalid parameters: %v", err)
	}
	return v, nil
}

func (d *Daemon) dispatch(ctx context.Context, req Request) (any, error) {
	switch req.Method {
	// agent-facing tools
	case "whoami":
		return d.whoami(ctx, req.Caller)
	case "list_agents":
		return d.listAgents(ctx)
	case "get_agent_capabilities":
		p, err := decode[struct{ Agent string }](req.Params)
		if err != nil {
			return nil, err
		}
		return d.capabilities(ctx, p.Agent)
	case "list_sessions", "search_sessions":
		p, err := decode[listParams](req.Params)
		if err != nil {
			return nil, err
		}
		return d.listSessions(ctx, req.Caller, p)
	case "get_session":
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.getSession(ctx, req.Caller, p.SessionID)
	case "get_session_history":
		p, err := decode[historyParams](req.Params)
		if err != nil {
			return nil, err
		}
		return d.history(ctx, req.Caller, p)
	case "send_message":
		p, err := decode[SendParams](req.Params)
		if err != nil {
			return nil, err
		}
		return d.send(ctx, req.Caller, p)
	case "reply":
		p, err := decode[replyParams](req.Params)
		if err != nil {
			return nil, err
		}
		return d.reply(ctx, req.Caller, p)
	case "get_inbox":
		p, err := decode[inboxParams](req.Params)
		if err != nil {
			return nil, err
		}
		return d.inbox(ctx, req.Caller, p)
	case "get_message_status":
		p, err := decode[struct {
			MessageID string `json:"message_id"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.messageStatus(ctx, req.Caller, p.MessageID)
	case "get_conversation":
		p, err := decode[struct {
			ConversationID string `json:"conversation_id"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.conversation(ctx, req.Caller, p.ConversationID)
	case "wait_for_messages":
		p, err := decode[struct {
			TimeoutSeconds int `json:"timeout_seconds"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.waitForMessages(ctx, req.Caller, p.TimeoutSeconds)
	case "cancel_message":
		p, err := decode[struct {
			MessageID string `json:"message_id"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.cancelMessage(ctx, req.Caller, p.MessageID)
	// integration endpoints
	case "hook_event":
		p, err := decode[HookEvent](req.Params)
		if err != nil {
			return nil, err
		}
		return d.hookEvent(ctx, p)
	case "idle_wait":
		p, err := decode[IdleWait](req.Params)
		if err != nil {
			return nil, err
		}
		return d.idleWait(ctx, p)
	case "ack_pickup":
		p, err := decode[struct {
			ClaimToken string `json:"claim_token"`
			Via        string `json:"via"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		return d.ackPickup(p.ClaimToken, p.Via)
	// operator endpoints (CLI)
	case "status":
		return d.status(), nil
	case "recent_messages":
		if req.Caller.Source != "cli" {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "operator-only method")
		}
		p, _ := decode[struct{ Limit int }](req.Params)
		if p.Limit <= 0 {
			p.Limit = 50
		}
		return d.store.Recent(p.Limit)
	case "message_events":
		p, err := decode[struct {
			MessageID string `json:"message_id"`
		}](req.Params)
		if err != nil {
			return nil, err
		}
		if _, err := d.messageStatus(ctx, req.Caller, p.MessageID); err != nil {
			return nil, err
		}
		return d.store.Events(p.MessageID)
	case "purge":
		if req.Caller.Source != "cli" {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "operator-only method")
		}
		p, _ := decode[struct {
			OlderThanDays int `json:"older_than_days"`
		}](req.Params)
		n, err := d.store.Purge(time.Now().Add(-time.Duration(p.OlderThanDays) * 24 * time.Hour))
		return map[string]any{"deleted": n}, err
	case "reload_config":
		if req.Caller.Source != "cli" {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "operator-only method")
		}
		return map[string]any{"ok": true}, d.reloadConfig()
	case "shutdown":
		if req.Caller.Source != "cli" {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "operator-only method")
		}
		go func() { time.Sleep(100 * time.Millisecond); d.cancel() }()
		return map[string]any{"ok": true}, nil
	}
	return nil, protocol.Errorf(protocol.CodeInvalidOption, "unknown method %q", req.Method)
}

func (d *Daemon) status() map[string]any {
	d.busyMu.Lock()
	busy := len(d.busy)
	d.busyMu.Unlock()
	cfg := d.config()
	return map[string]any{
		"version":        Version,
		"instance":       d.instance,
		"pid":            os.Getpid(),
		"schema_version": d.store.SchemaVersion(),
		"queued":         d.store.CountQueued(""),
		"turns_running":  busy,
		"workspaces":     cfg.Workspaces,
		"auto_wake":      cfg.AutoWake,
	}
}

// ---------- log redaction ----------

var secretRe = regexp.MustCompile(`(?i)(bearer\s+|token["=: ]+|key["=: ]+|sk-[a-z0-9_-]{6,}|[a-f0-9]{48,})[^\s",]*`)

type redactor struct{ w io.Writer }

func (r *redactor) Write(p []byte) (int, error) {
	out := secretRe.ReplaceAll(p, []byte("[redacted]"))
	_, err := r.w.Write(out)
	return len(p), err
}
