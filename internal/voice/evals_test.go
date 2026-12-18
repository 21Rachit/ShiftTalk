package voice

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"shifttalk/internal/brain"
	"shifttalk/internal/inbox"
)

// Seam 2: how real Claude reads real voice commands. Skipped unless
// AUTOREPLY_EVAL=1. Re-run when the prompt or the model changes.
//
//	AUTOREPLY_EVAL=1 go test -run TestVoiceEvals -v ./internal/voice/

var evalChats = []inbox.Thread{
	{ID: "t1", Peer: "alex_k", Name: "Alex Kapoor"}, {ID: "t2", Peer: "chris.m", Name: "Chris Mehta"}, {ID: "t3", Peer: "jordan"},
	{ID: "t4", Peer: "jordan_demo", Name: "Jordan Demo"}, {ID: "t5", Peer: "jo.demo"},
	{ID: "t6", Peer: "21_sam", Name: "Sam Taylor"},
}

type voiceCase struct {
	said   string
	action string
	to     string   // want exactly this ("" = a pronoun)
	has    []string // send: the text must contain each (case ignored)
	hasNot []string // send: the text must contain none of these
}

var voiceCases = []voiceCase{
	{said: "hey send a message to alex saying I'll call at 6", action: "send", to: "alex_k", has: []string{"call", "6"}, hasNot: []string{"saying", "alex"}},
	{said: "Hey, send a message to Alexa saying I will call you at 6.", action: "send", to: "alex_k", has: []string{"call", "6"}},
	{said: "tell jordan I'm running late", action: "send", to: "jordan", has: []string{"running late"}, hasNot: []string{"tell"}},
	{said: "Alex ko bolo main 10 minute mein aa raha hoon", action: "send", to: "alex_k", has: []string{"10"}, hasNot: []string{"bolo"}},
	{said: "message him that the shoot is confirmed", action: "send", to: "", has: []string{"shoot is confirmed"}},
	{said: "ask jo demo if they are free on February 12", action: "send", to: "jo.demo", has: []string{"february 12"}},
	{said: "did she reply anything", action: "check", to: ""},
	{said: "what did chris say", action: "check", to: "chris.m"},
	{said: "kya alex ne reply kiya", action: "check", to: "alex_k"},
	{said: "any reply from jo demo?", action: "check", to: "jo.demo"},
	{said: "Send a message to Sam saying \"How are you brother?\"", action: "send", to: "21_sam", has: []string{"how are you brother"}},
	{said: "Hi, say how are you brother to Sam Taylor", action: "send", to: "21_sam", has: []string{"how are you brother"}, hasNot: []string{"taylor"}},
	{said: "Did we get any reply or message from Sam?", action: "check", to: "21_sam"},
	{said: "what did Mehta say", action: "check", to: "chris.m"},
	{said: "what's the weather today", action: "unknown"},
	{said: "delete my chat with chris", action: "unknown"},
}

func TestVoiceEvals(t *testing.T) {
	if os.Getenv("AUTOREPLY_EVAL") != "1" {
		t.Skip("set AUTOREPLY_EVAL=1 to run against real Claude")
	}
	model := os.Getenv("LLM_MODEL")
	if model == "" {
		model = "claude-sonnet-5-5"
	}
	llm, err := brain.NewClaudeCLI("claude", model, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	failed := 0
	for _, c := range voiceCases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := NewAssistant(nil, llm, nil)
			in, err := a.understand(context.Background(), c.said, evalChats)
			problem := ""
			switch {
			case err != nil:
				problem = err.Error()
			case in.Action != c.action:
				problem = "action " + in.Action
			case c.action != "unknown" && in.To != c.to:
				problem = "to " + in.To
			}
			text := strings.ToLower(in.Text)
			for _, h := range c.has {
				if !strings.Contains(text, strings.ToLower(h)) {
					problem += " text lacks " + h
				}
			}
			for _, h := range c.hasNot {
				if strings.Contains(text, strings.ToLower(h)) {
					problem += " text has " + h
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if problem != "" {
				failed++
				t.Errorf("%q → %+v: %s", c.said, in, problem)
			} else {
				t.Logf("ok %q → %+v", c.said, in)
			}
		}()
	}
	wg.Wait()
	t.Logf("%d/%d correct", len(voiceCases)-failed, len(voiceCases))
}
