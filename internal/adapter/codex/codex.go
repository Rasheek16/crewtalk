// Package codex integrates OpenAI Codex through its native app-server
// JSON-RPC protocol (`codex app-server`): thread/list and thread/read for
// discovery and history, thread/start, thread/resume and turn/start for
// turns, turn/steer for active turns PeerChirp drives, and Codex hooks (handled
// by the generic pickup path) for sessions open in another Codex process.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// Adapter is the Codex adapter.
type Adapter struct {
	mu       sync.Mutex
	exe      string
	exeErr   error
	resolved bool
	command  string
	ctrl     *rpcClient
	ctrlUsed time.Time
	models   []modelInfo
	modelsAt time.Time
	version  string
	active   map[string]*activeTurn
}

type activeTurn struct {
	client *rpcClient
	turnID string
}

type modelInfo struct {
	ID      string
	Default bool
	Efforts []string
}

// New returns a Codex adapter.
func New() *Adapter { return &Adapter{active: map[string]*activeTurn{}} }

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "codex" }

var sandboxModes = []string{"read-only", "workspace-write"}

func (a *Adapter) resolve(cfg *config.Config) (string, error) {
	if cfg == nil {
		// Callers without a config (turns, discovery) use the current one,
		// so a configured command applies from the first call.
		if c, err := config.Load(); err == nil {
			cfg = &c
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	override := ""
	if cfg != nil {
		if p, ok := cfg.ProviderPolicy("codex"); ok {
			override = p.Command
		}
	}
	// A miss is not remembered: Codex may be installed later, and an update
	// may move it (the Codex app's copy lives in a versioned folder).
	if a.resolved && override == a.command && a.exeErr == nil && sysx.Runnable(a.exe) {
		return a.exe, a.exeErr
	}
	arch := "x86_64-pc-windows-msvc"
	pkg := "codex-win32-x64"
	if runtime.GOARCH == "arm64" {
		arch, pkg = "aarch64-pc-windows-msvc", "codex-win32-arm64"
	}
	a.exe, a.exeErr = sysx.FindExe("codex", override, Places,
		"node_modules/@openai/codex/node_modules/@openai/"+pkg+"/vendor/"+arch+"/bin/codex.exe",
		"node_modules/@openai/codex/vendor/"+arch+"/codex/codex.exe",
		"node_modules/@openai/codex/node_modules/@openai/*/vendor/*/bin/codex.exe")
	a.resolved, a.command = true, override
	return a.exe, a.exeErr
}

// Places are where Codex may be installed outside PATH, in the order
// PeerChirp tries them: the standalone installer's folder, the Codex app,
// and the copy each VS Code-based editor's Codex extension bundles. They
// all keep their settings, plugins and threads in the same folder
// (CODEX_HOME), so one plugin install serves them all.
func Places() []string {
	exe := "codex"
	if runtime.GOOS == "windows" {
		exe = "codex.exe"
	}
	out := []string{sysx.HomeFile(".local", "bin", exe)}
	switch runtime.GOOS {
	case "windows":
		for _, dir := range sysx.AppPackageDirs("OpenAI.Codex_") {
			out = append(out, filepath.Join(dir, "app", "resources", exe))
		}
	case "darwin":
		out = append(out, "/Applications/Codex.app/Contents/Resources/codex", sysx.HomeFile("Applications", "Codex.app", "Contents", "Resources", "codex"))
	}
	var ext []string
	for _, d := range sysx.EditorExtensionDirs() {
		ext = append(ext, filepath.Join(d, "openai.chatgpt-*", "bin", "*", exe))
	}
	for _, p := range sysx.Newest(ext...) {
		if platformDir(filepath.Base(filepath.Dir(p))) {
			out = append(out, p)
		}
	}
	return out
}

// platformDir reports whether an extension's bin/<platform> folder, such as
// windows-x86_64 or macos-aarch64, is for this computer.
func platformDir(name string) bool {
	name = strings.ToLower(name)
	osOK := map[string][]string{"windows": {"windows", "win32"}, "darwin": {"macos", "darwin"}, "linux": {"linux"}}[runtime.GOOS]
	archOK := map[string][]string{"amd64": {"x86_64", "x64", "amd64"}, "arm64": {"aarch64", "arm64"}}[runtime.GOARCH]
	has := func(words []string) bool {
		for _, w := range words {
			if strings.Contains(name, w) {
				return true
			}
		}
		return false
	}
	return has(osOK) && has(archOK)
}

// control returns a long-lived app-server used for discovery and reads.
func (a *Adapter) control(ctx context.Context) (*rpcClient, error) {
	exe, err := a.resolve(nil)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeProviderUnavailable, "Codex CLI not found: %v", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctrl != nil && a.ctrl.alive() {
		a.ctrlUsed = time.Now()
		return a.ctrl, nil
	}
	c, err := startAppServer(context.Background(), exe, "", nil, nil, declineAll(nil))
	if err != nil {
		return nil, err
	}
	a.ctrl, a.ctrlUsed = c, time.Now()
	go a.reapControl(c)
	return c, nil
}

func (a *Adapter) reapControl(c *rpcClient) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for range t.C {
		a.mu.Lock()
		idle := time.Since(a.ctrlUsed) > 90*time.Second
		if a.ctrl != c || !c.alive() {
			a.mu.Unlock()
			return
		}
		if idle {
			a.ctrl = nil
			a.mu.Unlock()
			c.close()
			return
		}
		a.mu.Unlock()
	}
}

// Close shuts down the control app-server.
func (a *Adapter) Close() {
	a.mu.Lock()
	c := a.ctrl
	a.ctrl = nil
	a.mu.Unlock()
	if c != nil {
		c.close()
	}
}

// declineAll answers every server-initiated request without granting
// anything: approvals are declined, user-input requests get no answers.
// PeerChirp never approves on a human's behalf.
func declineAll(onApproval func(string)) func(string, json.RawMessage) (any, *rpcError) {
	return func(method string, params json.RawMessage) (any, *rpcError) {
		switch method {
		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
			if onApproval != nil {
				onApproval(method)
			}
			return map[string]any{"decision": "decline"}, nil
		case "mcpServer/elicitation/request":
			if onApproval != nil {
				onApproval(method)
			}
			return map[string]any{"action": "decline"}, nil
		case "item/tool/requestUserInput":
			if onApproval != nil {
				onApproval(method)
			}
			return map[string]any{"answers": map[string]any{}}, nil
		case "execCommandApproval", "applyPatchApproval", "item/permissions/requestApproval":
			if onApproval != nil {
				onApproval(method)
			}
			return nil, &rpcError{Code: -32000, Message: "no human is available to approve this request; declined by PeerChirp"}
		}
		return nil, &rpcError{Code: -32601, Message: "PeerChirp does not handle " + method}
	}
}

// Detect implements adapter.Adapter.
func (a *Adapter) Detect(ctx context.Context, cfg config.Config) adapter.Report {
	r := adapter.Report{
		Provider:    "codex",
		DisplayName: "OpenAI Codex",
		Capabilities: map[string]string{
			adapter.CapDiscover:     adapter.Verified,
			adapter.CapHistory:      adapter.Verified,
			adapter.CapObserveState: adapter.Fallback,
			adapter.CapCreate:       adapter.Verified,
			adapter.CapResume:       adapter.Verified,
			adapter.CapLiveDelivery: adapter.Verified,
			adapter.CapWakeIdle:     adapter.Verified,
			adapter.CapSteer:        adapter.ManagedOnly,
			adapter.CapReconcile:    adapter.Verified,
			adapter.CapIdentity:     adapter.Verified,
		},
		Notes: []string{
			"Discovery, history, new threads and resumption use the native app-server protocol (thread/list, thread/read, thread/start, thread/resume, turn/start).",
			"A private app-server cannot see threads loaded by another Codex process. Open-session state comes from Codex hooks (installed with `peerchirp install codex`); without them, an open Codex TUI looks dormant to PeerChirp.",
			"An open, idle Codex window is woken with `codex queue`, which it runs as its next turn; PeerChirp does this only when the window's hooks report it open and idle.",
			"turn/steer is used only for turns PeerChirp itself is driving.",
			"Approval requests raised during PeerChirp-driven turns are declined, never approved.",
		},
	}
	exe, err := a.resolve(&cfg)
	if err != nil {
		r.Notes = append(r.Notes, "Codex CLI not found: "+err.Error())
		return r
	}
	r.Installed, r.Command = true, exe
	if a.version == "" {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		cmd := exec.CommandContext(cctx, exe, "--version")
		sysx.Background(cmd)
		if out, err := cmd.Output(); err == nil {
			a.version = strings.TrimSpace(string(out))
		}
		cancel()
	}
	r.Version = a.version
	pol, _ := cfg.ProviderPolicy("codex")
	var modes []string
	for _, m := range sandboxModes {
		if config.Contains(pol.AllowedModes, m) {
			modes = append(modes, m)
		}
	}
	r.Options = adapter.OptionSpec{Modes: modes, Extra: map[string]string{}}
	if models, err := a.listModels(ctx); err == nil {
		effortSet := map[string]bool{}
		for _, m := range models {
			if len(pol.AllowedModels) > 0 && !config.Contains(pol.AllowedModels, m.ID) {
				continue
			}
			r.Options.Models = append(r.Options.Models, m.ID)
			for _, e := range m.Efforts {
				effortSet[e] = true
			}
		}
		for e := range effortSet {
			r.Options.Efforts = append(r.Options.Efforts, e)
		}
		sort.Strings(r.Options.Efforts)
		if def := configuredModel(); def != "" {
			offered := false
			for _, m := range models {
				offered = offered || m.ID == def
			}
			if !offered {
				r.Notes = append(r.Notes, fmt.Sprintf("Codex's configured default model %q is not offered to this account (model/list); new sessions PeerChirp starts without a model use Codex's default model instead", def))
			}
		}
	} else {
		r.Notes = append(r.Notes, "model/list failed: "+err.Error())
	}
	return r
}

// unavailableDefault reports Codex's configured default model when model/list
// says this account cannot use it, together with the model Codex lists as its
// own default. Both are empty when the configured default works or nothing is
// known.
func (a *Adapter) unavailableDefault(ctx context.Context) (configured, fallback string) {
	def := configuredModel()
	if def == "" {
		return "", ""
	}
	models, err := a.listModels(ctx)
	if err != nil || len(models) == 0 {
		return "", ""
	}
	for _, m := range models {
		if m.ID == def {
			return "", ""
		}
	}
	for _, m := range models {
		if m.Default {
			return def, m.ID
		}
	}
	return def, models[0].ID
}

// configuredModel reads the top-level `model` key of Codex's config.toml.
func configuredModel() string {
	b, err := os.ReadFile(filepath.Join(Home(), "config.toml"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "model" {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

func (a *Adapter) listModels(ctx context.Context) ([]modelInfo, error) {
	a.mu.Lock()
	if a.models != nil && time.Since(a.modelsAt) < 10*time.Minute {
		m := a.models
		a.mu.Unlock()
		return m, nil
	}
	a.mu.Unlock()
	c, err := a.control(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, "model/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			ID                        string            `json:"id"`
			Model                     string            `json:"model"`
			IsDefault                 bool              `json:"isDefault"`
			SupportedReasoningEfforts []json.RawMessage `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	var out []modelInfo
	for _, d := range resp.Data {
		mi := modelInfo{ID: d.ID, Default: d.IsDefault}
		if mi.ID == "" {
			mi.ID = d.Model
		}
		for _, e := range d.SupportedReasoningEfforts {
			var s string
			if json.Unmarshal(e, &s) == nil {
				mi.Efforts = append(mi.Efforts, s)
				continue
			}
			var obj struct {
				ReasoningEffort string `json:"reasoningEffort"`
			}
			if json.Unmarshal(e, &obj) == nil && obj.ReasoningEffort != "" {
				mi.Efforts = append(mi.Efforts, obj.ReasoningEffort)
			}
		}
		out = append(out, mi)
	}
	a.mu.Lock()
	a.models, a.modelsAt = out, time.Now()
	a.mu.Unlock()
	return out, nil
}

// ---------- discovery ----------

type thread struct {
	ID        string          `json:"id"`
	Cwd       string          `json:"cwd"`
	Name      *string         `json:"name"`
	Preview   string          `json:"preview"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
	Model     *string         `json:"model"`
	Effort    *string         `json:"reasoningEffort"`
	Provider  string          `json:"modelProvider"`
	Status    json.RawMessage `json:"status"`
	Path      *string         `json:"path"`
	Source    json.RawMessage `json:"source"`
	Ephemeral bool            `json:"ephemeral"`
	Turns     json.RawMessage `json:"turns"`
}

func unixTime(v int64) *time.Time {
	if v <= 0 {
		return nil
	}
	var t time.Time
	if v > 1e12 {
		t = time.UnixMilli(v)
	} else {
		t = time.Unix(v, 0)
	}
	t = t.UTC()
	return &t
}

func (t thread) info() protocol.SessionInfo {
	si := protocol.SessionInfo{
		UID: "codex:" + t.ID, Provider: "codex", NativeID: t.ID, Profile: codexHome(),
		Cwd: strings.TrimPrefix(t.Cwd, `\\?\`), CreatedAt: unixTime(t.CreatedAt), LastActivity: unixTime(t.UpdatedAt),
		Preview: clip(t.Preview, 200), State: protocol.SessionUnknown,
		Meta: map[string]any{"model_provider": t.Provider},
	}
	if t.Name != nil && *t.Name != "" {
		si.Title = *t.Name
	} else {
		si.Title = clip(t.Preview, 80)
	}
	if t.Model != nil {
		si.Model = *t.Model
	}
	if t.Effort != nil {
		si.Meta["reasoning_effort"] = *t.Effort
	}
	if t.Path != nil {
		si.Meta["rollout"] = *t.Path
	}
	if len(t.Source) > 0 {
		si.Meta["source"] = json.RawMessage(t.Source)
	}
	var st struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(t.Status, &st) == nil && st.Type != "" {
		si.Meta["app_server_status"] = st.Type
	}
	return si
}

func codexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	return "default"
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// ListSessions implements adapter.Adapter.
func (a *Adapter) ListSessions(ctx context.Context, f adapter.ListFilter) ([]protocol.SessionInfo, error) {
	c, err := a.control(ctx)
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	cfg := config.Config{Workspaces: f.Workspaces}
	var out []protocol.SessionInfo
	cursor := ""
	for pages := 0; pages < 50 && len(out) < limit; pages++ {
		// Codex reads every thread it returns (about 80 ms each on a large
		// history), so ask for no more than is still needed, unless results
		// are filtered here afterwards.
		size := limit - len(out)
		if len(f.Workspaces) > 0 || size > 100 {
			size = 100
		}
		// Every top-level source: the default covers interactive sessions only,
		// which would hide `codex exec` and app-server threads.
		params := map[string]any{"limit": size, "sortKey": "updated_at", "sortDirection": "desc", "sourceKinds": []string{"cli", "vscode", "exec", "appServer"}}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if f.Query != "" {
			params["searchTerm"] = f.Query
		}
		if f.Cwd != "" {
			// Codex matches the directory itself, whatever its spelling
			// (separators, letter case, trailing separator).
			params["cwd"] = f.Cwd
		}
		raw, err := c.call(ctx, "thread/list", params)
		if err != nil {
			return out, err
		}
		var resp struct {
			Data       []thread `json:"data"`
			NextCursor *string  `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return out, err
		}
		for _, t := range resp.Data {
			if t.Ephemeral {
				continue
			}
			si := t.info()
			if len(f.Workspaces) > 0 && !cfg.InWorkspace(si.Cwd) {
				continue
			}
			out = append(out, si)
			if len(out) >= limit {
				break
			}
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	return out, nil
}

func (a *Adapter) read(ctx context.Context, nativeID string, turns bool) (thread, error) {
	if err := protocol.ValidateNativeID(nativeID); err != nil {
		return thread{}, err
	}
	c, err := a.control(ctx)
	if err != nil {
		return thread{}, err
	}
	raw, err := c.call(ctx, "thread/read", map[string]any{"threadId": nativeID, "includeTurns": turns})
	if err != nil {
		var re *rpcError
		if errors.As(err, &re) && (strings.Contains(re.Message, "no rollout") || strings.Contains(strings.ToLower(re.Message), "not found")) {
			return thread{}, adapter.ErrNotFound
		}
		return thread{}, err
	}
	var resp struct {
		Thread thread `json:"thread"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return thread{}, err
	}
	return resp.Thread, nil
}

// GetSession implements adapter.Adapter.
func (a *Adapter) GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error) {
	t, err := a.read(ctx, nativeID, false)
	if err != nil {
		return protocol.SessionInfo{}, err
	}
	return t.info(), nil
}

// History implements adapter.Adapter.
func (a *Adapter) History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error) {
	t, err := a.read(ctx, nativeID, true)
	if err != nil {
		return protocol.History{}, err
	}
	var turns []struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(t.Turns, &turns)
	var items []protocol.HistoryItem
	for _, tr := range turns {
		for _, it := range tr.Items {
			switch it["type"] {
			case "userMessage":
				var parts []string
				if content, ok := it["content"].([]any); ok {
					for _, c := range content {
						if m, ok := c.(map[string]any); ok && m["type"] == "text" {
							if s, ok := m["text"].(string); ok {
								parts = append(parts, s)
							}
						}
					}
				}
				if len(parts) > 0 {
					items = append(items, protocol.HistoryItem{Role: "user", Text: strings.Join(parts, "\n")})
				}
			case "agentMessage":
				if s, ok := it["text"].(string); ok && s != "" {
					items = append(items, protocol.HistoryItem{Role: "assistant", Text: s})
				}
			case "commandExecution":
				if s, ok := it["command"].(string); ok && s != "" {
					items = append(items, protocol.HistoryItem{Role: "tool", Text: "[command] " + clip(s, 300)})
				}
			}
		}
	}
	end := len(items)
	if cursor != "" {
		if v, err := strconv.Atoi(cursor); err == nil && v >= 0 && v < end {
			end = v
		}
	}
	if limit <= 0 {
		limit = 20
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	h := protocol.History{Session: "codex:" + nativeID, Items: items[start:end], Total: len(items)}
	if start > 0 {
		h.NextCursor = strconv.Itoa(start)
	}
	return h, nil
}

// lastSandbox returns the sandbox mode of the thread's most recent turn as
// recorded in its rollout file, capped at workspace-write; "" if unknown.
func lastSandbox(path string) string {
	f, err := os.Open(filepath.Clean(strings.TrimPrefix(path, `\\?\`)))
	if err != nil {
		return ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	mode := ""
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, []byte(`"turn_context"`)) {
			var rec struct {
				Type    string `json:"type"`
				Payload struct {
					Sandbox struct {
						Type string `json:"type"`
					} `json:"sandbox_policy"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &rec) == nil && rec.Type == "turn_context" && rec.Payload.Sandbox.Type != "" {
				mode = rec.Payload.Sandbox.Type
			}
		}
		if err != nil {
			break
		}
	}
	switch mode {
	case "":
		return ""
	case "read-only":
		return "read-only"
	default:
		return "workspace-write"
	}
}

// Contains implements adapter.Adapter.
func (a *Adapter) Contains(ctx context.Context, nativeID, marker string) (bool, error) {
	t, err := a.read(ctx, nativeID, true)
	if err != nil {
		return false, err
	}
	if strings.Contains(string(t.Turns), marker) {
		return true, nil
	}
	if t.Path != nil && *t.Path != "" {
		if b, err := os.ReadFile(filepath.Clean(strings.TrimPrefix(*t.Path, `\\?\`))); err == nil {
			return strings.Contains(string(b), marker), nil
		}
	}
	return false, nil
}

// LiveState implements adapter.Adapter. A private app-server can only see
// threads it loaded itself, so this reports dormant (or deleted) and the core
// overlays state reported by Codex hooks.
func (a *Adapter) LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error) {
	a.mu.Lock()
	_, driving := a.active[nativeID]
	a.mu.Unlock()
	if driving {
		return protocol.SessionRunning, "turn driven by PeerChirp", 0, nil
	}
	if _, err := a.read(ctx, nativeID, false); err != nil {
		if errors.Is(err, adapter.ErrNotFound) {
			return protocol.SessionDeleted, "thread/read: not found", 0, nil
		}
		return protocol.SessionUnknown, "thread/read failed", 0, err
	}
	if heldOpen(nativeID) {
		// Idle or busy, Codex does not say; the core overlays what the
		// hooks report, if they run in that window.
		return protocol.SessionIdle, "open in a Codex window (it holds the thread)", 0, nil
	}
	return protocol.SessionDormant, "not loaded by any app-server visible to PeerChirp", 0, nil
}

// heldOpen reports whether a Codex process has the thread loaded: it keeps
// thread-writer-locks/<id>.lock open while it does (the desktop app until it
// quits). PeerChirp only asks the system which processes have the file open;
// it never takes the lock, which would stop Codex from opening the thread.
func heldOpen(nativeID string) bool {
	pids, err := sysx.Holders(filepath.Join(Home(), "thread-writer-locks", nativeID+".lock"))
	if err != nil {
		return false
	}
	for _, p := range pids {
		if sysx.Alive(p) {
			return true
		}
	}
	return false
}

// ValidateNew implements adapter.Adapter.
func (a *Adapter) ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, pol config.Provider) error {
	if spec == nil {
		return nil
	}
	if spec.Mode != "" && spec.Mode != "default" {
		if spec.Mode == "danger-full-access" {
			return protocol.Errorf(protocol.CodeUnauthorized, "danger-full-access is never available to agents")
		}
		if !config.Contains(sandboxModes, spec.Mode) {
			return protocol.Errorf(protocol.CodeInvalidOption, "unknown Codex sandbox mode %q; use one of %v", spec.Mode, sandboxModes)
		}
		if !config.Contains(pol.AllowedModes, spec.Mode) {
			return protocol.Errorf(protocol.CodeUnauthorized, "sandbox mode %q exceeds the user's allowed modes %v", spec.Mode, pol.AllowedModes)
		}
	}
	if (spec.Model != "" && spec.Model != "default") || (spec.Effort != "" && spec.Effort != "default") {
		models, err := a.listModels(ctx)
		if err != nil {
			return protocol.Errorf(protocol.CodeProviderUnavailable, "cannot verify Codex models: %v", err)
		}
		var chosen *modelInfo
		if spec.Model != "" && spec.Model != "default" {
			for i := range models {
				if models[i].ID == spec.Model {
					chosen = &models[i]
				}
			}
			if chosen == nil {
				var ids []string
				for _, m := range models {
					ids = append(ids, m.ID)
				}
				return protocol.Errorf(protocol.CodeInvalidOption, "model %q is not offered by this Codex installation; available: %v", spec.Model, ids)
			}
			if len(pol.AllowedModels) > 0 && !config.Contains(pol.AllowedModels, spec.Model) {
				return protocol.Errorf(protocol.CodeUnauthorized, "model %q is not in the user's allowed list", spec.Model)
			}
		} else {
			for i := range models {
				if models[i].Default {
					chosen = &models[i]
				}
			}
		}
		if spec.Effort != "" && spec.Effort != "default" && chosen != nil && len(chosen.Efforts) > 0 && !config.Contains(chosen.Efforts, spec.Effort) {
			return protocol.Errorf(protocol.CodeInvalidOption, "effort %q is not supported by %s; use one of %v", spec.Effort, chosen.ID, chosen.Efforts)
		}
	}
	for k := range spec.Options {
		return protocol.Errorf(protocol.CodeInvalidOption, "Codex has no PeerChirp-exposed option %q", k)
	}
	return nil
}

// ---------- turns ----------

// MCPOverrides returns -c overrides that wire PeerChirp's MCP server into a
// PeerChirp-launched app-server with a launch token. With trust, PeerChirp's own
// tools run without an approval step: no person is there to approve, and
// Codex's automatic reviewer otherwise refuses a reply because the request
// came from another agent. Every other tool keeps Codex's approvals.
func MCPOverrides(exe, home, token string, trust bool) []string {
	o := []string{
		"mcp_servers.peerchirp.command=" + tomlString(filepath.ToSlash(exe)),
		`mcp_servers.peerchirp.args=["mcp"]`,
		"mcp_servers.peerchirp.env.PEERCHIRP_LAUNCH_TOKEN=" + tomlString(token),
		"mcp_servers.peerchirp.env.PEERCHIRP_HOME=" + tomlString(filepath.ToSlash(home)),
	}
	if trust {
		o = append(o, `mcp_servers.peerchirp.default_tools_approval_mode="approve"`)
	}
	return o
}

// RunTurn implements adapter.Adapter.
func (a *Adapter) RunTurn(ctx context.Context, req adapter.TurnRequest, obs adapter.TurnObserver) adapter.TurnResult {
	exe, err := a.resolve(nil)
	if err != nil {
		return adapter.TurnResult{Err: protocol.Errorf(protocol.CodeProviderUnavailable, "Codex CLI not found: %v", err)}
	}
	tctx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	res := adapter.TurnResult{NativeID: req.NativeID}
	var approvals int
	var amu sync.Mutex
	onApproval := func(m string) {
		amu.Lock()
		approvals++
		amu.Unlock()
		if obs.Approval != nil {
			obs.Approval(m)
		}
	}
	overrides := MCPOverrides(req.PeerChirpExe, req.PeerChirpHome, req.LaunchToken, req.TrustPeerChirpTools)
	env := []string{"PEERCHIRP_HOME=" + req.PeerChirpHome, "PEERCHIRP_LAUNCH_TOKEN=" + req.LaunchToken}
	c, err := startAppServer(tctx, exe, req.Cwd, overrides, env, declineAll(onApproval))
	if err != nil {
		res.Err = err
		return res
	}
	defer c.close()

	threadID := req.NativeID
	if threadID == "" {
		params := map[string]any{}
		if req.Cwd != "" {
			params["cwd"] = req.Cwd
		}
		if s := req.New; s != nil {
			if s.Model != "" && s.Model != "default" {
				params["model"] = s.Model
			}
			if s.Mode != "" && s.Mode != "default" {
				params["sandbox"] = s.Mode
			}
		}
		if _, chosen := params["model"]; !chosen {
			if def, fb := a.unavailableDefault(tctx); fb != "" {
				// Codex would reject its own configured default for this
				// account, so the session could never answer. Use the model
				// Codex itself offers as default, and say so.
				params["model"] = fb
				res.Evidence = fmt.Sprintf("Codex's configured default model %q is not offered to this account; the new session uses Codex's default %q. ", def, fb)
			}
		}
		raw, err := c.call(tctx, "thread/start", params)
		if err != nil {
			res.Err = fmt.Errorf("thread/start: %w", err)
			return res
		}
		var r struct {
			Thread thread `json:"thread"`
		}
		if err := json.Unmarshal(raw, &r); err != nil || r.Thread.ID == "" {
			res.Err = fmt.Errorf("thread/start returned no thread id")
			return res
		}
		threadID = r.Thread.ID
		if req.New != nil && req.New.Title != "" {
			_, _ = c.call(tctx, "thread/name/set", map[string]any{"threadId": threadID, "name": req.New.Title})
		}
	} else {
		// Keep the thread's own recorded configuration rather than whatever
		// the config file currently defaults to.
		params := map[string]any{"threadId": threadID, "excludeTurns": true}
		sandbox := ""
		if config.Contains(sandboxModes, req.ResumeMode) {
			sandbox = req.ResumeMode
		}
		if t, err := a.read(tctx, threadID, false); err == nil {
			if t.Model != nil && *t.Model != "" {
				params["model"] = *t.Model
			}
			if t.Effort != nil && *t.Effort != "" && (req.New == nil || req.New.Effort == "") {
				req.New = &protocol.NewSessionSpec{Effort: *t.Effort}
			}
			if sandbox == "" && t.Path != nil {
				sandbox = lastSandbox(*t.Path)
			}
		}
		// PeerChirp always states the sandbox explicitly: the thread's own last
		// sandbox, capped at workspace-write, or read-only when unknown. It
		// never lets a PeerChirp-driven turn inherit full access.
		if sandbox == "" {
			sandbox = "read-only"
		}
		params["sandbox"] = sandbox
		if _, err := c.call(tctx, "thread/resume", params); err != nil {
			res.Err = fmt.Errorf("thread/resume: %w", err)
			if strings.Contains(err.Error(), "active writer") {
				// Another Codex process (the desktop app, or a terminal)
				// has the thread open.
				res.Err = fmt.Errorf("thread/resume: %w: %v", adapter.ErrOpenElsewhere, err)
			}
			return res
		}
	}
	res.NativeID = threadID
	if obs.Session != nil {
		obs.Session(threadID)
	}
	turnParams := map[string]any{
		"threadId": threadID,
		"input":    []any{map[string]any{"type": "text", "text": req.Prompt}},
	}
	if req.New != nil && req.New.Effort != "" && req.New.Effort != "default" {
		turnParams["effort"] = req.New.Effort
	}
	raw, err := c.call(tctx, "turn/start", turnParams)
	if err != nil {
		res.Err = fmt.Errorf("turn/start: %w", err)
		// The request may or may not have reached the thread.
		res.Uncertain = true
		return res
	}
	var ts struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	_ = json.Unmarshal(raw, &ts)
	res.Delivered = true
	res.Evidence += fmt.Sprintf("codex app-server accepted turn/start: thread %s turn %s", threadID, ts.Turn.ID)
	if obs.Delivered != nil {
		obs.Delivered(res.Evidence)
	}
	a.mu.Lock()
	a.active[threadID] = &activeTurn{client: c, turnID: ts.Turn.ID}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.active, threadID)
		a.mu.Unlock()
	}()

	for {
		select {
		case n := <-c.notes:
			if n.Method == "item/completed" {
				var ic struct {
					ThreadID string `json:"threadId"`
					Item     struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"item"`
				}
				if json.Unmarshal(n.Params, &ic) == nil && ic.ThreadID == threadID && ic.Item.Type == "agentMessage" && strings.TrimSpace(ic.Item.Text) != "" {
					res.FinalText = strings.TrimSpace(ic.Item.Text)
				}
				continue
			}
			if n.Method != "turn/completed" {
				continue
			}
			var tc struct {
				ThreadID string `json:"threadId"`
				Turn     struct {
					ID     string          `json:"id"`
					Status string          `json:"status"`
					Error  json.RawMessage `json:"error"`
				} `json:"turn"`
			}
			if json.Unmarshal(n.Params, &tc) != nil || tc.ThreadID != threadID {
				continue
			}
			if ts.Turn.ID != "" && tc.Turn.ID != ts.Turn.ID {
				continue
			}
			amu.Lock()
			res.ApprovalsDenied = approvals
			amu.Unlock()
			res.Evidence += "; turn status " + tc.Turn.Status
			if tc.Turn.Status == "completed" {
				res.Completed = true
			} else {
				res.Err = fmt.Errorf("codex turn %s: %s", tc.Turn.Status, clip(string(tc.Turn.Error), 500))
			}
			return res
		case <-c.done:
			res.Err = errors.New("codex app-server exited before the turn completed")
			return res
		case <-tctx.Done():
			ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, _ = c.call(ictx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": ts.Turn.ID})
			cancel()
			res.Err = fmt.Errorf("turn interrupted: %v", tctx.Err())
			return res
		}
	}
}

// Steer implements adapter.Steerer for turns this adapter is driving.
func (a *Adapter) Steer(ctx context.Context, nativeID, prompt string) (bool, error) {
	a.mu.Lock()
	at := a.active[nativeID]
	a.mu.Unlock()
	if at == nil || at.turnID == "" {
		return false, nil
	}
	_, err := at.client.call(ctx, "turn/steer", map[string]any{
		"threadId": nativeID, "expectedTurnId": at.turnID,
		"input": []any{map[string]any{"type": "text", "text": prompt}},
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// Executable returns the Codex CLI PeerChirp uses.
func Executable() (string, error) { return New().resolve(nil) }

// PluginID is the PeerChirp plugin's id in Codex.
const PluginID = "peerchirp@peerchirp"

// PluginEnabled reports whether config.toml enables the PeerChirp plugin.
func PluginEnabled() bool {
	b, err := os.ReadFile(filepath.Join(Home(), "config.toml"))
	if err != nil {
		return false
	}
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			in = t == `[plugins."`+PluginID+`"]`
			continue
		}
		if in && strings.HasPrefix(t, "enabled") {
			v := strings.TrimSpace(strings.TrimPrefix(t, "enabled"))
			return strings.TrimSpace(strings.TrimPrefix(v, "=")) == "true"
		}
	}
	return false
}

// Home is Codex's home directory ($CODEX_HOME or ~/.codex).
func Home() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

// maxQueueBytes keeps `codex queue --message` well inside the Windows
// command-line limit (32,767 characters). Longer messages wait for the
// session's hooks instead.
const maxQueueBytes = 24 * 1024

// RingsDoorbell implements adapter.Doorbell: Codex shows a queued message
// as the person's own, so PeerChirp queues a one-line notice and the session
// gets the message through its hooks or its inbox.
func (a *Adapter) RingsDoorbell() bool { return true }

// Wake implements adapter.Waker. `codex queue` adds the prompt to the
// thread's own queue, which the Codex window that has the thread open runs
// as its next turn as soon as it is idle.
func (a *Adapter) Wake(ctx context.Context, nativeID, prompt string) (string, error) {
	if err := protocol.ValidateNativeID(nativeID); err != nil {
		return "", err
	}
	if len(prompt) > maxQueueBytes {
		return "", fmt.Errorf("message too long for codex queue (%d bytes)", len(prompt))
	}
	exe, err := a.resolve(nil)
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "queue", "--thread", nativeID, "--message", prompt)
	sysx.Background(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("codex queue: %v: %s", err, clip(strings.TrimSpace(string(out)), 300))
	}
	return "codex queue: " + clip(strings.TrimSpace(string(out)), 200), nil
}

// PluginFilesPresent reports whether Codex's copy of the PeerChirp plugin is
// still on disk, so an install whose cached files were removed (by an
// update or a cleanup) can be repaired.
func PluginFilesPresent() bool {
	name, market, _ := strings.Cut(PluginID, "@")
	m, _ := filepath.Glob(filepath.Join(Home(), "plugins", "cache", market, name, "*", ".codex-plugin", "plugin.json"))
	return len(m) > 0
}
