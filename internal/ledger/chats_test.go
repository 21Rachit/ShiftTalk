package ledger

import "testing"

// C1: the ledger remembers each chat's username, keeps the latest one if the
// contact renames their account, and survives a reopen of the same file.
func TestChatUsernamesAreRememberedAndUpdated(t *testing.T) {
	path := t.TempDir() + "/ledger.db"
	l, err := Open(path)
	must(t, err)
	must(t, l.SetPeers(map[string]string{"t1": "alex.demo", "t2": "sam.demo"}))
	must(t, l.SetPeers(map[string]string{"t1": "alex.demo.new"})) // renamed
	must(t, l.Close())

	l, err = Open(path)
	must(t, err)
	defer l.Close()
	peers := get[map[string]string](t)(l.Peers())
	if len(peers) != 2 || peers["t1"] != "alex.demo.new" || peers["t2"] != "sam.demo" {
		t.Errorf("peers = %v", peers)
	}
}
