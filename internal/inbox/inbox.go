// Package inbox is the seam to Instagram. Callers talk to an Inbox and
// never to the browser directly.
//
// Adapters: FakeInbox (scripted, for tests) and FirefoxInbox (the real thing:
// Playwright's Firefox on the tool's own copy of a Firefox profile, so the
// user's everyday Firefox is never touched).
package inbox

import (
	"context"
	"errors"

	"shifttalk/internal/ledger"
)

var (
	// ErrNoSuchThread means the inbox has no chat with that ID.
	ErrNoSuchThread = errors.New("inbox: no such thread")

	// ErrCheckpoint means Instagram is showing a challenge screen. The bot
	// must stop until the user resolves it.
	ErrCheckpoint = errors.New("inbox: instagram checkpoint")
	// ErrLoggedOut means the session is no longer logged in. The bot must
	// stop until the user logs in again.
	ErrLoggedOut = errors.New("inbox: logged out")

	// ErrSendUnverified means the message was typed but could not be seen in
	// the chat afterwards. It may or may not have been sent: mark the send
	// unclear and never resend it automatically.
	ErrSendUnverified = errors.New("inbox: send not verified")

	// ErrNotSent wraps a Send failure that happened before Enter was pressed:
	// nothing reached the chat. The original reason stays inside it (it may
	// also be ErrCheckpoint, ErrLoggedOut or ErrChanged).
	ErrNotSent = errors.New("inbox: not sent")
)

// Thread is one chat as the inbox currently shows it: its latest messages in
// both directions, oldest first.
type Thread struct {
	ID       string
	Peer     string // the other account's username, or the group's name
	Name     string // the person's name as their profile shows it ("" if none), or the group's name
	Group    bool   // a group chat; the bot only replies in 1:1 chats
	Messages []ledger.Message
	// Attachments flags the non-text messages (photo, voice, reel, ...):
	// message ID -> kind. Their Text is only a placeholder like "[photo]".
	Attachments map[string]string
}

// Inbox reads and writes Instagram DMs. Any method may return ErrCheckpoint
// or ErrLoggedOut; Send may also return ErrSendUnverified.
type Inbox interface {
	// Poll returns the recent chats with their latest messages.
	Poll(ctx context.Context) ([]Thread, error)
	// Read re-reads one chat.
	Read(ctx context.Context, threadID string) (Thread, error)
	// Send types text into the chat and sends it.
	Send(ctx context.Context, threadID, text string) error
}
