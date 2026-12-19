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

// Seen reports whether a message with this id has been recorded.
func (l *Ledger) Seen(msgID string) (bool, error) {
	var one int
	err := l.db.QueryRow(`SELECT 1 FROM messages WHERE id = ?`, msgID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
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
