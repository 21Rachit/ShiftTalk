// Command shifttalk drives Instagram DMs by voice (macOS): hold Left Shift
// and say "send a message to alex saying ..." or "did she reply?".
//
//	shifttalk login         pick the Firefox profile the tool copies, and check it's logged in
//	shifttalk voice         the voice commands
//	shifttalk voice-check   test the Shift key, the microphone and Whisper, one by one
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"shifttalk/internal/app"
	"shifttalk/internal/brain"
	"shifttalk/internal/inbox"
	"shifttalk/internal/ledger"
	"shifttalk/internal/voice"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "shifttalk:", err)
		os.Exit(1)
	}
}

const usage = `usage:
  shifttalk login         set up the tool's Firefox (copy a profile or log in fresh)
  shifttalk voice         the voice commands (macOS)
  shifttalk voice-check   test the Shift key, the microphone and Whisper, one by one`

func run(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%s", usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cfg, err := app.LoadConfig(os.Getenv, home)
	if err != nil {
		return err
	}
	switch args[0] {
	case "login":
		return login(cfg, home)
	case "voice":
		return voiceOnly(cfg)
	case "voice-check":
		return voiceCheck(cfg)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

// login sets up the bot's own Firefox profile, then opens it on Instagram
// until the inbox can be read.
func login(cfg app.Config, home string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	in := bufio.NewReader(os.Stdin)
	ask := func(prompt string) string {
		fmt.Print(prompt)
		line, _ := in.ReadString('\n')
		return strings.TrimSpace(line)
	}

	if _, err := os.Stat(cfg.ProfileDir); err == nil {
		fmt.Printf("The bot already has a Firefox profile at %s.\n", cfg.ProfileDir)
		if strings.EqualFold(ask("Replace it with a new copy? [y/N] "), "y") {
			if err := os.RemoveAll(cfg.ProfileDir); err != nil {
				return err
			}
		}
	}
	if _, err := os.Stat(cfg.ProfileDir); errors.Is(err, fs.ErrNotExist) {
		if err := chooseProfile(cfg.ProfileDir, home, ask); err != nil {
			return err
		}
	}

	fmt.Println("\nOpening the bot's Firefox on Instagram. Nothing is sent.")
	f, err := inbox.OpenFirefox(inbox.FirefoxConfig{ProfileDir: cfg.ProfileDir})
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		threads, err := f.Poll(ctx)
		switch {
		case err == nil:
			fmt.Printf("\nLogged in: the bot can read %d chats. Next: `shifttalk voice`.\n", len(threads))
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, inbox.ErrLoggedOut):
			fmt.Println("\nNot logged in: log in to Instagram in the Firefox window.")
		case errors.Is(err, inbox.ErrCheckpoint):
			fmt.Println("\nInstagram wants to confirm it's you: finish that in the Firefox window.")
		default:
			fmt.Printf("\nCouldn't read the inbox: %v\n", err)
		}
		ask("Press Enter when done (Ctrl-C to quit). ")
	}
}

// chooseProfile copies one of the user's Firefox profiles for the tool,
// or makes an empty one to log in to by hand.
func chooseProfile(dst, home string, ask func(string) string) error {
	profiles, err := app.FirefoxProfiles(app.FirefoxRoot(home))
	if err != nil {
		slog.Warn("no Firefox profiles found", "err", err)
	}
	fmt.Println("Which Firefox profile should the bot copy? (Your own Firefox is never changed.)")
	for i, p := range profiles {
		var notes []string
		if p.Current {
			notes = append(notes, "Firefox's current profile")
		}
		if p.Instagram {
			notes = append(notes, "logged in to Instagram")
		}
		note := ""
		if len(notes) > 0 {
			note = " (" + strings.Join(notes, ", ") + ")"
		}
		fmt.Printf("  %d) %s%s\n", i+1, p.Name, note)
	}
	fmt.Println("  0) none: start an empty profile and log in to Instagram by hand")
	choice, err := strconv.Atoi(ask("Choose: "))
	if err != nil || choice < 0 || choice > len(profiles) {
		return fmt.Errorf("no such choice")
	}
	if choice == 0 {
		return os.MkdirAll(dst, 0o700)
	}
	p := profiles[choice-1]
	fmt.Println("Tip: quit Firefox first, so the copy has its latest cookies.")
	ask("Press Enter to copy. ")
	if err := app.CopyProfile(p.Dir, dst); err != nil {
		return err
	}
	fmt.Printf("Copied %q to %s (only you can read it).\n", p.Name, dst)
	return nil
}

// voiceOnly runs the voice commands on the tool's own Firefox.
func voiceOnly(cfg app.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if _, err := os.Stat(cfg.ProfileDir); err != nil {
		return fmt.Errorf("the tool has no Firefox profile yet (%s): run `shifttalk login` first", cfg.ProfileDir)
	}
	llm, err := brain.NewClaudeCLI(cfg.ClaudeBin, cfg.LLMModel, cfg.LLMTimeout)
	if err != nil {
		return err
	}
	l, err := app.OpenLedger(cfg.DBPath)
	if err != nil {
		return err
	}
	defer l.Close()
	f, err := inbox.OpenFirefox(inbox.FirefoxConfig{ProfileDir: cfg.ProfileDir, Headless: cfg.Headless})
	if err != nil {
		return fmt.Errorf("%w (is another shifttalk already using the Firefox profile?)", err)
	}
	defer f.Close()
	if err := startVoice(ctx, cfg, f, llm, l); err != nil {
		return err
	}
	fmt.Println("Stop with Ctrl-C.")
	<-ctx.Done()
	return nil
}

// buildVoiceApp builds (once) the "ShiftTalk" helper app.
func buildVoiceApp() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return voice.BuildVoiceApp(filepath.Join(home, ".config", "autoreply", "bin"))
}

// voiceCheck tests each part of the voice feature on its own and says what
// it found: the Shift key, the microphone's level, and what Whisper hears.
// It uses the same helper app as the real thing. Nothing is sent anywhere;
// recordings are deleted.
func voiceCheck(cfg app.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ffmpeg, w, err := voiceTools(cfg)
	if err != nil {
		return err
	}
	appPath, err := buildVoiceApp()
	if err != nil {
		return err
	}
	fmt.Println("Using the helper app:", appPath)
	h, err := voice.StartHelper(ctx, voice.AppLauncher(appPath), ffmpeg)
	if err != nil {
		return err
	}
	defer h.Close()

	fmt.Println("\n1) Shift key. Press and release LEFT Shift a few times in the next 8 seconds...")
	downs := 0
	deadline := time.After(8 * time.Second)
keys:
	for {
		select {
		case k := <-h.Keys():
			if k == voice.ShiftDown {
				downs++
				fmt.Println("   Left Shift down")
			}
		case p := <-h.KeyProblems():
			fmt.Println("   FAIL:", p)
			break keys
		case <-h.Done():
			return errors.New("the helper app stopped")
		case <-deadline:
			break keys
		case <-ctx.Done():
			return nil
		}
	}
	if downs > 0 {
		fmt.Printf("   OK: saw Left Shift %d times.\n", downs)
	} else {
		fmt.Println("   No Left Shift seen. Turn on " + voice.AppName + " in System Settings > Privacy & Security > Input Monitoring, then run this again.")
	}

	dir, err := os.MkdirTemp("", "shifttalk-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "said.wav")
	fmt.Printf("\n2) Microphone %q. Get ready to speak...\n", cfg.Mic)
	time.Sleep(2 * time.Second)
	fmt.Println("   SPEAK NOW for 5 seconds: \"send a message to Sam saying how are you brother\"")
	if err := h.Record(cfg.Mic, path); err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	select {
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		h.Discard()
		return nil
	}
	if err := h.Stop(); err != nil {
		return fmt.Errorf("recording: %w", err)
	}
	fmt.Println("   Stopped. Level:", loudness(path))
	text, err := w.Transcribe(ctx, path)
	if err != nil {
		fmt.Println("   Whisper heard: nothing (" + err.Error() + ")")
	} else {
		fmt.Printf("   Whisper heard: %q\n", text)
	}
	fmt.Println("\nLevel guide: max_volume around -91 dB is silence (turn on " + voice.AppName + " in System Settings > Privacy & Security > Microphone); speech is usually -30 to -5 dB.")
	return nil
}

// loudness reports a recording's average and peak level, as ffmpeg measures it.
func loudness(path string) string {
	out, _ := exec.Command("ffmpeg", "-hide_banner", "-nostats", "-i", path, "-af", "volumedetect", "-f", "null", "-").CombinedOutput()
	var mean, peak string
	for _, line := range strings.Split(string(out), "\n") {
		if i := strings.Index(line, "mean_volume:"); i >= 0 {
			mean = strings.TrimSpace(line[i+len("mean_volume:"):])
		}
		if i := strings.Index(line, "max_volume:"); i >= 0 {
			peak = strings.TrimSpace(line[i+len("max_volume:"):])
		}
	}
	if mean == "" {
		return "unknown"
	}
	return "average " + mean + ", peak " + peak
}

// voiceTools finds the two programs voice needs (ffmpeg records the
// microphone, whisper-cli turns speech into text), checks the Whisper model
// is there, and returns the Whisper settings. voice-check and the real voice
// mode both use it, so the check tests what the real thing uses.
func voiceTools(cfg app.Config) (ffmpeg string, w voice.Whisper, err error) {
	ffmpeg, err = exec.LookPath("ffmpeg")
	if err != nil {
		return "", w, errors.New("ffmpeg not found: brew install ffmpeg")
	}
	whisperBin, err := exec.LookPath(cfg.WhisperBin)
	if err != nil {
		return "", w, fmt.Errorf("whisper-cli not found (%q): brew install whisper-cpp", cfg.WhisperBin)
	}
	if _, err := os.Stat(cfg.WhisperModel); err != nil {
		return "", w, fmt.Errorf("no Whisper model at %s (set AUTOREPLY_WHISPER_MODEL): %w", cfg.WhisperModel, err)
	}
	return ffmpeg, voice.Whisper{Bin: whisperBin, Model: cfg.WhisperModel, Lang: cfg.WhisperLang, Timeout: time.Minute}, nil
}

// startVoice turns on the voice commands: hold Left
// Shift and speak, or type a command, in this terminal.
func startVoice(ctx context.Context, cfg app.Config, in inbox.Inbox, llm brain.LLM, l *ledger.Ledger) error {
	if runtime.GOOS != "darwin" {
		return errors.New("voice needs macOS (microphone and Shift key)")
	}
	ffmpeg, whisper, err := voiceTools(cfg)
	if err != nil {
		return err
	}
	c := &voice.Console{
		Assistant: voice.NewAssistant(in, llm, l),
		Whisper:   whisper,
		Mic:       cfg.Mic,
		FFmpeg:    ffmpeg,
		In:        os.Stdin,
		Out:       os.Stdout,
	}
	if cfg.Speak {
		c.Speaker = &voice.Speaker{}
	}
	if appPath, err := buildVoiceApp(); err != nil {
		fmt.Println("Voice:", err, "- you can still type commands.")
	} else {
		c.Launch = voice.AppLauncher(appPath)
	}
	go func() {
		if err := c.Run(ctx); err != nil {
			fmt.Println("Voice stopped:", err)
		}
	}()
	return nil
}
