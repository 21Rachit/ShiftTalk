package voice

import "time"

// Key is a keyboard event from the key helper.
type Key int

const (
	ShiftDown Key = iota // Left Shift pressed
	ShiftUp              // Left Shift released
	OtherKey             // any other key, or another modifier
)

// Action is what to do with the microphone.
type Action int

const (
	Nothing Action = iota
	Start          // start recording
	Stop           // stop and transcribe
	Cancel         // stop and throw the recording away
)

func (a Action) String() string {
	return [...]string{"Nothing", "Start", "Stop", "Cancel"}[a]
}

// PushToTalk turns Left Shift into a talk button: recording starts once Shift
// has been held alone for Hold, and stops when it is let go. Any other key
// during the hold means the user is typing (a capital letter): no recording,
// or the one started is cancelled.
type PushToTalk struct {
	Hold    time.Duration // how long Shift must be held alone first
	MaxHold time.Duration // a recording stops by itself after this long

	down      bool      // Shift is held
	downAt    time.Time // when it was pressed
	spoiled   bool      // another key was pressed, or the recording ended: this hold records nothing more
	recording bool
}

func NewPushToTalk() *PushToTalk {
	return &PushToTalk{Hold: 300 * time.Millisecond, MaxHold: time.Minute}
}

// Key handles one keyboard event.
func (p *PushToTalk) Key(k Key, at time.Time) Action {
	switch k {
	case ShiftDown:
		if !p.down { // a repeat of a held Shift changes nothing
			p.down, p.downAt, p.spoiled = true, at, false
		}
	case ShiftUp:
		p.down = false
		if p.recording {
			p.recording = false
			return Stop
		}
	case OtherKey:
		if p.down {
			return p.Reset()
		}
	}
	return Nothing
}

// Tick is called often (every few tens of milliseconds): it starts the
// recording once Shift has been held long enough, and ends one held too long.
func (p *PushToTalk) Tick(now time.Time) Action {
	if !p.down || p.spoiled {
		return Nothing
	}
	held := now.Sub(p.downAt)
	switch {
	case !p.recording && held >= p.Hold:
		p.recording = true
		return Start
	case p.recording && held >= p.Hold+p.MaxHold:
		p.recording, p.spoiled = false, true
		return Stop
	}
	return Nothing
}

// Reset cancels any recording, for when the key helper stops: its release
// event may never come.
func (p *PushToTalk) Reset() Action {
	p.spoiled = true
	if p.recording {
		p.recording = false
		return Cancel
	}
	return Nothing
}
