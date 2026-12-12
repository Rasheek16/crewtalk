// Package adapter defines the contract every provider integration implements.
//
// The communication core never contains provider-specific behavior. It asks
// an adapter for primitives (discover, inspect, read history, observe state,
// run one native turn, check whether a message reached a session) and makes
// every routing decision itself from the observed state and the user's policy.
package adapter

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
)

// Capability names.
const (
	CapDiscover     = "discover_sessions"
	CapHistory      = "read_history"
	CapObserveState = "observe_state"
	CapCreate       = "create_session"
	CapResume       = "resume_session"
	CapLiveDelivery = "deliver_to_running_session"
	CapWakeIdle     = "wake_idle_session"
	CapSteer        = "steer_active_turn"
	CapReconcile    = "reconcile_delivery"
	CapIdentity     = "caller_identity"
)

// Support levels for the capability matrix.
const (
	Verified     = "verified"
	ManagedOnly  = "managed_sessions_only"
	Fallback     = "documented_fallback"
	Experimental = "experimental"
	Unsupported  = "unsupported"
	NotTested    = "not_tested"
)

// Report describes an installation and its verified capabilities.
type Report struct {
	Provider     string            `json:"provider"`
	DisplayName  string            `json:"display_name"`
	Installed    bool              `json:"installed"`
	Version      string            `json:"version,omitempty"`
	Command      string            `json:"command,omitempty"`
	Capabilities map[string]string `json:"capabilities"`
	Options      OptionSpec        `json:"new_session_options"`
	Notes        []string          `json:"notes,omitempty"`
}

// OptionSpec lists the options a sender may choose for a new session.
type OptionSpec struct {
	Models         []string          `json:"models,omitempty"`
	ModelsFreeForm bool              `json:"models_free_form,omitempty"`
	Efforts        []string          `json:"efforts,omitempty"`
	Modes          []string          `json:"modes,omitempty"`
	Extra          map[string]string `json:"options,omitempty"`
}

// ListFilter narrows session discovery.
type ListFilter struct {
	Workspaces []string // only sessions whose cwd is inside one of these
	// Cwd asks for the sessions of this one directory. Adapters that can
	// filter natively do; the core filters every result again.
	Cwd   string
	Query string
	Limit int
}

// TurnRequest asks an adapter to run one native turn.
type TurnRequest struct {
	// NativeID is the existing session to resume; empty for a new session.
	NativeID string
	// New holds validated options for a new session.
	New *protocol.NewSessionSpec
	// Cwd is the directory the native agent runs in.
	Cwd string
	// Prompt is the rendered PeerChirp envelope.
	Prompt string
	// LaunchToken identifies the launched process to PeerChirp's MCP server.
	LaunchToken string
	// PeerChirpExe is the absolute path of the peerchirp binary, for MCP/hook wiring.
	PeerChirpExe string
	// PeerChirpHome is passed through so child integrations find the daemon.
	PeerChirpHome string
	Timeout       time.Duration
	// TrustPeerChirpTools pre-approves PeerChirp's own MCP tools for this turn.
	TrustPeerChirpTools bool
	// ResumeMode is the execution/permission mode to apply when resuming:
	// the mode the session was created with, or the user's turn_mode cap.
	ResumeMode string
}

// TurnObserver receives turn lifecycle events.
type TurnObserver struct {
	// Session is called once the native session id is known.
	Session func(nativeID string)
	// Delivered is called with evidence once the native agent has accepted
	// the prompt into the session.
	Delivered func(evidence string)
	// Approval is called when the turn requests a human approval.
	Approval func(detail string)
	// HookSession returns the session a hook of this provider registered,
	// at or after since, for the agent process pid. Adapters whose agents
	// report a new session's id late use it to learn the id early.
	HookSession func(pid int, since time.Time) (nativeID string, ok bool)
}

// TurnResult reports how a turn ended.
type TurnResult struct {
	NativeID  string
	Delivered bool
	Completed bool
	Evidence  string
	Err       error
	// Uncertain is set when the adapter cannot tell whether the prompt
	// reached the session (for example the process died mid-start).
	Uncertain bool
	// ApprovalsDenied counts approval requests that no human could answer.
	ApprovalsDenied int
	// FinalText is the session's last message in the turn, when the
	// adapter can see it. PeerChirp sends it back to the sender when the
	// recipient ends its turn without calling reply.
	FinalText string
}

// Adapter is implemented by every provider integration.
type Adapter interface {
	Name() string
	Detect(ctx context.Context, cfg config.Config) Report
	ListSessions(ctx context.Context, f ListFilter) ([]protocol.SessionInfo, error)
	GetSession(ctx context.Context, nativeID string) (protocol.SessionInfo, error)
	History(ctx context.Context, nativeID, cursor string, limit int) (protocol.History, error)
	// LiveState reports the session's state as the provider itself sees it.
	LiveState(ctx context.Context, nativeID string) (protocol.SessionState, string, int, error)
	// ValidateNew checks sender-chosen options against verified capabilities
	// and the user's policy. It must reject anything that widens permissions.
	ValidateNew(ctx context.Context, spec *protocol.NewSessionSpec, policy config.Provider) error
	// RunTurn runs one native turn in a new or existing session and blocks
	// until the turn ends, the context is cancelled or the timeout fires.
	RunTurn(ctx context.Context, req TurnRequest, obs TurnObserver) TurnResult
	// Contains reports whether the session's native history contains marker.
	// Used to reconcile deliveries whose outcome is uncertain.
	Contains(ctx context.Context, nativeID, marker string) (bool, error)
}

// Steerer is implemented by adapters that can inject into an active turn the
// adapter itself is driving.
type Steerer interface {
	Steer(ctx context.Context, nativeID, prompt string) (bool, error)
}

// Waker is implemented by adapters that can hand a message to a session a
// person has open in the agent's own window, to run as that window's next
// turn (for Codex, `codex queue`). evidence says how it was handed over.
type Waker interface {
	Wake(ctx context.Context, nativeID, prompt string) (evidence string, err error)
}

// Doorbell is implemented by a Waker whose wake-up text the agent shows to
// the person as their own message (`codex queue`). The daemon then wakes the
// window with a one-line notice instead of the message, and the session gets
// the message itself through its hooks, as context, or from its inbox.
type Doorbell interface {
	RingsDoorbell() bool
}

// TurnReporter reports how a session's latest turn went. The daemon asks it
// after a doorbell rang, so that a turn the agent could not run (a model it
// no longer offers, say) fails the message and tells its sender, rather than
// leaving it queued until it expires.
type TurnReporter interface {
	LastTurn(ctx context.Context, nativeID string) (TurnReport, error)
}

// TurnReport is a session's latest turn. Status is TurnCompleted,
// TurnFailed, TurnInterrupted or TurnInProgress.
type TurnReport struct {
	ID        string
	StartedAt time.Time
	Status    string
	Error     string
}

// Turn statuses in a TurnReport.
const (
	TurnCompleted   = "completed"
	TurnFailed      = "failed"
	TurnInterrupted = "interrupted"
	TurnInProgress  = "in_progress"
)

// Projectless is implemented by an agent whose desktop app keeps chats that
// belong to no project in a folder of its own, and lists them as such (the
// Codex app's Documents/Codex). The daemon starts a new session there when
// its sender works in no real folder, so the person finds it in the app.
// ProjectlessFolder creates the folder and returns it.
type Projectless interface {
	ProjectlessFolder(title string) (string, error)
}

// AppAdder is implemented by an agent whose desktop app leaves out some
// sessions but can add one by id: the Claude desktop app does not list
// sessions started with claude -p, as PeerChirp starts new ones, and its
// claude://resume link imports one (bringing its window to the front). The
// daemon adds a session it created, after a turn it ran there ends, until
// InApp confirms it, unless the agent's show_in_app setting is off.
type AppAdder interface {
	MissingFromApp(nativeID string) bool
	AddToApp(nativeID string) error
	// InApp reports whether the app lists the session now.
	InApp(nativeID string) bool
}

// Opener says how a person opens a session in the agent's own terminal
// and desktop app, for get_session.
type Opener interface {
	OpenHints(si protocol.SessionInfo) []protocol.OpenHint
}

// PartialWaker is a Waker that can wake only some of its sessions: the
// Antigravity app's conversations, not the Antigravity CLI's. For the
// others the daemon does not try, and the message waits for the hooks.
type PartialWaker interface {
	CanWake(nativeID string) bool
}

// Availability is implemented by adapters whose sessions take messages only
// while the agent's app is running (Antigravity keeps the conversations it
// started inside its app). While it is not, PeerChirp keeps the message
// waiting instead of starting a turn; why says what it waits for. nativeID
// is the destination session, empty for a new one: one front end of an agent
// can be closed while another is not.
type Availability interface {
	Available(ctx context.Context, nativeID string) (ok bool, why string)
}

// ErrNotFound is returned when a session does not exist.
var ErrNotFound = errors.New("session not found")

// ErrOpenElsewhere is what RunTurn returns when the agent refuses to resume
// a session because another of its processes has it open: a window PeerChirp
// did not know was open, such as one whose hooks do not run. The message
// then goes to that window (see Waker) instead of a turn of PeerChirp's own.
var ErrOpenElsewhere = errors.New("the session is open in another window of the agent")

// Registry holds the configured adapters.
type Registry struct {
	order    []string
	adapters map[string]Adapter
}

// NewRegistry builds a registry from adapters.
func NewRegistry(as ...Adapter) *Registry {
	r := &Registry{adapters: map[string]Adapter{}}
	for _, a := range as {
		r.order = append(r.order, a.Name())
		r.adapters[a.Name()] = a
	}
	return r
}

// Get returns an adapter by provider name.
func (r *Registry) Get(name string) (Adapter, bool) {
	a, ok := r.adapters[name]
	return a, ok
}

// All returns adapters in registration order.
func (r *Registry) All() []Adapter {
	out := make([]Adapter, 0, len(r.order))
	for _, n := range r.order {
		out = append(out, r.adapters[n])
	}
	return out
}

// ScratchFolder reports whether dir is a throwaway folder a desktop app made
// for a chat that belongs to no project: the Claude desktop app keeps one per
// such chat under scratch-workspaces in its data folder. A new session sent
// from there gets the agent's own place for such chats (see Projectless)
// rather than another app's throwaway folder, where nobody would look for it.
func ScratchFolder(dir string) bool {
	if dir == "" {
		return false
	}
	parts := strings.FieldsFunc(filepath.ToSlash(dir), func(r rune) bool { return r == '/' || r == '\\' })
	claude := false
	for _, p := range parts {
		lp := strings.ToLower(p)
		if strings.HasPrefix(lp, "claude") {
			claude = true
		}
		if claude && lp == "scratch-workspaces" {
			return true
		}
	}
	return false
}
