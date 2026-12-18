package inbox

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/playwright-community/playwright-go"

	"shifttalk/internal/ledger"
)

// FirefoxInbox is the real Inbox: Playwright's Firefox, running the bot's own
// copy of the user's Firefox profile, logged in to Instagram.
//
// Reading opens the DM inbox page, like a person checking their messages,
// and reads the chats from the inbox data the page loads for itself (see
// instagram.go); the bot never calls Instagram's API on its own. Sending is
// done like a person too: open the chat, type the reply key by key, press
// Enter, then re-open the inbox until the reply shows up.
type FirefoxInbox struct {
	cfg  FirefoxConfig
	pw   *playwright.Playwright
	ctx  playwright.BrowserContext
	page playwright.Page

	mu sync.Mutex // Playwright pages are not safe for concurrent use
	// inboxData receives the inbox data each time the page loads it.
	inboxData chan []byte
	// misses counts inbox loads in a row that brought no inbox data.
	misses int
}

// maxMisses inbox loads in a row without inbox data mean Instagram changed.
const maxMisses = 3

// sendSettle is how long to stay in the chat after pressing Enter, so the
// message leaves before the bot opens the inbox to check it.
const sendSettle = 3 * time.Second

type FirefoxConfig struct {
	ProfileDir string // the bot's Firefox profile folder
	BaseURL    string // default https://www.instagram.com
	Headless   bool   // hide the window (a visible one lets the user solve checkpoints)
	// KeyDelay is the pause after each typed character. Default: random,
	// 70-220 ms, roughly a person typing.
	KeyDelay func() time.Duration
	// Timeout is how long to wait for the inbox data, for a chat's message
	// box, and for a sent reply to appear. Default 30s.
	Timeout time.Duration
}

// boxSelector finds Instagram's message box.
const boxSelector = `div[role="textbox"][contenteditable="true"]`

// OpenFirefox starts Firefox with the profile and opens the DM inbox.
//
// It needs the Playwright driver 1.60.0 (in ~/Library/Caches/ms-playwright-go/1.60.0,
// or PLAYWRIGHT_DRIVER_PATH) and its Firefox; node is taken from PATH unless
// PLAYWRIGHT_NODEJS_PATH is set.
func OpenFirefox(cfg FirefoxConfig) (*FirefoxInbox, error) {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://www.instagram.com"
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.KeyDelay == nil {
		cfg.KeyDelay = func() time.Duration { return time.Duration(70+rand.IntN(150)) * time.Millisecond }
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if os.Getenv("PLAYWRIGHT_NODEJS_PATH") == "" {
		if node, err := exec.LookPath("node"); err == nil {
			os.Setenv("PLAYWRIGHT_NODEJS_PATH", node) // read by playwright-go
		}
	}
	pw, err := playwright.Run(&playwright.RunOptions{SkipInstallBrowsers: true, Verbose: false})
	if err != nil {
		return nil, fmt.Errorf("start playwright: %w\n%s", err, driverHelp)
	}
	opts := playwright.BrowserTypeLaunchPersistentContextOptions{Headless: playwright.Bool(cfg.Headless)}
	if !cfg.Headless {
		opts.NoViewport = playwright.Bool(true) // a normal, resizable window
	}
	bctx, err := pw.Firefox.LaunchPersistentContext(cfg.ProfileDir, opts)
	if err != nil {
		pw.Stop()
		return nil, fmt.Errorf("start firefox: %w\n%s", err, driverHelp)
	}
	f := &FirefoxInbox{cfg: cfg, pw: pw, ctx: bctx, inboxData: make(chan []byte, 1)}
	if pages := bctx.Pages(); len(pages) > 0 {
		f.page = pages[0]
	} else if f.page, err = bctx.NewPage(); err != nil {
		f.Close()
		return nil, fmt.Errorf("open tab: %w", err)
	}
	f.page.On("response", f.watch)
	return f, nil
}

// watch keeps the inbox data from the page's own requests: GraphQL POSTs
// named by the form field fb_api_req_friendly_name.
func (f *FirefoxInbox) watch(r playwright.Response) {
	req := r.Request()
	if req.Method() != "POST" || !strings.Contains(req.URL(), "/graphql") {
		return
	}
	form, err := req.PostData()
	if err != nil {
		return
	}
	v, err := url.ParseQuery(form)
	if err != nil || v.Get("fb_api_req_friendly_name") != inboxQuery {
		return
	}
	body, err := r.Body()
	if err != nil {
		return
	}
	select { // keep only the newest
	case <-f.inboxData:
	default:
	}
	f.inboxData <- body
}

const driverHelp = `The Firefox inbox needs Playwright's driver 1.60.0 and its Firefox:
  mkdir -p ~/Library/Caches/ms-playwright-go/1.60.0 && cd "$(mktemp -d)" &&
  npm pack playwright-core@1.60.0 && tar -xzf playwright-core-1.60.0.tgz -C ~/Library/Caches/ms-playwright-go/1.60.0 &&
  node ~/Library/Caches/ms-playwright-go/1.60.0/package/cli.js install firefox`

// Close shuts Firefox down. The profile keeps the login for next time.
func (f *FirefoxInbox) Close() error {
	var errs []error
	if f.ctx != nil {
		errs = append(errs, f.ctx.Close())
	}
	if f.pw != nil {
		errs = append(errs, f.pw.Stop())
	}
	return errors.Join(errs...)
}

func (f *FirefoxInbox) Poll(ctx context.Context) ([]Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadInbox(ctx)
}

// loadInbox (re)opens the inbox page and reads the inbox data it loads.
func (f *FirefoxInbox) loadInbox(ctx context.Context) ([]Thread, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select { // forget data from an earlier load
	case <-f.inboxData:
	default:
	}
	if err := f.open(f.cfg.BaseURL + "/direct/inbox/"); err != nil {
		return nil, err
	}
	select {
	case body := <-f.inboxData:
		f.misses = 0
		return parseInbox(body)
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(f.cfg.Timeout):
	}
	if err := locationError(f.page.URL()); err != nil {
		return nil, err
	}
	f.misses++
	if f.misses >= maxMisses {
		return nil, fmt.Errorf("%w: the inbox page loaded %d times without its inbox data", ErrChanged, f.misses)
	}
	return nil, fmt.Errorf("inbox: no inbox data within %s", f.cfg.Timeout)
}

func (f *FirefoxInbox) Read(ctx context.Context, threadID string) (Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.read(ctx, threadID)
}

// read finds one chat in a fresh inbox load. Opening the inbox, not the chat,
// keeps "Seen" from being sent before the bot actually replies.
func (f *FirefoxInbox) read(ctx context.Context, threadID string) (Thread, error) {
	threads, err := f.loadInbox(ctx)
	if err != nil {
		return Thread{}, err
	}
	for _, th := range threads {
		if th.ID == threadID {
			return th, nil
		}
	}
	return Thread{}, fmt.Errorf("%w: %s", ErrNoSuchThread, threadID)
}

// Send types text into the chat and sends it. Anything that fails before
// Enter is pressed sends nothing and is wrapped in ErrNotSent; after Enter, a
// reply that can't be seen in the chat is ErrSendUnverified (never retry it).
func (f *FirefoxInbox) Send(ctx context.Context, threadID, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	text = normalize(text)
	before, err := f.typeReply(ctx, threadID, text)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if err := f.page.Keyboard().Press("Enter"); err != nil {
		return fmt.Errorf("%w: pressing Enter failed: %v", ErrSendUnverified, err)
	}
	time.Sleep(sendSettle)
	return f.verify(ctx, threadID, text, before)
}

// typeReply opens the chat and types text into its message box, ready for
// Enter. It returns the chat as it was before, for verify.
func (f *FirefoxInbox) typeReply(ctx context.Context, threadID, text string) (Thread, error) {
	if err := ctx.Err(); err != nil {
		return Thread{}, err
	}
	if text == "" {
		return Thread{}, errors.New("inbox: refusing to send an empty message")
	}
	before, err := f.read(ctx, threadID)
	if err != nil {
		return Thread{}, err
	}
	if err := f.open(f.cfg.BaseURL + "/direct/t/" + threadID + "/"); err != nil {
		return Thread{}, err
	}
	box := f.page.Locator(boxSelector).First()
	if err := box.WaitFor(playwright.LocatorWaitForOptions{
		State: playwright.WaitForSelectorStateVisible, Timeout: playwright.Float(ms(f.cfg.Timeout)),
	}); err != nil {
		if lerr := locationError(f.page.URL()); lerr != nil {
			return Thread{}, lerr
		}
		return Thread{}, fmt.Errorf("%w: no message box in chat %s: %v", ErrChanged, threadID, err)
	}
	if err := box.Click(); err != nil {
		return Thread{}, fmt.Errorf("click message box: %w", err)
	}
	if err := f.clear(box); err != nil {
		return Thread{}, err
	}
	if err := f.typeText(ctx, text); err != nil {
		f.clear(box)
		return Thread{}, err
	}
	// Only press Enter if the box holds exactly the reply: a stray
	// keystroke (or the user clicking into the window) must not send
	// something else.
	typed, err := box.InnerText()
	if err != nil || normalize(typed) != text {
		f.clear(box)
		return Thread{}, fmt.Errorf("inbox: the message box held %q instead of the reply", typed)
	}
	return before, nil
}

// verify re-opens the inbox until the reply shows up in the chat as a new
// message of ours.
func (f *FirefoxInbox) verify(ctx context.Context, threadID, text string, before Thread) error {
	seen := map[string]bool{}
	for _, m := range before.Messages {
		seen[m.ID] = true
	}
	deadline := time.Now().Add(f.cfg.Timeout)
	for {
		th, err := f.read(ctx, threadID)
		if errors.Is(err, ErrCheckpoint) || errors.Is(err, ErrLoggedOut) {
			return err // stops the bot; the send is already marked unclear
		}
		if err == nil && slices.ContainsFunc(th.Messages, func(m ledger.Message) bool {
			return !seen[m.ID] && m.Direction == ledger.Outbound && normalize(m.Text) == text
		}) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: reply not seen in chat %s after %s", ErrSendUnverified, threadID, f.cfg.Timeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ErrSendUnverified, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// typeText types like a person: one character at a time, Shift+Enter for a
// line break (Enter alone would send).
func (f *FirefoxInbox) typeText(ctx context.Context, text string) error {
	kb := f.page.Keyboard()
	for _, r := range text {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		if r == '\n' {
			err = kb.Press("Shift+Enter")
		} else {
			err = kb.Type(string(r))
		}
		if err != nil {
			return fmt.Errorf("typing: %w", err)
		}
		if d := f.cfg.KeyDelay(); d > 0 {
			time.Sleep(d)
		}
	}
	return nil
}

// clear empties the message box (Instagram keeps unsent drafts in it).
func (f *FirefoxInbox) clear(box playwright.Locator) error {
	if err := f.page.Keyboard().Press("ControlOrMeta+a"); err != nil {
		return fmt.Errorf("clear message box: %w", err)
	}
	if err := f.page.Keyboard().Press("Backspace"); err != nil {
		return fmt.Errorf("clear message box: %w", err)
	}
	if left, err := box.InnerText(); err != nil || normalize(left) != "" {
		return fmt.Errorf("inbox: could not clear the message box (it holds %q); nothing was sent", left)
	}
	return nil
}

// open navigates the tab and checks it didn't land on a checkpoint or login.
func (f *FirefoxInbox) open(url string) error {
	if _, err := f.page.Goto(url, playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}); err != nil {
		return fmt.Errorf("open %s: %w", url, err)
	}
	return locationError(f.page.URL())
}

// normalize makes typed and read-back text comparable.
func normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, " ", " ")
	return strings.TrimSpace(s)
}

func ms(d time.Duration) float64 { return float64(d / time.Millisecond) }
