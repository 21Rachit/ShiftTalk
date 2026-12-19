package voice

import (
	"reflect"
	"testing"
)

// Answers are turned into something natural to hear: usernames without @, _
// or dots, no list indentation, no symbols.
func TestSpokenText(t *testing.T) {
	cases := map[string]string{
		"@21_sam replied:\n  I am doing fine":                                             "21 sam replied: I am doing fine",
		"@21_sam replied:\n  ok\n  see you at 5":                                          "21 sam replied: ok. see you at 5",
		`Send "How are you brother?" to @21_sam? Say yes to send, anything else cancels.`: `Send "How are you brother?" to 21 sam? Say yes to send, anything else cancels.`,
		"No reply yet from @jo.demo.":                                                     "No reply yet from jo demo.",
		"Which one: @alex_k, @alex.sharma? Say it again with more of the username.":       "Which one: alex k, alex sharma? Say it again with more of the username.",
		"Instagram logged the bot out. Run `shifttalk login` again.":                      "Instagram logged the bot out. Run shifttalk login again.",
	}
	for in, want := range cases {
		if got := spokenText(in); got != want {
			t.Errorf("spokenText(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// A text starting with "-" (a chat named by someone else) must not be read by
// `say` as an option.
func TestSayArgsEndOptions(t *testing.T) {
	got := sayArgs("-o/tmp/x replied: hi")
	want := []string{"--", "-o/tmp/x replied: hi"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sayArgs = %q, want %q", got, want)
	}
}
