package inbox

import (
	"context"
	"testing"

	"shifttalk/internal/ledger"
)

// I1: a contact's scripted messages show up in Poll and Read, with the
// chat's history in order.
func TestContactMessagesAppearInPollAndRead(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.Contact("t1", "alex.demo", "Hi! Saw your post")
	f.Contact("t1", "alex.demo", "How are you?")
	f.Contact("t2", "sam.demo", "Hello")

	threads, err := f.Poll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 {
		t.Fatalf("Poll returned %d threads, want 2", len(threads))
	}

	t1, err := f.Read(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if t1.Peer != "alex.demo" {
		t.Errorf("peer = %q, want alex.demo", t1.Peer)
	}
	want := []string{"Hi! Saw your post", "How are you?"}
	if len(t1.Messages) != len(want) {
		t.Fatalf("got %d messages, want %d", len(t1.Messages), len(want))
	}
	for i, m := range t1.Messages {
		if m.Text != want[i] || m.Direction != ledger.Inbound || m.ThreadID != "t1" {
			t.Errorf("message %d = %+v, want inbound %q in t1", i, m, want[i])
		}
	}
	if t1.Messages[0].ID == t1.Messages[1].ID {
		t.Error("message IDs must be unique")
	}
	if t1.Messages[0].TS >= t1.Messages[1].TS {
		t.Error("timestamps must increase")
	}

	if _, err := f.Read(ctx, "nope"); err != ErrNoSuchThread {
		t.Errorf("Read(unknown) err = %v, want ErrNoSuchThread", err)
	}
}

// I2: a Send shows up as an outbound message on the next read, and the
// Ledger recognises it as the bot's own send.
func TestSendAppearsAsOutboundAndLedgerMatchesIt(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.Contact("t1", "alex.demo", "How are you?")

	l, err := ledger.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	reply := "Hey! We're looking at  See you soon 🙂"
	if _, err := l.BeginSend("s1", "t1", reply); err != nil {
		t.Fatal(err)
	}
	if err := f.Send(ctx, "t1", reply); err != nil {
		t.Fatal(err)
	}

	th, err := f.Read(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Messages) != 2 {
		t.Fatalf("got %d messages, want 2", len(th.Messages))
	}
	sent := th.Messages[1]
	if sent.Direction != ledger.Outbound || sent.Text != reply {
		t.Fatalf("last message = %+v, want outbound %q", sent, reply)
	}

	for _, m := range th.Messages {
		if _, err := l.RecordMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	origin, err := l.Origin(sent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if origin != ledger.FromBot {
		t.Errorf("origin = %q, want bot", origin)
	}

	if err := f.Send(ctx, "nope", "hi"); err != ErrNoSuchThread {
		t.Errorf("Send(unknown) err = %v, want ErrNoSuchThread", err)
	}
}

// I3: a checkpoint or logout blocks every call until it is resolved.
func TestBreakBlocksEveryCallUntilFixed(t *testing.T) {
	ctx := context.Background()
	for _, cause := range []error{ErrCheckpoint, ErrLoggedOut} {
		f := NewFake()
		f.Contact("t1", "alex.demo", "Hi")
		f.Break(cause)

		if _, err := f.Poll(ctx); err != cause {
			t.Errorf("Poll err = %v, want %v", err, cause)
		}
		if _, err := f.Read(ctx, "t1"); err != cause {
			t.Errorf("Read err = %v, want %v", err, cause)
		}
		if err := f.Send(ctx, "t1", "hello"); err != cause {
			t.Errorf("Send err = %v, want %v", err, cause)
		}
		if _, err := f.Poll(ctx); err != cause {
			t.Errorf("second Poll err = %v, want %v (must persist)", err, cause)
		}

		f.Fix()
		th, err := f.Read(ctx, "t1")
		if err != nil {
			t.Fatalf("after Fix: %v", err)
		}
		if len(th.Messages) != 1 {
			t.Errorf("a blocked Send must not reach the chat; got %d messages", len(th.Messages))
		}
	}
}

// I4: a send that can't be verified returns ErrSendUnverified. Whether the
// text actually landed only shows on a later Read, as on real Instagram.
func TestUnverifiedSends(t *testing.T) {
	ctx := context.Background()
	for _, lands := range []bool{true, false} {
		f := NewFake()
		f.Contact("t1", "alex.demo", "Hi")
		f.NextSendUnverified(lands)

		if err := f.Send(ctx, "t1", "first"); err != ErrSendUnverified {
			t.Fatalf("lands=%v: Send err = %v, want ErrSendUnverified", lands, err)
		}
		th, _ := f.Read(ctx, "t1")
		if got := len(th.Messages) == 2; got != lands {
			t.Errorf("lands=%v: text in chat = %v", lands, got)
		}

		// Only the next send fails.
		if err := f.Send(ctx, "t1", "second"); err != nil {
			t.Errorf("lands=%v: following Send err = %v, want nil", lands, err)
		}
	}
}

// I6: attachments and group chats are flagged, so callers can skip
// non-text messages and leave groups alone.
func TestAttachmentsAndGroupsAreFlagged(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	text := f.Contact("t1", "alex.demo", "Here's my portfolio")
	photo := f.Attachment("t1", "alex.demo", "photo")
	f.Group("g1", "Book club", "Hi all!")

	t1, err := f.Read(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if t1.Group {
		t.Error("t1 is a 1:1 chat")
	}
	if kind, ok := t1.Attachments[photo.ID]; !ok || kind != "photo" {
		t.Errorf("attachment kind = %q (present %v), want photo", kind, ok)
	}
	if _, ok := t1.Attachments[text.ID]; ok {
		t.Error("a text message must not be flagged as an attachment")
	}
	if photo.Direction != ledger.Inbound || photo.Text == "" {
		t.Errorf("attachment message = %+v, want inbound with placeholder text", photo)
	}

	g1, err := f.Read(ctx, "g1")
	if err != nil {
		t.Fatal(err)
	}
	if !g1.Group {
		t.Error("g1 must be flagged as a group chat")
	}
}

// I7: the next Send alone can fail with any error (for example a checkpoint
// that appears mid-send), without the text landing.
func TestNextSendFails(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.Contact("t1", "alex.demo", "Hi")
	f.NextSendFails(ErrCheckpoint)

	if _, err := f.Poll(ctx); err != nil {
		t.Fatalf("Poll err = %v, want nil", err)
	}
	if err := f.Send(ctx, "t1", "hello"); err != ErrCheckpoint {
		t.Fatalf("Send err = %v, want ErrCheckpoint", err)
	}
	th, _ := f.Read(ctx, "t1")
	if len(th.Messages) != 1 {
		t.Errorf("the failed send must not land; got %d messages", len(th.Messages))
	}
	if err := f.Send(ctx, "t1", "again"); err != nil {
		t.Errorf("following Send err = %v, want nil", err)
	}
}

// I8: Outreach scripts the user starting a new chat with a contact.
func TestOutreachStartsAChat(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	m := f.Outreach("t1", "alex.demo", "Hi! Loved your work")
	f.Contact("t1", "alex.demo", "Thanks! When are we meeting?")

	th, err := f.Read(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if th.Peer != "alex.demo" || len(th.Messages) != 2 || th.Messages[0].ID != m.ID || m.Direction != ledger.Outbound {
		t.Errorf("thread = %+v, want our opener then the reply", th)
	}
}

// I9: BeforeNextRead runs a script step just before the next Read, to stage
// a message arriving between a poll and a send.
func TestBeforeNextRead(t *testing.T) {
	ctx := context.Background()
	f := NewFake()
	f.Contact("t1", "alex.demo", "Hi")
	f.BeforeNextRead(func() { f.Contact("t1", "alex.demo", "Also, which city?") })

	if th, _ := f.Poll(ctx); len(th[0].Messages) != 1 {
		t.Fatal("Poll must not run the hook")
	}
	if th, _ := f.Read(ctx, "t1"); len(th.Messages) != 2 {
		t.Errorf("Read saw %d messages, want 2 (hook ran first)", len(th.Messages))
	}
	f.Contact("t2", "x", "y")
	if th, _ := f.Read(ctx, "t1"); len(th.Messages) != 2 {
		t.Error("the hook must run only once")
	}
}
