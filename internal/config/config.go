// Package config loads the user's PeerChirp configuration. The configuration is
// the authority on what agents may reach and do: agents can never widen it
// through messages or tool arguments.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Home returns the PeerChirp state directory: $PEERCHIRP_HOME or ~/.peerchirp.
func Home() string {
	if h := os.Getenv("PEERCHIRP_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".peerchirp")
}

// Path joins a name onto the PeerChirp state directory.
func Path(name ...string) string { return filepath.Join(append([]string{Home()}, name...)...) }

// Limits bound agent-to-agent traffic. They exist to stop runaway loops and
// cannot be changed by agents.
type Limits struct {
	MaxMessageBytes         int `json:"max_message_bytes"`
	MaxDepth                int `json:"max_conversation_depth"`
	MaxMessagesPerConv      int `json:"max_messages_per_conversation"`
	MaxWakesPerConv         int `json:"max_wakeups_per_conversation"`
	MaxMessagesPerMinute    int `json:"max_messages_per_sender_per_minute"`
	MaxQueuedPerSession     int `json:"max_queued_per_session"`
	MaxQueuedTotal          int `json:"max_queued_total"`
	RepeatLoopThreshold     int `json:"repeat_loop_threshold"`
	MaxConcurrentTurns      int `json:"max_concurrent_turns"`
	TurnTimeoutSeconds      int `json:"turn_timeout_seconds"`
	MaxAttempts             int `json:"max_delivery_attempts"`
	DefaultExpiryHours      int `json:"default_expiry_hours"`
	RetentionDays           int `json:"retention_days"`
	MaxWaitSeconds          int `json:"max_wait_seconds"`
	HookDeliveriesPerTurn   int `json:"max_hook_deliveries_per_turn"`
	MaxHistoryItemsPerPage  int `json:"max_history_items_per_page"`
	SessionDiscoveryMaxRows int `json:"session_discovery_max_rows"`
}

// Provider holds per-provider user policy.
type Provider struct {
	Enabled bool `json:"enabled"`
	// Command overrides the native CLI used for this provider.
	Command string `json:"command,omitempty"`
	// AllowedModes lists execution/permission modes a sender may choose for a
	// new session. Modes that disable approvals or sandboxing are refused
	// even when listed here.
	AllowedModes []string `json:"allowed_modes,omitempty"`
	// AllowedModels, when non-empty, restricts models a sender may choose.
	AllowedModels []string `json:"allowed_models,omitempty"`
	// Steer allows injecting into an active turn where the provider supports it.
	Steer bool `json:"allow_steer"`
	// TurnMode, when set, is applied to every turn PeerChirp drives in an
	// existing session that has no recorded PeerChirp mode (for example
	// "read-only" for Codex or "plan" for Claude). Empty keeps the agent's
	// native configuration.
	TurnMode string `json:"turn_mode,omitempty"`
	// ShowInApp adds a session PeerChirp ran a turn in to the agent's desktop
	// app when that app leaves it out (the Claude desktop app does not list
	// sessions started with claude -p; adding one brings its window to the
	// front). Unset means on.
	ShowInApp *bool `json:"show_in_app,omitempty"`
}

// ShowsInApp reports whether PeerChirp adds sessions to the agent's desktop
// app (see ShowInApp).
func (p Provider) ShowsInApp() bool { return p.ShowInApp == nil || *p.ShowInApp }

// Rule authorizes communication from one session pattern to another. Patterns
// are "*", "<provider>:*" or an exact universal session id.
type Rule struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Config is the user's PeerChirp configuration.
type Config struct {
	// Workspaces optionally limits PeerChirp to sessions working inside these
	// directories. Empty (the default) means every session of every
	// installed agent is reachable.
	Workspaces []string `json:"workspaces"`
	// AutoWake allows PeerChirp to resume dormant sessions and start turns in
	// idle ones when a message arrives.
	AutoWake bool `json:"auto_wake"`
	// AllowNewSessions allows agents to create new native sessions.
	AllowNewSessions bool `json:"allow_new_sessions"`
	// LogContent writes message bodies to the daemon log. Off by default.
	LogContent bool `json:"log_content"`
	// TrustPeerChirpTools pre-approves PeerChirp's own communication tools (and
	// nothing else) in sessions PeerChirp starts, so a headless recipient can
	// reply. Shell, file and every other tool keep their native approvals.
	TrustPeerChirpTools bool `json:"trust_peerchirp_tools"`
	// KeepAgentsSetUp lets the daemon keep the agents' setup current: set up
	// an agent installed after PeerChirp, refresh the plugins after a
	// PeerChirp update, and reinstall a plugin an agent update dropped. A
	// plugin the person removed in the agent is always left alone.
	KeepAgentsSetUp bool                `json:"keep_agents_set_up"`
	Rules           []Rule              `json:"rules"`
	Providers       map[string]Provider `json:"providers"`
	Limits          Limits              `json:"limits"`
}

// Default returns the safe default configuration.
func Default() Config {
	return Config{
		Workspaces:          nil,
		AutoWake:            true,
		AllowNewSessions:    true,
		TrustPeerChirpTools: true,
		KeepAgentsSetUp:     true,
		Rules:               []Rule{{From: "*", To: "*"}},
		Providers: map[string]Provider{
			"claude":      {Enabled: true, AllowedModes: []string{"plan", "dontAsk", "manual", "acceptEdits"}},
			"codex":       {Enabled: true, AllowedModes: []string{"read-only", "workspace-write"}},
			"hermes":      {Enabled: true},
			"antigravity": {Enabled: true},
		},
		Limits: Limits{
			MaxMessageBytes:         64 * 1024,
			MaxDepth:                12,
			MaxMessagesPerConv:      60,
			MaxWakesPerConv:         20,
			MaxMessagesPerMinute:    20,
			MaxQueuedPerSession:     50,
			MaxQueuedTotal:          1000,
			RepeatLoopThreshold:     3,
			MaxConcurrentTurns:      3,
			TurnTimeoutSeconds:      1800,
			MaxAttempts:             6,
			DefaultExpiryHours:      72,
			RetentionDays:           30,
			MaxWaitSeconds:          600,
			HookDeliveriesPerTurn:   8,
			MaxHistoryItemsPerPage:  50,
			SessionDiscoveryMaxRows: 500,
		},
	}
}

// File returns the configuration file path.
func File() string { return Path("config.json") }

// Load reads the configuration, filling unset fields from Default.
func Load() (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(File())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var fileCfg struct {
		Config
		LegacyTrust *bool `json:"trust_crewtalk_tools"`
	}
	if err := json.Unmarshal(b, &fileCfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", File(), err)
	}
	// A copied 0.1 config can disable pre-approval. Keep that restriction
	// unless the user explicitly sets the renamed option.
	if fileCfg.LegacyTrust != nil {
		cfg.TrustPeerChirpTools = *fileCfg.LegacyTrust
	}
	merge(&cfg, fileCfg.Config, b)
	return cfg, nil
}

func merge(dst *Config, src Config, raw []byte) {
	var present map[string]json.RawMessage
	_ = json.Unmarshal(raw, &present)
	if _, ok := present["workspaces"]; ok {
		dst.Workspaces = src.Workspaces
	}
	if _, ok := present["auto_wake"]; ok {
		dst.AutoWake = src.AutoWake
	}
	if _, ok := present["allow_new_sessions"]; ok {
		dst.AllowNewSessions = src.AllowNewSessions
	}
	if _, ok := present["trust_peerchirp_tools"]; ok {
		dst.TrustPeerChirpTools = src.TrustPeerChirpTools
	}
	if _, ok := present["keep_agents_set_up"]; ok {
		dst.KeepAgentsSetUp = src.KeepAgentsSetUp
	}
	if _, ok := present["log_content"]; ok {
		dst.LogContent = src.LogContent
	}
	if _, ok := present["rules"]; ok {
		dst.Rules = src.Rules
	}
	for name, p := range src.Providers {
		dst.Providers[name] = p
	}
	if lim, ok := present["limits"]; ok {
		_ = json.Unmarshal(lim, &dst.Limits)
	}
}

// Save writes the configuration with user-only permissions.
func Save(cfg Config) error {
	if err := os.MkdirAll(Home(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(File(), append(b, '\n'), 0o600)
}

// WriteFileAtomic writes data to a temp file and renames it into place.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	_ = os.Chmod(name, perm)
	return os.Rename(name, path)
}

// NormalizePath returns a cleaned absolute path suitable for comparison.
func NormalizePath(p string) string {
	if p == "" {
		return ""
	}
	p = strings.TrimPrefix(p, `\\?\`)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// InWorkspace reports whether dir is reachable: always when no workspaces
// are configured, otherwise when dir is inside one of them.
func (c Config) InWorkspace(dir string) bool {
	if len(c.Workspaces) == 0 {
		return true
	}
	d := NormalizePath(dir)
	if d == "" {
		return false
	}
	for _, w := range c.Workspaces {
		root := NormalizePath(w)
		if root == "" {
			continue
		}
		if d == root || strings.HasPrefix(d, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Allowed reports whether a rule authorizes from -> to.
func (c Config) Allowed(fromUID, toUID string) bool {
	for _, r := range c.Rules {
		if match(r.From, fromUID) && match(r.To, toUID) {
			return true
		}
	}
	return false
}

func match(pattern, uid string) bool {
	if pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, ":*") {
		return strings.HasPrefix(uid, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == uid
}

// ProviderPolicy returns the policy for a provider (zero value if unknown).
func (c Config) ProviderPolicy(name string) (Provider, bool) {
	p, ok := c.Providers[name]
	return p, ok
}

// TurnTimeout returns the configured per-turn execution timeout.
func (c Config) TurnTimeout() time.Duration {
	if c.Limits.TurnTimeoutSeconds <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(c.Limits.TurnTimeoutSeconds) * time.Second
}

// Contains reports whether list contains s (case-insensitive).
func Contains(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}
