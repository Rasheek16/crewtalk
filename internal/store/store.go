// Package store is PeerChirp's durable SQLite store: the session registry, the
// message queue, launch tokens and the per-message audit trail. Conversation
// histories are never copied here; they stay with the native agent.
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Rasheek16/peerchirp/internal/protocol"
	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

var migrations = []string{
	// 1: initial schema
	`CREATE TABLE sessions (
		uid TEXT PRIMARY KEY,
		provider TEXT NOT NULL,
		native_id TEXT NOT NULL,
		profile TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		cwd TEXT NOT NULL DEFAULT '',
		created_at INTEGER,
		last_activity INTEGER,
		state TEXT NOT NULL DEFAULT 'unknown',
		state_source TEXT NOT NULL DEFAULT '',
		state_at INTEGER,
		managed INTEGER NOT NULL DEFAULT 0,
		model TEXT NOT NULL DEFAULT '',
		meta TEXT NOT NULL DEFAULT '{}',
		preview TEXT NOT NULL DEFAULT '',
		pid INTEGER NOT NULL DEFAULT 0,
		lease_owner TEXT NOT NULL DEFAULT '',
		lease_until INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX sessions_provider ON sessions(provider, last_activity);
	CREATE TABLE messages (
		id TEXT PRIMARY KEY,
		protocol TEXT NOT NULL,
		conversation_id TEXT NOT NULL,
		parent_id TEXT NOT NULL DEFAULT '',
		from_uid TEXT NOT NULL,
		to_uid TEXT NOT NULL,
		to_provider TEXT NOT NULL,
		new_session TEXT NOT NULL DEFAULT '',
		content TEXT NOT NULL,
		content_hash TEXT NOT NULL,
		payload TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL DEFAULT 0,
		idempotency_key TEXT NOT NULL,
		delivery_prefs TEXT NOT NULL DEFAULT '{}',
		delivery_state TEXT NOT NULL,
		execution_state TEXT NOT NULL,
		depth INTEGER NOT NULL DEFAULT 0,
		attempts INTEGER NOT NULL DEFAULT 0,
		next_attempt_at INTEGER NOT NULL DEFAULT 0,
		last_error TEXT NOT NULL DEFAULT '',
		delivered_via TEXT NOT NULL DEFAULT '',
		delivered_at INTEGER NOT NULL DEFAULT 0,
		completed_at INTEGER NOT NULL DEFAULT 0,
		read_at INTEGER NOT NULL DEFAULT 0,
		waiting_for TEXT NOT NULL DEFAULT '',
		claim_token TEXT NOT NULL DEFAULT '',
		claim_until INTEGER NOT NULL DEFAULT 0,
		UNIQUE(from_uid, idempotency_key)
	);
	CREATE INDEX messages_due ON messages(delivery_state, next_attempt_at);
	CREATE INDEX messages_to ON messages(to_uid, created_at);
	CREATE INDEX messages_conv ON messages(conversation_id, created_at);
	CREATE INDEX messages_from ON messages(from_uid, created_at);
	CREATE TABLE events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id TEXT NOT NULL,
		at INTEGER NOT NULL,
		kind TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX events_msg ON events(message_id, id);
	CREATE TABLE launches (
		token_hash TEXT PRIMARY KEY,
		provider TEXT NOT NULL,
		session_uid TEXT NOT NULL DEFAULT '',
		message_id TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);`,
}

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var cur int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&cur); err != nil {
		return err
	}
	for i := cur; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, i+1, now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion() int {
	var v int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v)
	return v
}

func now() int64 { return time.Now().UnixMilli() }

func ms(t *time.Time) int64 {
	if t == nil || t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tp(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := time.UnixMilli(v).UTC()
	return &t
}

// ContentHash returns a stable hash of message content for loop detection.
func ContentHash(content string) string {
	norm := strings.Join(strings.Fields(strings.ToLower(content)), " ")
	h := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(h[:16])
}

// HashToken hashes a secret before it is stored.
func HashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// ---------- sessions ----------

// UpsertSession inserts or refreshes a session record. Lease and pid fields
// are not touched by discovery.
func (s *Store) UpsertSession(si protocol.SessionInfo) error {
	// Merge metadata so discovery refreshes never drop what PeerChirp recorded
	// (such as the mode a session was created with).
	merged := map[string]any{}
	var existing string
	if err := s.db.QueryRow(`SELECT meta FROM sessions WHERE uid=?`, si.UID).Scan(&existing); err == nil && existing != "" {
		_ = json.Unmarshal([]byte(existing), &merged)
	}
	for k, v := range si.Meta {
		merged[k] = v
	}
	meta, _ := json.Marshal(merged)
	if len(merged) == 0 {
		meta = []byte("{}")
	}
	_, err := s.db.Exec(`INSERT INTO sessions(uid, provider, native_id, profile, title, cwd, created_at, last_activity, state, state_source, state_at, managed, model, meta, preview, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(uid) DO UPDATE SET
			profile=CASE WHEN excluded.profile<>'' THEN excluded.profile ELSE sessions.profile END,
			title=CASE WHEN excluded.title<>'' THEN excluded.title ELSE sessions.title END,
			cwd=CASE WHEN excluded.cwd<>'' THEN excluded.cwd ELSE sessions.cwd END,
			created_at=COALESCE(sessions.created_at, excluded.created_at),
			last_activity=MAX(COALESCE(sessions.last_activity,0), COALESCE(excluded.last_activity,0)),
			state=excluded.state, state_source=excluded.state_source, state_at=excluded.state_at,
			managed=MAX(sessions.managed, excluded.managed),
			model=CASE WHEN excluded.model<>'' THEN excluded.model ELSE sessions.model END,
			meta=CASE WHEN excluded.meta<>'{}' THEN excluded.meta ELSE sessions.meta END,
			preview=CASE WHEN excluded.preview<>'' THEN excluded.preview ELSE sessions.preview END,
			updated_at=excluded.updated_at`,
		si.UID, si.Provider, si.NativeID, si.Profile, si.Title, si.Cwd, nullMs(si.CreatedAt), nullMs(si.LastActivity),
		string(si.State), si.StateSource, now(), b2i(si.Managed), si.Model, string(meta), si.Preview, now())
	return err
}

// SetSessionMeta records one metadata key for a session, adding the session
// if PeerChirp has not recorded it yet.
func (s *Store) SetSessionMeta(uid, provider, nativeID, key string, value any) error {
	merged := map[string]any{}
	var existing string
	if err := s.db.QueryRow(`SELECT meta FROM sessions WHERE uid=?`, uid).Scan(&existing); err == nil && existing != "" {
		_ = json.Unmarshal([]byte(existing), &merged)
	}
	merged[key] = value
	meta, _ := json.Marshal(merged)
	_, err := s.db.Exec(`INSERT INTO sessions(uid, provider, native_id, meta, updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(uid) DO UPDATE SET meta=excluded.meta`, uid, provider, nativeID, string(meta), now())
	return err
}

// SessionMeta returns one metadata key PeerChirp recorded for a session.
func (s *Store) SessionMeta(uid, key string) (any, bool) {
	var existing string
	if err := s.db.QueryRow(`SELECT meta FROM sessions WHERE uid=?`, uid).Scan(&existing); err != nil {
		return nil, false
	}
	m := map[string]any{}
	_ = json.Unmarshal([]byte(existing), &m)
	v, ok := m[key]
	return v, ok
}

// SetSessionState records an observed session state (from hooks or adapters).
func (s *Store) SetSessionState(uid string, st protocol.SessionState, source string, pid int) error {
	_, err := s.db.Exec(`UPDATE sessions SET state=?, state_source=?, state_at=?, pid=CASE WHEN ?>0 THEN ? ELSE pid END, last_activity=?, updated_at=? WHERE uid=?`,
		string(st), source, now(), pid, pid, now(), now(), uid)
	return err
}

func nullMs(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

const sessionCols = `uid, provider, native_id, profile, title, cwd, COALESCE(created_at,0), COALESCE(last_activity,0), state, state_source, COALESCE(state_at,0), managed, model, meta, preview, pid`

func scanSession(sc interface{ Scan(...any) error }) (protocol.SessionInfo, int64, error) {
	var si protocol.SessionInfo
	var created, last, stateAt int64
	var managed int
	var meta, state string
	err := sc.Scan(&si.UID, &si.Provider, &si.NativeID, &si.Profile, &si.Title, &si.Cwd, &created, &last, &state, &si.StateSource, &stateAt, &managed, &si.Model, &meta, &si.Preview, &si.PID)
	if err != nil {
		return si, 0, err
	}
	si.CreatedAt, si.LastActivity = tp(created), tp(last)
	si.State = protocol.SessionState(state)
	si.Managed = managed == 1
	if meta != "" && meta != "{}" {
		_ = json.Unmarshal([]byte(meta), &si.Meta)
	}
	return si, stateAt, nil
}

// GetSession returns a session record and when its state was observed.
func (s *Store) GetSession(uid string) (protocol.SessionInfo, time.Time, bool, error) {
	row := s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE uid=?`, uid)
	si, stateAt, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return si, time.Time{}, false, nil
	}
	if err != nil {
		return si, time.Time{}, false, err
	}
	return si, time.UnixMilli(stateAt), true, nil
}

// ListSessions returns registry records for a provider ("" for all).
func (s *Store) ListSessions(provider string, limit int) ([]protocol.SessionInfo, error) {
	q := `SELECT ` + sessionCols + ` FROM sessions`
	var args []any
	if provider != "" {
		q += ` WHERE provider=?`
		args = append(args, provider)
	}
	q += ` ORDER BY COALESCE(last_activity,0) DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.SessionInfo
	for rows.Next() {
		si, _, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, si)
	}
	return out, rows.Err()
}

// SessionByPID finds the session a hook most recently reported for an agent
// process.
// HookSessionSince returns the session a hook registered for pid at or
// after since; pids are reused, so older registrations do not count.
func (s *Store) HookSessionSince(provider string, pid int, since time.Time) (protocol.SessionInfo, bool) {
	si, _, err := scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE pid=? AND provider=? AND state_source LIKE 'hook%' AND state_at>=? ORDER BY state_at DESC LIMIT 1`, pid, provider, since.UnixMilli()))
	return si, err == nil
}

func (s *Store) SessionByPID(provider string, pid int) (protocol.SessionInfo, bool) {
	q := `SELECT ` + sessionCols + ` FROM sessions WHERE pid=? AND state_source LIKE 'hook%'`
	args := []any{pid}
	if provider != "" {
		q += ` AND provider=?`
		args = append(args, provider)
	}
	q += ` ORDER BY state_at DESC LIMIT 1`
	si, _, err := scanSession(s.db.QueryRow(q, args...))
	return si, err == nil
}

// AcquireLease takes an exclusive, expiring lease on a session so only one
// worker resumes or drives it at a time. The lease survives in the database
// so a restarted daemon will not double-resume a session whose turn is still
// running.
func (s *Store) AcquireLease(uid, owner string, ttl time.Duration) (bool, error) {
	res, err := s.db.Exec(`UPDATE sessions SET lease_owner=?, lease_until=? WHERE uid=? AND (lease_owner='' OR lease_owner=? OR lease_until<?)`,
		owner, now()+ttl.Milliseconds(), uid, owner, now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ReleaseLease releases a lease held by owner.
func (s *Store) ReleaseLease(uid, owner string) error {
	_, err := s.db.Exec(`UPDATE sessions SET lease_owner='', lease_until=0 WHERE uid=? AND lease_owner=?`, uid, owner)
	return err
}

// LeaseHolder returns the current lease owner, if the lease is live.
func (s *Store) LeaseHolder(uid string) string {
	var owner string
	var until int64
	if err := s.db.QueryRow(`SELECT lease_owner, lease_until FROM sessions WHERE uid=?`, uid).Scan(&owner, &until); err != nil {
		return ""
	}
	if owner == "" || until < now() {
		return ""
	}
	return owner
}

// ClearStaleLeases drops leases whose owner is not the current daemon
// instance. Called at startup, after reconciliation.
func (s *Store) ClearStaleLeases(currentOwnerPrefix string) error {
	_, err := s.db.Exec(`UPDATE sessions SET lease_owner='', lease_until=0 WHERE lease_owner<>'' AND lease_owner NOT LIKE ?`, currentOwnerPrefix+"%")
	return err
}

// ---------- messages ----------

const msgCols = `id, protocol, conversation_id, parent_id, from_uid, to_uid, new_session, content, payload, created_at, expires_at, idempotency_key, delivery_prefs, delivery_state, execution_state, depth, attempts, last_error, delivered_via, delivered_at, completed_at, read_at, waiting_for`

func scanMessage(sc interface{ Scan(...any) error }) (protocol.Message, error) {
	var m protocol.Message
	var from, to, newSess, payload, prefs, ds, es string
	var created, expires, delivered, completed, read int64
	err := sc.Scan(&m.ID, &m.Protocol, &m.ConversationID, &m.ParentID, &from, &to, &newSess, &m.Content, &payload, &created, &expires, &m.IdempotencyKey, &prefs, &ds, &es, &m.Depth, &m.Attempts, &m.LastError, &m.DeliveredVia, &delivered, &completed, &read, &m.WaitingFor)
	if err != nil {
		return m, err
	}
	if a, err := protocol.ParseUID(from); err == nil {
		m.From = a
	}
	if a, err := parseAnyUID(to); err == nil {
		m.To = a
	}
	if newSess != "" {
		var spec protocol.NewSessionSpec
		if json.Unmarshal([]byte(newSess), &spec) == nil {
			m.NewSession = &spec
		}
	}
	if payload != "" {
		m.Payload = json.RawMessage(payload)
	}
	_ = json.Unmarshal([]byte(prefs), &m.Delivery)
	m.CreatedAt = time.UnixMilli(created).UTC()
	m.ExpiresAt = tp(expires)
	m.DeliveryState = protocol.DeliveryState(ds)
	m.ExecutionState = protocol.ExecutionState(es)
	m.DeliveredAt, m.CompletedAt, m.ReadAt = tp(delivered), tp(completed), tp(read)
	return m, nil
}

func parseAnyUID(uid string) (protocol.Address, error) {
	if strings.HasSuffix(uid, ":"+protocol.NewSessionTarget) {
		return protocol.Address{Provider: strings.TrimSuffix(uid, ":"+protocol.NewSessionTarget), Session: protocol.NewSessionTarget}, nil
	}
	return protocol.ParseUID(uid)
}

// InsertMessage stores a new message. If a message with the same sender and
// idempotency key exists, it is returned instead and dup is true.
func (s *Store) InsertMessage(m protocol.Message) (stored protocol.Message, dup bool, err error) {
	if existing, ok, err := s.messageByIdem(m.From.UID(), m.IdempotencyKey); err != nil {
		return m, false, err
	} else if ok {
		return existing, true, nil
	}
	var newSess []byte
	if m.NewSession != nil {
		newSess, _ = json.Marshal(m.NewSession)
	}
	prefs, _ := json.Marshal(m.Delivery)
	_, err = s.db.Exec(`INSERT INTO messages(id, protocol, conversation_id, parent_id, from_uid, to_uid, to_provider, new_session, content, content_hash, payload, created_at, expires_at, idempotency_key, delivery_prefs, delivery_state, execution_state, depth, next_attempt_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.Protocol, m.ConversationID, m.ParentID, m.From.UID(), m.To.UID(), m.To.Provider, string(newSess), m.Content, ContentHash(m.Content), string(m.Payload),
		m.CreatedAt.UnixMilli(), ms(m.ExpiresAt), m.IdempotencyKey, string(prefs), string(m.DeliveryState), string(m.ExecutionState), m.Depth, 0)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			if existing, ok, err2 := s.messageByIdem(m.From.UID(), m.IdempotencyKey); err2 == nil && ok {
				return existing, true, nil
			}
		}
		return m, false, err
	}
	return m, false, nil
}

func (s *Store) messageByIdem(fromUID, key string) (protocol.Message, bool, error) {
	row := s.db.QueryRow(`SELECT `+msgCols+` FROM messages WHERE from_uid=? AND idempotency_key=?`, fromUID, key)
	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// GetMessage loads a message by id.
func (s *Store) GetMessage(id string) (protocol.Message, bool, error) {
	row := s.db.QueryRow(`SELECT `+msgCols+` FROM messages WHERE id=?`, id)
	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// Update is a partial message update. Nil fields are left unchanged.
type Update struct {
	Delivery      *protocol.DeliveryState
	Execution     *protocol.ExecutionState
	LastError     *string
	DeliveredVia  *string
	WaitingFor    *string
	NextAttempt   *time.Time
	IncAttempts   bool
	ToUID         *string // set when a new session receives its native id
	MarkDelivered bool
	MarkCompleted bool
	ClearClaim    bool
	// IfUndelivered applies the update only while no one else has taken the
	// message: not delivered, failed, expired or cancelled, and not held by
	// a hook's live claim. The delivery loop works from a snapshot; a hook may have
	// picked the message up since, and it must not be queued again or
	// delivered twice.
	IfUndelivered bool
}

// UpdateMessage applies a partial update.
func (s *Store) UpdateMessage(id string, u Update) error {
	_, err := s.UpdateMessageChanged(id, u)
	return err
}

// UpdateMessageChanged applies a partial update and reports whether the
// message was changed (false when IfUndelivered found it picked up).
func (s *Store) UpdateMessageChanged(id string, u Update) (bool, error) {
	sets := []string{}
	args := []any{}
	if u.Delivery != nil {
		sets = append(sets, "delivery_state=?")
		args = append(args, string(*u.Delivery))
	}
	if u.Execution != nil {
		sets = append(sets, "execution_state=?")
		args = append(args, string(*u.Execution))
	}
	if u.LastError != nil {
		sets = append(sets, "last_error=?")
		args = append(args, truncate(*u.LastError, 2000))
	}
	if u.DeliveredVia != nil {
		sets = append(sets, "delivered_via=?")
		args = append(args, *u.DeliveredVia)
	}
	if u.WaitingFor != nil {
		sets = append(sets, "waiting_for=?")
		args = append(args, *u.WaitingFor)
	}
	if u.NextAttempt != nil {
		sets = append(sets, "next_attempt_at=?")
		args = append(args, u.NextAttempt.UnixMilli())
	}
	if u.IncAttempts {
		sets = append(sets, "attempts=attempts+1")
	}
	if u.ToUID != nil {
		sets = append(sets, "to_uid=?")
		args = append(args, *u.ToUID)
	}
	if u.MarkDelivered {
		sets = append(sets, "delivered_at=?")
		args = append(args, now())
	}
	if u.MarkCompleted {
		sets = append(sets, "completed_at=?")
		args = append(args, now())
	}
	if u.ClearClaim {
		sets = append(sets, "claim_token=''", "claim_until=0")
	}
	if len(sets) == 0 {
		return false, nil
	}
	args = append(args, id)
	where := ` WHERE id=?`
	if u.IfUndelivered {
		// A lapsed claim no longer holds the message: it is reconciled and
		// may be queued again.
		where += ` AND delivery_state NOT IN ('delivered','failed','expired','cancelled') AND NOT (delivery_state='delivering' AND claim_token<>'' AND claim_until>?)`
		args = append(args, now())
	}
	res, err := s.db.Exec(`UPDATE messages SET `+strings.Join(sets, ", ")+where, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DueMessages returns undelivered messages whose next attempt is due.
func (s *Store) DueMessages(limit int) ([]protocol.Message, error) {
	return s.queryMessages(`WHERE delivery_state IN ('accepted','queued','delivery_uncertain') AND next_attempt_at<=? ORDER BY created_at LIMIT ?`, now(), limit)
}

// InFlight returns messages left in 'delivering' (for crash recovery).
func (s *Store) InFlight() ([]protocol.Message, error) {
	return s.queryMessages(`WHERE delivery_state='delivering' ORDER BY created_at`)
}

// Processing returns delivered messages whose execution has not finished.
func (s *Store) Processing(toUID string) ([]protocol.Message, error) {
	if toUID == "" {
		return s.queryMessages(`WHERE delivery_state='delivered' AND execution_state IN ('processing','awaiting_approval') ORDER BY created_at`)
	}
	return s.queryMessages(`WHERE to_uid=? AND delivery_state='delivered' AND execution_state IN ('processing','awaiting_approval') ORDER BY created_at`, toUID)
}

// Inbox returns messages addressed to uid.
func (s *Store) Inbox(uid string, unreadOnly bool, since time.Time, limit int) ([]protocol.Message, error) {
	q := `WHERE to_uid=? AND created_at>=?`
	if unreadOnly {
		q += ` AND read_at=0`
	}
	q += ` ORDER BY created_at LIMIT ?`
	return s.queryMessages(q, uid, since.UnixMilli(), limit)
}

// Outbox returns messages sent by uid.
func (s *Store) Outbox(uid string, limit int) ([]protocol.Message, error) {
	return s.queryMessages(`WHERE from_uid=? ORDER BY created_at DESC LIMIT ?`, uid, limit)
}

// Recent returns the most recent messages (operator view).
func (s *Store) Recent(limit int) ([]protocol.Message, error) {
	return s.queryMessages(`ORDER BY created_at DESC LIMIT ?`, limit)
}

// MarkRead marks messages as read by their recipient.
func (s *Store) MarkRead(ids []string) error {
	for _, id := range ids {
		if _, err := s.db.Exec(`UPDATE messages SET read_at=? WHERE id=? AND read_at=0`, now(), id); err != nil {
			return err
		}
	}
	return nil
}

// Conversation returns every message of a conversation in order.
func (s *Store) Conversation(convID string) ([]protocol.Message, error) {
	return s.queryMessages(`WHERE conversation_id=? ORDER BY created_at`, convID)
}

func (s *Store) queryMessages(where string, args ...any) ([]protocol.Message, error) {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ClaimForPickup atomically claims undelivered messages addressed to uid so a
// hook or channel can inject them into the live session. Claimed messages
// move to 'delivering' until acknowledged.
func (s *Store) ClaimForPickup(uid, token string, limit int, ttl time.Duration) ([]protocol.Message, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id FROM messages WHERE to_uid=? AND delivery_state IN ('accepted','queued') AND (expires_at=0 OR expires_at>?) ORDER BY created_at LIMIT ?`, uid, now(), limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE messages SET delivery_state='delivering', claim_token=?, claim_until=?, attempts=attempts+1 WHERE id=?`, token, now()+ttl.Milliseconds(), id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	var out []protocol.Message
	for _, id := range ids {
		if m, ok, err := s.GetMessage(id); err == nil && ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// Pending lists undelivered, unexpired messages addressed to uid, oldest
// first.
func (s *Store) Pending(uid string, limit int) ([]protocol.Message, error) {
	rows, err := s.db.Query(`SELECT `+msgCols+` FROM messages WHERE to_uid=? AND delivery_state IN ('accepted','queued') AND (expires_at=0 OR expires_at>?) ORDER BY created_at LIMIT ?`, uid, now(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ClaimIDs claims the given messages for a pickup, like ClaimForPickup, and
// returns those that were still undelivered.
func (s *Store) ClaimIDs(ids []string, token string, ttl time.Duration) ([]protocol.Message, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var claimed []string
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE messages SET delivery_state='delivering', claim_token=?, claim_until=?, attempts=attempts+1 WHERE id=? AND delivery_state IN ('accepted','queued')`, token, now()+ttl.Milliseconds(), id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			claimed = append(claimed, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	var out []protocol.Message
	for _, id := range claimed {
		if m, ok, err := s.GetMessage(id); err == nil && ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// ClaimedBy returns message ids held by a pickup claim.
func (s *Store) ClaimedBy(token string) ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM messages WHERE claim_token=? AND delivery_state='delivering'`, token)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ExpiredClaims returns ids whose pickup claim lapsed without acknowledgement.
func (s *Store) ExpiredClaims() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM messages WHERE delivery_state='delivering' AND claim_token<>'' AND claim_until<?`, now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ---------- counters for limits ----------

// CountConversation returns the number of messages in a conversation.
func (s *Store) CountConversation(convID string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id=?`, convID).Scan(&n)
	return n
}

// CountSentSince returns messages sent by uid since t.
func (s *Store) CountSentSince(uid string, t time.Time) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE from_uid=? AND created_at>=?`, uid, t.UnixMilli()).Scan(&n)
	return n
}

// CountQueued returns undelivered messages for uid ("" for all).
func (s *Store) CountQueued(uid string) int {
	var n int
	if uid == "" {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE delivery_state IN ('accepted','queued','delivering','delivery_uncertain')`).Scan(&n)
	} else {
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE to_uid=? AND delivery_state IN ('accepted','queued','delivering','delivery_uncertain')`, uid).Scan(&n)
	}
	return n
}

// CountRepeats counts messages in a conversation between the same pair with
// the same normalized content.
func (s *Store) CountRepeats(convID, fromUID, toUID, content string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE conversation_id=? AND from_uid=? AND to_uid=? AND content_hash=?`, convID, fromUID, toUID, ContentHash(content)).Scan(&n)
	return n
}

// CountEvents counts events of a kind for messages in a conversation.
func (s *Store) CountEvents(convID, kind string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM events e JOIN messages m ON m.id=e.message_id WHERE m.conversation_id=? AND e.kind=?`, convID, kind).Scan(&n)
	return n
}

// ---------- events ----------

// AddEvent appends to a message's audit trail.
func (s *Store) AddEvent(msgID, kind, detail string) {
	_, _ = s.db.Exec(`INSERT INTO events(message_id, at, kind, detail) VALUES(?,?,?,?)`, msgID, now(), kind, truncate(detail, 4000))
}

// Events returns a message's audit trail.
func (s *Store) Events(msgID string) ([]protocol.Event, error) {
	rows, err := s.db.Query(`SELECT at, kind, detail FROM events WHERE message_id=? ORDER BY id`, msgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.Event
	for rows.Next() {
		var at int64
		var e protocol.Event
		if err := rows.Scan(&at, &e.Kind, &e.Detail); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- launch tokens ----------

// AddLaunch records a launch token (stored hashed) for a PeerChirp-started process.
func (s *Store) AddLaunch(token, provider, sessionUID, msgID string) error {
	_, err := s.db.Exec(`INSERT INTO launches(token_hash, provider, session_uid, message_id, created_at) VALUES(?,?,?,?,?)`, HashToken(token), provider, sessionUID, msgID, now())
	return err
}

// BindLaunch sets the session a launch token belongs to.
func (s *Store) BindLaunch(token, sessionUID string) error {
	_, err := s.db.Exec(`UPDATE launches SET session_uid=? WHERE token_hash=?`, sessionUID, HashToken(token))
	return err
}

// ResolveLaunch returns the session bound to a launch token.
func (s *Store) ResolveLaunch(token string) (provider, sessionUID string, ok bool) {
	err := s.db.QueryRow(`SELECT provider, session_uid FROM launches WHERE token_hash=?`, HashToken(token)).Scan(&provider, &sessionUID)
	return provider, sessionUID, err == nil && sessionUID != ""
}

// ---------- retention ----------

// Purge deletes terminal messages (and their events) older than cutoff.
func (s *Store) Purge(cutoff time.Time) (int64, error) {
	c := cutoff.UnixMilli()
	if _, err := s.db.Exec(`DELETE FROM events WHERE message_id IN (SELECT id FROM messages WHERE created_at<? AND delivery_state IN ('delivered','failed','expired','cancelled'))`, c); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`DELETE FROM messages WHERE created_at<? AND delivery_state IN ('delivered','failed','expired','cancelled')`, c)
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(`DELETE FROM launches WHERE created_at<?`, c)
	return res.RowsAffected()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
