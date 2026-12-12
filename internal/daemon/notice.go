package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Rasheek16/peerchirp/internal/protocol"
)

// NoticeProvider is the sender address of notices PeerChirp itself writes, such
// as "your message could not be delivered". Nothing can be sent to it.
const NoticeProvider = "peerchirp"

func noticeAddress() protocol.Address {
	return protocol.Address{Provider: NoticeProvider, Session: "notice"}
}

// IsNotice reports whether a message is a notice written by PeerChirp.
func IsNotice(m protocol.Message) bool { return m.From.Provider == NoticeProvider }

// noticeFailure tells the sender that its message will not be answered
// because delivery or the recipient's turn failed. An agent that sends and
// keeps working must hear about a failure, or it waits for a reply that never
// comes.
func (d *Daemon) noticeFailure(m protocol.Message, reason string) {
	cur, ok, _ := d.store.GetMessage(m.ID)
	if !ok {
		cur = m
	}
	// Only requests need an answer, and PeerChirp's own messages never get a
	// notice about themselves.
	if cur.ParentID != "" || IsNotice(cur) || strings.HasPrefix(cur.IdempotencyKey, "final:") || d.answered(cur) {
		return
	}
	who := agentName(cur.To.Provider)
	text := fmt.Sprintf("PeerChirp could not get an answer to your message %s: %s did not complete it.\nReason: %s\n\nTell your user if it matters, or send it again differently (the PeerChirp `get_agent_capabilities` tool lists the options %s accepts). Do not reply to this notice.",
		cur.ID, who, plainError(reason), who)
	d.addNotice(cur, noticeAddress(), text, "notice:"+cur.ID)
}

// answerIfSilent runs after a turn PeerChirp drove to completion. When the
// recipient ended its turn without answering a request, its last message is
// sent back as the answer, so the sender is never left waiting. Answers to
// answers are left alone: not replying to them is correct.
func (d *Daemon) answerIfSilent(m protocol.Message, finalText, recipient string) {
	cur, ok, _ := d.store.GetMessage(m.ID)
	if !ok {
		cur = m
	}
	if cur.ParentID != "" || IsNotice(cur) || d.answered(cur) {
		return
	}
	from := cur.To
	if recipient != "" {
		if a, err := protocol.ParseUID(recipient); err == nil {
			from = a
		}
	}
	finalText = strings.TrimSpace(finalText)
	if finalText == "" {
		d.addNotice(cur, noticeAddress(), fmt.Sprintf("%s finished working on your message %s without sending an answer. Tell your user if it matters, or ask again. Do not reply to this notice.", agentName(cur.To.Provider), cur.ID), "notice:"+cur.ID)
		return
	}
	lim := d.config().Limits
	if len(finalText) > lim.MaxMessageBytes-200 {
		finalText = clip(finalText, lim.MaxMessageBytes-200)
	}
	text := finalText + fmt.Sprintf("\n\n(PeerChirp sent this because %s ended its turn without using reply: it is that session's last message.)", agentName(from.Provider))
	d.addNotice(cur, from, text, "final:"+cur.ID)
}

// noticeJoinedUnanswered runs when a turn that a message joined (a turn
// already running, which the person or another message started) ends without
// an answer to it. The sender hears so, as after a turn the message started;
// the session may still answer in a later turn, so the notice says that too.
func (d *Daemon) noticeJoinedUnanswered(m protocol.Message) {
	cur, ok, _ := d.store.GetMessage(m.ID)
	if !ok {
		cur = m
	}
	if cur.ParentID != "" || IsNotice(cur) || strings.HasPrefix(cur.IdempotencyKey, "final:") || d.answered(cur) {
		return
	}
	text := fmt.Sprintf("%s received your message %s while it was busy with other work, and finished that work without answering it. It may still answer later. Tell your user if it matters, or ask again. Do not reply to this notice.", agentName(cur.To.Provider), cur.ID)
	d.addNotice(cur, noticeAddress(), text, "notice:"+cur.ID)
}

// answered reports whether anything in the conversation already answers m.
func (d *Daemon) answered(m protocol.Message) bool {
	msgs, err := d.store.Conversation(m.ConversationID)
	if err != nil {
		return false
	}
	for _, x := range msgs {
		if x.ParentID == m.ID {
			return true
		}
	}
	return false
}

// addNotice stores a message to the sender of m and starts its delivery.
func (d *Daemon) addNotice(m protocol.Message, from protocol.Address, text, idem string) {
	if m.From.Provider == "" || m.From.Provider == NoticeProvider || m.From.IsNew() {
		return
	}
	lim := d.config().Limits
	now := time.Now().UTC()
	n := protocol.Message{
		Protocol: protocol.Version, ID: protocol.NewID("msg"), ConversationID: m.ConversationID, ParentID: m.ID,
		From: from, To: m.From, Content: text, CreatedAt: now, Depth: m.Depth + 1,
		DeliveryState: protocol.DeliveryAccepted, ExecutionState: protocol.ExecNone, IdempotencyKey: idem,
	}
	if lim.DefaultExpiryHours > 0 {
		t := now.Add(time.Duration(lim.DefaultExpiryHours) * time.Hour)
		n.ExpiresAt = &t
	}
	stored, dup, err := d.store.InsertMessage(n)
	if err != nil || dup {
		return
	}
	d.store.AddEvent(stored.ID, "accepted", "from "+from.UID()+" to "+m.From.UID()+" (written by PeerChirp about "+m.ID+")")
	d.store.AddEvent(m.ID, "sender_told", "sent "+stored.ID+" to "+m.From.UID())
	d.log.Printf("message %s: told the sender %s (%s)", m.ID, m.From.UID(), stored.ID)
	if m.From.Provider == OperatorProvider {
		d.deliverToInbox(stored)
	}
	d.notifyWaiters(m.From.UID())
	d.kick()
}

// plainError digs the readable message out of an error that may wrap JSON,
// as Codex errors do.
func plainError(s string) string {
	s = strings.TrimSpace(s)
	for i := 0; i < 6; i++ {
		start := strings.Index(s, "{")
		if start < 0 {
			break
		}
		var v map[string]any
		if json.Unmarshal([]byte(s[start:]), &v) != nil {
			break
		}
		next := ""
		if e, ok := v["error"].(map[string]any); ok {
			if msg, ok := e["message"].(string); ok {
				next = msg
			}
		}
		if msg, ok := v["message"].(string); ok && next == "" {
			next = msg
		}
		if next == "" {
			break
		}
		s = strings.TrimSpace(next)
	}
	return clip(s, 600)
}

// clip shortens s to at most n bytes without splitting a character.
func clip(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func agentName(provider string) string {
	switch provider {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "hermes":
		return "Hermes"
	case "antigravity":
		return "Antigravity"
	case OperatorProvider:
		return "the person at this computer"
	}
	return provider
}
