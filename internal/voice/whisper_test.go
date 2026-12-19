package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Seam 3: Whisper.Transcribe, against a fake whisper-cli script that records
// its arguments and prints what the test tells it to.

func fakeWhisper(t *testing.T, stdout, stderr string, exit int) (Whisper, string) {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	os.WriteFile(filepath.Join(dir, "out"), []byte(stdout), 0o600)
	os.WriteFile(filepath.Join(dir, "err"), []byte(stderr), 0o600)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile +
		"\ncat " + filepath.Join(dir, "out") +
		"\ncat " + filepath.Join(dir, "err") + " >&2" +
		"\nexit " + string(rune('0'+exit)) + "\n"
	bin := filepath.Join(dir, "whisper-cli")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return Whisper{Bin: bin, Model: "/models/ggml-small.bin", Lang: "en", Timeout: 10 * time.Second}, argsFile
}

func TestTranscribeReturnsTheSpokenText(t *testing.T) {
	w, argsFile := fakeWhisper(t, "\n Hey, send a message to Alex\n saying I'll call at 6.\n", "whisper_init: loading model\n", 0)
	got, err := w.Transcribe(context.Background(), "/tmp/said.wav")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Hey, send a message to Alex saying I'll call at 6."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	raw, _ := os.ReadFile(argsFile)
	args := strings.Fields(string(raw))
	for _, pair := range [][2]string{{"-m", "/models/ggml-small.bin"}, {"-f", "/tmp/said.wav"}, {"-l", "en"}} {
		if !hasPair(args, pair[0], pair[1]) {
			t.Fatalf("args %q: want %s %s", args, pair[0], pair[1])
		}
	}
	if !hasFlag(args, "-nt") {
		t.Fatalf("args %q: want -nt (no timestamps in the text)", args)
	}
}

func TestSilenceIsNothingHeard(t *testing.T) {
	for _, out := range []string{"", "\n  \n", " [BLANK_AUDIO]\n", " (silence)\n", "[Music]\n [BLANK_AUDIO]\n"} {
		w, _ := fakeWhisper(t, out, "", 0)
		if _, err := w.Transcribe(context.Background(), "x.wav"); !errors.Is(err, ErrNothingHeard) {
			t.Fatalf("output %q: err = %v, want ErrNothingHeard", out, err)
		}
	}
}

func TestWhisperFailureIsReported(t *testing.T) {
	w, _ := fakeWhisper(t, "", "error: failed to open model\nmore\n", 3)
	_, err := w.Transcribe(context.Background(), "x.wav")
	if err == nil || !strings.Contains(err.Error(), "failed to open model") {
		t.Fatalf("err = %v, want whisper's own reason", err)
	}
}

func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// Names from the chat list are given to Whisper as a hint, so it spells
// "Sam" rather than "Ramesh". Without names there is no hint.
func TestTranscribeIsHintedWithChatNames(t *testing.T) {
	w, argsFile := fakeWhisper(t, "send a message to Sam\n", "", 0)
	if _, err := w.Transcribe(context.Background(), "x.wav", "sam", "alex"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(argsFile)
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if !hasPair(args, "--prompt", "Names: Sam, Alex.") {
		t.Fatalf("args %q: want --prompt with the names", args)
	}

	w, argsFile = fakeWhisper(t, "hello\n", "", 0)
	w.Transcribe(context.Background(), "x.wav")
	raw, _ = os.ReadFile(argsFile)
	if strings.Contains(string(raw), "--prompt") {
		t.Fatalf("hint given without names: %q", raw)
	}
}

// Names that start with a letter outside ASCII reach Whisper intact.
func TestTranscribeHintKeepsNonASCIINames(t *testing.T) {
	w, argsFile := fakeWhisper(t, "hello", "", 0)
	if _, err := w.Transcribe(context.Background(), "/tmp/said.wav", "élodie", "राहुल", "sam"); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.Valid(args) {
		t.Fatalf("whisper got invalid UTF-8: %q", args)
	}
	if want := "Names: Élodie, राहुल, Sam."; !strings.Contains(string(args), want) {
		t.Fatalf("args %q lack %q", args, want)
	}
}
