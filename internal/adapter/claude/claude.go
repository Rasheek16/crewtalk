// Package claude integrates Anthropic Claude Code through its documented
// native interfaces:
//
//   - session discovery and history: read-only parsing of the transcripts
//     Claude Code writes under ~/.claude/projects (never modified);
//   - live state: `claude agents --json` (interactive and background sessions);
//   - new sessions: `claude -p --session-id <uuid>`;
//   - resuming: `claude -p --resume <id>` in the session's original directory;
//   - delivery into running sessions: Claude Code hooks (handled by the
//     generic pickup path, see internal/hooks).
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// Adapter is the Claude Code adapter.
type Adapter struct {
	mu        sync.Mutex
	exe       string
	exeErr    error
	resolved  bool
	command   string
	cache     map[string]cached
	live      map[string]liveEntry
	liveAt    time.Time
	liveErr   error
	version   string
	versionAt time.Time
}

type cached struct {
	size  int64
	mtime time.Time
	info  protocol.SessionInfo
}

type liveEntry struct {
	state protocol.SessionState
	pid   int
	kind  string
}

// New returns a Claude Code adapter.
func New() *Adapter { return &Adapter{cache: map[string]cached{}} }

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "claude" }

// Efforts supported by Claude Code's --effort flag.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// allModes are Claude Code permission modes PeerChirp may pass. bypassPermissions
// is never passed, whatever the configuration says.
var allModes = []string{"plan", "dontAsk", "manual", "default", "acceptEdits", "auto"}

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
		if p, ok := cfg.ProviderPolicy("claude"); ok {
			override = p.Command
		}
	}
	// A miss is not remembered: Claude Code may be installed later, and an
	// update may move it (an editor extension's copy lives in a versioned
	// folder).
	if a.resolved && override == a.command && a.exeErr == nil && sysx.Runnable(a.exe) {
		return a.exe, a.exeErr
	}
	a.exe, a.exeErr = sysx.FindExe("claude", override, Places,
		"node_modules/@anthropic-ai/claude-code/bin/claude.exe",
		"../node_modules/@anthropic-ai/claude-code/bin/claude.exe")
	a.resolved, a.command = true, override
	return a.exe, a.exeErr
}

// Places are where Claude Code may be installed outside PATH, in the order
// PeerChirp tries them: the native installer's folder, the copy each VS
// Code-based editor's Claude Code extension bundles, and the copy the
// Claude desktop app downloads. Every one of them keeps its settings,
// plugins and sessions in the same folder, so one plugin install serves
// them all.
func Places() []string {
	exe := "claude"
	if runtime.GOOS == "windows" {
		exe = "claude.exe"
	}
	out := []string{sysx.HomeFile(".local", "bin", exe)}
	var ext []string
	for _, d := range sysx.EditorExtensionDirs() {
		ext = append(ext, filepath.Join(d, "anthropic.claude-code-*", "resources", "native-binary", exe))
	}
	out = append(out, sysx.Newest(ext...)...)
	switch runtime.GOOS {
	case "windows":
		out = append(out, sysx.Newest(
			filepath.Join(os.Getenv("APPDATA"), "Claude", "claude-code", "*", exe),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages", "Claude_*", "LocalCache", "Roaming", "Claude", "claude-code", "*", exe))...)
	case "darwin":
		out = append(out, sysx.Newest(sysx.HomeFile("Library", "Application Support", "Claude", "claude-code", "*", exe))...)
	}
	return out
}

// WakeMinVersion is the oldest Claude Code release PeerChirp's background wait
// hook was tested with. Its asyncRewake field must run the hook in the
// background; a release that ran it in the foreground would hold the session.
var WakeMinVersion = [3]int{2, 1, 337}

// SupportsWake reports whether the installed Claude Code runs PeerChirp's
// background wait hook in the background. Unknown means no.
func SupportsWake(ctx context.Context) bool {
	exe := os.Getenv("CLAUDE_CODE_EXECPATH")
	if exe == "" {
		var err error
		if exe, err = New().resolve(nil); err != nil {
			return false
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "--version")
	sysx.Background(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return versionAtLeast(string(out), WakeMinVersion)
}

// SessionSupportsWake is SupportsWake for the Claude Code running a session.
// It reads the version Claude Code records in the session's transcript,
// which is the running program's own: while Claude Code updates itself, the
// installed `claude` can fail to start or be a newer copy. Without a version
// in the transcript it asks the installed program.
func SessionSupportsWake(ctx context.Context, transcript string) bool {
	if v, ok := TranscriptVersion(transcript); ok {
		return versionAtLeast(v, WakeMinVersion)
	}
	return SupportsWake(ctx)
}

// TranscriptVersion returns the Claude Code version in the newest record of a
// session transcript that has one, reading at most its last megabyte.
func TranscriptVersion(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", false
	}
	off := st.Size() - 1<<20
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return "", false
	}
	lines := bytes.Split(buf, []byte("\n"))
	if off > 0 {
		lines = lines[1:] // the first line is cut
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"version"`)) {
			continue
		}
		var r struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(lines[i], &r) == nil && r.Version != "" {
			return r.Version, true
		}
	}
	return "", false
}

// versionAtLeast parses the first "a.b.c" in s and compares it with min.
func versionAtLeast(s string, min [3]int) bool {
	var v [3]int
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	if n, _ := fmt.Sscanf(fields[0], "%d.%d.%d", &v[0], &v[1], &v[2]); n != 3 {
		return false
	}
	for i := range v {
		if v[i] != min[i] {
			return v[i] > min[i]
		}
	}
	return true
}

// ConfigDir is Claude Code's configuration directory.
func ConfigDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func projectsDir() string { return filepath.Join(ConfigDir(), "projects") }

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// EncodeProjectDir mirrors how Claude Code names per-directory project folders.
func EncodeProjectDir(cwd string) string { return nonAlnum.ReplaceAllString(cwd, "-") }

// Detect implements adapter.Adapter.
func (a *Adapter) Detect(ctx context.Context, cfg config.Config) adapter.Report {
	r := adapter.Report{
		Provider:    "claude",
		DisplayName: "Claude Code",
		Capabilities: map[string]string{
			adapter.CapDiscover:     adapter.Verified,
			adapter.CapHistory:      adapter.Verified,
			adapter.CapObserveState: adapter.Verified,
			adapter.CapCreate:       adapter.Verified,
			adapter.CapResume:       adapter.Verified,
			adapter.CapLiveDelivery: adapter.Verified,
			adapter.CapWakeIdle:     adapter.Unsupported,
			adapter.CapSteer:        adapter.Unsupported,
			adapter.CapReconcile:    adapter.Verified,
			adapter.CapIdentity:     adapter.Verified,
		},
		Notes: []string{
			"Running sessions receive messages through Claude Code hooks (PostToolUse during a turn, Stop at the end of a turn, UserPromptSubmit and SessionStart). Hooks must be installed with `peerchirp install claude`, except in sessions PeerChirp starts itself.",
			"From Claude Code 2.1.337, an open, idle window is woken when a message arrives: the plugin's background hook (asyncRewake) starts a turn with it. Older versions get it at the window's next hook, or PeerChirp resumes the session once the window is closed.",
			"Turns PeerChirp runs are headless (`claude -p`) with --permission-prompts none: anything that would need a human approval is denied, never bypassed.",
		},
	}
	exe, err := a.resolve(&cfg)
	if err != nil {
		r.Notes = append(r.Notes, "Claude Code CLI not found: "+err.Error())
		return r
	}
	r.Installed, r.Command = true, exe
	r.Version = a.cliVersion(ctx, exe)
	if versionAtLeast(r.Version, WakeMinVersion) {
		r.Capabilities[adapter.CapWakeIdle] = adapter.Verified
	}
	modes := []string{}
	pol, _ := cfg.ProviderPolicy("claude")
	for _, m := range allModes {
		if config.Contains(pol.AllowedModes, m) {
			modes = append(modes, m)
		}
	}
	r.Options = adapter.OptionSpec{
		Models:         []string{"fable", "opus", "sonnet", "haiku"},
		ModelsFreeForm: len(pol.AllowedModels) == 0,
		Efforts:        Efforts,
		Modes:          modes,
		Extra:          map[string]string{},
	}
	if len(pol.AllowedModels) > 0 {
		r.Options.Models = pol.AllowedModels
	}
	return r
}

func (a *Adapter) cliVersion(ctx context.Context, exe string) string {
	a.mu.Lock()
	if a.version != "" && time.Since(a.versionAt) < 10*time.Minute {
		v := a.version
		a.mu.Unlock()
		return v
	}
	a.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "--version")
	sysx.Background(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(string(out))
	a.mu.Lock()
	a.version, a.versionAt = v, time.Now()
	a.mu.Unlock()
	return v
}

// ---------- discovery ----------

// ListSessions implements adapter.Adapter.
func (a *Adapter) ListSessions(ctx context.Context, f adapter.ListFilter) ([]protocol.SessionInfo, error) {
	dirs, err := os.ReadDir(projectsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var prefixes []string
	for _, w := range f.Workspaces {
		prefixes = append(prefixes, strings.ToLower(EncodeProjectDir(strings.TrimRight(config.NormalizePath(w), `\/`))))
	}
	cfg := config.Config{Workspaces: f.Workspaces}
	type candidate struct {
		path  string
		mtime time.Time
	}
	var files []candidate
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := strings.ToLower(d.Name())
		ok := len(prefixes) == 0
		for _, p := range prefixes {
			if strings.HasPrefix(name, p) {
				ok = true
				break
			}
		}
		if !ok {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(projectsDir(), d.Name(), "*.jsonl"))
		for _, fn := range matches {
			if st, err := os.Stat(fn); err == nil {
				files = append(files, candidate{fn, st.ModTime()})
			}
		}
	}
	// Newest first, and stop once there are enough: a machine can hold
	// thousands of transcripts, and only the recent ones are listed.
	sort.Slice(files, func(i, j int) bool { return files[i].mtime.After(files[j].mtime) })
	var out []protocol.SessionInfo
	for _, c := range files {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
		si, err := a.infoForFile(c.path)
		if err != nil || si.NativeID == "" {
			continue
		}
		if len(f.Workspaces) > 0 && !cfg.InWorkspace(si.Cwd) {
			continue
		}
		if f.Query != "" && !matchQuery(si, f.Query) {
			continue
		}
		out = append(out, si)
	}
	sort.Slice(out, func(i, j int) bool { return after(out[i].LastActivity, out[j].LastActivity) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func after(a, b *time.Time) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	return a.After(*b)
}

func matchQuery(si protocol.SessionInfo, q string) bool {
	q = strings.ToLower(q)
	for _, s := range []string{si.Title, si.Preview, si.Cwd, si.NativeID} {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

func (a *Adapter) transcriptPath(nativeID string) (string, error) {
	if err := protocol.ValidateNativeID(nativeID); err != nil {
		return "", err
	}
	matches, _ := filepath.Glob(filepath.Join(projectsDir(), "*", nativeID+".jsonl"))
	if len(matches) == 0 {
		return "", adapter.ErrNotFound
	}
	if len(matches) > 1 {
		sort.Slice(matches, func(i, j int) bool { return modTime(matches[i]).After(modTime(matches[j])) })
	}
	return matches[0], nil
}

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// GetSession implements adapter.Adapter.
func (a *Adapter) GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error) {
	p, err := a.transcriptPath(nativeID)
	if err != nil {
		return protocol.SessionInfo{}, err
	}
	return a.infoForFile(p)
}

type line struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId"`
	Cwd         string          `json:"cwd"`
	Timestamp   string          `json:"timestamp"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	CustomTitle string          `json:"customTitle"`
	AgentName   string          `json:"agentName"`
	Message     json.RawMessage `json:"message"`
}

type msgBody struct {
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
}

// commandMarkup reports text Claude Code records for a slash command the
// person ran (the command, its output, and the note that goes with it), which
// is not what the session is about.
func commandMarkup(t string) bool {
	t = strings.TrimSpace(t)
	return strings.HasPrefix(t, "<command-") || strings.HasPrefix(t, "<local-command-")
}

func (a *Adapter) infoForFile(fn string) (protocol.SessionInfo, error) {
	st, err := os.Stat(fn)
	if err != nil {
		return protocol.SessionInfo{}, err
	}
	a.mu.Lock()
	if c, ok := a.cache[fn]; ok && c.size == st.Size() && c.mtime.Equal(st.ModTime()) {
		a.mu.Unlock()
		return c.info, nil
	}
	a.mu.Unlock()

	id := strings.TrimSuffix(filepath.Base(fn), ".jsonl")
	si := protocol.SessionInfo{UID: "claude:" + id, Provider: "claude", NativeID: id, Profile: profileName(), State: protocol.SessionUnknown}
	f, err := os.Open(fn)
	if err != nil {
		return si, err
	}
	defer f.Close()
	const window = 256 * 1024
	head := make([]byte, window)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	var tail []byte
	if st.Size() > window {
		off := st.Size() - window
		if off < int64(n) {
			off = int64(n)
		}
		tail = make([]byte, st.Size()-off)
		if _, err := f.ReadAt(tail, off); err != nil && !errors.Is(err, io.EOF) {
			tail = nil
		}
	}
	var first, last time.Time
	apply := func(buf []byte, isTail bool) {
		for _, raw := range bytes.Split(buf, []byte("\n")) {
			raw = bytes.TrimSpace(raw)
			if len(raw) == 0 || raw[0] != '{' {
				continue
			}
			var l line
			if json.Unmarshal(raw, &l) != nil {
				continue
			}
			if l.Cwd != "" && si.Cwd == "" {
				si.Cwd = l.Cwd
			}
			if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
				if first.IsZero() || t.Before(first) {
					first = t
				}
				if t.After(last) {
					last = t
				}
			}
			switch l.Type {
			case "custom-title":
				if l.CustomTitle != "" {
					si.Title = l.CustomTitle
				}
			case "agent-name":
				if l.AgentName != "" && si.Title == "" {
					si.Title = l.AgentName
				}
			case "user":
				if si.Preview == "" && !l.IsSidechain && !l.IsMeta {
					if t := userText(l.Message); t != "" && !commandMarkup(t) {
						si.Preview = clip(t, 200)
					}
				}
			case "assistant":
				var mb msgBody
				if json.Unmarshal(l.Message, &mb) == nil && mb.Model != "" {
					si.Model = mb.Model
				}
			}
		}
	}
	apply(head, false)
	if tail != nil {
		apply(tail, true)
	}
	if !first.IsZero() {
		t := first.UTC()
		si.CreatedAt = &t
	}
	if last.IsZero() {
		last = st.ModTime()
	}
	lt := last.UTC()
	si.LastActivity = &lt
	if si.Title == "" {
		si.Title = clip(si.Preview, 80)
	}
	si.Meta = map[string]any{"transcript": fn}
	a.mu.Lock()
	a.cache[fn] = cached{size: st.Size(), mtime: st.ModTime(), info: si}
	a.mu.Unlock()
	return si, nil
}

func profileName() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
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

func userText(raw json.RawMessage) string {
	var mb msgBody
	if json.Unmarshal(raw, &mb) != nil {
		return ""
	}
	return contentText(mb.Content, false)
}

func contentText(raw json.RawMessage, includeTools bool) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []map[string]any
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b["type"] {
		case "text":
			if t, ok := b["text"].(string); ok {
				parts = append(parts, t)
			}
		case "tool_use":
			if includeTools {
				parts = append(parts, fmt.Sprintf("[tool call: %v]", b["name"]))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// History implements adapter.Adapter. It returns the main conversation's
// user and assistant text, newest page first; cursor walks backwards.
func (a *Adapter) History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error) {
	p, err := a.transcriptPath(nativeID)
	if err != nil {
		return protocol.History{}, err
	}
	f, err := os.Open(p)
	if err != nil {
		return protocol.History{}, err
	}
	defer f.Close()
	var items []protocol.HistoryItem
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 {
			var l line
			if json.Unmarshal(bytes.TrimSpace(raw), &l) == nil && !l.IsSidechain && (l.Type == "user" || l.Type == "assistant") {
				var mb msgBody
				if json.Unmarshal(l.Message, &mb) == nil {
					text := contentText(mb.Content, l.Type == "assistant")
					if strings.TrimSpace(text) != "" {
						it := protocol.HistoryItem{Role: l.Type, Text: text}
						if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
							it.At = &t
						}
						items = append(items, it)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return page(nativeID, items, cursor, limit), nil
}

func page(id string, items []protocol.HistoryItem, cursor string, limit int) protocol.History {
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
	h := protocol.History{Session: "claude:" + id, Items: items[start:end], Total: len(items)}
	if start > 0 {
		h.NextCursor = strconv.Itoa(start)
	}
	return h
}

// Contains implements adapter.Adapter.
func (a *Adapter) Contains(ctx context.Context, nativeID, marker string) (bool, error) {
	p, err := a.transcriptPath(nativeID)
	if err != nil {
		return false, err
	}
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	needle := []byte(marker)
	for {
		raw, err := r.ReadBytes('\n')
		if bytes.Contains(raw, needle) {
			return true, nil
		}
		if err != nil {
			return false, nil
		}
	}
}

// ---------- live state ----------

type agentEntry struct {
	ID        string `json:"id"`
	PID       int    `json:"pid"`
	Cwd       string `json:"cwd"`
	Kind      string `json:"kind"`
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	State     string `json:"state"`
}

// LiveState implements adapter.Adapter using `claude agents --json`.
func (a *Adapter) LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error) {
	if err := a.refreshLive(ctx); err != nil {
		return protocol.SessionUnknown, "claude agents --json failed", 0, err
	}
	a.mu.Lock()
	e, ok := a.live[nativeID]
	a.mu.Unlock()
	if !ok {
		if _, err := a.transcriptPath(nativeID); errors.Is(err, adapter.ErrNotFound) {
			return protocol.SessionDeleted, "no transcript", 0, nil
		}
		return protocol.SessionDormant, "not listed by claude agents", 0, nil
	}
	return e.state, "claude agents (" + e.kind + ")", e.pid, nil
}

func (a *Adapter) refreshLive(ctx context.Context) error {
	a.mu.Lock()
	fresh := time.Since(a.liveAt) < 2*time.Second && a.live != nil
	a.mu.Unlock()
	if fresh {
		return nil
	}
	exe, err := a.resolve(nil)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, "agents", "--json")
	sysx.Background(cmd)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("claude agents --json: %w", err)
	}
	var entries []agentEntry
	if err := json.Unmarshal(bytes.TrimSpace(out), &entries); err != nil {
		return fmt.Errorf("parse claude agents output: %w", err)
	}
	live := map[string]liveEntry{}
	for _, e := range entries {
		if e.SessionID == "" {
			continue
		}
		live[e.SessionID] = liveEntry{state: mapState(e), pid: e.PID, kind: e.Kind}
	}
	a.mu.Lock()
	a.live, a.liveAt = live, time.Now()
	a.mu.Unlock()
	return nil
}

func mapState(e agentEntry) protocol.SessionState {
	s := strings.ToLower(e.Status + " " + e.State)
	switch {
	case strings.Contains(s, "block"), strings.Contains(s, "approval"), strings.Contains(s, "permission"):
		return protocol.SessionWaitingApproval
	case strings.Contains(s, "busy"), strings.Contains(s, "running"), strings.Contains(s, "working"):
		return protocol.SessionRunning
	case strings.Contains(s, "idle"), strings.Contains(s, "waiting"), strings.Contains(s, "ready"):
		return protocol.SessionIdle
	case strings.Contains(s, "done"), strings.Contains(s, "exit"), strings.Contains(s, "stop"), strings.Contains(s, "complete"):
		return protocol.SessionDormant
	}
	return protocol.SessionUnknown
}

// ---------- new-session validation ----------

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,79}$`)

// ValidateNew implements adapter.Adapter.
func (a *Adapter) ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, pol config.Provider) error {
	if spec == nil {
		return nil
	}
	if spec.Model != "" && spec.Model != "default" {
		if !modelRe.MatchString(spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "invalid model %q", spec.Model)
		}
		if len(pol.AllowedModels) > 0 && !config.Contains(pol.AllowedModels, spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "model %q is not in the user's allowed list %v", spec.Model, pol.AllowedModels)
		}
	}
	if spec.Effort != "" && spec.Effort != "default" && !config.Contains(Efforts, spec.Effort) {
		return protocol.Errorf(protocol.CodeInvalidOption, "effort %q is not supported by Claude Code; use one of %v", spec.Effort, Efforts)
	}
	if spec.Mode != "" && spec.Mode != "default" {
		if strings.EqualFold(spec.Mode, "bypassPermissions") {
			return protocol.Errorf(protocol.CodeUnauthorized, "bypassPermissions is never available to agents")
		}
		if !config.Contains(allModes, spec.Mode) {
			return protocol.Errorf(protocol.CodeInvalidOption, "unknown Claude Code permission mode %q", spec.Mode)
		}
		if !config.Contains(pol.AllowedModes, spec.Mode) {
			return protocol.Errorf(protocol.CodeUnauthorized, "permission mode %q exceeds the user's allowed modes %v", spec.Mode, pol.AllowedModes)
		}
	}
	for k := range spec.Options {
		return protocol.Errorf(protocol.CodeInvalidOption, "Claude Code has no PeerChirp-exposed option %q", k)
	}
	if len([]rune(spec.Title)) > 120 {
		return protocol.Errorf(protocol.CodeInvalidOption, "title is longer than 120 characters")
	}
	return nil
}

// ---------- turns ----------

type streamEvent struct {
	Type              string            `json:"type"`
	Subtype           string            `json:"subtype"`
	SessionID         string            `json:"session_id"`
	IsError           bool              `json:"is_error"`
	Result            string            `json:"result"`
	PermissionDenials []json.RawMessage `json:"permission_denials"`
}

// ManagedMCPConfig returns the --mcp-config JSON for a PeerChirp-launched session.
func ManagedMCPConfig(exe, home, token string) string {
	cfg := map[string]any{"mcpServers": map[string]any{"peerchirp": map[string]any{
		"type": "stdio", "command": exe, "args": []string{"mcp"},
		"env": map[string]string{"PEERCHIRP_LAUNCH_TOKEN": token, "PEERCHIRP_HOME": home},
	}}}
	b, _ := json.Marshal(cfg)
	return string(b)
}

// HookSettings returns Claude Code settings JSON that wires PeerChirp's hooks.
func HookSettings(exe string) map[string]any {
	cmd := func(event string) []any {
		return []any{map[string]any{"matcher": "", "hooks": []any{map[string]any{
			"type": "command", "command": HookCommand(exe, event), "timeout": 15,
		}}}}
	}
	return map[string]any{"hooks": map[string]any{
		"SessionStart":     cmd("SessionStart"),
		"UserPromptSubmit": cmd("UserPromptSubmit"),
		"PostToolUse":      cmd("PostToolUse"),
		"Stop":             cmd("Stop"),
		"SessionEnd":       cmd("SessionEnd"),
	}}
}

// HookCommand is the shell command Claude Code runs for a PeerChirp hook.
func HookCommand(exe, event string) string {
	return `"` + filepath.ToSlash(exe) + `" hook claude ` + event
}

// RunTurn implements adapter.Adapter.
func (a *Adapter) RunTurn(ctx context.Context, req adapter.TurnRequest, obs adapter.TurnObserver) adapter.TurnResult {
	exe, err := a.resolve(nil)
	if err != nil {
		return adapter.TurnResult{Err: protocol.Errorf(protocol.CodeProviderUnavailable, "Claude Code CLI not found: %v", err)}
	}
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-prompts", "none"}
	nativeID := req.NativeID
	mode := "default"
	if nativeID == "" {
		nativeID = newUUID()
		args = append(args, "--session-id", nativeID)
		if s := req.New; s != nil {
			if s.Model != "" && s.Model != "default" {
				args = append(args, "--model", s.Model)
			}
			if s.Effort != "" && s.Effort != "default" {
				args = append(args, "--effort", s.Effort)
			}
			if s.Mode != "" {
				mode = s.Mode
			}
			if s.Title != "" {
				args = append(args, "--name", s.Title)
			}
		}
	} else {
		args = append(args, "--resume", nativeID)
		if config.Contains(allModes, req.ResumeMode) {
			mode = req.ResumeMode
		}
	}
	// The permission mode is always explicit, so a PeerChirp-driven turn never
	// inherits a bypassPermissions default from the user's settings.
	args = append(args, "--permission-mode", mode)
	// With the plugin installed, its tools and hooks are already in every
	// session (they read the launch token from this process's environment);
	// adding PeerChirp's per-turn setup as well would duplicate both.
	plug := PluginEnabled()
	if req.TrustPeerChirpTools {
		// Only PeerChirp's communication tools; everything else keeps its
		// native permission handling.
		tools := "mcp__peerchirp"
		if plug {
			tools = PluginToolPrefix
		}
		args = append(args, "--allowedTools", tools)
	}
	if !plug {
		settings, _ := json.Marshal(HookSettings(req.PeerChirpExe))
		args = append(args, "--settings", string(settings), "--mcp-config", ManagedMCPConfig(req.PeerChirpExe, req.PeerChirpHome, req.LaunchToken))
	}
	if obs.Session != nil {
		obs.Session(nativeID)
	}
	tctx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(tctx, exe, args...)
	cmd.Dir = req.Cwd
	cmd.Env = append(os.Environ(), "PEERCHIRP_HOME="+req.PeerChirpHome, "PEERCHIRP_LAUNCH_TOKEN="+req.LaunchToken)
	cmd.Stdin = strings.NewReader(req.Prompt)
	sysx.Background(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return adapter.TurnResult{NativeID: nativeID, Err: err}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 16 * 1024}
	if err := cmd.Start(); err != nil {
		return adapter.TurnResult{NativeID: nativeID, Err: err}
	}
	res := adapter.TurnResult{NativeID: nativeID}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	var final *streamEvent
	for sc.Scan() {
		var ev streamEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.SessionID != "" && ev.SessionID != nativeID {
			// Claude Code reports the id it actually used; never assume.
			nativeID = ev.SessionID
			res.NativeID = nativeID
			if obs.Session != nil {
				obs.Session(nativeID)
			}
		}
		switch ev.Type {
		case "assistant", "user":
			if !res.Delivered {
				res.Delivered = true
				res.Evidence = "claude stream-json: session " + nativeID + " produced a turn event"
				if obs.Delivered != nil {
					obs.Delivered(res.Evidence)
				}
			}
		case "result":
			e := ev
			final = &e
		}
	}
	waitErr := cmd.Wait()
	if final != nil {
		res.ApprovalsDenied = len(final.PermissionDenials)
		if !res.Delivered && !final.IsError {
			res.Delivered = true
			res.Evidence = "claude stream-json result for session " + nativeID
		}
		if final.IsError {
			res.Err = fmt.Errorf("claude turn ended with error (%s): %s", final.Subtype, clip(final.Result, 500))
		} else {
			res.Completed = true
			res.FinalText = strings.TrimSpace(final.Result)
		}
	} else {
		msg := strings.TrimSpace(stderr.String())
		if tctx.Err() != nil {
			msg = "turn timed out or was cancelled: " + tctx.Err().Error()
		}
		if waitErr != nil {
			msg = waitErr.Error() + ": " + msg
		}
		res.Err = fmt.Errorf("claude exited without a result: %s", clip(msg, 800))
		if !res.Delivered {
			res.Uncertain = true
		}
	}
	if res.Delivered && res.Evidence != "" && res.ApprovalsDenied > 0 {
		res.Evidence += fmt.Sprintf("; %d permission request(s) denied (no human available in headless turns)", res.ApprovalsDenied)
	}
	return res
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

func newUUID() string {
	id := protocol.NewToken()[:32]
	b := []byte(id)
	b[12] = '4'
	b[16] = "89ab"[int(b[16])%4]
	return string(b[0:8]) + "-" + string(b[8:12]) + "-" + string(b[12:16]) + "-" + string(b[16:20]) + "-" + string(b[20:32])
}

// Executable returns the Claude Code CLI PeerChirp uses.
func Executable() (string, error) { return New().resolve(nil) }

// PluginID is the PeerChirp plugin's id in Claude Code.
const PluginID = "peerchirp@peerchirp"

// PluginToolPrefix is how Claude Code names the PeerChirp plugin's tools.
const PluginToolPrefix = "mcp__plugin_peerchirp_peerchirp"

// PluginEnabled reports whether the PeerChirp plugin is installed and enabled
// in the user's Claude Code settings.
func PluginEnabled() bool {
	b, err := os.ReadFile(filepath.Join(ConfigDir(), "plugins", "installed_plugins.json"))
	if err != nil {
		return false
	}
	var inst struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(b, &inst) != nil || inst.Plugins[PluginID] == nil {
		return false
	}
	s, err := os.ReadFile(filepath.Join(ConfigDir(), "settings.json"))
	if err != nil {
		return false
	}
	var set struct {
		Enabled map[string]bool `json:"enabledPlugins"`
	}
	return json.Unmarshal(s, &set) == nil && set.Enabled[PluginID]
}

// PluginFilesPresent reports whether Claude Code's copy of the PeerChirp
// plugin is still on disk, so an install whose cached files were removed
// (by an update or a cleanup) can be repaired.
func PluginFilesPresent() bool {
	b, err := os.ReadFile(filepath.Join(ConfigDir(), "plugins", "installed_plugins.json"))
	if err != nil {
		return false
	}
	var inst struct {
		Plugins map[string][]struct {
			InstallPath string `json:"installPath"`
		} `json:"plugins"`
	}
	if json.Unmarshal(b, &inst) != nil {
		return false
	}
	for _, e := range inst.Plugins[PluginID] {
		if _, err := os.Stat(filepath.Join(e.InstallPath, ".claude-plugin", "plugin.json")); err == nil {
			return true
		}
	}
	return false
}

// OpenHints implements adapter.Opener. Claude Code finds a session by the
// folder it ran in. The Claude desktop app lists only the sessions it
// started or that ran in an interactive terminal, not those started with
// claude -p, as PeerChirp starts new ones; its claude://resume link imports
// any of them by id into its Code tab, which keeps it from then on.
func (a *Adapter) OpenHints(si protocol.SessionInfo) []protocol.OpenHint {
	where := "terminal"
	if si.Cwd != "" {
		where = "terminal, in " + si.Cwd
	}
	return []protocol.OpenHint{
		{Where: where, How: "claude --resume " + si.NativeID},
		{Where: "Claude desktop app", How: "open the link: it adds the session to the Code tab", Link: "claude://resume?session=" + si.NativeID},
	}
}

// desktopApp reports whether the Claude desktop app is installed (it
// handles claude:// links); openLink opens one; appRecordDirs lists the
// folders where the app keeps a record of each Code session it lists.
// Tests replace them.
var (
	desktopApp    = func() bool { return sysx.LinkHandler("claude", "Claude.app") }
	openLink      = sysx.OpenLink
	appRecordDirs = defaultAppRecordDirs
)

// MissingFromApp implements adapter.AppAdder. The Claude desktop app lists
// the sessions it has a record of, and finds sessions run in an interactive
// terminal; it leaves out the rest, such as those started with claude -p.
// A session the person removed from the app (it leaves a
// <id>.desktop-released.json marker by the transcript) is not missing.
func (a *Adapter) MissingFromApp(nativeID string) bool {
	if !desktopApp() {
		return false
	}
	p, err := a.transcriptPath(nativeID)
	if err != nil || headEntrypoint(p) == "cli" {
		return false
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(p), nativeID+".desktop-released.json")); err == nil {
		return false
	}
	return !a.InApp(nativeID)
}

// InApp implements adapter.AppAdder: the app has a record of the session.
func (a *Adapter) InApp(nativeID string) bool {
	for _, dir := range appRecordDirs() {
		files, _ := filepath.Glob(filepath.Join(dir, "*", "*", "local_*.json"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil || !bytes.Contains(b, []byte(nativeID)) {
				continue
			}
			var rec struct {
				CliSessionID string `json:"cliSessionId"`
			}
			if json.Unmarshal(b, &rec) == nil && strings.EqualFold(rec.CliSessionID, nativeID) {
				return true
			}
		}
	}
	return false
}

// defaultAppRecordDirs lists where the Claude desktop app keeps its Code
// session records: its user data folder, which the Windows Store build
// keeps under %LOCALAPPDATA%\Claude-Data.
func defaultAppRecordDirs() []string {
	var dirs []string
	if d, err := os.UserConfigDir(); err == nil {
		dirs = append(dirs, filepath.Join(d, "Claude", "claude-code-sessions"))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		m, _ := filepath.Glob(filepath.Join(la, "Claude-Data", "*", "claude-code-sessions"))
		dirs = append(dirs, m...)
	}
	return dirs
}

// AddToApp implements adapter.AppAdder through the desktop app's own
// claude://resume link, which imports the session into its Code tab (and
// brings its window to the front).
func (a *Adapter) AddToApp(nativeID string) error {
	if _, err := uuid(nativeID); err != nil {
		return err
	}
	return openLink("claude://resume?session=" + nativeID)
}

// headEntrypoint returns how a transcript's session was started, from the
// first record that says (cli, sdk-cli for claude -p, claude-desktop, ...).
func headEntrypoint(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 4<<20))
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for n := 0; sc.Scan() && n < 200; n++ {
		var rec struct {
			Entrypoint string `json:"entrypoint"`
		}
		if json.Unmarshal(sc.Bytes(), &rec) == nil && rec.Entrypoint != "" {
			return rec.Entrypoint
		}
	}
	return ""
}

// uuid checks that a session id is the UUID the desktop app's link takes.
func uuid(id string) (string, error) {
	if !uuidRe.MatchString(id) {
		return "", fmt.Errorf("%q is not a Claude Code session id", id)
	}
	return id, nil
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
