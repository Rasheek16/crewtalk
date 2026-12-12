package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/adapter"
	"github.com/Rasheek16/peerchirp/internal/protocol"
	"github.com/Rasheek16/peerchirp/internal/store"
	"github.com/Rasheek16/peerchirp/internal/sysx"
)

// IdleWait is sent by an agent's background "wait" hook after a turn ends in
// a session a person has open. The daemon holds the request until a message
// for that session arrives, then hands it over so the hook can wake the
// session with it. Without this, a reply to an open but idle session would
// wait until the person typed something.
type IdleWait struct {
	Provider  string `json:"provider"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	AgentPID  int    `json:"agent_pid"`
	// MaxSeconds bounds one request; the hook asks again until its own
	// deadline.
	MaxSeconds int `json:"max_seconds"`
}

// IdleReply is the answer to IdleWait. Done tells the hook to stop waiting:
// a newer wait replaced it, the session ended, or PeerChirp is driving it.
type IdleReply struct {
	HookReply
	Done bool `json:"done,omitempty"`
}

func (d *Daemon) idleWait(ctx context.Context, p IdleWait) (IdleReply, error) {
	if _, ok := d.reg.Get(p.Provider); !ok || protocol.ValidateNativeID(p.SessionID) != nil {
		return IdleReply{Done: true}, nil
	}
	cfg := d.config()
	if !cfg.AutoWake || !cfg.InWorkspace(p.Cwd) {
		return IdleReply{Done: true}, nil
	}
	uid := p.Provider + ":" + p.SessionID
	if p.AgentPID > 0 {
		_ = d.store.SetSessionState(uid, protocol.SessionIdle, "hook:Stop", p.AgentPID)
	}
	d.idleMu.Lock()
	if d.idleGen == nil {
		d.idleGen = map[string]int{}
	}
	d.idleGen[uid]++
	gen := d.idleGen[uid]
	d.idleMu.Unlock()
	current := func() bool {
		d.idleMu.Lock()
		defer d.idleMu.Unlock()
		return d.idleGen[uid] == gen
	}
	max := time.Duration(p.MaxSeconds) * time.Second
	if max <= 0 || max > 10*time.Minute {
		max = 10 * time.Minute
	}
	deadline := time.Now().Add(max)
	for {
		if !current() || d.busyOwner(uid) != "" {
			return IdleReply{Done: true}, nil
		}
		if p.AgentPID > 0 && !sysx.Alive(p.AgentPID) {
			// The window closed without a SessionEnd hook (a killed
			// terminal, for example).
			_ = d.store.SetSessionState(uid, protocol.SessionDormant, "wait hook's agent process exited", 0)
			return IdleReply{Done: true}, nil
		}
		if rec, _, ok, _ := d.store.GetSession(uid); ok && rec.State == protocol.SessionDormant {
			return IdleReply{Done: true}, nil
		}
		if r, ok := d.claimForWake(uid, p.Provider); ok {
			return IdleReply{HookReply: r}, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return IdleReply{}, nil
		}
		ch := make(chan struct{}, 1)
		d.waitMu.Lock()
		d.waiters[uid] = append(d.waiters[uid], ch)
		d.waitMu.Unlock()
		recheck := 15 * time.Second
		if remaining < recheck {
			recheck = remaining
		}
		select {
		case <-ch:
		case <-time.After(recheck):
		case <-ctx.Done():
			return IdleReply{Done: true}, nil
		case <-d.ctx.Done():
			// PeerChirp is stopping (an update or a restart), not the
			// session: the hook waits again on the next daemon.
			return IdleReply{}, nil
		}
	}
}

// claimForWake claims the messages that may wake an idle session: not those
// whose sender asked PeerChirp not to wake the recipient, and not past the
// conversation's wake-up budget.
func (d *Daemon) claimForWake(uid, provider string) (HookReply, bool) {
	pending, err := d.store.Pending(uid, 20)
	if err != nil || len(pending) == 0 {
		return HookReply{}, false
	}
	cfg := d.config()
	var ids []string
	for _, m := range pending {
		if m.Delivery.Mode == "queue" || (m.Delivery.Wake != nil && !*m.Delivery.Wake) {
			continue
		}
		if d.store.CountEvents(m.ConversationID, "wake") >= cfg.Limits.MaxWakesPerConv {
			continue
		}
		ids = append(ids, m.ID)
		if len(ids) == 5 {
			break
		}
	}
	if len(ids) == 0 {
		return HookReply{}, false
	}
	token := protocol.NewToken()
	msgs, err := d.store.ClaimIDs(ids, token, 2*time.Minute)
	if err != nil || len(msgs) == 0 {
		return HookReply{}, false
	}
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.ID)
		d.store.AddEvent(m.ID, "wake", "waking the open, idle "+provider+" session "+uid)
		d.store.AddEvent(m.ID, "delivering", "claimed by the "+provider+" wait hook")
	}
	return HookReply{Inject: RenderEnvelope(msgs, d.titles(msgs...)), ClaimToken: token, MessageIDs: out}, true
}

// endIdleWait tells any background wait hook of the session to stop.
func (d *Daemon) endIdleWait(uid string) {
	d.idleMu.Lock()
	if d.idleGen == nil {
		d.idleGen = map[string]int{}
	}
	d.idleGen[uid]++
	d.idleMu.Unlock()
	d.notifyWaiters(uid)
}

// QueueVia prefixes DeliveredVia for messages handed to an open window's own
// queue; wakeFailed prefixes LastError when that failed.
const (
	QueueVia   = "queue:"
	wakeFailed = "wake failed: "
)

// wakeOpen hands a message to a session that is open in the agent's own
// window and idle, when the agent can take it as the window's next turn (see
// adapter.Waker). It respects the sender's wake preference and the
// conversation's wake-up budget, and reports whether the message was handed
// over.
func (d *Daemon) wakeOpen(ad adapter.Adapter, m protocol.Message, si protocol.SessionInfo) bool {
	w, ok := ad.(adapter.Waker)
	if !ok {
		return false
	}
	if pw, ok := ad.(adapter.PartialWaker); ok && !pw.CanWake(si.NativeID) {
		return false
	}
	db, bell := ad.(adapter.Doorbell)
	bell = bell && db.RingsDoorbell()
	if bell {
		if at, ok := d.bellAt(m.ID); ok {
			return d.afterBell(ad, m, si, at)
		}
	}
	cfg := d.config()
	if !cfg.AutoWake || m.Delivery.Mode == "queue" || (m.Delivery.Wake != nil && !*m.Delivery.Wake) {
		return false
	}
	if strings.HasPrefix(m.LastError, wakeFailed) {
		return false // it failed once for this message: wait for the hooks
	}
	if d.store.CountEvents(m.ConversationID, "wake") >= cfg.Limits.MaxWakesPerConv {
		return false
	}
	if bell {
		return d.ringDoorbell(ad, w, m, si)
	}
	if ok, _ := d.store.UpdateMessageChanged(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivering), IncAttempts: true, WaitingFor: ptr(""), IfUndelivered: true}); !ok {
		return true // a hook took it meanwhile
	}
	ctx, cancel := context.WithTimeout(d.ctx, 90*time.Second)
	evidence, err := w.Wake(ctx, si.NativeID, RenderEnvelope([]protocol.Message{m}, d.titles(m)))
	cancel()
	if err != nil {
		// Hand it back to the hooks, which deliver it when the person next
		// uses the window.
		d.store.AddEvent(m.ID, "wake_failed", err.Error())
		_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryQueued), LastError: ptr(wakeFailed + err.Error())})
		m.LastError = wakeFailed + err.Error()
		return false
	}
	via := QueueVia + ad.Name()
	_ = d.store.UpdateMessage(m.ID, store.Update{Delivery: ptr(protocol.DeliveryDelivered), Execution: ptr(protocol.ExecProcessing), DeliveredVia: &via, MarkDelivered: true})
	d.store.AddEvent(m.ID, "wake", "handed to the open, idle session "+si.UID+" as its next turn")
	d.store.AddEvent(m.ID, "delivered", evidence)
	d.notifyWaiters(m.To.UID())
	return true
}

// doorbellWait is what a message waits for after its doorbell rang.
const doorbellWait = "the window's next turn: PeerChirp queued a one-line notice there, and the session gets the message through its hooks or its PeerChirp inbox"

// ignoredWait is what a message waits for once the window ran the turn its
// notice started without taking it.
const ignoredWait = "the window's next turn: it ran the turn PeerChirp's notice started without reading the message, so it gets it through its hooks or its PeerChirp inbox next time"

// bell is the doorbell notice last rung in a window: for which message, when.
type bell struct {
	msg string
	at  time.Time
}

// ringDoorbell wakes an open, idle window whose agent would show a queued
// message as the person's own words (see adapter.Doorbell). It queues a
// one-line notice there and leaves the message waiting: the turn the notice
// starts takes it through the session's hooks, which add it as context, or
// from its inbox. A notice rings once per message, and not again while one
// already waits in that window for an earlier message, which the same turn
// takes along: while that message is still queued and, where the agent
// reports its turns, no turn has started since that notice.
func (d *Daemon) ringDoorbell(ad adapter.Adapter, w adapter.Waker, m protocol.Message, si protocol.SessionInfo) bool {
	d.bellMu.Lock()
	if d.bells == nil {
		d.bells = map[string]bell{}
	}
	prev := d.bells[si.UID]
	d.bellMu.Unlock()
	if prev.msg != "" && prev.msg != m.ID {
		if pm, ok, _ := d.store.GetMessage(prev.msg); ok && pm.DeliveryState == protocol.DeliveryQueued {
			if _, started := d.turnSince(ad, si, prev.at); !started {
				d.store.AddEvent(m.ID, "doorbell", "the notice already queued in "+si.UID+" for "+prev.msg+" covers it")
				d.wait(m, doorbellWait, 30*time.Second)
				return true
			}
		}
	}
	ctx, cancel := context.WithTimeout(d.ctx, 90*time.Second)
	evidence, err := w.Wake(ctx, si.NativeID, doorbellText(m, d.titles(m)))
	cancel()
	if err != nil {
		d.store.AddEvent(m.ID, "wake_failed", err.Error())
		_ = d.store.UpdateMessage(m.ID, store.Update{LastError: ptr(wakeFailed + err.Error())})
		return false
	}
	d.bellMu.Lock()
	d.bells[si.UID] = bell{msg: m.ID, at: time.Now()}
	d.bellMu.Unlock()
	d.store.AddEvent(m.ID, "wake", "queued a notice in the open, idle session "+si.UID)
	d.store.AddEvent(m.ID, "doorbell", evidence)
	d.wait(m, doorbellWait, 30*time.Second)
	return true
}

// bellAt reports when a doorbell notice went out for a message, or covered
// it, if one did.
func (d *Daemon) bellAt(id string) (time.Time, bool) {
	evs, _ := d.store.Events(id)
	for _, e := range evs {
		if e.Kind == "doorbell" {
			return e.At, true
		}
	}
	return time.Time{}, false
}

// afterBell follows a message whose doorbell rang. Where the agent reports
// its turns, a turn that started since the notice and failed fails the
// message, so its sender learns why (a model the agent no longer offers,
// say) instead of waiting until it expires; one that ended without taking
// the message leaves it for the window's next turn. It reports whether it
// dealt with the message.
func (d *Daemon) afterBell(ad adapter.Adapter, m protocol.Message, si protocol.SessionInfo, at time.Time) bool {
	r, started := d.turnSince(ad, si, at)
	if !started {
		return false // wait for the turn the notice starts
	}
	switch r.Status {
	case adapter.TurnFailed:
		why := r.Error
		if why == "" {
			why = "no reason given"
		}
		d.fail(m, protocol.Errorf(protocol.CodeProviderUnavailable, "%s could not run the turn PeerChirp's notice started in %s, so it never read the message: %s", agentName(m.To.Provider), si.UID, clip(why, 300)))
		return true
	case adapter.TurnCompleted, adapter.TurnInterrupted:
		if m.WaitingFor != ignoredWait {
			d.store.AddEvent(m.ID, "doorbell_ignored", "turn "+r.ID+" ended ("+r.Status+") without taking the message")
		}
		d.wait(m, ignoredWait, 30*time.Second)
		return true
	}
	return false
}

// turnSince reports the session's latest turn, and whether it started at
// or after t, where the agent reports its turns (adapter.TurnReporter).
func (d *Daemon) turnSince(ad adapter.Adapter, si protocol.SessionInfo, t time.Time) (adapter.TurnReport, bool) {
	tr, ok := ad.(adapter.TurnReporter)
	if !ok {
		return adapter.TurnReport{}, false
	}
	ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second)
	defer cancel()
	r, err := tr.LastTurn(ctx, si.NativeID)
	if err != nil || r.StartedAt.IsZero() {
		return r, false
	}
	// Turn start times may be whole seconds.
	return r, !r.StartedAt.Before(t.Truncate(time.Second))
}

// doorbellText is the notice the person sees in their window: who wrote,
// not what. The message itself reaches the session as context.
func doorbellText(m protocol.Message, titles map[string]string) string {
	if IsNotice(m) {
		return "[PeerChirp] A notice about a message you sent arrived. If you cannot see it, read it with PeerChirp's get_inbox tool."
	}
	who := agentName(m.From.Provider)
	if t := titles[m.From.UID()]; t != "" {
		who += fmt.Sprintf(" (%q)", clip(t, 60))
	}
	what := "message"
	if m.ParentID != "" {
		what = "reply"
	}
	return fmt.Sprintf("[PeerChirp] New %s from %s. If you cannot see it, read it with PeerChirp's get_inbox tool.", what, who)
}

// Session metadata keys: when PeerChirp added a session to its agent's
// desktop app, and how many times it opened the app's link to do so.
const (
	addedToApp = "added_to_app"
	appTries   = "app_add_tries"
)

// maxAppTries bounds how often PeerChirp brings an app's window up for one
// session whose import does not land (the app may be signed out, or refuse
// a session that is open in a terminal).
const maxAppTries = 3

// appWait is how long PeerChirp looks for the app's record after opening
// its link, and appPoll how often.
var appWait, appPoll = 30 * time.Second, time.Second

// showInApp adds a session PeerChirp created to its agent's desktop app
// when that app leaves it out (see adapter.AppAdder). It runs after a turn
// PeerChirp ran there, when no other message waits for the session, since
// the app will not take one that is busy. It is done once the app has a
// record of the session; a session the person then removes stays removed.
func (d *Daemon) showInApp(ad adapter.Adapter, provider, uid string) {
	aa, ok := ad.(adapter.AppAdder)
	if !ok {
		return
	}
	if pol, _ := d.config().ProviderPolicy(provider); !pol.ShowsInApp() {
		return
	}
	if si, _, ok, _ := d.store.GetSession(uid); !ok || !si.Managed {
		return // the person's own sessions are where they put them
	}
	if _, done := d.store.SessionMeta(uid, addedToApp); done {
		return
	}
	tries := 0
	if v, ok := d.store.SessionMeta(uid, appTries); ok {
		if f, ok := v.(float64); ok {
			tries = int(f)
		}
	}
	if tries >= maxAppTries || d.store.CountQueued(uid) > 0 {
		return
	}
	native := strings.TrimPrefix(uid, provider+":")
	if !aa.MissingFromApp(native) {
		return
	}
	if !d.setBusy("app:"+uid, d.instance) {
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.clearBusy("app:" + uid)
		_ = d.store.SetSessionMeta(uid, provider, native, appTries, tries+1)
		if err := aa.AddToApp(native); err != nil {
			d.log.Printf("could not add %s to its desktop app: %v", uid, err)
			return
		}
		for end := time.Now().Add(appWait); ; {
			if aa.InApp(native) {
				_ = d.store.SetSessionMeta(uid, provider, native, addedToApp, time.Now().UTC().Format(time.RFC3339))
				d.log.Printf("added %s to its desktop app", uid)
				return
			}
			if time.Now().After(end) {
				d.log.Printf("opened the desktop app's link for %s, but the app has not listed it; trying again after its next turn", uid)
				return
			}
			select {
			case <-d.ctx.Done():
				return
			case <-time.After(appPoll):
			}
		}
	}()
}
