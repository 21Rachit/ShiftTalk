// Package app holds configuration, Firefox profile handling and the ledger
// opener shared by the commands.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"shifttalk/internal/ledger"
)

// Config holds every setting. Each comes from an environment variable, with
// a default.
type Config struct {
	DBPath     string        // AUTOREPLY_DB
	ClaudeBin  string        // CLAUDE_BIN
	LLMModel   string        // LLM_MODEL
	LLMTimeout time.Duration // LLM_TIMEOUT
	ProfileDir string        // AUTOREPLY_PROFILE: the bot's own Firefox profile
	Headless   bool          // AUTOREPLY_HEADLESS: no Firefox window (the default); "0" shows it

	WhisperBin   string // WHISPER_BIN: whisper.cpp's whisper-cli
	WhisperModel string // AUTOREPLY_WHISPER_MODEL: the ggml model file
	WhisperLang  string // AUTOREPLY_WHISPER_LANG: the spoken language
	Mic          string // AUTOREPLY_MIC: microphone name, or "default"
	Speak        bool   // AUTOREPLY_SPEAK: read answers aloud (the default); "0" stays silent
}

// LoadConfig reads the settings. home is the user's home folder.
func LoadConfig(getenv func(string) string, home string) (Config, error) {
	get := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	cfg := Config{
		DBPath:       get("AUTOREPLY_DB", filepath.Join(home, ".local", "share", "autoreply", "autoreply.db")),
		ClaudeBin:    get("CLAUDE_BIN", "claude"),
		LLMModel:     get("LLM_MODEL", "claude-sonnet-5-5"),
		ProfileDir:   get("AUTOREPLY_PROFILE", filepath.Join(home, ".config", "autoreply", "firefox-profile")),
		Headless:     getenv("AUTOREPLY_HEADLESS") != "0",
		WhisperBin:   get("WHISPER_BIN", "whisper-cli"),
		WhisperModel: get("AUTOREPLY_WHISPER_MODEL", filepath.Join(home, ".config", "autoreply", "ggml-small.bin")),
		WhisperLang:  get("AUTOREPLY_WHISPER_LANG", "en"),
		Mic:          get("AUTOREPLY_MIC", "default"),
		Speak:        getenv("AUTOREPLY_SPEAK") != "0",
	}
	timeout, err := time.ParseDuration(get("LLM_TIMEOUT", "90s"))
	if err != nil || timeout <= 0 {
		return Config{}, fmt.Errorf("LLM_TIMEOUT %q: want a positive duration like 90s", getenv("LLM_TIMEOUT"))
	}
	cfg.LLMTimeout = timeout
	return cfg, nil
}

// OpenLedger opens the database, creating its folder (private) if needed.
func OpenLedger(path string) (*ledger.Ledger, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return ledger.Open(path)
}
