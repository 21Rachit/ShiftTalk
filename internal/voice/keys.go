package voice

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed keyhelper/keys.c
var keysSource []byte

const sdkDir = "/Library/Developer/CommandLineTools/SDKs"

// AppName is the helper app's name, as macOS shows it in Privacy & Security.
const AppName = "ShiftTalk"

const appInfo = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key><string>com.shifttalk.voice</string>
	<key>CFBundleName</key><string>ShiftTalk</string>
	<key>CFBundleExecutable</key><string>autoreply-voice</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleVersion</key><string>%s</string>
	<key>LSUIElement</key><true/>
	<key>NSMicrophoneUsageDescription</key><string>Records your voice commands for shifttalk while you hold Left Shift.</string>
</dict>
</plist>
`

// BuildVoiceApp builds the helper app ("ShiftTalk.app") in dir and
// returns its path. It is rebuilt only when keys.c changes, because macOS
// ties the permissions granted to it to its exact build. The C compiler is
// tried with the default macOS SDK, then each installed SDK from newest to
// oldest: a half-updated Command Line Tools can leave the default unusable.
func BuildVoiceApp(dir string) (string, error) {
	sum := sha256.Sum256(keysSource)
	version := hex.EncodeToString(sum[:6])
	app := filepath.Join(dir, AppName+".app")
	info := fmt.Sprintf(appInfo, version)
	if have, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err == nil && string(have) == info {
		return app, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp := app + ".partial"
	os.RemoveAll(tmp)
	macos := filepath.Join(tmp, "Contents", "MacOS")
	if err := os.MkdirAll(macos, 0o700); err != nil {
		return "", err
	}
	src := filepath.Join(dir, "keys.c")
	if err := os.WriteFile(src, keysSource, 0o600); err != nil {
		return "", err
	}
	if err := compile(src, filepath.Join(macos, "autoreply-voice")); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, "Contents", "Info.plist"), []byte(info), 0o600); err != nil {
		return "", err
	}
	// Ad-hoc signing binds the Info.plist (and its microphone reason) to the app.
	if out, err := exec.Command("codesign", "--force", "--sign", "-", "--identifier", "com.shifttalk.voice", tmp).CombinedOutput(); err != nil {
		os.RemoveAll(tmp)
		return "", fmt.Errorf("sign the voice helper app: %s", firstLine(string(out)))
	}
	os.RemoveAll(app)
	return app, os.Rename(tmp, app)
}

func compile(src, bin string) error {
	sdks := []string{""} // "" = the default
	if entries, err := os.ReadDir(sdkDir); err == nil {
		var found []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "MacOSX") && strings.HasSuffix(e.Name(), ".sdk") {
				found = append(found, filepath.Join(sdkDir, e.Name()))
			}
		}
		slices.Sort(found)
		slices.Reverse(found)
		sdks = append(sdks, found...)
	}
	var firstErr string
	for _, sdk := range sdks {
		args := []string{"-O2", "-framework", "ApplicationServices", "-o", bin, src}
		if sdk != "" {
			args = append([]string{"-isysroot", sdk}, args...)
		}
		out, err := exec.Command("cc", args...).CombinedOutput()
		if err == nil {
			return nil
		}
		if firstErr == "" {
			firstErr = firstLine(string(out))
		}
	}
	return fmt.Errorf("could not build the voice helper (needs Xcode Command Line Tools: xcode-select --install): %s", firstErr)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
