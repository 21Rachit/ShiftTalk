package brain

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeClaude writes a stand-in for the claude program. It records its
// arguments (NUL-separated), stdin and working folder into dir, sleeps for
// $FAKE_SLEEP if set, prints dir/out and exits with $FAKE_EXIT.
func fakeClaude(t *testing.T, out string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "claude")
	script := `#!/bin/sh
printf '%s\0' "$@" > "$FAKE_DIR/args"
cat > "$FAKE_DIR/stdin"
pwd > "$FAKE_DIR/cwd"
if [ -n "$FAKE_SLEEP" ]; then sleep "$FAKE_SLEEP"; fi
cat "$FAKE_DIR/out"
exit ${FAKE_EXIT:-0}
`
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "out"), []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DIR", dir)
	return bin, dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const okOutput = `{"type":"result","subtype":"success","is_error":false,"result":"{\"action\":\"reply\"}",
"total_cost_usd":0.0042,"usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000,"output_tokens":25}}`

// C1: the CLI runs with every way to act switched off, the system prompt as a
// flag, the chat on stdin, in an empty folder; a success returns the text.
func TestClaudeCLIRunsWithToolsOffAndReturnsText(t *testing.T) {
	bin, dir := fakeClaude(t, okOutput)
	c, err := NewClaudeCLI(bin, "claude-sonnet-5-5", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	res, err := c.Complete(context.Background(), Request{System: "RULES", Prompt: "<chat>\nhi\n</chat>"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != `{"action":"reply"}` || res.Model != "claude-sonnet-5-5" {
		t.Errorf("result = %+v", res)
	}
	if res.InputTokens != 1110 || res.OutputTokens != 25 || res.CostUSD != 0.0042 {
		t.Errorf("usage = in %d out %d cost %v, want 1110/25/0.0042", res.InputTokens, res.OutputTokens, res.CostUSD)
	}

	args := strings.Split(strings.TrimSuffix(readFile(t, filepath.Join(dir, "args")), "\x00"), "\x00")
	flag := func(name string) (string, bool) {
		i := slices.Index(args, name)
		if i < 0 || i+1 >= len(args) {
			return "", false
		}
		return args[i+1], true
	}
	for name, want := range map[string]string{
		"--output-format":   "json",
		"--model":           "claude-sonnet-5-5",
		"--system-prompt":   "RULES",
		"--tools":           "",
		"--setting-sources": "",
	} {
		if got, ok := flag(name); !ok || got != want {
			t.Errorf("%s = %q (present %v), want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"-p", "--strict-mcp-config", "--no-session-persistence"} {
		if !slices.Contains(args, name) {
			t.Errorf("missing %s", name)
		}
	}
	if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "hi") }) {
		t.Error("the chat must go on stdin, never as an argument")
	}
	if got := readFile(t, filepath.Join(dir, "stdin")); got != "<chat>\nhi\n</chat>" {
		t.Errorf("stdin = %q", got)
	}

	cwd := strings.TrimSpace(readFile(t, filepath.Join(dir, "cwd")))
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 || cwd == dir {
		t.Errorf("must run in an empty folder; ran in %s with %d entries", cwd, len(entries))
	}
}

// C2: every kind of failure is an error, so nothing is sent.
func TestClaudeCLIFailuresAreErrors(t *testing.T) {
	cases := []struct {
		name, out, exit, want string
	}{
		{"is_error", `{"subtype":"success","is_error":true,"result":"Credit balance too low"}`, "1", "Credit balance too low"},
		{"not success", `{"subtype":"error_max_turns","is_error":false,"result":""}`, "0", "error"},
		{"not json", "Please log in", "1", "failed"},
		{"empty answer", `{"subtype":"success","is_error":false,"result":"  "}`, "0", "empty"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin, _ := fakeClaude(t, c.out)
			t.Setenv("FAKE_EXIT", c.exit)
			cli, err := NewClaudeCLI(bin, "claude-sonnet-5-5", 10*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			_, err = cli.Complete(context.Background(), Request{System: "s", Prompt: "p"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// C3: a call that takes too long is stopped.
func TestClaudeCLITimesOut(t *testing.T) {
	bin, _ := fakeClaude(t, okOutput)
	t.Setenv("FAKE_SLEEP", "5")
	cli, err := NewClaudeCLI(bin, "claude-sonnet-5-5", 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = cli.Complete(context.Background(), Request{System: "s", Prompt: "p"})
	if err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("err = %v, want a timeout", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("took %s; the timeout must stop the call promptly", time.Since(start))
	}
}

func TestNewClaudeCLIRejectsMissingProgram(t *testing.T) {
	if _, err := NewClaudeCLI("/nope/claude", "claude-sonnet-5-5", time.Second); err == nil {
		t.Error("want an error for a missing claude program")
	}
}
