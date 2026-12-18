package ledger

import "testing"

func TestRecordedMessageIsSeenAndRecordingAgainIsNoop(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)

	if b(l.Seen("m1")) {
		t.Fatal("m1 seen before being recorded")
	}

	msg := Message{ID: "m1", ThreadID: "t1", Direction: Inbound, Text: "What dates?", TS: 1000}
	first := b(l.RecordMessage(msg))
	again := b(l.RecordMessage(msg))

	if !first {
		t.Error("first record should report new")
	}
	if again {
		t.Error("duplicate record should report not new")
	}
	if !b(l.Seen("m1")) {
		t.Error("m1 should be seen")
	}
	if b(l.Seen("other")) {
		t.Error("unrecorded message reported as seen")
	}
}
