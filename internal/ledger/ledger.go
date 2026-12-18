// Package ledger is the tool's memory: the messages it has seen and the
// sends it has made, so a voice-sent message is recognised in the chat.
//
// Files by topic:
//   - messages.go: the inbox log (what has been seen)
//   - sends.go:    the outbox log (intent to send, then confirmation)
//   - chats.go:    each thread's username
package ledger

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type Ledger struct {
	db  *sql.DB
	now func() time.Time // the clock for timestamps the Ledger writes itself
}

// execer is satisfied by both *sql.DB and *sql.Tx, so helpers can run inside
// or outside a transaction.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// Open opens (or creates) the ledger at path. Use ":memory:" in tests.
func Open(path string) (*Ledger, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open ledger: %w", err)
	}
	// One connection: keeps ":memory:" a single database and serialises writes.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(messagesSchema + sendsSchema + chatsSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	return &Ledger{db: db, now: time.Now}, nil
}

// SetClock replaces the Ledger's clock (time.Now by default). For tests.
func (l *Ledger) SetClock(now func() time.Time) { l.now = now }

func (l *Ledger) Close() error { return l.db.Close() }
