package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// ClaudeCLI is the real LLM. It runs the Claude Code CLI in headless mode
// ("claude -p"), using the login Claude Code already has on this machine, so
// no API key is needed.
type ClaudeCLI struct {
	bin     string        // path to the claude program
	model   string        // e.g. "claude-sonnet-5-5"
	timeout time.Duration // a call that takes longer is stopped
	workDir string        // an empty folder the CLI runs in
}

var _ LLM = (*ClaudeCLI)(nil)

// NewClaudeCLI checks that the claude program can be found and makes the
// empty folder it will run in.
func NewClaudeCLI(bin, model string, timeout time.Duration) (*ClaudeCLI, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("claude CLI not found (%q): %w", bin, err)
	}
	dir, err := os.MkdirTemp("", "autoreply-claude-")
	if err != nil {
		return nil, fmt.Errorf("make work dir: %w", err)
	}
	return &ClaudeCLI{bin: path, model: model, timeout: timeout, workDir: dir}, nil
}

// cliOutput is the part of "claude -p --output-format json" output we use.
type cliOutput struct {
	Subtype      string  `json:"subtype"` // "success" when it worked
	IsError      bool    `json:"is_error"`
	Result       string  `json:"result"` // the answer text
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		InputTokens  int `json:"input_tokens"`
		CacheWrite   int `json:"cache_creation_input_tokens"`
		CacheRead    int `json:"cache_read_input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (c *ClaudeCLI) Complete(ctx context.Context, req Request) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	// Safety: the prompt holds the chat list, whose usernames, display names
	// and group titles are chosen by other people and may try to give Claude
	// orders (prompt injection). Claude Code can normally run commands and
	// edit files, so every way to act is switched off: it can only write text
	// back. The caller then checks that text, and nothing is sent until the
	// user confirms it.
	cmd := exec.CommandContext(ctx, c.bin,
		// headless: answer once and exit, printing one JSON object
		"-p", "--output-format", "json",
		"--model", c.model,
		// replaces Claude Code's own coding-assistant prompt
		"--system-prompt", req.System,
		// no tools at all: no shell, no file edits, no web
		"--tools", "",
		// no MCP servers, and ignore settings files (hooks, permissions, plugins)
		"--strict-mcp-config", "--setting-sources", "",
		// don't save this as a session on disk (chats stay out of ~/.claude)
		"--no-session-persistence",
	)
	cmd.Dir = c.workDir                       // an empty folder: no project files to read
	cmd.Stdin = strings.NewReader(req.Prompt) // stdin, not an argument: no length limit, not shown in ps
	// Run the CLI in its own process group and, on timeout, kill the whole
	// group: killing only the launcher would leave its children running and
	// holding the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second // after the kill, don't wait long for the pipes to close

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	took := time.Since(start)

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{}, fmt.Errorf("claude CLI took longer than %s", c.timeout)
	}

	// Even when it fails, the CLI usually prints JSON that says why.
	var out cliOutput
	if jsonErr := json.Unmarshal(stdout.Bytes(), &out); jsonErr != nil {
		if err != nil {
			return Result{}, fmt.Errorf("claude CLI failed: %w: %s", err, firstLine(stderr.String()+stdout.String()))
		}
		return Result{}, fmt.Errorf("claude CLI printed something that isn't JSON: %w", jsonErr)
	}
	if out.IsError || out.Subtype != "success" {
		return Result{}, fmt.Errorf("claude CLI returned an error (%s): %s", out.Subtype, firstLine(out.Result))
	}
	if err != nil {
		return Result{}, fmt.Errorf("claude CLI failed: %w", err)
	}
	if strings.TrimSpace(out.Result) == "" {
		return Result{}, errors.New("claude CLI returned an empty answer")
	}

	return Result{
		Text:  out.Result,
		Model: c.model,
		// The CLI splits input into new, cache-written and cache-read tokens; all were sent.
		InputTokens:  out.Usage.InputTokens + out.Usage.CacheWrite + out.Usage.CacheRead,
		OutputTokens: out.Usage.OutputTokens,
		CostUSD:      out.TotalCostUSD,
		Took:         took,
	}, nil
}

// firstLine keeps error messages short: the first line, at most 200 characters.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
