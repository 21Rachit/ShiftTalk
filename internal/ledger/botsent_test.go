package ledger

import "testing"

func TestOutboundMessageMatchingABotSendIsTheBotsOtherwiseTheUsers(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)
	origin := get[Origin](t)

	b(l.RecordMessage(Message{ID: "m1", ThreadID: "t1", Direction: Inbound, Text: "Hi?", TS: 1}))
	b(l.BeginSend("s1", "t1", "See you Friday!", "m1"))

	b(l.RecordMessage(Message{ID: "o1", ThreadID: "t1", Direction: Outbound, Text: "See you Friday!", TS: 2}))
	b(l.RecordMessage(Message{ID: "o2", ThreadID: "t1", Direction: Outbound, Text: "I'll call you tonight", TS: 3}))

	if got := origin(l.Origin("m1")); got != FromContact {
		t.Errorf("inbound message origin = %q, want %q", got, FromContact)
	}
	if got := origin(l.Origin("o1")); got != FromBot {
		t.Errorf("message matching the bot's send: origin = %q, want %q", got, FromBot)
	}
	if got := origin(l.Origin("o2")); got != FromUser {
		t.Errorf("message with no matching send: origin = %q, want %q", got, FromUser)
	}
}

func TestEachBotSendAccountsForOnlyOneMessageInItsOwnChat(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)
	origin := get[Origin](t)

	b(l.BeginSend("s1", "t1", "Thanks!"))

	b(l.RecordMessage(Message{ID: "o1", ThreadID: "t1", Direction: Outbound, Text: "Thanks!", TS: 1}))
	// The user types the same words themselves a minute later...
	b(l.RecordMessage(Message{ID: "o2", ThreadID: "t1", Direction: Outbound, Text: "Thanks!", TS: 2}))
	// ...and in a different chat.
	b(l.RecordMessage(Message{ID: "o3", ThreadID: "t2", Direction: Outbound, Text: "Thanks!", TS: 3}))

	if got := origin(l.Origin("o1")); got != FromBot {
		t.Errorf("o1 origin = %q, want bot", got)
	}
	if got := origin(l.Origin("o2")); got != FromUser {
		t.Errorf("same text again: origin = %q, want user (s1 is already used up)", got)
	}
	if got := origin(l.Origin("o3")); got != FromUser {
		t.Errorf("same text in another chat: origin = %q, want user", got)
	}
}

func TestSeeingTheBotsMessageInTheChatVerifiesItsSend(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)

	b(l.BeginSend("s1", "t1", "See you Friday!")) // crashed before confirming
	b(l.BeginSend("s2", "t2", "Sounds good!"))
	must(t, l.MarkUnclear("s2")) // restart couldn't tell

	b(l.RecordMessage(Message{ID: "o1", ThreadID: "t1", Direction: Outbound, Text: "See you Friday!", TS: 1}))
	b(l.RecordMessage(Message{ID: "o2", ThreadID: "t2", Direction: Outbound, Text: "Sounds good!", TS: 2}))

	if got := get[[]Send](t)(l.UnresolvedSends()); len(got) != 0 {
		t.Errorf("sends seen in their chats should be verified, still unresolved: %v", sendIDs(got))
	}
}

func TestMatchingIgnoresWhitespaceDifferencesButNothingElse(t *testing.T) {
	l := newMemLedger(t)
	b := get[bool](t)
	origin := get[Origin](t)

	b(l.BeginSend("s1", "t1", "Hi!\n\nWe're free   on Friday 😊 "))
	b(l.BeginSend("s2", "t2", "Sounds good"))

	b(l.RecordMessage(Message{ID: "o1", ThreadID: "t1", Direction: Outbound, Text: "Hi! We're free on Friday 😊", TS: 1}))
	b(l.RecordMessage(Message{ID: "o2", ThreadID: "t2", Direction: Outbound, Text: "sounds good", TS: 2}))

	if got := origin(l.Origin("o1")); got != FromBot {
		t.Errorf("whitespace-only difference: origin = %q, want bot", got)
	}
	if got := origin(l.Origin("o2")); got != FromUser {
		t.Errorf("case difference: origin = %q, want user (when unsure, it's the user's)", got)
	}
}
