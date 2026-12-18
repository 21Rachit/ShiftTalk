package inbox

import (
	"context"
	"fmt"
	"maps"

	"shifttalk/internal/ledger"
)

// FakeInbox is a scripted Inbox for tests. Tests add messages with its helper
// methods; they are seen through the Inbox interface.
type FakeInbox struct {
	threads []*Thread // in creation order
	clock   int64     // fake timestamps, one tick per message
	nextID  int

	broken     error  // set by Break: every call fails with it until Fix
	unverified *bool  // set by NextSendUnverified: whether that send lands
	sendErr    error  // set by NextSendFails: the next Send fails with it
	beforeRead func() // set by BeforeNextRead: runs once before the next Read
}

var _ Inbox = (*FakeInbox)(nil)

func NewFake() *FakeInbox { return &FakeInbox{} }

// Contact scripts an inbound message from peer in threadID, creating
// the chat if needed. It returns the new message.
func (f *FakeInbox) Contact(threadID, peer, text string) ledger.Message {
	th := f.thread(threadID)
	if th == nil {
		th = &Thread{ID: threadID, Peer: peer}
		f.threads = append(f.threads, th)
	}
	return f.add(th, ledger.Inbound, text)
}

// Outreach scripts the user starting a new chat with peer.
func (f *FakeInbox) Outreach(threadID, peer, text string) ledger.Message {
	th := &Thread{ID: threadID, Peer: peer}
	f.threads = append(f.threads, th)
	return f.add(th, ledger.Outbound, text)
}

// You scripts the user typing a message in threadID themselves.
func (f *FakeInbox) You(threadID, text string) ledger.Message {
	return f.add(f.mustThread(threadID), ledger.Outbound, text)
}

// Attachment scripts a non-text inbound message (kind: "photo", "voice", ...).
func (f *FakeInbox) Attachment(threadID, peer, kind string) ledger.Message {
	m := f.Contact(threadID, peer, "["+kind+"]")
	th := f.thread(threadID)
	if th.Attachments == nil {
		th.Attachments = map[string]string{}
	}
	th.Attachments[m.ID] = kind
	return m
}

// Group scripts an inbound message in a group chat called name.
func (f *FakeInbox) Group(threadID, name, text string) ledger.Message {
	m := f.Contact(threadID, name, text)
	f.thread(threadID).Group = true
	return m
}

// SetName scripts the full name on the profile of the person in threadID.
func (f *FakeInbox) SetName(threadID, name string) { f.mustThread(threadID).Name = name }

// Break makes every call fail with err (ErrCheckpoint or ErrLoggedOut) until
// Fix is called, the way a real checkpoint persists until the user clears it.
func (f *FakeInbox) Break(err error) { f.broken = err }

// Fix clears Break.
func (f *FakeInbox) Fix() { f.broken = nil }

// NextSendUnverified makes the next Send return ErrSendUnverified. If lands
// is true the text still reaches the chat (it was sent, but verification
// failed); otherwise it doesn't.
func (f *FakeInbox) NextSendUnverified(lands bool) { f.unverified = &lands }

// NextSendFails makes the next Send return err without the text landing.
func (f *FakeInbox) NextSendFails(err error) { f.sendErr = err }

// BeforeNextRead runs fn once, just before the next Read (for example, to
// stage a message arriving between a poll and a send).
func (f *FakeInbox) BeforeNextRead(fn func()) { f.beforeRead = fn }

func (f *FakeInbox) Poll(ctx context.Context) ([]Thread, error) {
	if f.broken != nil {
		return nil, f.broken
	}
	out := make([]Thread, 0, len(f.threads))
	for _, th := range f.threads {
		out = append(out, copyThread(th))
	}
	return out, nil
}

func (f *FakeInbox) Read(ctx context.Context, threadID string) (Thread, error) {
	if fn := f.beforeRead; fn != nil {
		f.beforeRead = nil
		fn()
	}
	if f.broken != nil {
		return Thread{}, f.broken
	}
	th := f.thread(threadID)
	if th == nil {
		return Thread{}, ErrNoSuchThread
	}
	return copyThread(th), nil
}

func (f *FakeInbox) Send(ctx context.Context, threadID, text string) error {
	if f.broken != nil {
		return f.broken
	}
	th := f.thread(threadID)
	if th == nil {
		return ErrNoSuchThread
	}
	if err := f.sendErr; err != nil {
		f.sendErr = nil
		return err
	}
	if lands := f.unverified; lands != nil {
		f.unverified = nil
		if *lands {
			f.add(th, ledger.Outbound, text)
		}
		return ErrSendUnverified
	}
	f.add(th, ledger.Outbound, text)
	return nil
}

func (f *FakeInbox) add(th *Thread, dir ledger.Direction, text string) ledger.Message {
	f.clock++
	f.nextID++
	m := ledger.Message{
		ID:        fmt.Sprintf("m%d", f.nextID),
		ThreadID:  th.ID,
		Direction: dir,
		Text:      text,
		TS:        f.clock,
	}
	th.Messages = append(th.Messages, m)
	return m
}

// mustThread is for script helpers: scripting a chat that doesn't exist is a
// bug in the test.
func (f *FakeInbox) mustThread(id string) *Thread {
	th := f.thread(id)
	if th == nil {
		panic("FakeInbox: no thread " + id)
	}
	return th
}

func (f *FakeInbox) thread(id string) *Thread {
	for _, th := range f.threads {
		if th.ID == id {
			return th
		}
	}
	return nil
}

// copyThread returns a copy, so callers can't change the fake's state.
func copyThread(th *Thread) Thread {
	c := *th
	c.Messages = append([]ledger.Message(nil), th.Messages...)
	c.Attachments = maps.Clone(th.Attachments)
	return c
}
