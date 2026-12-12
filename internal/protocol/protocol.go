// Package protocol defines the provider-independent PeerChirp message protocol.
//
// The protocol is versioned. Every message carries the protocol version, a
// unique id, a conversation id, an authenticated sender, a destination,
// content, delivery state and execution state. Delivery state and execution
// state are tracked separately: a message can be delivered while the
// recipient is still processing it, and a recipient acknowledging a message
// does not mean the work it asked for is complete.
package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Version is the protocol version carried by every message.
const Version = "peerchirp/1"

// DeliveryState tracks whether a message reached its destination session.
type DeliveryState string

const (
	DeliveryAccepted   DeliveryState = "accepted"   // stored durably, not yet attempted
	DeliveryQueued     DeliveryState = "queued"     // waiting for the next supported delivery opportunity
	DeliveryDelivering DeliveryState = "delivering" // a delivery attempt is in flight
	DeliveryDelivered  DeliveryState = "delivered"  // the native agent accepted the message into the session
	DeliveryUncertain  DeliveryState = "delivery_uncertain"
	DeliveryFailed     DeliveryState = "failed"
	DeliveryExpired    DeliveryState = "expired"
	DeliveryCancelled  DeliveryState = "cancelled"
)

// Terminal reports whether no further delivery attempts will be made.
func (s DeliveryState) Terminal() bool {
	switch s {
	case DeliveryDelivered, DeliveryFailed, DeliveryExpired, DeliveryCancelled:
		return true
	}
	return false
}

// ExecutionState tracks what the recipient did with a delivered message.
type ExecutionState string

const (
	ExecNone             ExecutionState = "none"
	ExecProcessing       ExecutionState = "processing"
	ExecAwaitingApproval ExecutionState = "awaiting_approval"
	// ExecCompleted means the recipient finished the turn that carried the
	// message. It does not mean the recipient agreed or that a task succeeded.
	ExecCompleted ExecutionState = "completed"
	ExecFailed    ExecutionState = "failed"
	ExecUnknown   ExecutionState = "unknown"
)

// SessionState is the observed execution state of a native session.
type SessionState string

const (
	SessionRunning         SessionState = "running"
	SessionIdle            SessionState = "idle"
	SessionDormant         SessionState = "dormant"
	SessionWaitingApproval SessionState = "waiting_for_approval"
	SessionUnreachable     SessionState = "unreachable"
	SessionUnknown         SessionState = "unknown"
	SessionDeleted         SessionState = "deleted"
)

// Open reports whether a native process currently holds the session.
func (s SessionState) Open() bool {
	return s == SessionRunning || s == SessionIdle || s == SessionWaitingApproval
}

// NewSessionTarget is the reserved session value that asks for a new session.
const NewSessionTarget = "new"

// Address identifies a session. Session is the provider's native session id,
// or "new" for a session that does not exist yet.
type Address struct {
	Provider string `json:"provider"`
	Session  string `json:"session"`
}

// UID returns the universal session id, "<provider>:<native id>".
func (a Address) UID() string { return a.Provider + ":" + a.Session }

// IsNew reports whether the address asks for a new session.
func (a Address) IsNew() bool { return a.Session == NewSessionTarget }

var providerRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ParseUID parses "<provider>:<native id>".
func ParseUID(uid string) (Address, error) {
	uid = strings.TrimSpace(uid)
	i := strings.Index(uid, ":")
	if i <= 0 || i == len(uid)-1 {
		return Address{}, Errorf(CodeInvalidOption, "session id %q must look like <provider>:<native-session-id>", uid)
	}
	a := Address{Provider: strings.ToLower(uid[:i]), Session: uid[i+1:]}
	if !providerRe.MatchString(a.Provider) {
		return Address{}, Errorf(CodeInvalidOption, "invalid provider name %q", a.Provider)
	}
	if err := ValidateNativeID(a.Session); err != nil {
		return Address{}, err
	}
	return a, nil
}

var nativeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// ValidateNativeID rejects native ids that could be mistaken for command-line
// flags or path segments. Native ids are only ever passed as argument values.
func ValidateNativeID(id string) error {
	if !nativeIDRe.MatchString(id) || strings.Contains(id, "..") {
		return Errorf(CodeInvalidOption, "invalid native session id %q", id)
	}
	return nil
}

// NewSessionSpec holds the options a sender may choose for a new session. All
// fields are optional; omitted fields use the provider's native defaults. The
// user's configuration bounds every field.
type NewSessionSpec struct {
	Model     string            `json:"model,omitempty"`
	Effort    string            `json:"effort,omitempty"`
	Workspace string            `json:"workspace,omitempty"`
	Mode      string            `json:"mode,omitempty"` // provider execution/permission mode
	Title     string            `json:"title,omitempty"`
	Options   map[string]string `json:"options,omitempty"`
}

// DeliveryPrefs are optional sender preferences. They never widen the user's
// policy: a sender can ask for less (no wake-up) but not more.
type DeliveryPrefs struct {
	// Mode is "auto" (default), "queue" (never start a turn; wait for the
	// recipient's next turn) or "steer" (inject into an active turn where the
	// provider supports it and the user allows it).
	Mode string `json:"mode,omitempty"`
	// Wake set to false asks PeerChirp not to resume a dormant recipient.
	Wake *bool `json:"wake,omitempty"`
}

// Message is a PeerChirp protocol message.
type Message struct {
	Protocol       string          `json:"protocol"`
	ID             string          `json:"id"`
	ConversationID string          `json:"conversation_id"`
	ParentID       string          `json:"parent_id,omitempty"`
	From           Address         `json:"from"`
	To             Address         `json:"to"`
	NewSession     *NewSessionSpec `json:"new_session,omitempty"`
	Content        string          `json:"content"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	IdempotencyKey string          `json:"idempotency_key"`
	Delivery       DeliveryPrefs   `json:"delivery"`
	DeliveryState  DeliveryState   `json:"delivery_state"`
	ExecutionState ExecutionState  `json:"execution_state"`
	Depth          int             `json:"depth"`
	Attempts       int             `json:"attempts"`
	LastError      string          `json:"last_error,omitempty"`
	DeliveredVia   string          `json:"delivered_via,omitempty"`
	DeliveredAt    *time.Time      `json:"delivered_at,omitempty"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
	ReadAt         *time.Time      `json:"read_at,omitempty"`
	WaitingFor     string          `json:"waiting_for,omitempty"`
}

// NewID returns a random id with the given prefix.
func NewID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// NewToken returns a 256-bit random secret encoded as hex.
func NewToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b[:])
}

// Error codes returned in structured errors.
const (
	CodeUnknownProvider     = "unknown_provider"
	CodeProviderUnavailable = "provider_unavailable"
	CodeUnsupported         = "unsupported_capability"
	CodeAmbiguousSession    = "ambiguous_session"
	CodeSessionNotFound     = "session_not_found"
	CodeInvalidOption       = "invalid_option"
	CodeUnauthorized        = "unauthorized"
	CodeIdentityRequired    = "identity_required"
	CodeLimitExceeded       = "limit_exceeded"
	CodeLoopDetected        = "loop_detected"
	CodeNotFound            = "not_found"
	CodeDaemonUnavailable   = "daemon_unavailable"
	CodeInternal            = "internal"
)

// Error is a structured error returned to agents and CLI users.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Errorf builds a structured error.
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// AsError converts any error into a structured error.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	if pe, ok := err.(*Error); ok {
		return pe
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

// CleanTitle turns a session title that an agent derived from a PeerChirp
// envelope (its first message, in a session PeerChirp started) into a readable
// one: "via PeerChirp: <the message's first line>".
func CleanTitle(t string) string {
	s := strings.TrimSpace(t)
	if !strings.HasPrefix(s, "<peerchirp-message") {
		return t
	}
	body := s
	if i := strings.Index(body, "\nFrom: "); i >= 0 {
		body = body[i+len("\nFrom: "):]
		if j := strings.Index(body, "\n"); j >= 0 {
			body = body[j+1:]
		} else {
			body = ""
		}
	} else if i := strings.Index(body, ">"); i >= 0 {
		body = body[i+1:]
	}
	body = strings.TrimSpace(strings.SplitN(body, "\n", 2)[0])
	body = strings.TrimSuffix(body, "</peerchirp-message>")
	if body == "" || strings.HasPrefix(body, "<peerchirp-message") {
		return "via PeerChirp"
	}
	if r := []rune(body); len(r) > 80 {
		body = string(r[:80]) + "…"
	}
	return "via PeerChirp: " + body
}
