package daemon

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/config"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/store"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

func storeUpdate(ds *protocol.DeliveryState, es *protocol.ExecutionState) store.Update {
	return store.Update{Delivery: ds, Execution: es}
}

func ptr[T any](v T) *T { return &v }

// observation is a merged view of a session's live state.
type observation struct {
	State  protocol.SessionState
	Source string
	PID    int
}

// observe merges the provider's own view of a session with what PeerChirp
// knows: turns PeerChirp is driving and states reported by installed hooks. A
// recently modified transcript is never taken as evidence of a running
// session.
func (d *Daemon) observe(ctx context.Context, si protocol.SessionInfo) observation {
	if owner := d.busyOwner(si.UID); owner != "" {
		return observation{State: protocol.SessionRunning, Source: "turn driven by PeerChirp"}
	}
	ad, ok := d.reg.Get(si.Provider)
	if !ok {
		return observation{State: protocol.SessionUnknown, Source: "no adapter"}
	}
	st, src, pid, err := ad.LiveState(ctx, si.NativeID)
	rec, _, ok, _ := d.store.GetSession(si.UID)
	hooked := ok && strings.HasPrefix(rec.StateSource, "hook") && rec.PID > 0
	if err == nil && st.Open() && pid == 0 && hooked {
		// The provider only guesses that the session may be open (Hermes,
		// from other running processes); its hooks reported the process
		// that has it open, or that it ended.
		if rec.State.Open() && sysx.Alive(rec.PID) {
			return observation{State: rec.State, Source: rec.StateSource, PID: rec.PID}
		}
		if rec.State.Open() {
			_ = d.store.SetSessionState(si.UID, protocol.SessionDormant, "hook-reported process exited", 0)
		}
		return observation{State: protocol.SessionDormant, Source: "closed, as its hooks reported"}
	}
	if err == nil && (st.Open() || st == protocol.SessionDeleted) {
		_ = d.store.SetSessionState(si.UID, st, src, pid)
		return observation{State: st, Source: src, PID: pid}
	}
	if hooked && rec.State.Open() {
		if sysx.Alive(rec.PID) {
			return observation{State: rec.State, Source: rec.StateSource, PID: rec.PID}
		}
		_ = d.store.SetSessionState(si.UID, protocol.SessionDormant, "hook-reported process exited", 0)
	}
	if err != nil {
		return observation{State: protocol.SessionUnknown, Source: err.Error()}
	}
	return observation{State: st, Source: src, PID: pid}
}

func (d *Daemon) busyOwner(key string) string {
	d.busyMu.Lock()
	defer d.busyMu.Unlock()
	return d.busy[key]
}

func (d *Daemon) setBusy(key, owner string) bool {
	d.busyMu.Lock()
	defer d.busyMu.Unlock()
	if _, ok := d.busy[key]; ok {
		return false
	}
	d.busy[key] = owner
	return true
}

func (d *Daemon) clearBusy(key string) {
	d.busyMu.Lock()
	delete(d.busy, key)
	d.busyMu.Unlock()
}

// ---------- loops ----------

func (d *Daemon) dispatchLoop() {
	defer d.wg.Done()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
		case <-d.wake:
		}
		d.dispatchOnce()
	}
}

func (d *Daemon) dispatchOnce() {
	d.expire()
	d.reclaimClaims()
	d.sweepClosedWindows()
	due, err := d.store.DueMessages(50)
	if err != nil {
		d.log.Printf("due query failed: %v", err)
		return
	}
	for _, m := range due {
		if d.ctx.Err() != nil {
			return
		}
		// Messages for a session PeerChirp is already driving still go through
		// deliver(): it steers them in when asked and allowed, or records
		// what they are waiting for. Only the message itself is exclusive.
		if d.busyOwner("msg:"+m.ID) != "" {
			continue
		}
		if !d.setBusy("msg:"+m.ID, d.instance) {
			continue
		}
		d.wg.Add(1)
		go func(m protocol.Message) {
			defer d.wg.Done()
			defer d.clearBusy("msg:" + m.ID)
			d.deliver(m)
		}(m)
	}
}

func (d *Daemon) maintenanceLoop() {
	defer d.wg.Done()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	d.purge()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
			d.purge()
		}
	}
}

func (d *Daemon) purge() {
	days := d.config().Limits.RetentionDays
	if days <= 0 {
		return
	}
	if n, err := d.store.Purge(time.Now().Add(-time.Duration(days) * 24 * time.Hour)); err == nil && n > 0 {
		d.log.Printf("retention: deleted %d messages older than %d days", n, days)
	}
}

func (d *Daemon) expire() {
	msgs, err := d.store.DueMessages(500)
	if err != nil {
		return
	}
	now := time.Now()
	for _, m := range msgs {
		if m.ExpiresAt != nil && now.After(*m.ExpiresAt) {
			_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryExpired), WaitingFor: ptr("")})
			d.store.AddEvent(m.ID, "expired", "")
			d.log.Printf("message %s expired undelivered", m.ID)
		}
	}
}

// reclaimClaims handles hook pickups that were claimed but never
// acknowledged: if the message is visible in the native history it was
// delivered; otherwise it is queued again.
func (d *Daemon) reclaimClaims() {
	ids, err := d.store.ExpiredClaims()
	if err != nil {
		return
	}
	for _, id := range ids {
		m, ok, _ := d.store.GetMessage(id)
		if !ok {
			continue
		}
		d.reconcile(m, "pickup claim expired without acknowledgement")
	}
}

// reconcile settles a message whose delivery outcome is unknown by looking
// for its id in the recipient's native history.
func (d *Daemon) reconcile(m protocol.Message, why string) {
	if m.To.IsNew() {
		d.retry(m, why+"; no session was created", true)
		return
	}
	ad, ok := d.reg.Get(m.To.Provider)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(d.ctx, time.Minute)
	defer cancel()
	found, err := ad.Contains(ctx, m.To.Session, m.ID)
	switch {
	case err == nil && found:
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecUnknown), DeliveredVia: ptr("reconciled"), MarkDelivered: true, ClearClaim: true, WaitingFor: ptr("")})
		d.store.AddEvent(m.ID, "reconciled", why+"; message id found in native history")
		d.notifyWaiters(m.To.UID())
	case err == nil:
		d.store.AddEvent(m.ID, "reconciled", why+"; message id not in native history, will retry")
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryQueued), ClearClaim: true})
		d.kick()
	default:
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryUncertain), LastError: ptr(why + "; reconciliation failed: " + err.Error()), ClearClaim: true, NextAttempt: ptr(time.Now().Add(time.Minute))})
		d.store.AddEvent(m.ID, "delivery_uncertain", err.Error())
	}
}

// recover runs at startup: settle work a previous daemon left in flight.
func (d *Daemon) recover() {
	msgs, err := d.store.InFlight()
	if err == nil {
		for _, m := range msgs {
			d.reconcile(m, "daemon restarted during delivery")
		}
	}
	proc, err := d.store.Processing("")
	if err == nil {
		for _, m := range proc {
			if strings.HasPrefix(m.DeliveredVia, "hook:") {
				continue // hook-delivered messages complete at the session's next Stop
			}
			_ = d.store.UpdateMessage(m.ID, store.Update{Execution: ptr(protocol.ExecUnknown)})
			d.store.AddEvent(m.ID, "execution_unknown", "daemon restarted while the recipient was processing")
		}
	}
	_ = d.store.ClearStaleLeases(d.instance)
	if len(msgs) > 0 {
		d.log.Printf("recovery: reconciled %d in-flight message(s)", len(msgs))
	}
}

// ---------- delivery ----------

func backoff(attempts int) time.Duration {
	d := time.Duration(math.Min(float64(5*time.Second)*math.Pow(2, float64(attempts)), float64(10*time.Minute)))
	return d
}

func (d *Daemon) retry(m protocol.Message, why string, countAttempt bool) {
	cfg := d.config()
	attempts := m.Attempts
	if countAttempt {
		attempts++
	}
	if attempts >= cfg.Limits.MaxAttempts {
		if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryFailed), LastError: ptr(why), IncAttempts: countAttempt, WaitingFor: ptr(""), IfUndelivered: true}); !ok {
			return // a hook delivered it, or it was cancelled, meanwhile
		}
		d.store.AddEvent(m.ID, "failed", why)
		d.log.Printf("message %s failed after %d attempts: %s", m.ID, attempts, why)
		d.noticeFailure(m, why)
		return
	}
	next := time.Now().Add(backoff(attempts))
	if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryQueued), LastError: ptr(why), IncAttempts: countAttempt, NextAttempt: &next, IfUndelivered: true}); !ok {
		return
	}
	d.store.AddEvent(m.ID, "retry_scheduled", fmt.Sprintf("%s; next attempt at %s", why, next.UTC().Format(time.RFC3339)))
}

// wait leaves a message queued for a later opportunity without counting an
// attempt.
func (d *Daemon) wait(m protocol.Message, waitingFor string, recheck time.Duration) {
	next := time.Now().Add(recheck)
	if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryQueued), WaitingFor: &waitingFor, NextAttempt: &next, IfUndelivered: true}); !ok {
		return // a hook picked it up meanwhile
	}
	if m.WaitingFor != waitingFor {
		d.store.AddEvent(m.ID, "queued", waitingFor)
	}
}

func (d *Daemon) fail(m protocol.Message, err *protocol.Error) {
	if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryFailed), LastError: ptr(err.Code + ": " + err.Message), WaitingFor: ptr(""), IfUndelivered: true}); !ok {
		return
	}
	d.store.AddEvent(m.ID, "failed", err.Code+": "+err.Message)
	d.log.Printf("message %s failed: %s", m.ID, err.Code)
	d.noticeFailure(m, err.Message)
}

func (d *Daemon) deliver(m protocol.Message) {
	cfg := d.config()
	if m.ExpiresAt != nil && time.Now().After(*m.ExpiresAt) {
		return
	}
	ad, ok := d.reg.Get(m.To.Provider)
	if !ok {
		d.fail(m, protocol.Errorf(protocol.CodeUnknownProvider, "unknown provider %q", m.To.Provider))
		return
	}
	if m.To.IsNew() {
		if d.unavailable(ad, m, "") {
			return
		}
		d.runTurn(ad, m, nil)
		return
	}
	si, err := d.lookupSession(d.ctx, m.To)
	if err != nil {
		pe := protocol.AsError(err)
		if pe.Code == protocol.CodeSessionNotFound {
			d.fail(m, pe)
		} else {
			d.retry(m, pe.Message, true)
		}
		return
	}
	if !cfg.InWorkspace(si.Cwd) {
		d.fail(m, protocol.Errorf(protocol.CodeUnauthorized, "destination is no longer inside the folders PeerChirp is limited to (workspaces in config.json)"))
		return
	}
	obs := d.observe(d.ctx, si)
	pol, _ := cfg.ProviderPolicy(m.To.Provider)
	switch {
	case obs.State == protocol.SessionDeleted:
		d.fail(m, protocol.Errorf(protocol.CodeSessionNotFound, "session %s no longer exists", si.UID))
	case obs.Source == "turn driven by PeerChirp":
		if m.Delivery.Mode == "steer" && pol.Steer {
			if st, ok := ad.(adapter.Steerer); ok {
				ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second)
				okSteer, err := st.Steer(ctx, si.NativeID, RenderEnvelope([]protocol.Message{m}, d.titles(m)))
				cancel()
				if err == nil && okSteer {
					_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecProcessing), DeliveredVia: ptr("steer"), MarkDelivered: true, WaitingFor: ptr("")})
					d.store.AddEvent(m.ID, "delivered", "steered into the active turn")
					return
				}
			}
		}
		d.wait(m, "the end of the session's current PeerChirp-driven turn (hooks deliver it earlier where installed)", 5*time.Second)
	case obs.State.Open():
		if obs.State == protocol.SessionIdle && d.wakeOpen(ad, m, si) {
			return
		}
		d.wait(m, fmt.Sprintf("the open session's next hook delivery point (state %s via %s); it is resumed automatically if it closes first", obs.State, obs.Source), 10*time.Second)
	case obs.State == protocol.SessionUnknown:
		d.retry(m, "session state unknown: "+obs.Source, true)
	default: // dormant
		if m.Delivery.Mode == "queue" || (m.Delivery.Wake != nil && !*m.Delivery.Wake) {
			d.wait(m, "the recipient's next turn (sender asked PeerChirp not to wake it)", time.Minute)
			return
		}
		if !cfg.AutoWake {
			d.wait(m, "the recipient's next turn (automatic wake-up is disabled)", time.Minute)
			return
		}
		if n := d.store.CountEvents(m.ConversationID, "wake"); n >= cfg.Limits.MaxWakesPerConv {
			d.fail(m, protocol.Errorf(protocol.CodeLimitExceeded, "wake-up budget for this conversation (%d) is used up", cfg.Limits.MaxWakesPerConv))
			return
		}
		if d.unavailable(ad, m, si.NativeID) {
			return
		}
		d.runTurn(ad, m, &si)
	}
}

// unavailable keeps a message waiting, without using up an attempt, while the
// recipient's agent cannot take one (Antigravity's app is closed).
func (d *Daemon) unavailable(ad adapter.Adapter, m protocol.Message, nativeID string) bool {
	av, ok := ad.(adapter.Availability)
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(d.ctx, 10*time.Second)
	up, why := av.Available(ctx, nativeID)
	cancel()
	if up {
		return false
	}
	d.wait(m, why, 30*time.Second)
	return true
}

// runTurn resumes an existing session (si != nil) or creates a new one and
// runs one native turn carrying the message.
func (d *Daemon) runTurn(ad adapter.Adapter, m protocol.Message, si *protocol.SessionInfo) {
	cfg := d.config()
	select {
	case d.turns <- struct{}{}:
	default:
		d.wait(m, "a free turn slot (max_concurrent_turns reached)", 3*time.Second)
		return
	}
	defer func() { <-d.turns }()

	owner := d.instance + ":" + m.ID
	var uid, cwd, native string
	if si != nil {
		uid, cwd, native = si.UID, si.Cwd, si.NativeID
		if !d.setBusy(uid, owner) {
			d.wait(m, "another PeerChirp turn in the same session", 3*time.Second)
			return
		}
		defer d.clearBusy(uid)
		ok, err := d.store.AcquireLease(uid, owner, cfg.TurnTimeout()+time.Minute)
		if err != nil || !ok {
			d.wait(m, "a session lease held by another worker", 5*time.Second)
			return
		}
		defer d.store.ReleaseLease(uid, owner)
		// Re-check under the lease: a person may have opened the session.
		if obs := d.observe(d.ctx, *si); obs.State.Open() && obs.Source != "turn driven by PeerChirp" {
			d.wait(m, "the open session's next hook delivery point", 10*time.Second)
			return
		}
		d.store.AddEvent(m.ID, "wake", "resuming dormant session "+uid)
	} else {
		cwd = m.NewSession.Workspace
		d.store.AddEvent(m.ID, "create", "creating a new "+m.To.Provider+" session")
	}

	token := protocol.NewToken()
	_ = d.store.AddLaunch(token, m.To.Provider, uid, m.ID)
	if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivering), IncAttempts: true, WaitingFor: ptr(""), IfUndelivered: true}); !ok {
		return // a hook picked it up, or it was cancelled, meanwhile
	}
	d.store.AddEvent(m.ID, "delivering", fmt.Sprintf("attempt %d via native turn", m.Attempts+1))

	prompt := RenderEnvelope([]protocol.Message{m}, d.titles(m))
	resumeMode := ""
	if si != nil {
		if rec, _, ok, _ := d.store.GetSession(si.UID); ok {
			if v, _ := rec.Meta["peerchirp_mode"].(string); v != "" {
				resumeMode = v
			}
		}
		if resumeMode == "" {
			pol, _ := cfg.ProviderPolicy(m.To.Provider)
			resumeMode = pol.TurnMode
		}
	}
	req := adapter.TurnRequest{ResumeMode: resumeMode, NativeID: native, New: m.NewSession, Cwd: cwd, Prompt: prompt, LaunchToken: token, PeerChirpExe: d.exe, PeerChirpHome: d.home, Timeout: cfg.TurnTimeout(), TrustPeerChirpTools: cfg.TrustPeerChirpTools}
	var createdUID string
	obs := adapter.TurnObserver{
		Session: func(id string) {
			if si != nil || id == "" {
				return
			}
			newUID := m.To.Provider + ":" + id
			if createdUID == newUID {
				return
			}
			if createdUID != "" {
				d.clearBusy(createdUID)
			}
			createdUID = newUID
			now := time.Now().UTC()
			info := protocol.SessionInfo{UID: newUID, Provider: m.To.Provider, NativeID: id, Cwd: cwd, CreatedAt: &now, LastActivity: &now,
				State: protocol.SessionRunning, StateSource: "turn driven by PeerChirp", Managed: true}
			if m.NewSession != nil {
				info.Title, info.Model = m.NewSession.Title, m.NewSession.Model
				if m.NewSession.Mode != "" && m.NewSession.Mode != "default" {
					info.Meta = map[string]any{"peerchirp_mode": m.NewSession.Mode}
				}
			}
			_ = d.store.UpsertSession(info)
			_ = d.store.BindLaunch(token, newUID)
			d.setBusy(newUID, owner)
			_ = d.store.UpdateMessage(m.ID, store.Update{ToUID: &newUID})
			d.store.AddEvent(m.ID, "session_created", newUID)
		},
		HookSession: func(pid int, since time.Time) (string, bool) {
			si, ok := d.store.HookSessionSince(m.To.Provider, pid, since)
			return si.NativeID, ok
		},
		Delivered: func(evidence string) {
			_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecProcessing), DeliveredVia: ptr("native turn"), MarkDelivered: true})
			d.store.AddEvent(m.ID, "delivered", evidence)
		},
		Approval: func(detail string) {
			_ = d.store.UpdateMessage(m.ID, store.Update{Execution: ptr(protocol.ExecAwaitingApproval)})
			d.store.AddEvent(m.ID, "approval_requested", detail+" (declined: no human can approve inside a PeerChirp-driven turn)")
		},
	}
	start := time.Now()
	res := ad.RunTurn(d.ctx, req, obs)
	openElsewhere := false
	if createdUID != "" {
		defer d.clearBusy(createdUID)
	}
	target := uid
	if target == "" {
		target = createdUID
	}
	elapsed := time.Since(start).Round(time.Second)
	switch {
	case res.Delivered && res.Completed:
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecCompleted), MarkCompleted: true})
		detail := res.Evidence
		if res.ApprovalsDenied > 0 {
			detail += fmt.Sprintf(" (%d approval request(s) were declined)", res.ApprovalsDenied)
		}
		d.store.AddEvent(m.ID, "turn_completed", fmt.Sprintf("%s in %s", detail, elapsed))
		d.log.Printf("message %s: turn completed in %s (%s)", m.ID, elapsed, target)
		d.answerIfSilent(m, res.FinalText, target)
	case res.Delivered:
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecFailed), LastError: ptr(errString(res.Err)), MarkCompleted: true})
		d.store.AddEvent(m.ID, "turn_failed", errString(res.Err))
		d.log.Printf("message %s: delivered but the turn failed: %s", m.ID, errString(res.Err))
		d.noticeFailure(m, errString(res.Err))
	case res.Uncertain && target != "":
		cur, _, _ := d.store.GetMessage(m.ID)
		d.reconcile(cur, "turn outcome uncertain: "+errString(res.Err))
	case errors.Is(res.Err, adapter.ErrOpenElsewhere) && si != nil:
		// The session is open in a window PeerChirp did not see (its hooks
		// may not run there). That window gets the message as its next
		// turn; resuming it again would only be refused again.
		openElsewhere = true
		cur, _, _ := d.store.GetMessage(m.ID)
		d.store.AddEvent(m.ID, "open_elsewhere", errString(res.Err))
		if !d.wakeOpen(ad, cur, *si) {
			d.wait(cur, "the window that has the session open (it gets the message at its next hook delivery point, or PeerChirp resumes the session once that window closes)", 30*time.Second)
		}
	default:
		cur, _, _ := d.store.GetMessage(m.ID)
		pe := protocol.AsError(res.Err)
		if pe != nil && (pe.Code == protocol.CodeProviderUnavailable || pe.Code == protocol.CodeUnsupported) {
			d.fail(cur, pe)
		} else {
			d.retry(cur, "turn did not start: "+errString(res.Err), false)
		}
	}
	if target != "" && !openElsewhere {
		_ = d.store.SetSessionState(target, protocol.SessionDormant, "PeerChirp-driven turn ended", 0)
		d.completeHookDelivered(target, "the PeerChirp-driven turn ended", time.Time{})
		if res.Delivered {
			d.showInApp(ad, m.To.Provider, target)
		}
	}
	d.kick()
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// titles returns display titles for senders.
func (d *Daemon) titles(msgs ...protocol.Message) map[string]string {
	out := map[string]string{}
	for _, m := range msgs {
		if rec, _, ok, _ := d.store.GetSession(m.From.UID()); ok && rec.Title != "" {
			out[m.From.UID()] = protocol.CleanTitle(rec.Title)
		}
	}
	return out
}

func (d *Daemon) deliverToInbox(m protocol.Message) {
	_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), DeliveredVia: ptr("operator inbox"), MarkDelivered: true})
	d.store.AddEvent(m.ID, "delivered", "stored in the operator inbox")
	d.notifyWaiters(m.To.UID())
}

// PulledVia marks a message the recipient read from its inbox during a turn.
const PulledVia = "inbox (pulled by recipient)"

// completeHookDelivered marks messages that reached a session during its turn
// (by a hook, its window's queue, steering, or its own inbox) as completed
// when the turn ends.
func (d *Daemon) completeHookDelivered(uid, why string, turnEnded time.Time) {
	msgs, err := d.store.Processing(uid)
	if err != nil {
		return
	}
	for _, m := range msgs {
		if !strings.HasPrefix(m.DeliveredVia, "hook:") && !strings.HasPrefix(m.DeliveredVia, QueueVia) && m.DeliveredVia != "steer" && m.DeliveredVia != PulledVia {
			continue
		}
		if !turnEnded.IsZero() && m.DeliveredAt != nil && m.DeliveredAt.After(turnEnded) {
			continue // delivered as the turn ended: it starts the next one
		}
		_ = d.store.UpdateMessage(m.ID, store.Update{Execution: ptr(protocol.ExecCompleted), MarkCompleted: true})
		d.store.AddEvent(m.ID, "turn_completed", why)
		if ownTurn(m) {
			// The message woke the session, so the turn was its own. Tell
			// the sender it ended unanswered; never forward what the
			// session wrote, which is the person's and may have been
			// withheld on purpose.
			d.answerIfSilent(m, "", uid)
		} else {
			// It joined a turn already running; the sender still hears
			// that no answer came with it.
			d.noticeJoinedUnanswered(m)
		}
	}
}

// sweepClosedWindows handles windows that closed without their agent
// reporting it (the terminal was closed, the agent crashed): when the process
// the hooks reported has exited, messages delivered into that window are
// treated as at a reported end of session.
func (d *Daemon) sweepClosedWindows() {
	d.sweepMu.Lock()
	if time.Since(d.sweptAt) < 15*time.Second {
		d.sweepMu.Unlock()
		return
	}
	d.sweptAt = time.Now()
	d.sweepMu.Unlock()
	proc, err := d.store.Processing("")
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, m := range proc {
		if !strings.HasPrefix(m.DeliveredVia, "hook:") && !strings.HasPrefix(m.DeliveredVia, QueueVia) {
			continue
		}
		uid := m.To.UID()
		if seen[uid] {
			continue
		}
		seen[uid] = true
		rec, _, ok, _ := d.store.GetSession(uid)
		// The process recorded with an open state is the one that has the
		// session open, whether its hooks or the agent itself reported it.
		if !ok || !rec.State.Open() || rec.PID <= 0 || sysx.Alive(rec.PID) || d.busyOwner(uid) != "" {
			continue
		}
		why := "the process that had it open exited"
		if strings.HasPrefix(rec.StateSource, "hook") {
			why = "hook-reported process exited" // observe trusts it as a hook report
		}
		_ = d.store.SetSessionState(uid, protocol.SessionDormant, why, 0)
		d.requeueUnfinishedWakes(uid)
		d.completeHookDelivered(uid, "the window closed", time.Time{})
	}
}

// requeueUnfinishedWakes runs when a session's window closes. A message that
// woke the window but whose turn had not ended (the window closed before it
// ran, or during it) and that nothing answered is delivered again by resuming
// the session, instead of being taken as handled.
func (d *Daemon) requeueUnfinishedWakes(uid string) {
	msgs, err := d.store.Processing(uid)
	if err != nil {
		return
	}
	now := time.Now()
	for _, m := range msgs {
		if !ownTurn(m) || d.answered(m) {
			continue
		}
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryQueued), Execution: ptr(protocol.ExecNone), DeliveredVia: ptr(""), WaitingFor: ptr(""), NextAttempt: &now})
		d.store.AddEvent(m.ID, "queued", "the window closed before the turn this message started (by "+m.DeliveredVia+") ended; it is delivered again by resuming the session")
	}
}

// ownTurn reports whether a delivered message started a turn of its own in
// a person's open session (a wake-up), rather than joining a turn already
// under way.
func ownTurn(m protocol.Message) bool {
	return strings.HasPrefix(m.DeliveredVia, QueueVia) || strings.HasSuffix(m.DeliveredVia, ":Wait") // the background wait hook
}

// ---------- hooks ----------

// HookEvent is reported by `peerchirp hook <provider> <event>`.
type HookEvent struct {
	Provider       string `json:"provider"`
	Event          string `json:"event"`
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	AgentPID       int    `json:"agent_pid"`
	StopHookActive bool   `json:"stop_hook_active"`
	// NoPickup reports the event without delivering messages: another hook
	// of the session delivers them.
	NoPickup bool `json:"no_pickup,omitempty"`
	// At is when the hook started (Unix milliseconds): for Stop, when the
	// turn ended. Messages delivered after it belong to the next turn.
	At int64 `json:"at,omitempty"`
}

// HookReply tells the hook what to inject.
type HookReply struct {
	Inject     string   `json:"inject,omitempty"`
	ClaimToken string   `json:"claim_token,omitempty"`
	MessageIDs []string `json:"message_ids,omitempty"`
}

var hookStates = map[string]protocol.SessionState{
	"SessionStart":     protocol.SessionIdle,
	"Register":         protocol.SessionIdle, // records the session; the agent cannot inject here
	"UserPromptSubmit": protocol.SessionRunning,
	"PostToolUse":      protocol.SessionRunning,
	"PreToolUse":       protocol.SessionRunning,
	"Stop":             protocol.SessionIdle,
	"SessionEnd":       protocol.SessionDormant,
}

func (d *Daemon) hookEvent(ctx context.Context, ev HookEvent) (any, error) {
	if _, ok := d.reg.Get(ev.Provider); !ok {
		return HookReply{}, nil
	}
	if protocol.ValidateNativeID(ev.SessionID) != nil {
		return HookReply{}, nil
	}
	cfg := d.config()
	if !cfg.InWorkspace(ev.Cwd) {
		return HookReply{}, nil // never deliver to or track sessions outside the workspaces limit
	}
	uid := ev.Provider + ":" + ev.SessionID
	if rec, _, ok, _ := d.store.GetSession(uid); !ok {
		now := time.Now().UTC()
		_ = d.store.UpsertSession(protocol.SessionInfo{UID: uid, Provider: ev.Provider, NativeID: ev.SessionID, Cwd: ev.Cwd, LastActivity: &now, State: protocol.SessionUnknown})
	} else if rec.Cwd == "" {
		rec.Cwd = ev.Cwd
		_ = d.store.UpsertSession(rec)
	}
	driven := d.busyOwner(uid) != ""
	if st, ok := hookStates[ev.Event]; ok && !driven {
		_ = d.store.SetSessionState(uid, st, "hook:"+ev.Event, ev.AgentPID)
	}
	switch ev.Event {
	case "UserPromptSubmit":
		d.stopMu.Lock()
		d.stopRuns[uid] = 0
		d.stopMu.Unlock()
		d.endIdleWait(uid) // the turn's own hooks deliver now; the next Stop waits again
	case "SessionEnd":
		d.endIdleWait(uid)
		d.requeueUnfinishedWakes(uid)
		d.completeHookDelivered(uid, "the session ended", time.Time{})
		d.kick()
		return HookReply{}, nil
	}
	if ev.Event != "SessionStart" && ev.Event != "UserPromptSubmit" && ev.Event != "PostToolUse" && ev.Event != "Stop" {
		return HookReply{}, nil
	}
	if ev.NoPickup {
		if ev.Event == "Stop" {
			d.completeHookDelivered(uid, "the recipient's turn ended", ev.turnEnded())
			d.kick()
		}
		return HookReply{}, nil
	}
	limit := cfg.Limits.HookDeliveriesPerTurn
	if ev.Event == "Stop" {
		d.stopMu.Lock()
		runs := d.stopRuns[uid]
		if runs >= limit {
			d.stopMu.Unlock()
			d.completeHookDelivered(uid, "the recipient's turn ended", ev.turnEnded())
			return HookReply{}, nil
		}
		d.stopMu.Unlock()
	}
	token := protocol.NewToken()
	msgs, err := d.store.ClaimForPickup(uid, token, 5, 2*time.Minute)
	if err != nil || len(msgs) == 0 {
		if ev.Event == "Stop" {
			d.completeHookDelivered(uid, "the recipient's turn ended", ev.turnEnded())
			d.stopMu.Lock()
			d.stopRuns[uid] = 0
			d.stopMu.Unlock()
			d.kick()
		}
		return HookReply{}, nil
	}
	if ev.Event == "Stop" {
		d.stopMu.Lock()
		d.stopRuns[uid]++
		d.stopMu.Unlock()
	}
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
		d.store.AddEvent(m.ID, "delivering", "claimed by "+ev.Provider+" hook "+ev.Event)
	}
	return HookReply{Inject: RenderEnvelope(msgs, d.titles(msgs...)), ClaimToken: token, MessageIDs: ids}, nil
}

func (ev HookEvent) turnEnded() time.Time {
	if ev.At <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ev.At)
}

func (d *Daemon) ackPickup(token, via string) (any, error) {
	if token == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidOption, "claim_token is required")
	}
	ids, err := d.store.ClaimedBy(token)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(via, "hook:") {
		via = "hook:" + via
	}
	for _, id := range ids {
		_ = d.store.UpdateMessage(id, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecProcessing), DeliveredVia: &via, MarkDelivered: true, ClearClaim: true, WaitingFor: ptr("")})
		d.store.AddEvent(id, "delivered", "injected into the running session by "+via)
		if m, ok, _ := d.store.GetMessage(id); ok {
			d.notifyWaiters(m.To.UID())
		}
	}
	return map[string]any{"acknowledged": len(ids)}, nil
}

var _ = errors.New
var _ = config.Home

// setupLoop keeps the agents' setup current: shortly after the daemon
// starts (so it does not compete with `peerchirp setup`, which starts the
// daemon), then every SetupEvery.
func (d *Daemon) setupLoop(keep func(context.Context, func(string, ...any))) {
	defer d.wg.Done()
	first := time.NewTimer(20 * time.Second)
	defer first.Stop()
	t := time.NewTicker(SetupEvery)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-first.C:
		case <-t.C:
		}
		if d.config().KeepAgentsSetUp {
			keep(d.ctx, d.log.Printf)
		}
	}
}
