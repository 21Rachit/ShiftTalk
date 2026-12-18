package voice

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// Console is the voice feature's front end in the terminal: hold Left Shift
// and speak, or type a command and press Enter. Commands run one at a time;
// answers are printed.
type Console struct {
	Assistant *Assistant
	Whisper   Whisper
	Mic       string    // microphone for ffmpeg, "default" for the system's
	FFmpeg    string    // path to ffmpeg
	Launch    Launcher  // starts the voice helper; nil means typing only
	Speaker   *Speaker  // reads answers aloud; nil stays silent
	In        io.Reader // typed commands
	Out       io.Writer
}

type job struct {
	text string // a typed command
	wav  string // or a recording to transcribe first
}

// Run serves commands until ctx ends.
func (c *Console) Run(ctx context.Context) error {
	dir, err := tempDir()
	if err != nil {
		return err
	}
	var helper *Helper
	var keys <-chan Key
	var probs <-chan string
	var helperDone <-chan struct{}
	if c.Launch != nil {
		h, err := StartHelper(ctx, c.Launch, c.FFmpeg)
		if err != nil {
			c.say("Voice helper didn't start (" + err.Error() + "). You can still type commands.")
		} else {
			helper = h
			defer h.Close()
			keys, probs, helperDone = h.Keys(), h.KeyProblems(), h.Done()
		}
	}
	lines := make(chan string)
	go func() {
		sc := bufio.NewScanner(c.In)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	work := make(chan job)
	done := make(chan struct{})
	go c.worker(ctx, work, done)
	defer close(work)

	c.say("Voice commands on: hold Left Shift and speak, or type a command and press Enter.")
	ptt := NewPushToTalk()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	recording, recPath := false, ""
	busy := false

	act := func(a Action) {
		switch a {
		case Start:
			if busy {
				ptt.Reset()
				c.say("Still working on the last command…")
				return
			}
			if c.Speaker != nil {
				c.Speaker.Stop() // don't record the computer talking
			}
			f, err := os.CreateTemp(dir, "said-*.wav")
			if err == nil {
				f.Close()
				err = helper.Record(c.Mic, f.Name())
			}
			if err != nil {
				ptt.Reset()
				c.say("Can't use the microphone: " + err.Error())
				return
			}
			recording, recPath = true, f.Name()
			c.say("🎙  Listening… let go of Shift when you're done.")
		case Stop:
			if !recording {
				return
			}
			recording = false
			if err := helper.Stop(); err != nil {
				os.Remove(recPath)
				c.say("Recording failed: " + err.Error())
				return
			}
			if tooShort(recPath) {
				os.Remove(recPath)
				c.say("Didn't catch that: hold Shift a little longer.")
				return
			}
			busy = true
			work <- job{wav: recPath}
		case Cancel:
			if recording {
				recording = false
				helper.Discard()
				c.say("Recording cancelled (another key was pressed).")
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			if recording {
				helper.Discard()
			}
			return nil
		case k := <-keys:
			act(ptt.Key(k, time.Now()))
		case now := <-tick.C:
			act(ptt.Tick(now))
		case p := <-probs:
			c.say("Hold-Shift-to-talk is off: " + p + "\nYou can still type commands.")
		case <-helperDone:
			helperDone, keys = nil, nil
			recording = false
			ptt.Reset()
			if ctx.Err() == nil {
				c.say("The voice helper stopped. You can still type commands.")
			}
		case line := <-lines:
			if line == "" {
				continue
			}
			if busy {
				c.say("Still working on the last command…")
				continue
			}
			busy = true
			work <- job{text: line}
		case <-done:
			busy = false
		}
	}
}

// worker carries out commands one at a time, so the Assistant is never used
// concurrently, and signals done after each.
func (c *Console) worker(ctx context.Context, work <-chan job, done chan<- struct{}) {
	// Read the chat names once up front, so even the first recording is
	// hinted with them. A failure here only means no hint yet.
	c.Assistant.Refresh(ctx)
	for j := range work {
		text := j.text
		if j.wav != "" {
			c.say("…")
			t, err := "", checkLevel(j.wav) // never let Whisper guess words from silence
			if err == nil {
				t, err = c.Whisper.Transcribe(ctx, j.wav, c.Assistant.NameHints()...)
			}
			os.Remove(j.wav) // the audio is never kept
			switch {
			case errors.Is(err, ErrMicBlocked):
				c.say("The recording is pure silence: macOS is blocking the microphone. Turn on " + AppName + " in System Settings > Privacy & Security > Microphone, then try again.")
			case errors.Is(err, ErrNothingHeard):
				c.say("Didn't hear anything. Try again.")
			case err != nil:
				c.say("Couldn't understand the recording: " + err.Error())
			default:
				text = t
				c.say("You said: " + t)
			}
		}
		if text != "" {
			answer := c.Assistant.Handle(ctx, text)
			c.say("→ " + answer)
			if c.Speaker != nil {
				c.Speaker.Say(answer)
			}
		}
		select {
		case done <- struct{}{}:
		case <-ctx.Done():
		}
	}
}

func (c *Console) say(s string) { fmt.Fprintln(c.Out, s) }
