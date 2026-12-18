package voice

import (
	"testing"
	"time"
)

// Seam 4: the push-to-talk rules. Key events and clock ticks go in, what to
// do with the microphone comes out. No real keyboard, no real clock.

type step struct {
	at   int    // milliseconds since the start
	ev   string // "down", "up", "key" (any other key) or "tick"
	want Action
}

func runSteps(t *testing.T, name string, steps []step) {
	t.Helper()
	p := NewPushToTalk()
	t0 := time.Unix(1000, 0)
	for i, s := range steps {
		at := t0.Add(time.Duration(s.at) * time.Millisecond)
		var got Action
		switch s.ev {
		case "down":
			got = p.Key(ShiftDown, at)
		case "up":
			got = p.Key(ShiftUp, at)
		case "key":
			got = p.Key(OtherKey, at)
		case "tick":
			got = p.Tick(at)
		}
		if got != s.want {
			t.Fatalf("%s: step %d (%s at %dms) = %v, want %v", name, i, s.ev, s.at, got, s.want)
		}
	}
}

func TestPushToTalkRules(t *testing.T) {
	cases := map[string][]step{
		"hold, speak, release": {
			{0, "down", Nothing}, {100, "tick", Nothing}, {299, "tick", Nothing},
			{300, "tick", Start}, {350, "tick", Nothing}, {2500, "up", Stop},
		},
		"a quick tap never records": {
			{0, "down", Nothing}, {150, "up", Nothing}, {400, "tick", Nothing},
		},
		"typing a capital letter never records": {
			{0, "down", Nothing}, {80, "key", Nothing}, {400, "tick", Nothing}, {600, "up", Nothing},
		},
		"a key pressed while recording cancels it": {
			{0, "down", Nothing}, {300, "tick", Start}, {900, "key", Cancel},
			{1200, "tick", Nothing}, {1500, "up", Nothing},
		},
		"key repeat of Shift itself is ignored": {
			{0, "down", Nothing}, {200, "down", Nothing}, {300, "tick", Start}, {500, "down", Nothing}, {800, "up", Stop},
		},
		"held too long stops by itself": {
			{0, "down", Nothing}, {300, "tick", Start}, {60299, "tick", Nothing},
			{60300, "tick", Stop}, {61000, "tick", Nothing}, {62000, "up", Nothing},
		},
		"a release with no press does nothing": {
			{0, "up", Nothing}, {500, "tick", Nothing},
		},
		"each hold is its own": {
			{0, "down", Nothing}, {50, "key", Nothing}, {100, "up", Nothing},
			{1000, "down", Nothing}, {1300, "tick", Start}, {2000, "up", Stop},
		},
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) { runSteps(t, name, steps) })
	}
}

// When the key helper dies mid-recording, the recording is cancelled.
func TestPushToTalkResetCancelsARecording(t *testing.T) {
	p := NewPushToTalk()
	t0 := time.Unix(1000, 0)
	if got := p.Reset(); got != Nothing {
		t.Fatalf("Reset when idle = %v, want Nothing", got)
	}
	p.Key(ShiftDown, t0)
	p.Tick(t0.Add(time.Second))
	if got := p.Reset(); got != Cancel {
		t.Fatalf("Reset while recording = %v, want Cancel", got)
	}
	if got := p.Key(ShiftUp, t0.Add(2*time.Second)); got != Nothing {
		t.Fatalf("release after Reset = %v, want Nothing", got)
	}
}
