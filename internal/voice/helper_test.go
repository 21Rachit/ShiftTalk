package voice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The voice helper, through a fake helper script that speaks the same line
// protocol: key events come out, recording commands get their replies, and
// a keyboard problem is reported without breaking recording.

const fakeHelperScript = `#!/bin/sh
echo "keyerror needs Input Monitoring permission"
echo down
echo key
echo up
while read cmd rest; do
  case "$cmd" in
    start)
      path=$(printf '%s' "$rest" | cut -f3)
      mic=$(printf '%s' "$rest" | cut -f2)
      if [ "$mic" = "broken" ]; then echo "error could not start ffmpeg"; continue; fi
      printf 'audio' > "$path"; echo recording ;;
    stop) echo stopped ;;
    discard) rm -f "$path"; echo discarded ;;
  esac
done
`

func startFakeHelper(t *testing.T) *Helper {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(bin, []byte(fakeHelperScript), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h, err := StartHelper(ctx, ExecLauncher(bin), "/opt/homebrew/bin/ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

func nextKey(t *testing.T, h *Helper) Key {
	t.Helper()
	select {
	case k := <-h.Keys():
		return k
	case <-time.After(5 * time.Second):
		t.Fatal("no key event")
	}
	return 0
}

func TestHelperReportsKeysAndKeyboardProblems(t *testing.T) {
	h := startFakeHelper(t)
	for _, want := range []Key{ShiftDown, OtherKey, ShiftUp} {
		if got := nextKey(t, h); got != want {
			t.Fatalf("key = %v, want %v", got, want)
		}
	}
	select {
	case p := <-h.KeyProblems():
		if !strings.Contains(p, "Input Monitoring") {
			t.Fatalf("problem = %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("keyboard problem not reported")
	}
}

func TestHelperRecordsStopsAndDiscards(t *testing.T) {
	h := startFakeHelper(t)
	dir := t.TempDir()

	kept := filepath.Join(dir, "a.wav")
	if err := h.Record("default", kept); err != nil {
		t.Fatal(err)
	}
	if err := h.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("stopped recording missing: %v", err)
	}

	thrown := filepath.Join(dir, "b.wav")
	if err := h.Record("default", thrown); err != nil {
		t.Fatal(err)
	}
	if err := h.Discard(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(thrown); !os.IsNotExist(err) {
		t.Fatalf("discarded recording still there: %v", err)
	}

	if err := h.Record("broken", filepath.Join(dir, "c.wav")); err == nil || !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("Record with a failing ffmpeg: err = %v", err)
	}
}

// A helper that answers too late must not leave the console confused: the
// late reply can't be taken for the answer to a later command, and the helper
// is stopped rather than left recording unseen.
func TestHelperLateReplyStopsHelper(t *testing.T) {
	script := "#!/bin/sh\nwhile read cmd rest; do\n  case \"$cmd\" in\n    start) sleep 1; echo recording ;;\n    stop) echo stopped ;;\n  esac\ndone\n"
	bin := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := StartHelper(context.Background(), ExecLauncher(bin), "ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.timeout = 200 * time.Millisecond

	if err := h.Record("default", filepath.Join(t.TempDir(), "a.wav")); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("Record with a slow helper: err = %v", err)
	}
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("a helper that stopped answering was left running")
	}
	// The late \"recording\" reply must not pass for the answer to this.
	if err := h.Stop(); err == nil {
		t.Fatal("Stop on a stopped helper succeeded")
	}
}

// Replies left in the queue from an earlier command are dropped before the
// next one is sent.
func TestHelperIgnoresStaleReply(t *testing.T) {
	h := startFakeHelper(t)
	h.replies <- "recording" // left over from an earlier, timed-out command
	if err := h.Record("default", filepath.Join(t.TempDir(), "a.wav")); err != nil {
		t.Fatal(err)
	}
	if err := h.Stop(); err != nil {
		t.Fatalf("Stop read a stale reply: %v", err)
	}
}

// When the helper dies, Done says so (the console cancels any recording).
func TestHelperDeathIsReported(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "helper")
	os.WriteFile(bin, []byte("#!/bin/sh\necho down\nexit 3\n"), 0o700)
	h, err := StartHelper(context.Background(), ExecLauncher(bin), "ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("helper exit not reported")
	}
	if err := h.Record("default", filepath.Join(t.TempDir(), "x.wav")); err == nil {
		t.Fatal("Record on a dead helper succeeded")
	}
}
