package voice

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The real helper app builds on this Mac (macOS only), signed, with the
// microphone reason macOS needs, and is reused while its source is unchanged.
func TestVoiceAppBuilds(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	dir := t.TempDir()
	app, err := BuildVoiceApp(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "autoreply-voice"))
	if err != nil || fi.Mode()&0o100 == 0 {
		t.Fatalf("helper binary missing or not executable: %v", err)
	}
	info, _ := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if !strings.Contains(string(info), "NSMicrophoneUsageDescription") {
		t.Fatal("Info.plist has no microphone reason: macOS would silently refuse the microphone")
	}
	if out, err := exec.Command("codesign", "--verify", "--strict", app).CombinedOutput(); err != nil {
		t.Fatalf("app signature invalid: %s", out)
	}
	before, _ := os.Stat(filepath.Join(app, "Contents", "MacOS", "autoreply-voice"))
	again, err := BuildVoiceApp(dir)
	if err != nil || again != app {
		t.Fatalf("second build = %s, %v", again, err)
	}
	after, _ := os.Stat(filepath.Join(app, "Contents", "MacOS", "autoreply-voice"))
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("the app was rebuilt although its source didn't change (that would reset its permissions)")
	}
}
