package ledger

import (
	"path/filepath"
	"testing"
)

func TestUnconfirmedSendIsReportedAfterRestart(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ledger.db")
	b := get[bool](t)
	sends := get[[]Send](t)

	before, err := Open(db)
	must(t, err)
	b(before.BeginSend("s1", "t1", "Hi! See you on Friday."))
	b(before.BeginSend("s2", "t2", "Thanks!"))
	must(t, before.MarkVerified("s2"))
	must(t, before.Close()) // process dies here; s1 was never confirmed

	after, err := Open(db)
	must(t, err)
	defer after.Close()

	unresolved := sends(after.UnresolvedSends())
	if got := sendIDs(unresolved); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("unresolved = %v, want [s1]", got)
	}
	if unresolved[0].ThreadID != "t1" || unresolved[0].Text != "Hi! See you on Friday." {
		t.Errorf("unresolved send has wrong details: %+v", unresolved[0])
	}

	must(t, after.MarkUnclear("s1"))
	if got := sends(after.UnresolvedSends()); len(got) != 1 {
		t.Errorf("unclear send should stay unresolved, got %v", sendIDs(got))
	}
	must(t, after.MarkVerified("s1"))
	if got := sends(after.UnresolvedSends()); len(got) != 0 {
		t.Errorf("verified send should be resolved, got %v", sendIDs(got))
	}
}

func TestSameSendCannotBeStartedTwice(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)

	firstClick := b(l.BeginSend("hold-7", "t1", "Sounds good!"))
	secondClick := b(l.BeginSend("hold-7", "t1", "Sounds good!"))

	if !firstClick {
		t.Error("first click should be allowed to send")
	}
	if secondClick {
		t.Error("second click must not send again")
	}
	if got := get[[]Send](t)(l.UnresolvedSends()); len(got) != 1 {
		t.Errorf("want exactly 1 send in flight, got %v", sendIDs(got))
	}
}
