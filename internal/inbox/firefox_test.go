package inbox

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Seam 2: the real FirefoxInbox, in real (headless) Firefox, against fakeIG.
// These need the Playwright driver and its Firefox; see OpenFirefox.

func openFirefox(t *testing.T, ig *fakeIG) *FirefoxInbox {
	t.Helper()
	if os.Getenv("AUTOREPLY_SKIP_BROWSER") == "1" {
		t.Skip("AUTOREPLY_SKIP_BROWSER=1")
	}
	f, err := OpenFirefox(FirefoxConfig{
		ProfileDir: t.TempDir(),
		BaseURL:    ig.srv.URL,
		Headless:   true,
		KeyDelay:   func() time.Duration { return 0 },
		Timeout:    3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// F1: Poll opens the inbox page and reads the chats from the data the page
// loads for itself (picking the inbox query out of the page's others).
func TestFirefoxPollReadsTheInbox(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "How are you?")
	ig.contact("t2", "sam.demo", "hello there")
	f := openFirefox(t, ig)

	threads, err := f.Poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 || threads[0].Peer != "alex.demo" || threads[1].Peer != "sam.demo" ||
		len(threads[0].Messages) != 1 || threads[0].Messages[0].Text != "How are you?" {
		t.Errorf("threads = %+v", threads)
	}
}

// F2: Read re-reads one chat; an unknown chat is ErrNoSuchThread.
func TestFirefoxReadOneChat(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "hello")
	f := openFirefox(t, ig)

	th, err := f.Read(context.Background(), "t1")
	if err != nil || th.ID != "t1" || len(th.Messages) != 1 {
		t.Fatalf("Read = %+v, %v", th, err)
	}
	if _, err := f.Read(context.Background(), "nope"); !errors.Is(err, ErrNoSuchThread) {
		t.Errorf("unknown chat: err = %v, want ErrNoSuchThread", err)
	}
}

// F3: Send types the reply character by character (never pastes), keeps
// line breaks and emoji, clears a draft Instagram left in the box, and
// returns once the reply shows up in the chat.
func TestFirefoxSendTypesAndVerifies(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "Hi?")
	ig.set(func(f *fakeIG) { f.draft = "old unsent draft" })
	f := openFirefox(t, ig)

	text := "Hey! See you soon 🙂\nSecond line"
	if err := f.Send(context.Background(), "t1", text); err != nil {
		t.Fatal(err)
	}
	sends := ig.sent()
	// The box's text can end in a line break the browser adds; the fake site
	// (like Instagram) drops it.
	if len(sends) != 1 || strings.TrimRight(sends[0].Text, "\n") != text || sends[0].Thread != "t1" {
		t.Fatalf("sends = %+v, want exactly %q once", sends, text)
	}
	if n := utf8.RuneCountInString(text); sends[0].Inputs < n-1 {
		t.Errorf("%d input events for %d characters: the text was pasted, not typed", sends[0].Inputs, n)
	}
	th, err := f.Read(context.Background(), "t1")
	if err != nil || len(th.Messages) != 2 || th.Messages[1].Text != text {
		t.Errorf("chat after send = %+v, %v", th.Messages, err)
	}
}

// F4: a reply that never shows up is ErrSendUnverified, and is not retried.
func TestFirefoxUnverifiedSend(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "Hi?")
	ig.set(func(f *fakeIG) { f.dropSends = true })
	f := openFirefox(t, ig)

	err := f.Send(context.Background(), "t1", "See you soon")
	if !errors.Is(err, ErrSendUnverified) {
		t.Fatalf("err = %v, want ErrSendUnverified", err)
	}
	if errors.Is(err, ErrNotSent) {
		t.Fatalf("err = %v: Enter was pressed, so it must not claim nothing was sent", err)
	}
	if n := len(ig.sent()); n != 1 {
		t.Errorf("sent %d times, want exactly once", n)
	}
}

// F5: a checkpoint or logout is reported by every method, and Send types
// nothing.
func TestFirefoxCheckpointAndLogout(t *testing.T) {
	for mode, want := range map[string]error{"checkpoint": ErrCheckpoint, "loggedout": ErrLoggedOut} {
		ig := newFakeIG(t)
		ig.contact("t1", "alex.demo", "Hi?")
		f := openFirefox(t, ig)
		if _, err := f.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
		ig.set(func(f *fakeIG) { f.mode = mode })

		if _, err := f.Poll(context.Background()); !errors.Is(err, want) {
			t.Errorf("%s: Poll err = %v, want %v", mode, err, want)
		}
		if _, err := f.Read(context.Background(), "t1"); !errors.Is(err, want) {
			t.Errorf("%s: Read err = %v, want %v", mode, err, want)
		}
		if err := f.Send(context.Background(), "t1", "hi"); !errors.Is(err, want) || !errors.Is(err, ErrNotSent) {
			t.Errorf("%s: Send err = %v, want %v", mode, err, want)
		}
		if n := len(ig.sent()); n != 0 {
			t.Errorf("%s: sent %d messages", mode, n)
		}
	}
}

// F6: a DM page without the message box means Instagram changed: stop, and
// send nothing.
func TestFirefoxMissingMessageBox(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "Hi?")
	ig.set(func(f *fakeIG) { f.noBox = true })
	f := openFirefox(t, ig)

	if err := f.Send(context.Background(), "t1", "hi"); !errors.Is(err, ErrChanged) || !errors.Is(err, ErrNotSent) {
		t.Errorf("err = %v, want ErrChanged and ErrNotSent", err)
	}
	if n := len(ig.sent()); n != 0 {
		t.Errorf("sent %d messages", n)
	}
}

// F7: a cancelled context stops Send before anything is typed.
func TestFirefoxSendHonoursCancel(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "Hi?")
	f := openFirefox(t, ig)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.Send(ctx, "t1", "hi"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if n := len(ig.sent()); n != 0 {
		t.Errorf("sent %d messages", n)
	}
}

// F8: if the inbox page stops loading the inbox data (Instagram renamed or
// replaced it), a slow page is retried, but three misses in a row stop the
// bot. A good load in between resets the count.
func TestFirefoxMissingInboxData(t *testing.T) {
	ig := newFakeIG(t)
	ig.contact("t1", "alex.demo", "Hi?")
	f := openFirefox(t, ig)
	ig.set(func(f *fakeIG) { f.queryName = "SomethingElseQuery" })

	for i := 1; i <= 2; i++ {
		if _, err := f.Poll(context.Background()); err == nil || errors.Is(err, ErrChanged) {
			t.Fatalf("miss %d: err = %v, want a plain error (retry)", i, err)
		}
	}
	ig.set(func(f *fakeIG) { f.queryName = inboxQuery })
	if _, err := f.Poll(context.Background()); err != nil {
		t.Fatalf("good load: %v", err)
	}
	ig.set(func(f *fakeIG) { f.queryName = "SomethingElseQuery" })
	for i := 1; i <= 3; i++ {
		_, err := f.Poll(context.Background())
		if i < 3 && (err == nil || errors.Is(err, ErrChanged)) {
			t.Fatalf("miss %d after reset: err = %v, want a plain error", i, err)
		}
		if i == 3 && !errors.Is(err, ErrChanged) {
			t.Fatalf("third miss in a row: err = %v, want ErrChanged", err)
		}
	}
}
