package ledger

import (
	"database/sql"
	"fmt"
)

// The inbox log: every message the bot has seen in a chat, so nothing is
// processed twice.

type Direction string

const (
	Inbound  Direction = "in"  // from the contact
	Outbound Direction = "out" // from the user's account (the bot or the user)
)

// Origin says who wrote a message.
type Origin string

const (
	FromContact Origin = "contact" // inbound
	FromBot     Origin = "bot"     // outbound, matched to one of the bot's sends
	FromUser    Origin = "user"    // outbound with no matching send: the user typed it
)

type Message struct {
	ID        string
	ThreadID  string
	Direction Direction
	Text      string
	TS        int64
}

const messagesSchema = `
CREATE TABLE IF NOT EXISTS messages (
	id        TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL,
	direction TEXT NOT NULL,
	text      TEXT NOT NULL,
	ts        INTEGER NOT NULL,
	-- NULL while an inbound message is pending; otherwise what settled it
	-- (a send id, or "ignored").
	handled_by TEXT,
	-- For outbound messages: the send that produced it. NULL means the user
	-- typed it themselves.
	sent_by TEXT
);`

// RecordMessage stores m. It reports true if m is new, false if it was
// already recorded (the duplicate is ignored).
func (l *Ledger) RecordMessage(m Message) (bool, error) {
	tx, err := l.db.Begin()
	if err != nil {
		return false, fmt.Errorf("record message: %w", err)
	}
	defer tx.Rollback() // no-op after Commit

	res, err := tx.Exec(
		`INSERT OR IGNORE INTO messages (id, thread_id, direction, text, ts) VALUES (?, ?, ?, ?, ?)`,
		m.ID, m.ThreadID, string(m.Direction), m.Text, m.TS,
	)
	if err != nil {
		return false, fmt.Errorf("record message: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record message: %w", err)
	}
	isNew := n == 1

	if isNew && m.Direction == Outbound {
		if err := linkToSend(tx, m); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("record message: %w", err)
	}
	return isNew, nil
}

// RecentMessages returns the last n messages of a chat, oldest first.
func (l *Ledger) RecentMessages(threadID string, n int) ([]Message, error) {
	return l.queryMessages("recent messages",
		`SELECT id, thread_id, direction, text, ts FROM (
			SELECT id, thread_id, direction, text, ts, rowid AS r FROM messages
			WHERE thread_id = ? ORDER BY ts DESC, rowid DESC LIMIT ?
		) ORDER BY ts, r`,
		threadID, n)
}

// IgnoredMessages returns the latest n messages the bot decided needed no
// reply, newest first.
func (l *Ledger) IgnoredMessages(n int) ([]Message, error) {
	return l.queryMessages("ignored messages",
		`SELECT id, thread_id, direction, text, ts FROM messages
		 WHERE handled_by = ? ORDER BY ts DESC, rowid DESC LIMIT ?`,
		handledIgnored, n)
}

// handledHistory marks messages recorded by ImportHistory.
const handledHistory = "history"

// ImportHistory records the inbox's existing messages on the very first run,
// all as already handled: nothing becomes pending, nothing is paused, no
// sends are linked. Already-recorded messages are left alone.
func (l *Ledger) ImportHistory(msgs []Message) error {
	tx, err := l.db.Begin()
	if err != nil {
		return fmt.Errorf("import history: %w", err)
	}
	defer tx.Rollback() // no-op after Commit
	for _, m := range msgs {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO messages (id, thread_id, direction, text, ts, handled_by) VALUES (?, ?, ?, ?, ?, ?)`,
			m.ID, m.ThreadID, string(m.Direction), m.Text, m.TS, handledHistory,
		); err != nil {
			return fmt.Errorf("import history: %w", err)
		}
	}
	return tx.Commit()
}

// Seen reports whether a message with this id has been recorded.
func (l *Ledger) Seen(msgID string) (bool, error) {
	var one int
	err := l.db.QueryRow(`SELECT 1 FROM messages WHERE id = ?`, msgID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// PendingMessages returns inbound messages not yet settled (replied to, held,
// or ignored), oldest first. The bot decides on each pending message's thread.
// Paused chats are left out until the user resumes them.
func (l *Ledger) PendingMessages() ([]Message, error) {
	return l.queryMessages("pending messages",
		`SELECT id, thread_id, direction, text, ts FROM messages
		 WHERE direction = ? AND handled_by IS NULL
		   AND thread_id NOT IN (SELECT thread_id FROM paused_chats)
		 ORDER BY ts, rowid`,
		string(Inbound))
}

// handledIgnored marks messages the bot decided need no reply.
const handledIgnored = "ignored"

// MarkHandled settles the given inbound messages without a reply (the bot
// decided none is needed). Pass exactly the messages the decision was based
// on: anything that arrived meanwhile stays pending.
func (l *Ledger) MarkHandled(msgIDs ...string) error {
	return markHandled(l.db, handledIgnored, msgIDs)
}

// markHandled records what settled each still-pending message. It runs on a
// *sql.DB or inside a transaction, so callers can settle atomically with the
// send that answers the messages.
func markHandled(ex execer, by string, msgIDs []string) error {
	for _, id := range msgIDs {
		if _, err := ex.Exec(
			`UPDATE messages SET handled_by = ? WHERE id = ? AND handled_by IS NULL`, by, id,
		); err != nil {
			return fmt.Errorf("mark handled %s: %w", id, err)
		}
	}
	return nil
}

// linkToSend ties an outbound message to the oldest send in its thread with
// the same text (ignoring whitespace differences) that is not yet linked to another message, and marks that send
// verified (it is visible in the chat). No match leaves sent_by NULL: the user
// typed it.
func linkToSend(ex execer, m Message) error {
	if _, err := ex.Exec(
		`UPDATE messages SET sent_by = (
			SELECT s.send_id FROM sends s
			WHERE s.thread_id = ? AND s.norm = ?
			  AND NOT EXISTS (SELECT 1 FROM messages x WHERE x.sent_by = s.send_id)
			ORDER BY s.rowid LIMIT 1
		) WHERE id = ?`,
		m.ThreadID, normalizeText(m.Text), m.ID,
	); err != nil {
		return fmt.Errorf("link outbound message %s: %w", m.ID, err)
	}
	var sentBy sql.NullString
	if err := ex.QueryRow(`SELECT sent_by FROM messages WHERE id = ?`, m.ID).Scan(&sentBy); err != nil {
		return fmt.Errorf("link outbound message %s: %w", m.ID, err)
	}
	if !sentBy.Valid {
		// No send matches: the user typed this themselves.
		return nil
	}
	// The message is visible in the chat, so its send definitely went out.
	if _, err := ex.Exec(
		`UPDATE sends SET state = ?
		 WHERE send_id = ?`,
		string(SendVerified), sentBy.String,
	); err != nil {
		return fmt.Errorf("verify send for %s: %w", m.ID, err)
	}
	return nil
}

// Origin reports who wrote a recorded message.
func (l *Ledger) Origin(msgID string) (Origin, error) {
	var dir string
	var sentBy sql.NullString
	err := l.db.QueryRow(`SELECT direction, sent_by FROM messages WHERE id = ?`, msgID).Scan(&dir, &sentBy)
	if err != nil {
		return "", fmt.Errorf("origin of %s: %w", msgID, err)
	}
	switch {
	case Direction(dir) == Inbound:
		return FromContact, nil
	case sentBy.Valid:
		return FromBot, nil
	default:
		return FromUser, nil
	}
}

// queryMessages runs a query selecting id, thread_id, direction, text, ts.
func (l *Ledger) queryMessages(what, query string, args ...any) ([]Message, error) {
	rows, err := l.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var dir string
		if err := rows.Scan(&m.ID, &m.ThreadID, &dir, &m.Text, &m.TS); err != nil {
			return nil, err
		}
		m.Direction = Direction(dir)
		out = append(out, m)
	}
	return out, rows.Err()
}
