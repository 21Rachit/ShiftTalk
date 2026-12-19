package brain

import (
	"context"
	"errors"
	"time"
)

// Request is one call to the model.
type Request struct {
	System string // instructions
	Prompt string // the chat list and the command; names in it are untrusted data
}

// Result is one answer from the model.
type Result struct {
	Text         string        // the model's raw answer
	Model        string        // which model answered
	InputTokens  int           // tokens sent (system prompt + prompt)
	OutputTokens int           // tokens in the answer
	CostUSD      float64       // what this call cost, in US dollars
	Took         time.Duration // how long the call took
}

// LLM is the seam to the model. Every call stands alone, with no history.
// The caller parses and checks the answer; nothing the model says is trusted
// as is.
type LLM interface {
	Complete(ctx context.Context, req Request) (Result, error)
}

// ScriptedLLM is an LLM for tests: it returns Responses in order and records
// every Request it receives.
type ScriptedLLM struct {
	Responses []string
	Err       error // if set, every call fails with it
	Requests  []Request
}

var errScriptExhausted = errors.New("ScriptedLLM: no responses left")

func (s *ScriptedLLM) Complete(ctx context.Context, req Request) (Result, error) {
	s.Requests = append(s.Requests, req)
	if s.Err != nil {
		return Result{}, s.Err
	}
	if len(s.Responses) == 0 {
		return Result{}, errScriptExhausted
	}
	r := s.Responses[0]
	s.Responses = s.Responses[1:]
	return Result{Text: r, Model: "scripted"}, nil
}
