package voice

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

// handle matches an @username; the trailing character can't be a dot, so a
// full stop after a name is kept.
var handle = regexp.MustCompile(`@([A-Za-z0-9_.]*[A-Za-z0-9_])`)

// spokenText turns an answer into something natural to hear: "@21_sam"
// becomes "21 sam", lines become sentences, symbols are dropped.
func spokenText(s string) string {
	s = handle.ReplaceAllStringFunc(s, func(h string) string {
		return strings.NewReplacer("_", " ", ".", " ").Replace(h[1:])
	})
	s = strings.ReplaceAll(s, "`", "")
	var out strings.Builder
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if out.Len() > 0 {
			if strings.HasSuffix(out.String(), ":") {
				out.WriteString(" ")
			} else {
				out.WriteString(". ")
			}
		}
		out.WriteString(line)
	}
	return out.String()
}

// Speaker reads answers aloud with macOS's built-in voice (`say`), offline.
// Saying something new, or Stop, cuts off what is being said.
type Speaker struct {
	mu   sync.Mutex
	stop context.CancelFunc
}

// Say starts reading text aloud and returns at once.
func (s *Speaker) Say(text string) {
	s.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.stop = cancel
	s.mu.Unlock()
	cmd := exec.CommandContext(ctx, "say", sayArgs(text)...)
	if err := cmd.Start(); err != nil {
		cancel()
		return
	}
	go func() { cmd.Wait(); cancel() }()
}

// sayArgs is the argument list for `say`. The text can start with a name that
// other people choose, so "--" comes first: without it a name like "-o/tmp/x"
// would be read as an option, and nothing would be spoken.
func sayArgs(text string) []string { return []string{"--", spokenText(text)} }

// Stop cuts off anything being said (for example, when the user starts
// talking, so the microphone doesn't record the computer).
func (s *Speaker) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
}
