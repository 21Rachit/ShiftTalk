package inbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"shifttalk/internal/ledger"
)

// Reading Instagram's own inbox data: the response to PolarisDirectInboxQuery,
// which the Instagram website loads whenever its DM inbox page opens.
// FirefoxInbox captures that response from the page (it never calls
// Instagram's API itself); this file turns it into Threads.
//
// Instagram doesn't document this data. The shape was confirmed against the
// real response on 2026-12-18. Anything unrecognised is ErrChanged, which
// stops the bot.

// ErrChanged means Instagram's page or data no longer looks the way the bot
// expects. The bot must stop: guessing could mean missing or misreading
// messages.
var ErrChanged = errors.New("inbox: instagram changed its page; the bot needs updating")

// inboxQuery is the website's name for the query that loads the DM inbox.
const inboxQuery = "PolarisDirectInboxQuery"

type igThread struct {
	ThreadKey   string `json:"thread_key"` // the id in the chat's URL
	ThreadTitle string `json:"thread_title"`
	IsGroup     bool   `json:"is_group"`
	Viewer      struct {
		Fbid string `json:"interop_messaging_user_fbid"`
	} `json:"viewer"`
	Users []struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
	} `json:"users"`
	Messages struct {
		Edges []struct {
			Node igMessage `json:"node"`
		} `json:"edges"`
	} `json:"slide_messages"`
}

type igMessage struct {
	ID          string `json:"id"`
	SenderFbid  string `json:"sender_fbid"`
	TimestampMS string `json:"timestamp_ms"`
	ContentType string `json:"content_type"`
	TextBody    string `json:"text_body"`
}

type igThreadList struct {
	Edges []struct {
		Node struct {
			Thread *igThread `json:"as_ig_direct_thread"`
		} `json:"node"`
	} `json:"edges"`
}

// parseInbox reads the inbox response: every chat in it, with its latest
// messages (Instagram sends the last few per chat), oldest first.
func parseInbox(body []byte) ([]Thread, error) {
	var resp struct {
		Data *struct {
			Mailbox *struct {
				ByFolder       *igThreadList `json:"threads_by_folder"`
				BySystemFolder *igThreadList `json:"threads_by_system_folder_and_ig_inbox_folder"`
			} `json:"get_slide_mailbox_for_iris_subscription"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: inbox data is not JSON: %v", ErrChanged, err)
	}
	if resp.Data == nil || resp.Data.Mailbox == nil {
		return nil, fmt.Errorf("%w: inbox data has no mailbox", ErrChanged)
	}
	box := resp.Data.Mailbox
	if box.ByFolder == nil && box.BySystemFolder == nil {
		return nil, fmt.Errorf("%w: inbox data has no chat list", ErrChanged)
	}

	// A chat can appear in both lists; keep its first appearance, but take
	// messages from whichever copy has them.
	var threads []Thread
	index := map[string]int{}
	for _, list := range []*igThreadList{box.ByFolder, box.BySystemFolder} {
		if list == nil {
			continue
		}
		for _, e := range list.Edges {
			if e.Node.Thread == nil {
				continue // not a DM chat
			}
			th, err := toThread(*e.Node.Thread)
			if err != nil {
				return nil, err
			}
			if i, seen := index[th.ID]; seen {
				if len(threads[i].Messages) == 0 {
					threads[i] = th
				}
				continue
			}
			index[th.ID] = len(threads)
			threads = append(threads, th)
		}
	}
	return threads, nil
}

func toThread(raw igThread) (Thread, error) {
	if raw.ThreadKey == "" {
		return Thread{}, fmt.Errorf("%w: a chat has no id", ErrChanged)
	}
	if raw.Viewer.Fbid == "" {
		// Without knowing which account is ours, every message would look
		// inbound and the bot would answer its own messages.
		return Thread{}, fmt.Errorf("%w: chat %s does not say who the viewer is", ErrChanged, raw.ThreadKey)
	}
	th := Thread{ID: raw.ThreadKey, Group: raw.IsGroup || len(raw.Users) > 1}
	switch {
	case th.Group:
		th.Peer, th.Name = raw.ThreadTitle, raw.ThreadTitle
	case len(raw.Users) == 1:
		th.Peer, th.Name = raw.Users[0].Username, strings.TrimSpace(raw.Users[0].FullName)
	}

	edges := slices.Clone(raw.Messages.Edges)
	slices.Reverse(edges) // Instagram lists newest first
	for _, e := range edges {
		it := e.Node
		if it.ID == "" {
			return Thread{}, fmt.Errorf("%w: a message in chat %s has no id", ErrChanged, raw.ThreadKey)
		}
		ts, err := strconv.ParseInt(it.TimestampMS, 10, 64)
		if err != nil {
			return Thread{}, fmt.Errorf("%w: message %s has timestamp %q", ErrChanged, it.ID, it.TimestampMS)
		}
		m := ledger.Message{ID: it.ID, ThreadID: th.ID, Direction: ledger.Inbound, TS: ts}
		if it.SenderFbid == raw.Viewer.Fbid {
			m.Direction = ledger.Outbound
		}
		m.Text = it.TextBody
		if kind := messageKind(it); kind != "" {
			m.Text = strings.TrimSpace("[" + kind + "] " + it.TextBody)
			if th.Attachments == nil {
				th.Attachments = map[string]string{}
			}
			th.Attachments[m.ID] = kind
		}
		th.Messages = append(th.Messages, m)
	}
	return th, nil
}

// messageKind is "" for a plain text message, otherwise the kind of
// attachment. Unknown kinds keep Instagram's name, so new features are held
// for the user rather than silently dropped.
func messageKind(it igMessage) string {
	ct := it.ContentType
	switch {
	case ct == "TEXT":
		if strings.TrimSpace(it.TextBody) == "" {
			return "empty"
		}
		return ""
	case ct == "":
		return "unknown"
	case strings.Contains(ct, "SHARE") || strings.Contains(ct, "XMA"):
		return "share"
	case strings.Contains(ct, "AUDIO") || strings.Contains(ct, "VOICE"):
		return "voice"
	case strings.Contains(ct, "IMAGE") || strings.Contains(ct, "PHOTO"):
		return "photo"
	case strings.Contains(ct, "VIDEO"):
		return "video"
	case strings.Contains(ct, "STICKER"):
		return "sticker"
	}
	return strings.ToLower(ct)
}

// locationError tells whether a page URL is a checkpoint or login screen.
func locationError(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	p := u.Path
	switch {
	case strings.HasPrefix(p, "/challenge"), strings.HasPrefix(p, "/accounts/suspended"),
		strings.HasPrefix(p, "/accounts/disabled"), strings.HasPrefix(p, "/checkpoint"):
		return ErrCheckpoint
	case strings.HasPrefix(p, "/accounts/login"):
		return ErrLoggedOut
	}
	return nil
}
