package voice

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"shifttalk/internal/brain"
	"shifttalk/internal/inbox"
	"shifttalk/internal/ledger"
)

// Seam 1: Assistant.Handle. What the user said goes in, what to show them
// comes out. Instagram is the FakeInbox, Claude is scripted, the Ledger is real.

type rig struct {
	in  *inbox.FakeInbox
	llm *brain.ScriptedLLM
	l   *ledger.Ledger
	a   *Assistant
}

func newRig(t *testing.T) *rig {
	t.Helper()
	l, err := ledger.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	r := &rig{in: inbox.NewFake(), llm: &brain.ScriptedLLM{}, l: l}
	r.a = NewAssistant(r.in, r.llm, l)
	return r
}

// say scripts Claude's reading of the next command, then hands the words to
// the Assistant.
func (r *rig) say(t *testing.T, words, intentJSON string) string {
	t.Helper()
	if intentJSON != "" {
		r.llm.Responses = append(r.llm.Responses, intentJSON)
	}
	return r.a.Handle(context.Background(), words)
}

func outbound(th inbox.Thread) []string {
	var out []string
	for _, m := range th.Messages {
		if m.Direction == ledger.Outbound {
			out = append(out, m.Text)
		}
	}
	return out
}

func (r *rig) thread(t *testing.T, id string) inbox.Thread {
	t.Helper()
	th, err := r.in.Read(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func mustContain(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(w)) {
			t.Fatalf("answer %q: want it to contain %q", got, w)
		}
	}
}

// V1: a send is read back first and only goes out after "yes".
func TestSendIsConfirmedBeforeItGoesOut(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")
	r.in.Contact("t2", "jo.demo", "Hi, packages attached")

	got := r.say(t, "hey send a message to alex saying I'll call at 6",
		`{"action":"send","to":"alex","text":"I'll call at 6"}`)
	mustContain(t, got, "@alex_k", "I'll call at 6", "yes")
	if n := len(outbound(r.thread(t, "t1"))); n != 1 {
		t.Fatalf("sent before confirmation: %d outbound messages", n)
	}

	got = r.say(t, "yes", "")
	mustContain(t, got, "sent", "@alex_k")
	if out := outbound(r.thread(t, "t1")); len(out) != 2 || out[1] != "I'll call at 6" {
		t.Fatalf("outbound = %q, want the confirmed text sent once", out)
	}
	if out := outbound(r.thread(t, "t2")); len(out) != 0 {
		t.Fatalf("message went to the wrong chat: %q", out)
	}
	// The send is in the bot's own log, verified.
	if unresolved, _ := r.l.UnresolvedSends(); len(unresolved) != 0 {
		t.Fatalf("send not verified in the ledger: %+v", unresolved)
	}
	if len(r.llm.Requests) != 1 {
		t.Fatalf("\"yes\" must be understood locally; Claude was called %d times", len(r.llm.Requests))
	}
}

// V2: anything but a clear yes cancels the send. A new command in its place
// is carried out instead.
func TestAnythingButYesCancels(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")
	r.in.Outreach("t2", "chris.m", "yo")

	r.say(t, "tell alex I'm late", `{"action":"send","to":"alex","text":"I'm late"}`)
	mustContain(t, r.say(t, "no", ""), "cancel")

	r.say(t, "tell alex I'm late", `{"action":"send","to":"alex","text":"I'm late"}`)
	got := r.say(t, "actually tell chris I'm late", `{"action":"send","to":"chris","text":"I'm late"}`)
	mustContain(t, got, "@chris.m")
	r.say(t, "yes", "")

	if out := outbound(r.thread(t, "t1")); len(out) != 1 {
		t.Fatalf("a cancelled send went out: %q", out)
	}
	if out := outbound(r.thread(t, "t2")); len(out) != 2 || out[1] != "I'm late" {
		t.Fatalf("chris outbound = %q", out)
	}
}

// V3: "did she reply" shows exactly what she sent after the user's last
// message, and her messages never go to Claude.
func TestCheckShowsOnlyRepliesSinceYourLastMessage(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "are you free sunday?")
	r.in.Contact("t1", "alex_k", "old reply, already seen")
	r.in.You("t1", "what time works?")

	got := r.say(t, "did alex reply", `{"action":"check","to":"alex"}`)
	mustContain(t, got, "no reply yet", "@alex_k")

	r.in.Contact("t1", "alex_k", "5 pm works")
	r.in.Attachment("t1", "alex_k", "photo")
	got = r.say(t, "did alex reply", `{"action":"check","to":"alex"}`)
	mustContain(t, got, "@alex_k", "5 pm works", "[photo]")
	if strings.Contains(got, "old reply") {
		t.Fatalf("showed a message from before the user's last one: %q", got)
	}
	for _, req := range r.llm.Requests {
		if strings.Contains(req.Prompt+req.System, "5 pm works") {
			t.Fatal("her message was sent to Claude")
		}
	}
}

// V4: "she"/"her" means the last person talked about; with nobody yet, it
// asks who instead of guessing.
func TestPronounMeansTheLastPersonTalkedAbout(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")
	r.in.Outreach("t2", "chris.m", "yo")

	got := r.say(t, "did she reply", `{"action":"check","to":""}`)
	mustContain(t, got, "who")
	if strings.Contains(got, "@") {
		t.Fatalf("guessed a person: %q", got)
	}

	r.say(t, "tell alex I'm on my way", `{"action":"send","to":"alex","text":"I'm on my way"}`)
	r.say(t, "yes", "")
	r.in.Contact("t2", "chris.m", "where are you")
	r.in.Contact("t1", "alex_k", "ok see you")

	got = r.say(t, "did she reply anything", `{"action":"check","to":""}`)
	mustContain(t, got, "@alex_k", "ok see you")
	if strings.Contains(got, "chris") {
		t.Fatalf("answered about the wrong person: %q", got)
	}
}

// V5: a name matching no chat or several chats is asked about, never guessed.
func TestUnknownOrAmbiguousNamesAreAskedAbout(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")
	r.in.Outreach("t2", "alex.sharma", "hello")
	r.in.Outreach("t3", "chris.m", "yo")
	r.in.Outreach("t4", "jordan", "hi")
	r.in.Outreach("t5", "jordan_demo", "hi")

	got := r.say(t, "tell alex hi", `{"action":"send","to":"alex","text":"hi"}`)
	mustContain(t, got, "@alex_k", "@alex.sharma")
	r.say(t, "yes", "")
	if out := outbound(r.thread(t, "t1")); len(out) != 1 {
		t.Fatalf("sent to a guessed alex: %q", out)
	}
	if out := outbound(r.thread(t, "t2")); len(out) != 1 {
		t.Fatalf("sent to a guessed alex: %q", out)
	}

	mustContain(t, r.say(t, "tell palex hi", `{"action":"send","to":"palex","text":"hi"}`), "can't find", "palex")

	// Speech puts spaces where usernames have _ or .; an exact username wins.
	mustContain(t, r.say(t, "tell alex k hi", `{"action":"send","to":"alex k","text":"hi"}`), "@alex_k")
	r.say(t, "no", "")
	mustContain(t, r.say(t, "tell jordan hi", `{"action":"send","to":"jordan","text":"hi"}`), `to @jordan?`)
}

// V6: a send that can't be confirmed is reported honestly and left unclear in
// the send log (never retried); Instagram blocking the bot is said plainly.
func TestFailedSendsAreReportedNotRetried(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")

	r.say(t, "tell alex hi", `{"action":"send","to":"alex","text":"hi"}`)
	r.in.NextSendUnverified(false)
	got := r.say(t, "yes", "")
	mustContain(t, got, "couldn't confirm", "check the chat")
	if strings.Contains(strings.ToLower(got), "sent to") {
		t.Fatalf("claimed success: %q", got)
	}
	unresolved, _ := r.l.UnresolvedSends()
	if len(unresolved) != 1 || unresolved[0].State != ledger.SendUnclear {
		t.Fatalf("want one unclear send, got %+v", unresolved)
	}
	if out := outbound(r.thread(t, "t1")); len(out) != 1 {
		t.Fatalf("send was retried: %q", out)
	}

	r.in.Break(inbox.ErrCheckpoint)
	mustContain(t, r.say(t, "did she reply", `{"action":"check","to":""}`), "instagram", "security check")
}

// V7: when Claude's answer is unusable, or the command isn't one it can do,
// nothing happens and the user is told.
func TestUnclearCommandsDoNothing(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "hey")

	cases := []struct{ said, model, want string }{
		{"blah", `I think you want to send something`, "couldn't work that out"},
		{"what's the weather", `{"action":"unknown","to":"","text":""}`, "can"},
		{"message alex", `{"action":"send","to":"alex","text":""}`, "what should"},
		{"order pizza for alex", `{"action":"order","to":"alex"}`, "can"},
	}
	for _, c := range cases {
		got := r.say(t, c.said, c.model)
		mustContain(t, got, c.want)
		if got2 := r.say(t, "yes", ""); strings.Contains(strings.ToLower(got2), "sent to") {
			t.Fatalf("%q then yes: sent something (%q)", c.said, got2)
		}
		r.llm.Responses = nil // the "yes" above may have been read as a new command
	}
	if out := outbound(r.thread(t, "t1")); len(out) != 1 {
		t.Fatalf("something was sent: %q", out)
	}
}

// V9: speech-to-text spells names its own way ("Alexa" for alex_k). Claude is
// shown the chat names (never their messages) to pick the right one, and a
// name it makes up still has to match a real chat.
func TestMisheardNamesArePickedFromTheChatList(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "alex_k", "secret plans for sunday")
	r.in.Outreach("t2", "chris.m", "yo")

	got := r.say(t, "send a message to Alexa saying hi", `{"action":"send","to":"alex_k","text":"hi"}`)
	mustContain(t, got, "@alex_k")
	req := r.llm.Requests[len(r.llm.Requests)-1]
	if !strings.Contains(req.Prompt, "alex_k") || !strings.Contains(req.Prompt, "chris.m") {
		t.Fatalf("Claude wasn't shown the chat names: %q", req.Prompt)
	}
	if strings.Contains(req.Prompt+req.System, "secret plans") {
		t.Fatal("a chat's messages were sent to Claude")
	}
	r.say(t, "no", "")

	mustContain(t, r.say(t, "tell palex hi", `{"action":"send","to":"palex_x","text":"hi"}`), "can't find")
}

// V10: the names to hint Whisper with come from the chat list as last seen:
// the word parts of each username, without digits or single letters.
func TestNameHintsComeFromTheChatList(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "21_sam", "hey")
	r.in.Outreach("t2", "alex_k", "hi")
	r.in.Outreach("t3", "jo.demo", "hello")
	if got := r.a.NameHints(); len(got) != 0 {
		t.Fatalf("hints before reading the chats: %q", got)
	}
	if err := r.a.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.a.NameHints(), ",")
	if got != "sam,alex,jo,demo" {
		t.Fatalf("hints = %q", got)
	}
}

// V11: a send that failed before anything was typed is reported as certainly
// not sent, with the reason, and is safe to say again.
func TestSendThatNeverStartedSaysNotSent(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "21_sam", "hey")

	r.say(t, "tell sam how are you brother", `{"action":"send","to":"21_sam","text":"How are you brother?"}`)
	r.in.NextSendFails(fmt.Errorf("%w: click message box: timeout", inbox.ErrNotSent))
	got := r.say(t, "yes", "")
	mustContain(t, got, "not sent", "click message box", "try again")
	if strings.Contains(strings.ToLower(got), "may") {
		t.Fatalf("hedged although nothing was typed: %q", got)
	}

	r.say(t, "tell sam how are you brother", `{"action":"send","to":"21_sam","text":"How are you brother?"}`)
	mustContain(t, r.say(t, "yes", ""), "sent to @21_sam")
	if out := outbound(r.thread(t, "t1")); len(out) != 2 {
		t.Fatalf("outbound = %q, want the retry sent once", out)
	}
}

// V12: people are called by their name. The @username is added only where
// the name alone could mean more than one chat, and is used when there is
// no name. Saying the full name finds them too.
func TestPeopleAreCalledByName(t *testing.T) {
	r := newRig(t)
	r.in.Outreach("t1", "21_sam", "hey")
	r.in.SetName("t1", "Sam Taylor")
	r.in.Outreach("t2", "alex_k", "hi")
	r.in.SetName("t2", "Alex Kapoor")
	r.in.Outreach("t3", "alex.sharma", "hello")
	r.in.SetName("t3", "Alex Sharma")
	r.in.Outreach("t4", "jordan.p", "yo")
	r.in.SetName("t4", "Jordan")
	r.in.Outreach("t5", "jordan.k", "yo")
	r.in.SetName("t5", "Jordan")
	r.in.Outreach("t6", "jo.demo", "hi") // no name on the profile

	got := r.say(t, "send a message to Sam Taylor saying how are you brother",
		`{"action":"send","to":"sam taylor","text":"How are you brother?"}`)
	mustContain(t, got, "to Sam Taylor?")
	if strings.Contains(got, "@") {
		t.Fatalf("handle shown although the name is clear: %q", got)
	}
	if req := r.llm.Requests[len(r.llm.Requests)-1]; !strings.Contains(req.Prompt, "21_sam (Sam Taylor)") {
		t.Fatalf("Claude wasn't shown the names: %q", req.Prompt)
	}
	mustContain(t, r.say(t, "yes", ""), "Sent to Sam Taylor.")

	r.in.Contact("t1", "21_sam", "I am doing fine")
	mustContain(t, r.say(t, "did he reply", `{"action":"check","to":""}`), "Sam Taylor replied:", "I am doing fine")

	got = r.say(t, "tell alex hi", `{"action":"send","to":"alex","text":"hi"}`)
	mustContain(t, got, "Alex Kapoor (@alex_k)", "Alex Sharma (@alex.sharma)")

	// Two people with the same name: the handle tells them apart.
	mustContain(t, r.say(t, "tell jordan p hi", `{"action":"send","to":"jordan.p","text":"hi"}`), "to Jordan (@jordan.p)?")
	r.say(t, "no", "")
	mustContain(t, r.say(t, "tell jo demo hi", `{"action":"send","to":"jo.demo","text":"hi"}`), "to @jo.demo?")
	r.say(t, "no", "")

	// Whisper is hinted with names as well as usernames.
	hints := strings.Join(r.a.NameHints(), ",")
	if !strings.Contains(hints, "taylor") || !strings.Contains(hints, "kapoor") {
		t.Fatalf("hints = %q, want the names' words too", hints)
	}
}
