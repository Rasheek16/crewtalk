// Package hermes integrates Nous Research Hermes Agent.
//
// Hermes keeps every session in a SQLite database ($HERMES_HOME/state.db),
// which PeerChirp opens read-only for discovery, history and reconciliation.
// PeerChirp drives a turn with Hermes' own non-interactive chat command:
//
//	hermes chat -Q -q <message> [--resume <session id>]
//
// PeerChirp never uses `hermes -z` (one-shot), which turns approvals off. Driven
// turns run with HERMES_EXEC_ASK=1, so a command Hermes classifies as
// dangerous is left pending for a person instead of running, and PeerChirp
// refuses to drive turns when the user's Hermes configuration turns
// approvals off.
//
// Hermes records no working directory for a session, so a session becomes
// visible to PeerChirp once PeerChirp knows its directory: when PeerChirp created it,
// or when it called PeerChirp's tools from that directory.
package hermes

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
	_ "modernc.org/sqlite"
)

// quietWindow is how long a session must have been quiet, while another
// Hermes process is running, before PeerChirp treats it as closed.
const quietWindow = 5 * time.Minute

// maxPrompt keeps the message within the Windows command-line limit; Hermes
// takes the query as an argument.
const maxPrompt = 30000

// Adapter is the Hermes adapter.
type Adapter struct {
	mu       sync.Mutex
	resolved bool
	command  string
	exe      string
	exeErr   error
	active   map[string]bool      // sessions with a PeerChirp-driven turn
	pids     map[int]bool         // Hermes processes PeerChirp started
	driven   map[string]time.Time // end of PeerChirp's last turn per session
}

// New returns a Hermes adapter.
func New() *Adapter {
	return &Adapter{active: map[string]bool{}, pids: map[int]bool{}, driven: map[string]time.Time{}}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "hermes" }

// Home is Hermes' state directory: HERMES_HOME when set, otherwise the
// folder of the configuration file the installed Hermes reports (`hermes
// config path`). Hermes 0.19 and later keep it in %LOCALAPPDATA%\hermes on
// Windows, earlier releases in ~/.hermes; with no Hermes to ask, Home
// follows the same rule from what is on disk.
func Home() string {
	if h := os.Getenv("HERMES_HOME"); h != "" {
		return h
	}
	if h := homes.get(); h != "" {
		return h
	}
	return defaultHome()
}

// defaultHome is Hermes' home when Hermes cannot be asked: on Windows the
// platform folder Hermes 0.19 and later use, once it holds Hermes' files,
// and ~/.hermes otherwise.
func defaultHome() string {
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			native := filepath.Join(la, "hermes")
			for _, f := range []string{"config.yaml", "state.db"} {
				if _, err := os.Stat(filepath.Join(native, f)); err == nil {
					return native
				}
			}
		}
	}
	return sysx.HomeFile(".hermes")
}

// homes keeps the installed Hermes' answer, per program (its path and
// modification time). It asks again every ten minutes, since an upgrade
// in place can keep the program file, and retries a failure after a
// minute.
var homes = &homeCache{}

type homeCache struct {
	mu      sync.Mutex
	exe     string
	mod     time.Time
	home    string
	asked   time.Time
	checked time.Time
}

func (c *homeCache) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.checked.IsZero() && time.Since(c.checked) < time.Minute {
		return c.home
	}
	c.checked = time.Now()
	exe, err := New().resolve(nil)
	if err != nil {
		c.exe, c.home = "", ""
		return ""
	}
	var mod time.Time
	if st, err := os.Stat(exe); err == nil {
		mod = st.ModTime()
	}
	if exe == c.exe && mod.Equal(c.mod) && c.home != "" && time.Since(c.asked) < 10*time.Minute {
		return c.home
	}
	c.exe, c.mod, c.asked = exe, mod, time.Now()
	c.home, _ = askHome(exe)
	return c.home
}

// askHome runs `<exe> config path` and returns the configuration file's
// folder. Tests replace it.
var askHome = func(exe string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "config", "path")
	cmd.Env = append(adapter.CleanEnv(os.Environ()), "PYTHONUTF8=1")
	sysx.Background(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	if h := homeFromConfigPath(string(out)); h != "" {
		return h, nil
	}
	return "", fmt.Errorf("hermes config path printed no configuration file")
}

// homeFromConfigPath picks the configuration file's folder from the output
// of `hermes config path`, ignoring any other line Hermes prints.
func homeFromConfigPath(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if strings.EqualFold(filepath.Base(l), "config.yaml") && filepath.IsAbs(l) {
			return filepath.Dir(l)
		}
	}
	return ""
}

func dbPath() string { return filepath.Join(Home(), "state.db") }

// ConfigFile is Hermes' configuration file.
func ConfigFile() string { return filepath.Join(Home(), "config.yaml") }

func (a *Adapter) resolve(cfg *config.Config) (string, error) {
	if cfg == nil {
		// Callers without a config (turns) use the current one, so a
		// configured command applies from the first call.
		if c, err := config.Load(); err == nil {
			cfg = &c
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	override := ""
	if cfg != nil {
		if p, ok := cfg.ProviderPolicy("hermes"); ok {
			override = p.Command
		}
	}
	// A miss is not remembered: Hermes may be installed later.
	if a.resolved && override == a.command && a.exeErr == nil && sysx.Runnable(a.exe) {
		return a.exe, a.exeErr
	}
	// Hermes' installer links the command into ~/.local/bin, which a
	// desktop session's PATH may lack.
	a.exe, a.exeErr = sysx.FindExe("hermes", override, func() []string {
		name := "hermes"
		if runtime.GOOS == "windows" {
			name = "hermes.exe"
		}
		return []string{sysx.HomeFile(".local", "bin", name)}
	})
	a.resolved, a.command = true, override
	return a.exe, a.exeErr
}

// Detect implements adapter.Adapter.
func (a *Adapter) Detect(ctx context.Context, cfg config.Config) adapter.Report {
	r := adapter.Report{
		Provider: "hermes", DisplayName: "Hermes Agent (Nous Research)",
		Capabilities: map[string]string{
			adapter.CapDiscover: adapter.Verified, adapter.CapHistory: adapter.Verified,
			adapter.CapObserveState: adapter.Verified, adapter.CapCreate: adapter.Verified,
			adapter.CapResume: adapter.Verified, adapter.CapLiveDelivery: adapter.Verified,
			adapter.CapWakeIdle: adapter.Verified, adapter.CapSteer: adapter.Unsupported,
			adapter.CapReconcile: adapter.Verified, adapter.CapIdentity: adapter.Verified,
		},
		Notes: []string{
			"Turns run through `hermes chat -Q -q` with HERMES_EXEC_ASK=1: commands Hermes flags as dangerous wait for a person and do not run. Hermes' own file tools do not ask for approval.",
			"Hermes records no working directory: when PeerChirp is limited to some folders (workspaces), a Hermes session is visible once PeerChirp created it, or once it started or called PeerChirp from one of them with the PeerChirp plugin installed.",
			"With the PeerChirp plugin, an interactive Hermes window that is idle starts a turn with a message as it arrives (Hermes' inject_message); during a turn, the message waits for the start of the next one. A turn cannot be interrupted. Sessions with no window open are resumed with `hermes chat -q`; without the plugin's reports, PeerChirp waits until no other Hermes process is running, or the session has been quiet for 5 minutes.",
			"Hermes sessions reply through the PeerChirp plugin's native tools, so the model must make structured tool calls; a model that writes tool calls as plain text cannot reply.",
		},
	}
	exe, err := a.resolve(&cfg)
	if err != nil {
		return r
	}
	r.Installed, r.Command = true, exe
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(vctx, exe, "--version")
	sysx.Background(cmd)
	if out, err := cmd.Output(); err == nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); line != "" {
			r.Version = strings.TrimSpace(line)
		}
	}
	if err := approvalsSafe(); err != nil {
		r.Notes = append(r.Notes, "PeerChirp will not drive Hermes turns: "+err.Error())
	}
	if !PluginInstalled() && !MCPConfigured() {
		r.Notes = append(r.Notes, "the PeerChirp plugin is not installed in Hermes; run `peerchirp install hermes` so Hermes sessions can reply and send messages")
	}
	return r
}

// MCPConfigured reports whether Hermes' config.yaml has a PeerChirp MCP entry.
func MCPConfigured() bool {
	b, err := os.ReadFile(ConfigFile())
	if err != nil {
		return false
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimRight(line, "\r")
		if t == "" || strings.HasPrefix(strings.TrimSpace(t), "#") {
			continue
		}
		if !strings.HasPrefix(t, " ") && !strings.HasPrefix(t, "\t") {
			in = strings.HasPrefix(t, "mcp_servers:")
			continue
		}
		if in && strings.HasPrefix(strings.TrimSpace(t), "peerchirp:") {
			return true
		}
	}
	return false
}

// approvalsSafe refuses Hermes configurations that turn approvals off.
func approvalsSafe() error {
	if b, err := os.ReadFile(ConfigFile()); err == nil {
		in := false
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimRight(line, "\r")
			if t == "" || strings.HasPrefix(strings.TrimSpace(t), "#") {
				continue
			}
			if !strings.HasPrefix(t, " ") && !strings.HasPrefix(t, "\t") {
				in = strings.HasPrefix(t, "approvals:")
				continue
			}
			if k, v, ok := strings.Cut(strings.TrimSpace(t), ":"); in && ok && strings.TrimSpace(k) == "mode" {
				switch strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`)) {
				case "off", "false", "no":
					return fmt.Errorf("approvals.mode is off in %s", ConfigFile())
				}
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(Home(), ".env")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if ok && strings.TrimSpace(k) == "HERMES_YOLO_MODE" {
				switch strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`)) {
				case "", "0", "false", "no", "off":
				default:
					return fmt.Errorf("HERMES_YOLO_MODE is set in %s", filepath.Join(Home(), ".env"))
				}
			}
		}
	}
	return nil
}

func open() (*sql.DB, error) {
	if _, err := os.Stat(dbPath()); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath())+"?mode=ro&_pragma=busy_timeout(3000)")
}

func secs(v sql.NullFloat64) *time.Time {
	if !v.Valid || v.Float64 <= 0 {
		return nil
	}
	t := time.Unix(int64(v.Float64), int64((v.Float64-float64(int64(v.Float64)))*1e9)).UTC()
	return &t
}

const sessionCols = `s.id, COALESCE(s.source,''), COALESCE(s.model,''), s.started_at, COALESCE(s.title,''), COALESCE(s.parent_session_id,''),
	(SELECT MAX(m.timestamp) FROM messages m WHERE m.session_id=s.id),
	COALESCE((SELECT substr(m.content,1,200) FROM messages m WHERE m.session_id=s.id AND m.role='user' ORDER BY m.id LIMIT 1),'')`

func scanSession(rows interface{ Scan(...any) error }) (protocol.SessionInfo, error) {
	var id, source, model, title, parent, preview string
	var started, last sql.NullFloat64
	if err := rows.Scan(&id, &source, &model, &started, &title, &parent, &last, &preview); err != nil {
		return protocol.SessionInfo{}, err
	}
	si := protocol.SessionInfo{UID: "hermes:" + id, Provider: "hermes", NativeID: id, Profile: Home(), Title: title,
		CreatedAt: secs(started), LastActivity: secs(last), Model: model, State: protocol.SessionUnknown, Preview: preview,
		Meta: map[string]any{"source": source}}
	if parent != "" {
		si.Meta["parent_session"] = parent
	}
	if si.LastActivity == nil {
		si.LastActivity = si.CreatedAt
	}
	return si, nil
}

// ListSessions implements adapter.Adapter. Sessions carry no working
// directory; the core fills in the one PeerChirp observed and filters by
// workspace.
func (a *Adapter) ListSessions(ctx context.Context, f adapter.ListFilter) ([]protocol.SessionInfo, error) {
	db, err := open()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions s ORDER BY COALESCE((SELECT MAX(m.timestamp) FROM messages m WHERE m.session_id=s.id), s.started_at) DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.SessionInfo
	for rows.Next() {
		si, err := scanSession(rows)
		if err != nil {
			return out, err
		}
		if protocol.ValidateNativeID(si.NativeID) != nil {
			continue
		}
		if q := strings.ToLower(f.Query); q != "" && !strings.Contains(strings.ToLower(si.Title+" "+si.NativeID+" "+si.Preview), q) {
			continue
		}
		out = append(out, si)
	}
	return out, rows.Err()
}

// GetSession implements adapter.Adapter.
func (a *Adapter) GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error) {
	db, err := open()
	if errors.Is(err, os.ErrNotExist) {
		return protocol.SessionInfo{}, adapter.ErrNotFound
	}
	if err != nil {
		return protocol.SessionInfo{}, err
	}
	defer db.Close()
	si, err := scanSession(db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s WHERE s.id=?`, nativeID))
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.SessionInfo{}, adapter.ErrNotFound
	}
	return si, err
}

// History implements adapter.Adapter.
func (a *Adapter) History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error) {
	db, err := open()
	if err != nil {
		return protocol.History{}, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT role, COALESCE(content,''), timestamp FROM messages WHERE session_id=? AND role IN ('user','assistant') ORDER BY id`, nativeID)
	if err != nil {
		return protocol.History{}, err
	}
	defer rows.Close()
	var items []protocol.HistoryItem
	for rows.Next() {
		var role, content string
		var ts sql.NullFloat64
		if err := rows.Scan(&role, &content, &ts); err != nil {
			return protocol.History{}, err
		}
		if strings.TrimSpace(content) != "" {
			items = append(items, protocol.HistoryItem{Role: role, Text: content, At: secs(ts)})
		}
	}
	end := len(items)
	if v, err := strconv.Atoi(cursor); err == nil && v >= 0 && v < end {
		end = v
	}
	if limit <= 0 {
		limit = 20
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	h := protocol.History{Session: "hermes:" + nativeID, Items: items[start:end], Total: len(items)}
	if start > 0 {
		h.NextCursor = strconv.Itoa(start)
	}
	return h, nil
}

// LiveState implements adapter.Adapter. Hermes exposes no live-session
// signal, so PeerChirp combines what it knows: its own turns, whether any other
// Hermes process is running, and how recently the session changed.
func (a *Adapter) LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error) {
	a.mu.Lock()
	driving := a.active[nativeID]
	drivenAt := a.driven[nativeID]
	own := map[int]bool{}
	for p := range a.pids {
		own[p] = true
	}
	a.mu.Unlock()
	if driving {
		return protocol.SessionRunning, "turn driven by PeerChirp", 0, nil
	}
	si, err := a.GetSession(ctx, nativeID)
	if errors.Is(err, adapter.ErrNotFound) {
		return protocol.SessionDeleted, "not in Hermes state.db", 0, nil
	}
	if err != nil {
		return protocol.SessionUnknown, "Hermes state.db unreadable", 0, err
	}
	others := 0
	for _, pid := range sysx.FindByName("hermes") {
		if !own[pid] {
			others++
		}
	}
	if others == 0 {
		return protocol.SessionDormant, "no Hermes process is running", 0, nil
	}
	if si.LastActivity != nil && time.Since(*si.LastActivity) < quietWindow && si.LastActivity.After(drivenAt.Add(2*time.Second)) {
		return protocol.SessionIdle, fmt.Sprintf("may be open: %d Hermes process(es) running and the session changed within %s", others, quietWindow), 0, nil
	}
	return protocol.SessionDormant, "quiet for " + quietWindow.String(), 0, nil
}

// ValidateNew implements adapter.Adapter. Hermes takes any model its
// configured providers serve; the provider is chosen with option "provider".
func (a *Adapter) ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, pol config.Provider) error {
	if spec == nil {
		return nil
	}
	if spec.Mode != "" && spec.Mode != "default" {
		return protocol.Errorf(protocol.CodeInvalidOption, "Hermes has no execution modes PeerChirp can set; omit mode")
	}
	if spec.Effort != "" && spec.Effort != "default" {
		return protocol.Errorf(protocol.CodeInvalidOption, "PeerChirp cannot set reasoning effort for Hermes; omit effort")
	}
	if spec.Model != "" && spec.Model != "default" {
		if !modelRe.MatchString(spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "invalid Hermes model name %q", spec.Model)
		}
		if len(pol.AllowedModels) > 0 && !config.Contains(pol.AllowedModels, spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "model %q is not allowed by your PeerChirp configuration; allowed: %v", spec.Model, pol.AllowedModels)
		}
	}
	for k, v := range spec.Options {
		if k != "provider" {
			return protocol.Errorf(protocol.CodeInvalidOption, "unknown Hermes option %q; supported: provider", k)
		}
		if !modelRe.MatchString(v) {
			return protocol.Errorf(protocol.CodeInvalidOption, "invalid Hermes provider %q", v)
		}
		if spec.Model == "" || spec.Model == "default" {
			return protocol.Errorf(protocol.CodeInvalidOption, "Hermes needs a model when a provider is given")
		}
	}
	return nil
}

var (
	modelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)
	markerRe = regexp.MustCompile(`<peerchirp-message id="(msg_[0-9a-f]+)"`)
	sidRe    = regexp.MustCompile(`(?m)^session_id:\s*(\S+)\s*$`)
)

// RunTurn implements adapter.Adapter.
func (a *Adapter) RunTurn(ctx context.Context, req adapter.TurnRequest, obs adapter.TurnObserver) adapter.TurnResult {
	exe, err := a.resolve(nil)
	if err != nil {
		return adapter.TurnResult{Err: protocol.Errorf(protocol.CodeProviderUnavailable, "Hermes is not installed: %v", err)}
	}
	if err := approvalsSafe(); err != nil {
		return adapter.TurnResult{Err: protocol.Errorf(protocol.CodeUnauthorized, "PeerChirp will not drive a Hermes turn: %v", err)}
	}
	if len(req.Prompt) > maxPrompt {
		return adapter.TurnResult{Err: protocol.Errorf(protocol.CodeLimitExceeded, "message too long for a Hermes turn (%d bytes; limit %d)", len(req.Prompt), maxPrompt)}
	}
	marker := ""
	if m := markerRe.FindStringSubmatch(req.Prompt); m != nil {
		marker = m[1]
	}
	args := []string{"chat", "-Q", "-q", req.Prompt}
	nativeID := req.NativeID
	if nativeID != "" {
		args = append(args, "--resume", nativeID)
	} else if s := req.New; s != nil {
		if s.Model != "" && s.Model != "default" {
			args = append(args, "-m", s.Model)
		}
		if p := s.Options["provider"]; p != "" {
			args = append(args, "--provider", p)
		}
	}
	tctx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(tctx, exe, args...)
	cmd.Dir = req.Cwd
	cmd.Env = turnEnv(req)
	sysx.Background(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &stdout, max: 64 * 1024}
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 64 * 1024}
	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		return adapter.TurnResult{NativeID: nativeID, Err: err}
	}
	pid := cmd.Process.Pid
	a.mu.Lock()
	a.pids[pid] = true
	if nativeID != "" {
		a.active[nativeID] = true
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pids, pid)
		if nativeID != "" {
			delete(a.active, nativeID)
			a.driven[nativeID] = time.Now()
		}
		a.mu.Unlock()
	}()

	res := adapter.TurnResult{NativeID: nativeID}
	if nativeID != "" && obs.Session != nil {
		obs.Session(nativeID)
	}
	// Watch Hermes' store for the message: it identifies a new session and
	// proves delivery before the turn finishes.
	found := func() {
		// With PeerChirp's Hermes hooks installed, on_session_start registers
		// the new session for the Hermes process PeerChirp started; binding it
		// now lets the recipient use PeerChirp's tools during this first turn.
		if nativeID == "" && obs.HookSession != nil {
			if id, ok := obs.HookSession(pid, startedAt); ok && protocol.ValidateNativeID(id) == nil {
				nativeID, res.NativeID = id, id
				a.mu.Lock()
				a.active[id] = true
				a.mu.Unlock()
				if obs.Session != nil {
					obs.Session(id)
				}
			}
		}
		if marker == "" || res.Delivered {
			return
		}
		id, ok := a.findMarker(context.Background(), nativeID, marker, startedAt)
		if !ok {
			return
		}
		if nativeID == "" {
			nativeID, res.NativeID = id, id
			a.mu.Lock()
			a.active[id] = true
			a.mu.Unlock()
			if obs.Session != nil {
				obs.Session(id)
			}
		}
		res.Delivered = true
		res.Evidence = "Hermes state.db: session " + id + " recorded message " + marker
		if obs.Delivered != nil {
			obs.Delivered(res.Evidence)
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var waitErr error
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-tick.C:
			found()
		}
	}
	found()
	if m := sidRe.FindAllStringSubmatch(stderr.String(), -1); len(m) > 0 {
		sid := m[len(m)-1][1]
		if protocol.ValidateNativeID(sid) == nil && sid != nativeID {
			// Hermes continues a compressed conversation in a new session
			// and reports the id it ended in; follow it.
			if nativeID == "" && obs.Session != nil {
				obs.Session(sid)
			}
			nativeID, res.NativeID = sid, sid
		}
	}
	if marker != "" && nativeID != "" {
		res.ApprovalsDenied = a.pendingApprovals(nativeID, startedAt)
	}
	switch {
	case waitErr == nil:
		res.Completed = true
		if !res.Delivered {
			res.Delivered = true
			res.Evidence = "hermes chat exited 0 for session " + nativeID
		}
	default:
		msg := strings.TrimSpace(stdout.String() + "\n" + stderr.String())
		if tctx.Err() != nil {
			msg = "turn timed out or was cancelled: " + tctx.Err().Error()
		}
		res.Err = fmt.Errorf("hermes turn failed (%v): %s", waitErr, clip(msg, 800))
		if !res.Delivered && marker == "" {
			res.Uncertain = true
		}
	}
	if res.ApprovalsDenied > 0 {
		res.Evidence += fmt.Sprintf("; %d command(s) left waiting for approval (no person available)", res.ApprovalsDenied)
	}
	return res
}

// turnEnv is the environment for a PeerChirp-driven Hermes turn: approvals are
// kept on, and the launch token reaches PeerChirp's MCP server through the
// ${PEERCHIRP_LAUNCH_TOKEN} placeholder in Hermes' config.
func turnEnv(req adapter.TurnRequest) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HERMES_YOLO_MODE", "HERMES_EXEC_ASK", "PEERCHIRP_LAUNCH_TOKEN", "PEERCHIRP_HOME":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HERMES_EXEC_ASK=1", "PEERCHIRP_HOME="+req.PeerChirpHome, "PEERCHIRP_LAUNCH_TOKEN="+req.LaunchToken)
}

// findMarker finds the session holding a user message that carries marker.
func (a *Adapter) findMarker(ctx context.Context, nativeID, marker string, since time.Time) (string, bool) {
	db, err := open()
	if err != nil {
		return "", false
	}
	defer db.Close()
	var id string
	if nativeID != "" {
		err = db.QueryRowContext(ctx, `SELECT session_id FROM messages WHERE session_id=? AND role='user' AND instr(content, ?)>0 LIMIT 1`, nativeID, marker).Scan(&id)
	} else {
		err = db.QueryRowContext(ctx, `SELECT session_id FROM messages WHERE role='user' AND timestamp>=? AND instr(content, ?)>0 ORDER BY id DESC LIMIT 1`, float64(since.Add(-time.Minute).Unix()), marker).Scan(&id)
	}
	return id, err == nil && protocol.ValidateNativeID(id) == nil
}

// pendingApprovals counts tool results in this turn that Hermes left waiting
// for approval.
func (a *Adapter) pendingApprovals(nativeID string, since time.Time) int {
	db, err := open()
	if err != nil {
		return 0
	}
	defer db.Close()
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=? AND role='tool' AND timestamp>=? AND (instr(content,'pending_approval')>0 OR instr(content,'approval_required')>0)`, nativeID, float64(since.Unix())).Scan(&n)
	return n
}

// Contains implements adapter.Adapter.
func (a *Adapter) Contains(ctx context.Context, nativeID, marker string) (bool, error) {
	db, err := open()
	if err != nil {
		return false, err
	}
	defer db.Close()
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=? AND instr(content, ?)>0`, nativeID, marker).Scan(&n)
	return n > 0, err
}

type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Executable returns the Hermes CLI PeerChirp uses.
func Executable() (string, error) { return New().resolve(nil) }

// PluginDir is where Hermes loads the PeerChirp plugin from.
func PluginDir() string { return filepath.Join(Home(), "plugins", "peerchirp") }

// PluginInstalled reports whether the PeerChirp plugin is in Hermes' plugin
// directory.
func PluginInstalled() bool {
	_, err := os.Stat(filepath.Join(PluginDir(), "plugin.yaml"))
	return err == nil
}

// OpenHints implements adapter.Opener.
func (a *Adapter) OpenHints(si protocol.SessionInfo) []protocol.OpenHint {
	return []protocol.OpenHint{{Where: "terminal", How: "hermes --resume " + si.NativeID}}
}
