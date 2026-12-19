// Package voice is the heart of ShiftTalk: the user holds Left Shift and
// speaks a command ("send a message to alex saying ...", "did she reply?")
// and the Assistant carries it out in an existing Instagram chat. A send is
// read back first and only happens after the user says yes.
package voice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"shifttalk/internal/brain"
	"shifttalk/internal/inbox"
	"shifttalk/internal/ledger"
)

// Assistant turns one spoken or typed command into an action and the answer
// to show the user. It remembers the last person talked about and a send
// waiting for "yes". Not safe for concurrent use: one user, one console.
type Assistant struct {
	inbox  inbox.Inbox
	llm    brain.LLM
	ledger *ledger.Ledger

	pending *pendingSend   // a send read back to the user, waiting for "yes"
	last    string         // the chat last talked about, for "she", "him", ...
	names   []string       // the chat list's names as last read, for NameHints
	chats   []inbox.Thread // the chat list as last read, to tell same-named people apart
}

type pendingSend struct {
	chat inbox.Thread
	text string
}

func NewAssistant(in inbox.Inbox, llm brain.LLM, l *ledger.Ledger) *Assistant {
	return &Assistant{inbox: in, llm: llm, ledger: l}
}

// Handle carries out what the user said and returns what to show them.
func (a *Assistant) Handle(ctx context.Context, said string) string {
	said = strings.TrimSpace(said)
	if p := a.pending; p != nil {
		a.pending = nil
		if isYes(said) {
			return a.send(ctx, p)
		}
		if isNo(said) {
			return "Cancelled, nothing sent."
		}
		// Something else: the send is dropped and this is a new command.
	}
	chats, err := a.inbox.Poll(ctx)
	if err != nil {
		return "Couldn't read your chats: " + problemText(err)
	}
	a.remember(chats)
	in, err := a.understand(ctx, said, chats)
	if err != nil {
		return "Sorry, I couldn't work that out (" + err.Error() + "). Try again."
	}
	switch {
	case in.Action != "send" && in.Action != "check":
		return "I can only send a message to someone you already chat with, or check whether they replied."
	case in.Action == "send" && in.Text == "":
		return "What should the message say? Say the whole command again with the message."
	}
	chat, problem := a.resolve(chats, in.To)
	if problem != "" {
		return problem
	}
	a.last = chat.ID
	switch in.Action {
	case "send":
		a.pending = &pendingSend{chat: chat, text: in.Text}
		return fmt.Sprintf("Send %q to %s? Say yes to send, anything else cancels.", in.Text, a.label(chat))
	default: // "check"
		return a.check(ctx, chat)
	}
}

// check shows what the other side wrote after the user's last message,
// exactly as written. The chat is re-read, which does not mark it seen.
func (a *Assistant) check(ctx context.Context, chat inbox.Thread) string {
	th, err := a.inbox.Read(ctx, chat.ID)
	if err != nil {
		return "Couldn't read the chat with " + a.label(chat) + ": " + problemText(err)
	}
	var replies []string
	for _, m := range th.Messages {
		if m.Direction == ledger.Outbound {
			replies = nil // only what came after the user's last message
			continue
		}
		replies = append(replies, m.Text)
	}
	if len(replies) == 0 {
		return "No reply yet from " + a.label(chat) + "."
	}
	return a.label(chat) + " replied:\n  " + strings.Join(replies, "\n  ")
}

// send carries out a confirmed send.
func (a *Assistant) send(ctx context.Context, p *pendingSend) string {
	// Recorded in the send log, so the chat recognises it as sent by this tool.
	id := newSendID()
	if _, err := a.ledger.BeginUserSend(id, p.chat.ID, p.text); err != nil {
		return "Not sent: " + err.Error()
	}
	if err := a.inbox.Send(ctx, p.chat.ID, p.text); err != nil {
		// It may or may not have gone out: never send it again by itself.
		if mErr := a.ledger.MarkUnclear(id); mErr != nil {
			return "Couldn't record the send: " + mErr.Error()
		}
		if errors.Is(err, inbox.ErrNotSent) {
			return "Not sent: nothing was typed into the chat (" + strings.TrimPrefix(problemText(err), inbox.ErrNotSent.Error()+": ") + "). You can try again."
		}
		if errors.Is(err, inbox.ErrSendUnverified) {
			return "I typed it but couldn't confirm it was sent. Check the chat with " + a.label(p.chat) + " before sending again."
		}
		return "It may not have been sent (" + problemText(err) + "). Check the chat with " + a.label(p.chat) + " before sending again."
	}
	if err := a.ledger.MarkVerified(id); err != nil {
		return "Sent, but couldn't record it: " + err.Error()
	}
	return "Sent to " + a.label(p.chat) + "."
}

// problemText explains an inbox error in plain words.
func problemText(err error) string {
	switch {
	case errors.Is(err, inbox.ErrCheckpoint):
		return "Instagram is showing a security check. Open the bot's Firefox and clear it, then try again."
	case errors.Is(err, inbox.ErrLoggedOut):
		return "Instagram logged the bot out. Run `shifttalk login` again."
	}
	return err.Error()
}

func newSendID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return "voice-" + hex.EncodeToString(b)
}

// label is how a chat is shown and spoken: the person's name, with the
// @username added only if another chat has the same name; just the
// @username if the profile has no name; a group's title.
func (a *Assistant) label(th inbox.Thread) string {
	if th.Group || th.Name == "" {
		return fullLabel(th)
	}
	for _, other := range a.chats {
		if other.ID != th.ID && squash(other.Name) == squash(th.Name) {
			return fullLabel(th)
		}
	}
	return th.Name
}

// fullLabel is the name with the @username, for telling people apart.
func fullLabel(th inbox.Thread) string {
	switch {
	case th.Group:
		return th.Peer
	case th.Name == "":
		return "@" + th.Peer
	}
	return th.Name + " (@" + th.Peer + ")"
}

func isYes(said string) bool {
	switch strings.Trim(strings.ToLower(said), " .!") {
	case "yes", "yeah", "yep", "yup", "ok", "okay", "haan", "send", "send it":
		return true
	}
	return false
}

func isNo(said string) bool {
	switch strings.Trim(strings.ToLower(said), " .!") {
	case "no", "nope", "nah", "cancel", "stop", "don't", "dont", "nahi", "mat bhejo":
		return true
	}
	return false
}

// resolve finds the one chat meant by who. "" means the last chat talked
// about. Otherwise it returns what to tell the user instead.
func (a *Assistant) resolve(chats []inbox.Thread, who string) (inbox.Thread, string) {
	if who == "" {
		for _, th := range chats {
			if a.last != "" && th.ID == a.last {
				return th, ""
			}
		}
		return inbox.Thread{}, "Who do you mean? Say their name."
	}
	q := squash(who)
	if q == "" {
		return inbox.Thread{}, "Who do you mean? Say their name."
	}
	// A chat matches on its username or its person's name. Exact matches
	// beat partial ones.
	var exact, partial []inbox.Thread
	for _, th := range chats {
		peer, name := squash(th.Peer), squash(th.Name)
		switch {
		case peer == q || (name != "" && name == q):
			exact = append(exact, th)
		case strings.Contains(peer, q) || (name != "" && strings.Contains(name, q)):
			partial = append(partial, th)
		}
	}
	found := exact
	if len(found) == 0 {
		found = partial
	}
	switch len(found) {
	case 0:
		return inbox.Thread{}, fmt.Sprintf("I can't find a chat with %q.", who)
	case 1:
		return found[0], ""
	}
	names := make([]string, len(found))
	for i, th := range found {
		names[i] = fullLabel(th)
	}
	return inbox.Thread{}, "Which one: " + strings.Join(names, ", ") + "? Say it again with more of the name or username."
}

// squash lowercases s and keeps only letters and digits, so "Alex K" matches
// alex_k and "alex sharma" matches alex.sharma.
func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Refresh reads the chat list, for NameHints.
func (a *Assistant) Refresh(ctx context.Context) error {
	chats, err := a.inbox.Poll(ctx)
	if err != nil {
		return err
	}
	a.remember(chats)
	return nil
}

// NameHints returns the names in the chat list as last read: the word parts
// of each username and person's name ("21_sam" gives "sam"), for
// hinting speech-to-text.
func (a *Assistant) NameHints() []string { return a.names }

func (a *Assistant) remember(chats []inbox.Thread) {
	a.chats = chats
	seen := map[string]bool{}
	var names []string
	for _, th := range chats {
		words := strings.FieldsFunc(strings.ToLower(th.Peer+" "+th.Name), func(r rune) bool { return !unicode.IsLetter(r) })
		for _, w := range words {
			if len([]rune(w)) > 1 && !seen[w] {
				seen[w] = true
				names = append(names, w)
			}
		}
	}
	a.names = names
}
