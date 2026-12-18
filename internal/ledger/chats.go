package ledger

import "fmt"

// Chats: the contact's username for each thread, so people can be
// shown instead of thread ids.

const chatsSchema = `
CREATE TABLE IF NOT EXISTS chats (
	thread_id TEXT PRIMARY KEY,
	peer      TEXT NOT NULL
);`

// SetPeers stores the username of each thread, replacing an older one (an
// account can be renamed).
func (l *Ledger) SetPeers(peers map[string]string) error {
	tx, err := l.db.Begin()
	if err != nil {
		return fmt.Errorf("set peers: %w", err)
	}
	defer tx.Rollback() // no-op after Commit
	for thread, peer := range peers {
		if _, err := tx.Exec(
			`INSERT INTO chats (thread_id, peer) VALUES (?, ?)
			 ON CONFLICT (thread_id) DO UPDATE SET peer = excluded.peer`, thread, peer); err != nil {
			return fmt.Errorf("set peers: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set peers: %w", err)
	}
	return nil
}

// Peers returns every known username, by thread id.
func (l *Ledger) Peers() (map[string]string, error) {
	rows, err := l.db.Query(`SELECT thread_id, peer FROM chats`)
	if err != nil {
		return nil, fmt.Errorf("peers: %w", err)
	}
	defer rows.Close()
	peers := map[string]string{}
	for rows.Next() {
		var thread, peer string
		if err := rows.Scan(&thread, &peer); err != nil {
			return nil, fmt.Errorf("peers: %w", err)
		}
		peers[thread] = peer
	}
	return peers, rows.Err()
}
