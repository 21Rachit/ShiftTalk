package ledger

import (
	"fmt"
	"strings"
	"time"
)

// The outbox log: the bot's own replies, recorded as an intent BEFORE the
// browser is touched, so a crash mid-send can be checked on restart.

// SendState tracks an outgoing message from intent to confirmation.
type SendState string

const (
	SendIntended SendState = "intended" // recorded before touching the browser
	SendVerified SendState = "verified" // seen in the chat after sending
	SendUnclear  SendState = "unclear"  // could not confirm; needs the user, never auto-resent
)

type Send struct {
	SendID   string
	ThreadID string
	Text     string
	State    SendState
}

const sendsSchema = `
CREATE TABLE IF NOT EXISTS sends (
	send_id   TEXT PRIMARY KEY,
	thread_id TEXT NOT NULL,
	text      TEXT NOT NULL,
	norm      TEXT NOT NULL, -- normalizeText(text), for matching what appears in the chat
	state     TEXT NOT NULL,
	sent_at   INTEGER NOT NULL -- unix seconds when the send began, by the Ledger's clock
);`

// BeginSend records the intent to send text in a thread. Call it BEFORE
// touching the browser, so a crash mid-send leaves a trace to check on restart.
//
// It reports true if the caller may send, false if this send was already
// started (a double-clicked approve, or a retry): the caller must not send.
//
// The inbound messages the reply answers (handles) are settled in the same
// transaction, and only when the send actually starts.
func (l *Ledger) BeginSend(sendID, threadID, text string, handles ...string) (bool, error) {
	tx, err := l.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin send: %w", err)
	}
	defer tx.Rollback() // no-op after Commit

	res, err := tx.Exec(
		`INSERT OR IGNORE INTO sends (send_id, thread_id, text, norm, state, sent_at) VALUES (?, ?, ?, ?, ?, ?)`,
		sendID, threadID, text, normalizeText(text), string(SendIntended), l.now().Unix(),
	)
	if err != nil {
		return false, fmt.Errorf("begin send: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("begin send: %w", err)
	}
	if n == 0 {
		return false, nil // already started: settle nothing, send nothing
	}
	if err := markHandled(tx, sendID, handles); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("begin send: %w", err)
	}
	return true, nil
}

// BeginUserSend records a message the user sends themselves through the bot's
// browser (the voice feature), before it is typed. Like BeginSend, it reports
// false if this send was already started. In the same transaction the user's
// message takes over the reply: the bot's unsent replies in the thread
// (open, approved or queued) are retired and every inbound message still
// waiting there is settled by this send. Because it is in the send log, the
// message is the bot's when it shows up in the chat.
func (l *Ledger) BeginUserSend(sendID, threadID, text string) (bool, error) {
	tx, err := l.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin user send: %w", err)
	}
	defer tx.Rollback() // no-op after Commit

	res, err := tx.Exec(
		`INSERT OR IGNORE INTO sends (send_id, thread_id, text, norm, state, sent_at) VALUES (?, ?, ?, ?, ?, ?)`,
		sendID, threadID, text, normalizeText(text), string(SendIntended), l.now().Unix(),
	)
	if err != nil {
		return false, fmt.Errorf("begin user send: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err // already started: change nothing, send nothing
	}
	if _, err := tx.Exec(
		`UPDATE messages SET handled_by = ? WHERE thread_id = ? AND direction = ? AND handled_by IS NULL`,
		sendID, threadID, string(Inbound),
	); err != nil {
		return false, fmt.Errorf("begin user send: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("begin user send: %w", err)
	}
	return true, nil
}

// SendTimesSince returns when each send at or after since began, oldest
// first. Every attempt counts, including unclear ones: the Pacer uses these
// for the daily cap.
func (l *Ledger) SendTimesSince(since time.Time) ([]time.Time, error) {
	rows, err := l.db.Query(`SELECT sent_at FROM sends WHERE sent_at >= ? ORDER BY sent_at`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("send times: %w", err)
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var sec int64
		if err := rows.Scan(&sec); err != nil {
			return nil, err
		}
		out = append(out, time.Unix(sec, 0))
	}
	return out, rows.Err()
}

func (l *Ledger) MarkVerified(sendID string) error { return l.setSendState(sendID, SendVerified) }
func (l *Ledger) MarkUnclear(sendID string) error  { return l.setSendState(sendID, SendUnclear) }

// UnresolvedSends returns every send not yet verified, oldest first.
func (l *Ledger) UnresolvedSends() ([]Send, error) {
	rows, err := l.db.Query(
		`SELECT send_id, thread_id, text, state FROM sends WHERE state != ? ORDER BY rowid`,
		string(SendVerified),
	)
	if err != nil {
		return nil, fmt.Errorf("unresolved sends: %w", err)
	}
	defer rows.Close()
	var out []Send
	for rows.Next() {
		var s Send
		var state string
		if err := rows.Scan(&s.SendID, &s.ThreadID, &s.Text, &state); err != nil {
			return nil, err
		}
		s.State = SendState(state)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (l *Ledger) setSendState(sendID string, state SendState) error {
	_, err := l.db.Exec(`UPDATE sends SET state = ? WHERE send_id = ?`, string(state), sendID)
	if err != nil {
		return fmt.Errorf("set send state: %w", err)
	}
	return nil
}

// normalizeText collapses every run of whitespace (spaces, tabs, newlines) to
// one space and trims the ends: text read back from Instagram's page may differ
// in whitespace from what was typed. Nothing else is normalised: when unsure,
// a message counts as the user's.
func normalizeText(s string) string { return strings.Join(strings.Fields(s), " ") }
