// Package antigravity integrates Google Antigravity, the desktop app.
//
// Antigravity runs every conversation inside one local language server. The
// server serves a documented ConversationService (Connect HTTP+JSON on
// loopback, authenticated with a CSRF token) and describes itself, with its
// port, token and process id, in ~/.gemini/antigravity/daemon/hub_<port>.json.
// PeerChirp uses that service to list, inspect and create conversations and to
// read whether one is running, and the server's own `agentapi send-message`
// to message a conversation: an idle conversation starts a turn with the
// message, a running one takes it before its next model call. Histories come
// from the transcripts in ~/.gemini/antigravity/brain/<id>.
//
// Conversations started in the app live inside it, so they take messages
// only while it runs; while it is closed, messages wait for it. Conversations
// started in the Antigravity CLI (agy) live in its own folder and are resumed
// with agy itself (cli.go): a message reaches an agy window that has the
// conversation open through PeerChirp's hooks, and a closed one runs the turn
// with `agy --print`.
package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// Adapter is the Antigravity adapter.
type Adapter struct {
	mu     sync.Mutex
	active map[string]bool // conversations with a PeerChirp-driven turn
}

// New returns an Antigravity adapter.
func New() *Adapter { return &Adapter{active: map[string]bool{}} }

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "antigravity" }

// Executable finds the Antigravity app. The adapter itself talks to the
// running app; the program is used to report the installation and notice
// updates.
func Executable() (string, error) {
	override := ""
	if cfg, err := config.Load(); err == nil {
		if p, ok := cfg.ProviderPolicy("antigravity"); ok {
			override = p.Command
		}
	}
	if override != "" {
		if sysx.Runnable(override) {
			return override, nil
		}
		return "", fmt.Errorf("configured Antigravity command %s does not exist", override)
	}
	for _, p := range appPaths() {
		if sysx.Runnable(p) {
			return p, nil
		}
	}
	return "", errors.New("Antigravity is not installed")
}

func appPaths() []string {
	switch runtime.GOOS {
	case "windows":
		var out []string
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			out = append(out, filepath.Join(d, "Programs", "antigravity", "Antigravity.exe"))
		}
		if d := os.Getenv("ProgramFiles"); d != "" {
			out = append(out, filepath.Join(d, "Antigravity", "Antigravity.exe"))
		}
		return out
	case "darwin":
		return []string{"/Applications/Antigravity.app/Contents/MacOS/Antigravity", sysx.HomeFile("Applications", "Antigravity.app", "Contents", "MacOS", "Antigravity")}
	}
	return []string{"/usr/share/antigravity/antigravity", "/opt/Antigravity/antigravity", "/usr/bin/antigravity"}
}

// Detect implements adapter.Adapter.
func (a *Adapter) Detect(ctx context.Context, cfg config.Config) adapter.Report {
	r := adapter.Report{
		Provider: "antigravity", DisplayName: "Google Antigravity",
		Capabilities: map[string]string{
			adapter.CapDiscover: adapter.Verified, adapter.CapHistory: adapter.Verified,
			adapter.CapObserveState: adapter.Verified, adapter.CapCreate: adapter.Verified,
			adapter.CapResume: adapter.Verified, adapter.CapLiveDelivery: adapter.Verified,
			adapter.CapWakeIdle: adapter.Verified, adapter.CapSteer: adapter.Unsupported,
			adapter.CapReconcile: adapter.Verified, adapter.CapIdentity: adapter.Verified,
		},
		Options: adapter.OptionSpec{Models: []string{"flash_lite", "flash", "pro"}, ModelsFreeForm: true},
		Notes: []string{
			"PeerChirp works with the Antigravity app through its local conversation service and `agentapi send-message`; conversations take messages only while the app is running, and messages wait while it is closed.",
			"A message to an idle conversation starts a turn with it; a message to a running one joins it before its next model call. Antigravity shows a message from another agent as a system message.",
			"New conversations PeerChirp starts are not in an Antigravity project, so they have no folder; Antigravity asks before they run commands or edit files, as usual.",
			"Conversations reply with the PeerChirp plugin's tools; `peerchirp install antigravity` allows the plugin's reply and read-only tools in Antigravity's permissions, so a conversation can answer without a prompt.",
			"Conversations started in the Antigravity CLI (agy) stay in it: a window that has one open takes a message when its turn starts or ends (an idle window, when its person next sends a message), and a closed one runs the turn with `agy --print`, without a window. A new conversation starts in agy when the app is not running.",
		},
	}
	exe, err := Executable()
	if err == nil {
		r.Installed, r.Command = true, exe
	}
	if cli, err := cliExe(); err == nil {
		r.Installed = true
		if r.Command == "" {
			r.Command = cli
		}
	}
	if s, err := findServer(); err == nil {
		r.Installed = true
		r.Version = s.Version
	} else if r.Installed {
		r.Notes = append(r.Notes, "Antigravity is not running now: start it to deliver messages to its conversations.")
	}
	if r.Installed && !PluginInstalled() {
		r.Notes = append(r.Notes, "the PeerChirp plugin is not installed in Antigravity; run `peerchirp install antigravity` so its conversations can reply and send messages")
	}
	return r
}

// PluginDir is where Antigravity loads the PeerChirp plugin from.
func PluginDir() string { return filepath.Join(ConfigDir(), "plugins", "peerchirp") }

// PluginInstalled reports whether the PeerChirp plugin is in Antigravity's
// plugin directory.
func PluginInstalled() bool {
	_, err := os.Stat(filepath.Join(PluginDir(), "plugin.json"))
	return err == nil
}

func (c conversation) info() protocol.SessionInfo {
	si := protocol.SessionInfo{UID: "antigravity:" + c.ID, Provider: "antigravity", NativeID: c.ID,
		Title: c.Annotations.Title, Preview: clip(c.State.Summary, 200), State: runState(c.State.RunState),
		StateSource: "Antigravity: " + c.State.RunState, Meta: map[string]any{}}
	if si.Title == "" {
		si.Title = clip(c.State.Summary, 80)
	}
	if t, err := time.Parse(time.RFC3339Nano, c.Metadata.CreateTime); err == nil {
		t = t.UTC()
		si.CreatedAt = &t
	}
	if t, err := time.Parse(time.RFC3339Nano, c.State.UpdateTime); err == nil {
		t = t.UTC()
		si.LastActivity = &t
	} else {
		si.LastActivity = si.CreatedAt
	}
	if p := c.Metadata.ProjectID; p != "" && p != "outside-of-project" {
		si.Meta["project"] = p
	}
	if p := c.Metadata.ParentConversationID; p != "" {
		si.Meta["parent_session"] = p
	}
	if c.Annotations.Archived {
		si.Meta["archived"] = true
	}
	if len(si.Meta) == 0 {
		si.Meta = nil
	}
	return si
}

func runState(s string) protocol.SessionState {
	switch s {
	case "RUN_STATE_IDLE":
		return protocol.SessionIdle
	case "RUN_STATE_RUNNING", "RUN_STATE_CANCELLING":
		return protocol.SessionRunning
	}
	return protocol.SessionUnknown
}

// ListSessions implements adapter.Adapter. With the app closed, the
// conversations come from their transcripts.
func (a *Adapter) ListSessions(ctx context.Context, f adapter.ListFilter) ([]protocol.SessionInfo, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	var out []protocol.SessionInfo
	if s, err := findServer(); err == nil {
		convs, err := s.list(ctx, limit)
		if err != nil {
			return nil, err
		}
		for _, c := range convs {
			if protocol.ValidateNativeID(c.ID) == nil {
				out = append(out, c.info())
			}
		}
	} else {
		out = offlineSessions(limit)
	}
	out = append(out, cliSessions(limit)...)
	sort.SliceStable(out, func(i, j int) bool { return after(out[i].LastActivity, out[j].LastActivity) })
	if len(out) > limit {
		out = out[:limit]
	}
	if q := strings.ToLower(f.Query); q != "" {
		keep := out[:0]
		for _, si := range out {
			if strings.Contains(strings.ToLower(si.Title+" "+si.NativeID+" "+si.Preview), q) {
				keep = append(keep, si)
			}
		}
		out = keep
	}
	return out, nil
}

// offlineSessions lists the app's conversations from their transcripts, most
// recent first, for when the app is closed.
func offlineSessions(limit int) []protocol.SessionInfo {
	return sessionsIn(Home(), limit, "Antigravity is not running")
}

// after orders sessions most recent first; one with no time goes last.
func after(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a != nil
	}
	return a.After(*b)
}

func offlineInfo(id string, mod time.Time) protocol.SessionInfo {
	mod = mod.UTC()
	si := protocol.SessionInfo{UID: "antigravity:" + id, Provider: "antigravity", NativeID: id,
		LastActivity: &mod, State: protocol.SessionDormant, StateSource: "Antigravity is not running"}
	steps, _ := readSteps(id, 8)
	for _, s := range steps {
		if role, text, ok := s.text(); ok && role == "user" {
			si.Preview = clip(text, 200)
			si.Title = clip(text, 80)
			si.CreatedAt = s.at()
			break
		}
	}
	return si
}

// GetSession implements adapter.Adapter.
func (a *Adapter) GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error) {
	if err := protocol.ValidateNativeID(nativeID); err != nil {
		return protocol.SessionInfo{}, err
	}
	if IsCLI(nativeID) {
		p, err := transcriptIn(CLIHome(), nativeID)
		if err != nil {
			return protocol.SessionInfo{}, adapter.ErrNotFound
		}
		si := offlineInfo(nativeID, modTime(p))
		si.StateSource = cliClosed
		return si, nil
	}
	if s, err := findServer(); err == nil {
		c, err := s.get(ctx, nativeID)
		if err != nil {
			return protocol.SessionInfo{}, err
		}
		si := c.info()
		si.PID = s.PID
		return si, nil
	}
	p, err := transcriptIn(Home(), nativeID)
	if err != nil {
		return protocol.SessionInfo{}, adapter.ErrNotFound
	}
	return offlineInfo(nativeID, modTime(p)), nil
}

// History implements adapter.Adapter.
func (a *Adapter) History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error) {
	steps, err := readSteps(nativeID, 0)
	if errors.Is(err, os.ErrNotExist) {
		return protocol.History{}, adapter.ErrNotFound
	}
	if err != nil {
		return protocol.History{}, err
	}
	items := history(steps)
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
	h := protocol.History{Session: "antigravity:" + nativeID, Items: items[start:end], Total: len(items)}
	if start > 0 {
		h.NextCursor = strconv.Itoa(start)
	}
	return h, nil
}

// LiveState implements adapter.Adapter: the app's own run state, with the
// language server as the process that has the conversation open.
func (a *Adapter) LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error) {
	a.mu.Lock()
	driving := a.active[nativeID]
	a.mu.Unlock()
	if driving {
		return protocol.SessionRunning, "turn driven by PeerChirp", 0, nil
	}
	if IsCLI(nativeID) {
		// An agy window that has it open may be idle or running a turn;
		// either way it takes a message at its next hook point.
		if open, pid := cliOpen(nativeID); open {
			return protocol.SessionIdle, cliOpenSource, pid, nil
		}
		return protocol.SessionDormant, cliClosed, 0, nil
	}
	s, err := findServer()
	if err != nil {
		if _, err := transcriptIn(Home(), nativeID); err != nil {
			return protocol.SessionDeleted, "no Antigravity transcript", 0, nil
		}
		return protocol.SessionDormant, "Antigravity is not running", 0, nil
	}
	c, err := s.get(ctx, nativeID)
	if errors.Is(err, adapter.ErrNotFound) {
		return protocol.SessionDeleted, "not in Antigravity", 0, nil
	}
	if err != nil {
		return protocol.SessionUnknown, "Antigravity's local server failed", 0, err
	}
	st := runState(c.State.RunState)
	if st == protocol.SessionUnknown {
		return st, "Antigravity reported " + c.State.RunState, 0, nil
	}
	return st, "Antigravity: " + c.State.RunState, s.PID, nil
}

// Available reports whether a conversation can take a message now: one of
// the app's while the app runs, one of the CLI's while agy is installed. A
// new conversation starts in the app when it runs, else in agy.
func (a *Adapter) Available(ctx context.Context, nativeID string) (bool, string) {
	if nativeID != "" && IsCLI(nativeID) {
		if _, err := cliExe(); err != nil {
			return false, "the Antigravity CLI (agy), which this conversation was started in, to be installed again"
		}
		return true, ""
	}
	if _, err := findServer(); err == nil {
		return true, ""
	}
	if nativeID == "" {
		if _, err := cliExe(); err == nil {
			return true, ""
		}
	}
	return false, "Antigravity to start (it is not running; its conversations take messages only while it runs)"
}

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)

// ValidateNew implements adapter.Adapter. Antigravity takes a model tier
// (flash_lite, flash, pro) or a model id; it has no modes or efforts that
// PeerChirp can set.
func (a *Adapter) ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, pol config.Provider) error {
	if spec == nil {
		return nil
	}
	// Antigravity's API starts a conversation outside any project, with no
	// folder, so PeerChirp does not record the sender's folder as its own.
	spec.Workspace = ""
	if spec.Mode != "" && spec.Mode != "default" {
		return protocol.Errorf(protocol.CodeInvalidOption, "Antigravity has no execution modes PeerChirp can set; omit mode")
	}
	if spec.Effort != "" && spec.Effort != "default" {
		return protocol.Errorf(protocol.CodeInvalidOption, "PeerChirp cannot set reasoning effort for Antigravity; omit effort")
	}
	if len(spec.Options) > 0 {
		return protocol.Errorf(protocol.CodeInvalidOption, "Antigravity takes no options")
	}
	if spec.Model != "" && spec.Model != "default" {
		if !modelRe.MatchString(spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "invalid Antigravity model %q", spec.Model)
		}
		if len(pol.AllowedModels) > 0 && !config.Contains(pol.AllowedModels, spec.Model) {
			return protocol.Errorf(protocol.CodeInvalidOption, "model %q is not allowed by your PeerChirp configuration; allowed: %v", spec.Model, pol.AllowedModels)
		}
	}
	return nil
}

var markerRe = regexp.MustCompile(`<peerchirp-message id="(msg_[0-9a-f]+)"`)

// RunTurn implements adapter.Adapter: it creates a conversation with the
// message, or sends the message to an existing one, and waits until the
// conversation is idle again.
func (a *Adapter) RunTurn(ctx context.Context, req adapter.TurnRequest, obs adapter.TurnObserver) adapter.TurnResult {
	if req.NativeID != "" && IsCLI(req.NativeID) {
		return a.runCLI(ctx, req, obs)
	}
	s, err := findServer()
	if err != nil && req.NativeID == "" {
		if _, cerr := cliExe(); cerr == nil {
			return a.runCLI(ctx, req, obs)
		}
	}
	if err != nil {
		return adapter.TurnResult{NativeID: req.NativeID, Err: err}
	}
	marker := ""
	if m := markerRe.FindStringSubmatch(req.Prompt); m != nil {
		marker = m[1]
	}
	tctx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		tctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	res := adapter.TurnResult{NativeID: req.NativeID}
	id := req.NativeID
	if id == "" {
		title, model := "", ""
		if n := req.New; n != nil {
			title = n.Title
			if n.Model != "default" {
				model = n.Model
			}
		}
		c, err := s.create(tctx, req.Prompt, title, model)
		if err != nil {
			return adapter.TurnResult{Err: err}
		}
		id, res.NativeID = c.ID, c.ID
		a.setActive(id, true)
		defer a.setActive(id, false)
		if obs.Session != nil {
			obs.Session(id)
		}
		res.Delivered, res.Evidence = true, "Antigravity created conversation "+id+" with the message"
	} else {
		if obs.Session != nil {
			obs.Session(id)
		}
		a.setActive(id, true)
		defer a.setActive(id, false)
		ev, err := s.send(tctx, id, req.Prompt)
		if err != nil {
			return adapter.TurnResult{NativeID: id, Err: err}
		}
		res.Delivered, res.Evidence = true, ev
	}
	if obs.Delivered != nil {
		obs.Delivered(res.Evidence)
	}
	// The turn is over once the conversation is idle again after it ran,
	// or is idle with an answer after the message.
	ran := false
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		c, err := s.get(tctx, id)
		switch {
		case err == nil && runState(c.State.RunState) == protocol.SessionRunning:
			ran = true
		case err == nil && runState(c.State.RunState) == protocol.SessionIdle:
			steps, _ := readSteps(id, 0)
			found, final := turnAfter(steps, marker)
			if ran || (marker != "" && found && final != "") {
				res.Completed, res.FinalText = true, final
				return res
			}
		case errors.Is(err, adapter.ErrNotFound):
			res.Err = errors.New("the conversation was deleted during the turn")
			return res
		}
		select {
		case <-tctx.Done():
			res.Err = fmt.Errorf("turn timed out or was cancelled: %w", tctx.Err())
			return res
		case <-tick.C:
		}
		if _, err := findServer(); err != nil {
			res.Err = errors.New("Antigravity closed during the turn")
			return res
		}
	}
}

func (a *Adapter) setActive(id string, on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		a.active[id] = true
	} else {
		delete(a.active, id)
	}
}

// CanWake implements adapter.PartialWaker: only the app's conversations can
// be woken from outside.
func (a *Adapter) CanWake(nativeID string) bool { return !IsCLI(nativeID) }

// Wake implements adapter.Waker: it hands the message to the conversation
// with `agentapi send-message`, which starts a turn when the conversation is
// idle.
func (a *Adapter) Wake(ctx context.Context, nativeID, prompt string) (string, error) {
	if IsCLI(nativeID) {
		// agy has no way to hand an idle window a message from outside: it
		// takes it when its person next sends one, or PeerChirp runs the turn
		// once the window closes.
		return "", errors.New("an Antigravity CLI window takes a message only at its next turn")
	}
	s, err := findServer()
	if err != nil {
		return "", err
	}
	return s.send(ctx, nativeID, prompt)
}

// Contains implements adapter.Adapter.
func (a *Adapter) Contains(ctx context.Context, nativeID, marker string) (bool, error) {
	return containsMarker(nativeID, marker)
}

// OpenHints implements adapter.Opener. The Antigravity app and its CLI keep
// separate conversations: each opens only its own.
func (a *Adapter) OpenHints(si protocol.SessionInfo) []protocol.OpenHint {
	if IsCLI(si.NativeID) {
		return []protocol.OpenHint{{Where: "terminal", How: "agy --conversation " + si.NativeID}}
	}
	return []protocol.OpenHint{{Where: "Antigravity app", How: "in its conversation list"}}
}
