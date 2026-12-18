package voice

import (
	"os"
	"path/filepath"
)

// tempDir is a private folder for recordings.
func tempDir() (string, error) {
	dir := filepath.Join(os.TempDir(), "autoreply-voice")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700)
}

// tooShort reports whether a WAV file holds less than about a quarter second
// of audio (header 44 bytes, 32000 bytes a second).
func tooShort(path string) bool {
	fi, err := os.Stat(path)
	return err != nil || fi.Size() < 44+8000
}
