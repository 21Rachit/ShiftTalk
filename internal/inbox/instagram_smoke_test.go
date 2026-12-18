package inbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A read-only check against the real account (manual smoke test): Poll
// twice through the bot's profile and print counts, never message text.
// Never sends. Run with AUTOREPLY_INSTAGRAM_SMOKE=1.
func TestRealInstagramPoll(t *testing.T) {
	if os.Getenv("AUTOREPLY_INSTAGRAM_SMOKE") != "1" {
		t.Skip("set AUTOREPLY_INSTAGRAM_SMOKE=1 to read the real inbox")
	}
	home, _ := os.UserHomeDir()
	f, err := OpenFirefox(FirefoxConfig{ProfileDir: filepath.Join(home, ".config", "autoreply", "firefox-profile")})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for round := 1; round <= 2; round++ {
		start := time.Now()
		threads, err := f.Poll(context.Background())
		if err != nil {
			t.Fatalf("poll %d: %v", round, err)
		}
		kinds := map[string]int{}
		in, out, groups, named := 0, 0, 0, 0
		for _, th := range threads {
			if th.Group {
				groups++
			}
			if th.Peer != "" {
				named++
			}
			for _, m := range th.Messages {
				if m.Direction == "in" {
					in++
				} else {
					out++
				}
			}
			for _, k := range th.Attachments {
				kinds[k]++
			}
		}
		t.Logf("poll %d in %s: %d chats (%d with a username/title, %d groups), %d inbound + %d outbound messages, attachments %v",
			round, time.Since(start).Round(time.Millisecond), len(threads), named, groups, in, out, kinds)
	}
}
