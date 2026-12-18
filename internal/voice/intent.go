package voice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"shifttalk/internal/brain"
	"shifttalk/internal/inbox"
)

// intent is what Claude made of one command.
type intent struct {
	Action string `json:"action"` // "send", "check" or "unknown"
	To     string `json:"to"`     // a chat name from the list, else the name as said; "" for she/he/them
	Text   string `json:"text"`   // for send: the message itself
}

const intentSystem = `You turn one voice command into JSON. The user is talking to their own assistant about their Instagram chats.

Answer with exactly one JSON object and nothing else:
{"action": "send" | "check" | "unknown", "to": "<name>", "text": "<message>"}

- "send": the user wants a message sent. "text" is the message exactly as it should be sent, written as the user talking to that person (turn "tell alex I'm late" into "I'm late"; keep their words, fix only obvious speech-to-text slips).
- "check": the user wants to know whether someone replied or what they said.
- "unknown": anything else.
- "to": which chat the user means. Pick it from the chat list, which gives each username and, in brackets, the person's name: copy the username exactly as listed. Speech-to-text often misspells names ("Alexa" for alex_k, "Jordana" for jordan), so pick the listed name that sounds like what was said. If several fit equally, or none does, give the name as the user said it, lowercase. If they used a pronoun (she, he, her, him, them) or no name, use "".
The command may mix Hindi and English.`

// understand asks Claude what the command means. Claude sees the chat names
// (to match misheard names) but never any chat's messages.
func (a *Assistant) understand(ctx context.Context, said string, chats []inbox.Thread) (intent, error) {
	var p strings.Builder
	p.WriteString("Chat list:\n")
	for _, th := range chats {
		if th.Name != "" && !th.Group {
			p.WriteString("- " + th.Peer + " (" + th.Name + ")\n")
		} else {
			p.WriteString("- " + th.Peer + "\n")
		}
	}
	p.WriteString("\nCommand: " + said)
	res, err := a.llm.Complete(ctx, brain.Request{System: intentSystem, Prompt: p.String()})
	if err != nil {
		return intent{}, err
	}
	s := res.Text
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j < i {
		return intent{}, errors.New("no JSON in the answer")
	}
	var in intent
	if err := json.Unmarshal([]byte(s[i:j+1]), &in); err != nil {
		return intent{}, err
	}
	in.To = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.To), "@"))
	in.Text = strings.TrimSpace(in.Text)
	return in, nil
}
