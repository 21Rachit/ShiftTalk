package inbox

import (
	"errors"
	"reflect"
	"testing"

	"shifttalk/internal/ledger"
)

// Seam 1: turning the inbox data Instagram's web page loads for itself (the
// PolarisDirectInboxQuery response) into Threads. The sample's shape was
// taken from the real response on 2026-12-18 (field names and types only).

const inboxSample = `{"data": {"get_slide_mailbox_for_iris_subscription": {
  "threads_by_folder": {"edges": [
    {"node": {"as_ig_direct_thread": {
      "thread_key": "111222333444555", "thread_title": "Alex Demo", "is_group": false,
      "viewer": {"id": "100", "interop_messaging_user_fbid": "17800000000000100"},
      "users": [{"id": "201", "username": "alex.demo", "full_name": "Alex Morgan", "interop_messaging_user_fbid": "17800000000000201"}],
      "slide_messages": {"edges": [
        {"node": {"id": "mid.$4", "sender_fbid": "17800000000000100", "timestamp_ms": "1734500004000", "content_type": "TEXT", "text_body": "Thank you!", "igd_snippet": "You: Thank you!"}},
        {"node": {"id": "mid.$3", "sender_fbid": "17800000000000201", "timestamp_ms": "1734500003000", "content_type": "INSTAGRAM_GENERIC_MESSAGE_XMA", "text_body": "", "igd_snippet": "Alex sent an attachment."}},
        {"node": {"id": "mid.$2", "sender_fbid": "17800000000000201", "timestamp_ms": "1734500002000", "content_type": "MESSAGE_INLINE_SHARE", "text_body": "this style?", "igd_snippet": "Alex shared a reel"}},
        {"node": {"id": "mid.$1", "sender_fbid": "17800000000000201", "timestamp_ms": "1734500001000", "content_type": "TEXT", "text_body": "How are you? <b>hi</b>"}}
      ]}
    }}}
  ]},
  "threads_by_system_folder_and_ig_inbox_folder": {"edges": [
    {"node": {"as_ig_direct_thread": {
      "thread_key": "111222333444555", "thread_title": "Alex Demo", "is_group": false,
      "viewer": {"id": "100", "interop_messaging_user_fbid": "17800000000000100"},
      "users": [{"id": "201", "username": "alex.demo", "interop_messaging_user_fbid": "17800000000000201"}],
      "slide_messages": {"edges": []}
    }}},
    {"node": {"as_ig_direct_thread": {
      "thread_key": "99988877766655544", "thread_title": "Weekend plans", "is_group": true,
      "viewer": {"id": "100", "interop_messaging_user_fbid": "17800000000000100"},
      "users": [{"id": "202", "username": "sam.demo", "interop_messaging_user_fbid": "17800000000000202"},
                {"id": "203", "username": "pat.demo", "interop_messaging_user_fbid": "17800000000000203"}],
      "slide_messages": {"edges": [
        {"node": {"id": "mid.$g1", "sender_fbid": "17800000000000202", "timestamp_ms": "1734500005000", "content_type": "TEXT", "text_body": "hello all"}}
      ]}
    }}}
  ]}
}}, "extensions": {"is_final": true}}`

func TestInboxDataBecomesThreadsOldestFirst(t *testing.T) {
	threads, err := parseInbox([]byte(inboxSample))
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 2 {
		t.Fatalf("got %d threads, want 2 (the same chat in two lists counts once)", len(threads))
	}

	alex := threads[0]
	const t1 = "111222333444555"
	if alex.ID != t1 || alex.Peer != "alex.demo" || alex.Group {
		t.Errorf("thread = %q %q group=%v, want the 1:1 chat with alex.demo", alex.ID, alex.Peer, alex.Group)
	}
	if alex.Name != "Alex Morgan" {
		t.Errorf("name = %q, want the person's full name", alex.Name)
	}
	want := []ledger.Message{
		{ID: "mid.$1", ThreadID: t1, Direction: ledger.Inbound, Text: "How are you? <b>hi</b>", TS: 1734500001000},
		{ID: "mid.$2", ThreadID: t1, Direction: ledger.Inbound, Text: "[share] this style?", TS: 1734500002000},
		{ID: "mid.$3", ThreadID: t1, Direction: ledger.Inbound, Text: "[share]", TS: 1734500003000},
		{ID: "mid.$4", ThreadID: t1, Direction: ledger.Outbound, Text: "Thank you!", TS: 1734500004000},
	}
	if !reflect.DeepEqual(alex.Messages, want) {
		t.Errorf("messages =\n%+v\nwant (oldest first, yours marked outbound)\n%+v", alex.Messages, want)
	}
	if !reflect.DeepEqual(alex.Attachments, map[string]string{"mid.$2": "share", "mid.$3": "share"}) {
		t.Errorf("attachments = %v, want both shares flagged", alex.Attachments)
	}

	group := threads[1]
	if !group.Group || group.Peer != "Weekend plans" || group.Name != "Weekend plans" || len(group.Messages) != 1 {
		t.Errorf("group = %+v, want the group named by its title", group)
	}
}

// Every non-text message is flagged, including kinds Instagram adds later:
// they are not guessed.
func TestNonTextMessagesAreFlaggedNeverDropped(t *testing.T) {
	kinds := map[string]string{
		`"content_type": "TEXT", "text_body": ""`:                          "empty",
		`"content_type": "MESSAGE_INLINE_SHARE", "text_body": ""`:          "share",
		`"content_type": "INSTAGRAM_GENERIC_MESSAGE_XMA", "text_body": ""`: "share",
		`"content_type": "AUDIO_CLIP", "text_body": ""`:                    "voice",
		`"content_type": "IMAGE", "text_body": ""`:                         "photo",
		`"content_type": "VIDEO", "text_body": ""`:                         "video",
		`"content_type": "STICKER", "text_body": ""`:                       "sticker",
		`"content_type": "HOLOGRAM_CALL", "text_body": ""`:                 "hologram_call",
		`"text_body": "x"`: "unknown",
	}
	for item, kind := range kinds {
		body := `{"data": {"get_slide_mailbox_for_iris_subscription": {"threads_by_folder": {"edges": [{"node": {"as_ig_direct_thread": {
		  "thread_key": "t", "viewer": {"interop_messaging_user_fbid": "1"}, "users": [{"username": "p", "interop_messaging_user_fbid": "2"}],
		  "slide_messages": {"edges": [{"node": {"id": "x", "sender_fbid": "2", "timestamp_ms": "5", ` + item + `}}]}}}}]}}}}`
		threads, err := parseInbox([]byte(body))
		if err != nil {
			t.Fatalf("%s: %v", item, err)
		}
		th := threads[0]
		if len(th.Messages) != 1 || th.Attachments["x"] != kind || th.Messages[0].Text[:len(kind)+2] != "["+kind+"]" {
			t.Errorf("%s: messages %+v attachments %v, want flagged %q", item, th.Messages, th.Attachments, kind)
		}
	}
}

// If Instagram changes its data, the bot stops instead of guessing (or
// silently seeing an empty inbox).
func TestUnrecognisedDataIsReportedAsAChange(t *testing.T) {
	thread := func(fields string) string {
		return `{"data": {"get_slide_mailbox_for_iris_subscription": {"threads_by_folder": {"edges": [{"node": {"as_ig_direct_thread": {` + fields + `}}}]}}}}`
	}
	for name, body := range map[string]string{
		"html page":       `<!DOCTYPE html><html>…</html>`,
		"graphql error":   `{"errors": [{"message": "something"}], "data": null}`,
		"no mailbox":      `{"data": {}}`,
		"no thread lists": `{"data": {"get_slide_mailbox_for_iris_subscription": {}}}`,
		"no chat id":      thread(`"viewer": {"interop_messaging_user_fbid": "1"}, "users": [], "slide_messages": {"edges": []}`),
		"no viewer":       thread(`"thread_key": "t", "users": [], "slide_messages": {"edges": []}`),
		"message no id":   thread(`"thread_key": "t", "viewer": {"interop_messaging_user_fbid": "1"}, "users": [], "slide_messages": {"edges": [{"node": {"sender_fbid": "2", "content_type": "TEXT", "text_body": "x", "timestamp_ms": "1"}}]}`),
		"bad timestamp":   thread(`"thread_key": "t", "viewer": {"interop_messaging_user_fbid": "1"}, "users": [], "slide_messages": {"edges": [{"node": {"id": "m", "sender_fbid": "2", "content_type": "TEXT", "text_body": "x", "timestamp_ms": "soon"}}]}`),
	} {
		if _, err := parseInbox([]byte(body)); !errors.Is(err, ErrChanged) {
			t.Errorf("%s: err = %v, want ErrChanged", name, err)
		}
	}
}

// The page itself can be sitting on a checkpoint or login screen.
func TestPageLocationIsClassified(t *testing.T) {
	for url, want := range map[string]error{
		"https://www.instagram.com/challenge/action/":   ErrCheckpoint,
		"https://www.instagram.com/accounts/suspended/": ErrCheckpoint,
		"https://www.instagram.com/accounts/login/":     ErrLoggedOut,
		"https://www.instagram.com/direct/inbox/":       nil,
		"https://www.instagram.com/direct/t/123/":       nil,
	} {
		if err := locationError(url); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("%s: err = %v, want %v", url, err, want)
		}
	}
}
