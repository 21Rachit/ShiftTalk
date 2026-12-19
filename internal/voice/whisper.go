package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrNothingHeard means the recording held no speech.
var ErrNothingHeard = errors.New("nothing heard")

// Whisper turns a recording into text with whisper.cpp's whisper-cli, on
// this machine: the audio never leaves it.
type Whisper struct {
	Bin     string // path to whisper-cli
	Model   string // path to the ggml model file
	Lang    string // spoken language, e.g. "en"
	Timeout time.Duration
}

// Whisper marks sounds that aren't speech like [BLANK_AUDIO], (silence) or
// [Music]: they are dropped.
var nonSpeech = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)`)

// Transcribe returns what was said in the WAV file at path. names, if any,
// are given to Whisper as a hint so it spells them the way the user's chats
// do ("Sam", not "Ramesh").
func (w Whisper) Transcribe(ctx context.Context, path string, names ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, w.Timeout)
	defer cancel()
	args := []string{"-m", w.Model, "-f", path, "-l", w.Lang,
		"-nt", // no timestamps: just the text
		"-np", // no progress or model info on stdout
	}
	if len(names) > 0 {
		titled := make([]string, len(names))
		for i, n := range names {
			// By character, not byte: a name like "élodie" starts with a
			// two-byte letter that n[:1] would cut in half.
			r, size := utf8.DecodeRuneInString(n)
			titled[i] = string(unicode.ToUpper(r)) + n[size:]
		}
		args = append(args, "--prompt", "Names: "+strings.Join(titled, ", ")+".")
	}
	cmd := exec.CommandContext(ctx, w.Bin, args...)
	// Own process group, killed as a whole on timeout, so no child of
	// whisper-cli outlives the call or holds the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("whisper took longer than %s", w.Timeout)
		}
		return "", fmt.Errorf("whisper failed: %w: %s", err, reason(stderr.String()))
	}
	text := strings.Join(strings.Fields(nonSpeech.ReplaceAllString(stdout.String(), " ")), " ")
	if text == "" {
		return "", ErrNothingHeard
	}
	return text, nil
}

// reason picks the line of whisper's log that says what went wrong: the
// first mentioning an error, else the last.
func reason(log string) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	for _, l := range lines {
		if strings.Contains(strings.ToLower(l), "error") {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}
