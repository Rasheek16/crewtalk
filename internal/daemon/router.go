package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/store"
)

// OperatorProvider is the pseudo-provider for the local human using the CLI.
const OperatorProvider = "user"

// ---------- identity ----------

// identity is a resolved caller.
type identity struct {
	UID      string
	Addr     protocol.Address
	Operator bool
	Session  protocol.SessionInfo
	// Source names the evidence the identity was established from.
	Source string
}

func operatorID() string {
	name := "local"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
	}
	return OperatorProvider + ":" + sanitizeID(name)
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 && (r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "local"
	}
	return b.String()
}

// resolve establishes the caller's identity from runtime evidence. The model
// never supplies its own identity: the MCP server and hooks report what the
// native runtime put in their environment, or a launch token PeerChirp issued.
func (d *Daemon) resolve(ctx context.Context, c protocol.Caller) (identity, error) {
	if c.Source == "cli" {
		uid := operatorID()
		a, _ := protocol.ParseUID(uid)
		return identity{UID: uid, Addr: a, Operator: true}, nil
	}
	var uid string
	if c.LaunchToken != "" {
		prov, sess, ok := d.store.ResolveLaunch(c.LaunchToken)
		if prov != "" && c.AncestorProvider != "" && c.AncestorProvider != prov {
			// The token was issued to a session of another agent and leaked
			// into this process through the environment (that session
			// started this agent). It says nothing about this caller.
			c.LaunchToken = ""
		} else {
			// A token issued for a new session is bound once the agent
			// reports the session id; some agents (Hermes) report it only
			// after the turn has started, so give the binding a moment.
			for wait := 0; !ok && prov != "" && wait < 40; wait++ {
				select {
				case <-ctx.Done():
					return identity{}, protocol.Errorf(protocol.CodeIdentityRequired, "cancelled while waiting for the session to register")
				case <-time.After(500 * time.Millisecond):
				}
				prov, sess, ok = d.store.ResolveLaunch(c.LaunchToken)
			}
			if !ok {
				return identity{}, protocol.Errorf(protocol.CodeIdentityRequired, "unknown or unbound PeerChirp launch token")
			}
			uid = sess
		}
	}
	source := c.Source
	if uid != "" {
		source = "peerchirp launch token"
	} else if source == "peerchirp launch token" {
		source = "runtime environment"
	}
	switch {
	case uid != "":
	case c.Provider != "" && c.Session != "":
		a := protocol.Address{Provider: c.Provider, Session: c.Session}
		if err := protocol.ValidateNativeID(c.Session); err != nil {
			return identity{}, err
		}
		uid = a.UID()
	case c.AgentPID > 0:
		si, ok := d.store.SessionByPID(c.Provider, c.AgentPID)
		if !ok {
			return identity{}, protocol.Errorf(protocol.CodeIdentityRequired, "could not determine which %s session this is; install PeerChirp hooks (`peerchirp install %s`) so sessions register themselves", orDefault(c.Provider, "agent"), orDefault(c.Provider, "<agent>"))
		}
		uid = si.UID
	default:
		return identity{}, protocol.Errorf(protocol.CodeIdentityRequired, "the caller's session identity could not be established by the runtime")
	}
	a, err := protocol.ParseUID(uid)
	if err != nil {
		return identity{}, err
	}
	si, err := d.lookupSession(ctx, a)
	if err != nil {
		return identity{}, err
	}
	if si.Cwd == "" && c.Cwd != "" && c.LaunchToken == "" {
		// The agent records no directory for its sessions (Hermes): use the
		// working directory of the process the agent started for PeerChirp.
		si.Cwd = c.Cwd
		_ = d.store.UpsertSession(si)
	}
	if !d.config().InWorkspace(si.Cwd) {
		return identity{}, protocol.Errorf(protocol.CodeUnauthorized, "the calling session's directory %q is outside the folders PeerChirp is limited to (workspaces in config.json)", si.Cwd)
	}
	return identity{UID: uid, Addr: a, Session: si, Source: source}, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// lookupSession returns registry metadata, refreshing it from the adapter.
func (d *Daemon) lookupSession(ctx context.Context, a protocol.Address) (protocol.SessionInfo, error) {
	ad, ok := d.reg.Get(a.Provider)
	if !ok {
		return protocol.SessionInfo{}, protocol.Errorf(protocol.CodeUnknownProvider, "unknown provider %q", a.Provider)
	}
	si, err := ad.GetSession(ctx, a.Session)
	if err == nil {
		rec, _, ok, _ := d.store.GetSession(a.UID())
		if ok {
			si.Managed = rec.Managed
			if si.Cwd == "" {
				si.Cwd = rec.Cwd
			}
		}
		_ = d.store.UpsertSession(withState(si, rec, ok))
		return si, nil
	}
	// A session PeerChirp just created may not be visible to the native store
	// yet; fall back to the registry.
	rec, _, ok, _ := d.store.GetSession(a.UID())
	if ok {
		return rec, nil
	}
	if errors.Is(err, adapter.ErrNotFound) {
		return protocol.SessionInfo{}, protocol.Errorf(protocol.CodeSessionNotFound, "session %s was not found", a.UID())
	}
	return protocol.SessionInfo{}, protocol.AsError(err)
}

func withState(si, rec protocol.SessionInfo, ok bool) protocol.SessionInfo {
	if ok {
		si.State, si.StateSource = rec.State, rec.StateSource
	}
	if si.State == "" {
		si.State = protocol.SessionUnknown
	}
	return si
}

func (d *Daemon) whoami(ctx context.Context, c protocol.Caller) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"session_id": id.UID, "provider": id.Addr.Provider, "native_session_id": id.Addr.Session, "operator": id.Operator}
	if !id.Operator {
		out["cwd"] = id.Session.Cwd
		out["title"] = protocol.CleanTitle(id.Session.Title)
		out["identity_source"] = id.Source
	}
	return out, nil
}

// ---------- discovery ----------

func (d *Daemon) listAgents(ctx context.Context) (any, error) {
	cfg := d.config()
	var out []map[string]any
	for _, a := range d.reg.All() {
		pol, _ := cfg.ProviderPolicy(a.Name())
		r := a.Detect(ctx, cfg)
		out = append(out, map[string]any{
			"provider": a.Name(), "name": r.DisplayName, "installed": r.Installed, "enabled": pol.Enabled,
			"version": r.Version,
		})
	}
	return out, nil
}

func (d *Daemon) capabilities(ctx context.Context, agent string) (any, error) {
	ad, ok := d.reg.Get(strings.ToLower(agent))
	if !ok {
		return nil, protocol.Errorf(protocol.CodeUnknownProvider, "unknown agent %q", agent)
	}
	cfg := d.config()
	r := ad.Detect(ctx, cfg)
	pol, _ := cfg.ProviderPolicy(ad.Name())
	return map[string]any{"report": r, "policy": map[string]any{
		"enabled": pol.Enabled, "allow_new_sessions": cfg.AllowNewSessions, "auto_wake": cfg.AutoWake, "allow_steer": pol.Steer,
	}}, nil
}

type listParams struct {
	Agent string `json:"agent"`
	Query string `json:"query"`
	State string `json:"state"`
	Limit int    `json:"limit"`
	Cwd   string `json:"cwd"`
}

func (d *Daemon) listSessions(ctx context.Context, c protocol.Caller, p listParams) (any, error) {
	if _, err := d.resolve(ctx, c); err != nil {
		return nil, err
	}
	cfg := d.config()
	limit := p.Limit
	if limit <= 0 || limit > 200 {
		limit = 20 // some agents read every session they list (Codex: ~80 ms each)
	}
	// Adapters list newest first. Ask for the page size when nothing is
	// filtered out afterwards, so a large history is not read in full.
	scan := limit
	if len(cfg.Workspaces) > 0 || p.Cwd != "" {
		scan = cfg.Limits.SessionDiscoveryMaxRows
	}
	out, errs, err := d.collectSessions(ctx, p.Agent, p.Query, p.Cwd, scan)
	if err != nil {
		return nil, err
	}
	// Observe live state only for the page we return: it can be expensive.
	var page []protocol.SessionInfo
	for _, si := range out {
		if len(page) >= limit {
			break
		}
		st := d.observe(ctx, si)
		si.State, si.StateSource, si.Reachable = st.State, st.Source, st.State != protocol.SessionDeleted && st.State != protocol.SessionUnreachable
		si.PID = st.PID
		if p.State != "" && string(si.State) != p.State {
			continue
		}
		page = append(page, si)
	}
	if len(errs) > 0 && len(page) == 0 {
		return nil, protocol.Errorf(protocol.CodeProviderUnavailable, "session discovery failed: %s", strings.Join(errs, "; "))
	}
	return page, nil
}

// collectSessions lists the sessions of one agent (or all, when agent is
// empty) that PeerChirp may reach, newest first, optionally only those working
// in folder cwd. errs lists agents whose discovery failed when all are asked.
func (d *Daemon) collectSessions(ctx context.Context, agent, query, cwd string, scan int) (out []protocol.SessionInfo, errs []string, err error) {
	cfg := d.config()
	for _, ad := range d.reg.All() {
		if agent != "" && !strings.EqualFold(agent, ad.Name()) {
			continue
		}
		if pol, _ := cfg.ProviderPolicy(ad.Name()); !pol.Enabled {
			continue
		}
		sessions, lerr := ad.ListSessions(ctx, adapter.ListFilter{Workspaces: cfg.Workspaces, Cwd: cwd, Query: query, Limit: scan})
		if lerr != nil {
			if agent != "" {
				return nil, nil, protocol.AsError(lerr)
			}
			errs = append(errs, ad.Name()+": "+lerr.Error())
			continue
		}
		for _, si := range sessions {
			si.Title = protocol.CleanTitle(si.Title)
			rec, _, ok, _ := d.store.GetSession(si.UID)
			if ok {
				si.Managed = rec.Managed
				// Some agents (Hermes) record no working directory; use the
				// one PeerChirp observed when it created or heard from the session.
				if si.Cwd == "" {
					si.Cwd = rec.Cwd
				}
				if si.Title == "" {
					si.Title = protocol.CleanTitle(rec.Title)
				}
			}
			if !cfg.InWorkspace(si.Cwd) {
				continue
			}
			if cwd != "" && config.NormalizePath(si.Cwd) != config.NormalizePath(cwd) {
				continue
			}
			_ = d.store.UpsertSession(withState(si, rec, ok))
			out = append(out, si)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].LastActivity, out[j].LastActivity
		if a == nil {
			return false
		}
		return b == nil || a.After(*b)
	})
	return out, errs, nil
}

// sessionInFolder finds the session of an agent working in a folder, so a
// sender can reach "the Codex session in D:\app" in one call: the most
// recently active one, never the sender itself.
func (d *Daemon) sessionInFolder(ctx context.Context, agent, folder string, self string) (protocol.Address, error) {
	agent = strings.ToLower(strings.TrimSpace(agent))
	if _, ok := d.reg.Get(agent); !ok {
		return protocol.Address{}, protocol.Errorf(protocol.CodeInvalidOption, "unknown agent %q: with folder, to names the agent (claude, codex, hermes or antigravity)", agent)
	}
	cfg := d.config()
	if !cfg.InWorkspace(folder) {
		return protocol.Address{}, protocol.Errorf(protocol.CodeUnauthorized, "folder %q is outside the folders PeerChirp is limited to (workspaces in config.json)", folder)
	}
	out, _, err := d.collectSessions(ctx, agent, "", folder, cfg.Limits.SessionDiscoveryMaxRows)
	if err != nil {
		return protocol.Address{}, err
	}
	for _, si := range out {
		if si.UID == self {
			continue
		}
		return protocol.ParseUID(si.UID)
	}
	return protocol.Address{}, protocol.Errorf(protocol.CodeSessionNotFound, "no %s session works in %s; to start one there, send to %q with new_session.workspace set to that folder", agentName(agent), folder, agent+":"+protocol.NewSessionTarget)
}

func (d *Daemon) getSession(ctx context.Context, c protocol.Caller, uid string) (any, error) {
	if _, err := d.resolve(ctx, c); err != nil {
		return nil, err
	}
	si, err := d.authorizedSession(ctx, uid)
	if err != nil {
		return nil, err
	}
	st := d.observe(ctx, si)
	si.State, si.StateSource, si.PID = st.State, st.Source, st.PID
	si.Reachable = st.State != protocol.SessionDeleted && st.State != protocol.SessionUnreachable
	si.Title = protocol.CleanTitle(si.Title)
	if ad, ok := d.reg.Get(si.Provider); ok {
		r := ad.Detect(ctx, d.config())
		for k, v := range r.Capabilities {
			if v != adapter.Unsupported {
				si.Capabilities = append(si.Capabilities, k)
			}
		}
		sort.Strings(si.Capabilities)
		if o, ok := ad.(adapter.Opener); ok {
			si.Open = o.OpenHints(si)
		}
	}
	return si, nil
}

// authorizedSession loads a session the caller is allowed to see.
func (d *Daemon) authorizedSession(ctx context.Context, uid string) (protocol.SessionInfo, error) {
	a, err := protocol.ParseUID(uid)
	if err != nil {
		return protocol.SessionInfo{}, d.ambiguity(ctx, uid, err)
	}
	cfg := d.config()
	if pol, ok := cfg.ProviderPolicy(a.Provider); !ok || !pol.Enabled {
		return protocol.SessionInfo{}, protocol.Errorf(protocol.CodeProviderUnavailable, "provider %q is not enabled", a.Provider)
	}
	si, err := d.lookupSession(ctx, a)
	if err != nil {
		return si, err
	}
	if !cfg.InWorkspace(si.Cwd) {
		// Same answer as a missing session: do not reveal sessions outside
		// the folders PeerChirp is limited to.
		return protocol.SessionInfo{}, protocol.Errorf(protocol.CodeSessionNotFound, "session %s was not found", uid)
	}
	return si, nil
}

// ambiguity turns a partial session id into a helpful structured error.
func (d *Daemon) ambiguity(ctx context.Context, uid string, parseErr error) error {
	prefix := strings.TrimSpace(uid)
	if prefix == "" || strings.Contains(prefix, " ") {
		return parseErr
	}
	all, err := d.store.ListSessions("", 2000)
	if err != nil {
		return parseErr
	}
	var hits []string
	cfg := d.config()
	for _, s := range all {
		if cfg.InWorkspace(s.Cwd) && (strings.HasPrefix(s.NativeID, prefix) || strings.HasPrefix(s.UID, prefix)) {
			hits = append(hits, s.UID)
		}
	}
	switch len(hits) {
	case 0:
		return parseErr
	case 1:
		return &protocol.Error{Code: protocol.CodeInvalidOption, Message: "use the full session id", Details: map[string]any{"did_you_mean": hits[0]}}
	}
	if len(hits) > 10 {
		hits = hits[:10]
	}
	return &protocol.Error{Code: protocol.CodeAmbiguousSession, Message: "more than one session matches " + prefix, Details: map[string]any{"candidates": hits}}
}

type historyParams struct {
	SessionID string `json:"session_id"`
	Cursor    string `json:"cursor"`
	Limit     int    `json:"limit"`
}

func (d *Daemon) history(ctx context.Context, c protocol.Caller, p historyParams) (any, error) {
	if _, err := d.resolve(ctx, c); err != nil {
		return nil, err
	}
	si, err := d.authorizedSession(ctx, p.SessionID)
	if err != nil {
		return nil, err
	}
	ad, _ := d.reg.Get(si.Provider)
	limit := p.Limit
	max := d.config().Limits.MaxHistoryItemsPerPage
	if limit <= 0 || limit > max {
		limit = max
	}
	h, err := ad.History(ctx, si.NativeID, p.Cursor, limit)
	if err != nil {
		return nil, protocol.AsError(err)
	}
	for i := range h.Items {
		if len(h.Items[i].Text) > 8000 {
			h.Items[i].Text = h.Items[i].Text[:8000] + "…[truncated]"
		}
	}
	return h, nil
}

// ---------- send ----------

// SendParams are the parameters of send_message.
type SendParams struct {
	To string `json:"to"`
	// Folder, with To naming an agent, picks that agent's session working
	// in the folder (see sessionInFolder).
	Folder         string                   `json:"folder"`
	Provider       string                   `json:"provider"`
	Session        string                   `json:"session"`
	Message        string                   `json:"message"`
	Payload        json.RawMessage          `json:"payload"`
	ConversationID string                   `json:"conversation_id"`
	ParentID       string                   `json:"parent_id"`
	IdempotencyKey string                   `json:"idempotency_key"`
	ExpiresIn      int                      `json:"expires_in_seconds"`
	Delivery       protocol.DeliveryPrefs   `json:"delivery"`
	New            *protocol.NewSessionSpec `json:"new_session"`
}

type sendResult struct {
	MessageID      string                  `json:"message_id"`
	ConversationID string                  `json:"conversation_id"`
	To             string                  `json:"to"`
	DeliveryState  protocol.DeliveryState  `json:"delivery_state"`
	ExecutionState protocol.ExecutionState `json:"execution_state"`
	Duplicate      bool                    `json:"duplicate,omitempty"`
	Note           string                  `json:"note,omitempty"`
}

func (d *Daemon) send(ctx context.Context, c protocol.Caller, p SendParams) (any, error) {
	from, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	return d.enqueue(ctx, from, p, nil)
}

func (d *Daemon) enqueue(ctx context.Context, from identity, p SendParams, parent *protocol.Message) (_ any, rerr error) {
	cfg := d.config()
	lim := cfg.Limits

	// destination
	var to protocol.Address
	switch {
	case strings.TrimSpace(p.Folder) != "":
		if strings.Contains(p.To, ":") || strings.TrimSpace(p.To) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidOption, "with folder, to names the agent only (for example \"codex\"); PeerChirp picks its session working in that folder")
		}
		a, err := d.sessionInFolder(ctx, p.To, strings.TrimSpace(p.Folder), from.UID)
		if err != nil {
			return nil, err
		}
		to = a
	case p.To != "":
		if strings.HasSuffix(p.To, ":"+protocol.NewSessionTarget) {
			to = protocol.Address{Provider: strings.ToLower(strings.TrimSuffix(p.To, ":"+protocol.NewSessionTarget)), Session: protocol.NewSessionTarget}
		} else if a, err := protocol.ParseUID(p.To); err == nil {
			to = a
		} else {
			return nil, d.ambiguity(ctx, p.To, err)
		}
	case p.Provider != "":
		s := p.Session
		if s == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidOption, "session is required: give an existing native session id or \"new\"")
		}
		to = protocol.Address{Provider: strings.ToLower(p.Provider), Session: s}
		if !to.IsNew() {
			if err := protocol.ValidateNativeID(s); err != nil {
				return nil, err
			}
		}
	default:
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "a destination is required (to, or provider + session)")
	}
	if to.UID() == from.UID {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "a session cannot send a message to itself")
	}

	// content
	content := strings.TrimSpace(p.Message)
	if content == "" && len(p.Payload) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "message is empty")
	}
	if !utf8.ValidString(content) {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "message is not valid UTF-8")
	}
	if len(content)+len(p.Payload) > lim.MaxMessageBytes {
		return nil, protocol.Errorf(protocol.CodeLimitExceeded, "message is larger than %d bytes", lim.MaxMessageBytes)
	}
	if len(p.Payload) > 0 && !json.Valid(p.Payload) {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "payload is not valid JSON")
	}
	switch p.Delivery.Mode {
	case "", "auto", "queue":
	case "steer":
		if pol, _ := cfg.ProviderPolicy(to.Provider); !pol.Steer {
			return nil, protocol.Errorf(protocol.CodeUnauthorized, "the user has not allowed steering %s sessions", to.Provider)
		}
	default:
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "delivery.mode must be auto, queue or steer")
	}

	// destination authorization
	var spec *protocol.NewSessionSpec
	if to.Provider == OperatorProvider {
		if to.UID() != operatorID() {
			return nil, protocol.Errorf(protocol.CodeSessionNotFound, "unknown operator %s", to.UID())
		}
		if p.New != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidOption, "new_session options are not valid for the operator inbox")
		}
	} else {
		ad, ok := d.reg.Get(to.Provider)
		if !ok {
			return nil, protocol.Errorf(protocol.CodeUnknownProvider, "unknown provider %q", to.Provider)
		}
		pol, _ := cfg.ProviderPolicy(to.Provider)
		if !pol.Enabled {
			return nil, protocol.Errorf(protocol.CodeProviderUnavailable, "provider %q is disabled in the PeerChirp configuration", to.Provider)
		}
		if to.IsNew() {
			if !cfg.AllowNewSessions {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "the user has not allowed agents to create new sessions")
			}
			rep := ad.Detect(ctx, cfg)
			if !rep.Installed {
				return nil, protocol.Errorf(protocol.CodeProviderUnavailable, "%s is not installed on this machine", rep.DisplayName)
			}
			if rep.Capabilities[adapter.CapCreate] == adapter.Unsupported || rep.Capabilities[adapter.CapCreate] == "" {
				return nil, protocol.Errorf(protocol.CodeUnsupported, "%s does not support creating sessions through PeerChirp", rep.DisplayName)
			}
			s := protocol.NewSessionSpec{}
			if p.New != nil {
				s = *p.New
			}
			made := ""
			if s.Workspace == "" {
				// The command line sends its own folder; the daemon's own
				// folder is PeerChirp's home, never a place to work in.
				s.Workspace = from.Session.Cwd
				// A sender in no real folder (none, or a desktop app's
				// throwaway one) gets the agent's own place for chats that
				// belong to no project, where its app lists them.
				if pl, ok := ad.(adapter.Projectless); ok && (s.Workspace == "" || adapter.ScratchFolder(s.Workspace)) {
					dir, err := pl.ProjectlessFolder(s.Title)
					if err != nil {
						d.log.Printf("no folder of %s's own for a new session: %v", rep.DisplayName, err)
					} else {
						s.Workspace, made = dir, dir
						defer func() {
							if rerr != nil {
								_ = os.Remove(made) // still empty: the send failed
							}
						}()
					}
				}
			}
			if s.Workspace == "" {
				return nil, protocol.Errorf(protocol.CodeInvalidOption, "your session has no folder, so give new_session.workspace: the folder the new %s session should work in", rep.DisplayName)
			}
			if !cfg.InWorkspace(s.Workspace) {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "workspace %q is outside the folders PeerChirp is limited to (workspaces in config.json)", s.Workspace)
			}
			if st, err := os.Stat(s.Workspace); err != nil || !st.IsDir() {
				return nil, protocol.Errorf(protocol.CodeInvalidOption, "workspace %q is not a directory", s.Workspace)
			}
			if err := ad.ValidateNew(ctx, &s, pol); err != nil {
				return nil, err
			}
			// An adapter clears the folder when its sessions start without
			// one; such a session could not reply when PeerChirp is limited
			// to folders.
			if s.Workspace == "" && !cfg.InWorkspace("") {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "%s starts sessions with no folder, and PeerChirp is limited to folders (workspaces in config.json)", rep.DisplayName)
			}
			spec = &s
			if !cfg.Allowed(from.UID, to.Provider+":*") {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "no PeerChirp rule allows %s to start %s sessions", from.UID, to.Provider)
			}
		} else {
			if p.New != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidOption, "configuration options are only accepted when creating a new session; existing sessions keep their native configuration")
			}
			si, err := d.authorizedSession(ctx, to.UID())
			if err != nil {
				return nil, err
			}
			if !cfg.Allowed(from.UID, si.UID) {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "no PeerChirp rule allows %s to message %s", from.UID, si.UID)
			}
		}
	}

	// conversation, parent and limits
	m := protocol.Message{
		Protocol: protocol.Version, ID: protocol.NewID("msg"), From: from.Addr, To: to, NewSession: spec,
		Content: content, Payload: p.Payload, CreatedAt: time.Now().UTC(), Delivery: p.Delivery,
		DeliveryState: protocol.DeliveryAccepted, ExecutionState: protocol.ExecNone,
	}
	if parent == nil && p.ParentID != "" {
		pm, ok, err := d.store.GetMessage(p.ParentID)
		if err != nil || !ok || !d.participant(pm, from.UID) {
			return nil, protocol.Errorf(protocol.CodeNotFound, "parent message %s was not found", p.ParentID)
		}
		parent = &pm
	}
	switch {
	case parent != nil:
		m.ConversationID, m.ParentID, m.Depth = parent.ConversationID, parent.ID, parent.Depth+1
	case p.ConversationID != "":
		msgs, err := d.store.Conversation(p.ConversationID)
		if err != nil || len(msgs) == 0 || !d.participant(msgs[0], from.UID) && !participantAny(msgs, from.UID) {
			return nil, protocol.Errorf(protocol.CodeNotFound, "conversation %s was not found", p.ConversationID)
		}
		last := msgs[len(msgs)-1]
		m.ConversationID, m.Depth = p.ConversationID, last.Depth+1
	default:
		m.ConversationID = protocol.NewID("conv")
	}
	if m.Depth > lim.MaxDepth {
		return nil, protocol.Errorf(protocol.CodeLoopDetected, "conversation depth limit (%d) reached; a person must start a new conversation", lim.MaxDepth)
	}
	if n := d.store.CountConversation(m.ConversationID); n >= lim.MaxMessagesPerConv {
		return nil, protocol.Errorf(protocol.CodeLimitExceeded, "conversation message limit (%d) reached", lim.MaxMessagesPerConv)
	}
	if !from.Operator {
		if n := d.store.CountSentSince(from.UID, time.Now().Add(-time.Minute)); n >= lim.MaxMessagesPerMinute {
			return nil, protocol.Errorf(protocol.CodeLimitExceeded, "rate limit: at most %d messages per minute per session", lim.MaxMessagesPerMinute)
		}
		if n := d.store.CountRepeats(m.ConversationID, from.UID, to.UID(), content); n+1 >= lim.RepeatLoopThreshold && lim.RepeatLoopThreshold > 0 {
			return nil, protocol.Errorf(protocol.CodeLoopDetected, "the same message was already sent %d times in this conversation", n)
		}
	}
	if !to.IsNew() && d.store.CountQueued(to.UID()) >= lim.MaxQueuedPerSession {
		return nil, protocol.Errorf(protocol.CodeLimitExceeded, "the destination already has %d undelivered messages", lim.MaxQueuedPerSession)
	}
	if d.store.CountQueued("") >= lim.MaxQueuedTotal {
		return nil, protocol.Errorf(protocol.CodeLimitExceeded, "the PeerChirp queue is full (%d messages)", lim.MaxQueuedTotal)
	}
	expiry := time.Duration(lim.DefaultExpiryHours) * time.Hour
	if p.ExpiresIn > 0 && time.Duration(p.ExpiresIn)*time.Second < expiry {
		expiry = time.Duration(p.ExpiresIn) * time.Second
	}
	if expiry > 0 {
		t := m.CreatedAt.Add(expiry)
		m.ExpiresAt = &t
	}
	m.IdempotencyKey = strings.TrimSpace(p.IdempotencyKey)
	if m.IdempotencyKey == "" {
		m.IdempotencyKey = m.ID
	}
	if len(m.IdempotencyKey) > 200 {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "idempotency_key is longer than 200 characters")
	}

	stored, dup, err := d.store.InsertMessage(m)
	if err != nil {
		return nil, err
	}
	if dup {
		return sendResult{MessageID: stored.ID, ConversationID: stored.ConversationID, To: stored.To.UID(), DeliveryState: stored.DeliveryState, ExecutionState: stored.ExecutionState, Duplicate: true,
			Note: "a message with this idempotency key was already accepted; it was not sent again"}, nil
	}
	d.store.AddEvent(m.ID, "accepted", "from "+from.UID+" to "+to.UID())
	if cfg.LogContent {
		d.log.Printf("message %s accepted %s -> %s: %q", m.ID, from.UID, to.UID(), content)
	} else {
		d.log.Printf("message %s accepted %s -> %s (%d bytes)", m.ID, from.UID, to.UID(), len(content))
	}
	if to.Provider == OperatorProvider {
		d.deliverToInbox(m)
	}
	d.notifyWaiters(to.UID())
	d.kick()
	cur, _, _ := d.store.GetMessage(m.ID)
	note := "accepted; delivery continues in the background. Keep working: the reply comes back to you on its own (get_message_status shows progress)."
	if m.ParentID != "" {
		note = "sent; it reaches the sender on its own. Nothing more is needed unless they ask something else."
	}
	return sendResult{MessageID: m.ID, ConversationID: m.ConversationID, To: to.UID(), DeliveryState: cur.DeliveryState, ExecutionState: cur.ExecutionState, Note: note}, nil
}

func (d *Daemon) participant(m protocol.Message, uid string) bool {
	return m.From.UID() == uid || m.To.UID() == uid
}

func participantAny(msgs []protocol.Message, uid string) bool {
	for _, m := range msgs {
		if m.From.UID() == uid || m.To.UID() == uid {
			return true
		}
	}
	return false
}

type replyParams struct {
	MessageID      string          `json:"message_id"`
	Message        string          `json:"message"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey string          `json:"idempotency_key"`
}

func (d *Daemon) reply(ctx context.Context, c protocol.Caller, p replyParams) (any, error) {
	from, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	orig, ok, err := d.store.GetMessage(p.MessageID)
	if err != nil {
		return nil, err
	}
	if !ok || orig.To.UID() != from.UID {
		return nil, protocol.Errorf(protocol.CodeNotFound, "message %s was not addressed to this session", p.MessageID)
	}
	return d.enqueue(ctx, from, SendParams{To: orig.From.UID(), Message: p.Message, Payload: p.Payload, IdempotencyKey: p.IdempotencyKey}, &orig)
}

// ---------- inbox & status ----------

type inboxParams struct {
	UnreadOnly *bool `json:"unread_only"`
	Limit      int   `json:"limit"`
	SinceHours int   `json:"since_hours"`
	MarkRead   *bool `json:"mark_read"`
}

type inboxItem struct {
	MessageID      string          `json:"message_id"`
	ConversationID string          `json:"conversation_id"`
	ParentID       string          `json:"parent_id,omitempty"`
	From           string          `json:"from"`
	Content        string          `json:"content"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	DeliveryState  string          `json:"delivery_state"`
	DeliveredVia   string          `json:"delivered_via,omitempty"`
	Read           bool            `json:"read"`
}

func (d *Daemon) inbox(ctx context.Context, c protocol.Caller, p inboxParams) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	unread := p.UnreadOnly == nil || *p.UnreadOnly
	limit := p.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	since := time.Time{}
	if p.SinceHours > 0 {
		since = time.Now().Add(-time.Duration(p.SinceHours) * time.Hour)
	}
	msgs, err := d.store.Inbox(id.UID, unread, since, limit)
	if err != nil {
		return nil, err
	}
	items := make([]inboxItem, 0, len(msgs))
	var ids []string
	for _, m := range msgs {
		items = append(items, toInboxItem(m))
		ids = append(ids, m.ID)
	}
	if p.MarkRead == nil || *p.MarkRead {
		d.markPulled(msgs)
	}
	return map[string]any{"session_id": id.UID, "messages": items}, nil
}

// markPulled marks messages read; any not yet pushed into the session count
// as delivered by pull, so they are not injected again later.
func (d *Daemon) markPulled(msgs []protocol.Message) {
	var ids []string
	for _, m := range msgs {
		ids = append(ids, m.ID)
		if m.DeliveryState == protocol.DeliveryAccepted || m.DeliveryState == protocol.DeliveryQueued {
			_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecProcessing), DeliveredVia: ptr(PulledVia), MarkDelivered: true, WaitingFor: ptr("")})
			d.store.AddEvent(m.ID, "delivered", "the recipient read it from its inbox")
		}
	}
	_ = d.store.MarkRead(ids)
}

func toInboxItem(m protocol.Message) inboxItem {
	return inboxItem{MessageID: m.ID, ConversationID: m.ConversationID, ParentID: m.ParentID, From: m.From.UID(), Content: m.Content,
		Payload: m.Payload, CreatedAt: m.CreatedAt, DeliveryState: string(m.DeliveryState), DeliveredVia: m.DeliveredVia, Read: m.ReadAt != nil}
}

func (d *Daemon) messageStatus(ctx context.Context, c protocol.Caller, msgID string) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	m, ok, err := d.store.GetMessage(msgID)
	if err != nil {
		return nil, err
	}
	if !ok || (!id.Operator && !d.participant(m, id.UID)) {
		return nil, protocol.Errorf(protocol.CodeNotFound, "message %s was not found", msgID)
	}
	evs, _ := d.store.Events(msgID)
	out := map[string]any{
		"message_id": m.ID, "conversation_id": m.ConversationID, "from": m.From.UID(), "to": m.To.UID(),
		"delivery_state": m.DeliveryState, "execution_state": m.ExecutionState, "attempts": m.Attempts,
		"delivered_via": m.DeliveredVia, "delivered_at": m.DeliveredAt, "completed_at": m.CompletedAt,
		"waiting_for": m.WaitingFor, "last_error": m.LastError, "expires_at": m.ExpiresAt, "events": evs,
	}
	return out, nil
}

func (d *Daemon) conversation(ctx context.Context, c protocol.Caller, convID string) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	msgs, err := d.store.Conversation(convID)
	if err != nil {
		return nil, err
	}
	if len(msgs) == 0 || (!id.Operator && !participantAny(msgs, id.UID)) {
		return nil, protocol.Errorf(protocol.CodeNotFound, "conversation %s was not found", convID)
	}
	type item struct {
		inboxItem
		To             string `json:"to"`
		ExecutionState string `json:"execution_state"`
	}
	var out []item
	for _, m := range msgs {
		out = append(out, item{inboxItem: toInboxItem(m), To: m.To.UID(), ExecutionState: string(m.ExecutionState)})
	}
	return map[string]any{"conversation_id": convID, "messages": out}, nil
}

func (d *Daemon) cancelMessage(ctx context.Context, c protocol.Caller, msgID string) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	m, ok, err := d.store.GetMessage(msgID)
	if err != nil {
		return nil, err
	}
	if !ok || (!id.Operator && m.From.UID() != id.UID) {
		return nil, protocol.Errorf(protocol.CodeNotFound, "message %s was not found", msgID)
	}
	if m.DeliveryState != protocol.DeliveryAccepted && m.DeliveryState != protocol.DeliveryQueued {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "message %s is %s and can no longer be cancelled", msgID, m.DeliveryState)
	}
	st := protocol.DeliveryCancelled
	_ = d.store.UpdateMessage(msgID, storeUpdate(&st, nil))
	d.store.AddEvent(msgID, "cancelled", "by "+id.UID)
	return map[string]any{"message_id": msgID, "delivery_state": st}, nil
}

// ---------- waiting ----------

func (d *Daemon) waitForMessages(ctx context.Context, c protocol.Caller, timeout int) (any, error) {
	id, err := d.resolve(ctx, c)
	if err != nil {
		return nil, err
	}
	max := d.config().Limits.MaxWaitSeconds
	if timeout <= 0 || timeout > max {
		timeout = max
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for {
		msgs, err := d.store.Inbox(id.UID, true, time.Time{}, 20)
		if err != nil {
			return nil, err
		}
		if len(msgs) > 0 {
			items := make([]inboxItem, 0, len(msgs))
			for _, m := range msgs {
				items = append(items, toInboxItem(m))
			}
			d.markPulled(msgs)
			return map[string]any{"session_id": id.UID, "messages": items}, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return map[string]any{"session_id": id.UID, "messages": []inboxItem{}, "timed_out": true}, nil
		}
		ch := make(chan struct{}, 1)
		d.waitMu.Lock()
		d.waiters[id.UID] = append(d.waiters[id.UID], ch)
		d.waitMu.Unlock()
		select {
		case <-ch:
		case <-time.After(remaining):
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-d.ctx.Done():
			return nil, protocol.Errorf(protocol.CodeDaemonUnavailable, "daemon is shutting down")
		}
	}
}

func (d *Daemon) notifyWaiters(uid string) {
	d.waitMu.Lock()
	ws := d.waiters[uid]
	delete(d.waiters, uid)
	d.waitMu.Unlock()
	for _, ch := range ws {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
