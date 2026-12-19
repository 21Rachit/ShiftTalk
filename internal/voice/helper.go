package voice

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Helper is the running voice helper (keyhelper/keys.c): it reports key
// events and records the microphone on request. Record, Stop and Discard are
// called from one goroutine at a time.
type Helper struct {
	in      io.WriteCloser
	ffmpeg  string
	keys    chan Key
	probs   chan string
	replies chan string
	done    chan struct{}
	close   sync.Once
	wait    func() error
	timeout time.Duration // how long a command may wait for its reply
}

// Launcher starts the helper process and returns its input, its output, and
// a function that waits for it to exit.
type Launcher func(ctx context.Context) (in io.WriteCloser, out io.ReadCloser, wait func() error, err error)

// ExecLauncher runs the helper program at bin as a child process. macOS then
// counts it as part of the terminal app, with the terminal's permissions.
func ExecLauncher(bin string) Launcher {
	return func(ctx context.Context) (io.WriteCloser, io.ReadCloser, func() error, error) {
		cmd := exec.CommandContext(ctx, bin)
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, nil, nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, nil, nil, err
		}
		return in, out, cmd.Wait, nil
	}
}

// AppLauncher starts the helper app bundle at app through macOS's `open`, so
// it runs as its own app with its own Microphone and Input Monitoring
// permissions, whatever terminal started autoreply. It talks to the app
// through two named pipes.
func AppLauncher(app string) Launcher {
	return func(ctx context.Context) (io.WriteCloser, io.ReadCloser, func() error, error) {
		dir, err := os.MkdirTemp("", "autoreply-helper-")
		if err != nil {
			return nil, nil, nil, err
		}
		inPath, outPath := filepath.Join(dir, "in"), filepath.Join(dir, "out")
		for _, p := range []string{inPath, outPath} {
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				os.RemoveAll(dir)
				return nil, nil, nil, fmt.Errorf("make pipe: %w", err)
			}
		}
		// -n a new instance, -W wait for it to exit, -g stay in the background.
		cmd := exec.CommandContext(ctx, "open", "-n", "-W", "-g", "-a", app,
			"--stdin", inPath, "--stdout", outPath, "--stderr", "/dev/null")
		if err := cmd.Start(); err != nil {
			os.RemoveAll(dir)
			return nil, nil, nil, fmt.Errorf("open %s: %w", app, err)
		}
		type opened struct {
			f   *os.File
			err error
		}
		inc, outc := make(chan opened, 1), make(chan opened, 1)
		go func() { f, err := os.OpenFile(inPath, os.O_WRONLY, 0); inc <- opened{f, err} }()
		go func() { f, err := os.OpenFile(outPath, os.O_RDONLY, 0); outc <- opened{f, err} }()
		var in, out *os.File
		var inGot, outGot bool // whether that open's result was received
		// abort gives up: stop the app, release any open that is still
		// waiting for the other end, close what was opened, remove the folder.
		abort := func() {
			cmd.Process.Kill()
			if !inGot {
				if f, err := os.OpenFile(inPath, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
					f.Close()
				}
				go func() {
					if o := <-inc; o.f != nil {
						o.f.Close()
					}
				}()
			}
			if !outGot {
				if f, err := os.OpenFile(outPath, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					f.Close()
				}
				go func() {
					if o := <-outc; o.f != nil {
						o.f.Close()
					}
				}()
			}
			if in != nil {
				in.Close()
			}
			if out != nil {
				out.Close()
			}
			os.RemoveAll(dir)
		}
		timeout := time.After(15 * time.Second)
		for in == nil || out == nil {
			select {
			case o := <-inc:
				inGot = true
				if o.err != nil {
					abort()
					return nil, nil, nil, o.err
				}
				in = o.f
			case o := <-outc:
				outGot = true
				if o.err != nil {
					abort()
					return nil, nil, nil, o.err
				}
				out = o.f
			case <-timeout:
				abort()
				return nil, nil, nil, errors.New("the ShiftTalk helper app did not start")
			}
		}
		os.RemoveAll(dir) // both ends are open: the names are no longer needed
		return in, out, cmd.Wait, nil
	}
}

// StartHelper starts the helper with launch. ffmpeg is the path the helper
// records with.
func StartHelper(ctx context.Context, launch Launcher, ffmpeg string) (*Helper, error) {
	in, out, wait, err := launch(ctx)
	if err != nil {
		return nil, err
	}
	h := &Helper{
		in: in, ffmpeg: ffmpeg, wait: wait,
		keys:    make(chan Key, 64),
		probs:   make(chan string, 4),
		replies: make(chan string, 4),
		done:    make(chan struct{}),
		timeout: 10 * time.Second,
	}
	go h.read(out)
	return h, nil
}

func (h *Helper) read(out io.ReadCloser) {
	defer close(h.done)
	defer out.Close()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		line := sc.Text()
		word, rest, _ := strings.Cut(line, " ")
		switch word {
		case "down":
			h.keys <- ShiftDown
		case "up":
			h.keys <- ShiftUp
		case "key":
			h.keys <- OtherKey
		case "keyerror":
			select {
			case h.probs <- rest:
			default:
			}
		case "recording", "stopped", "discarded", "error":
			h.replies <- line
		}
	}
}

// Keys delivers Left Shift and other key events.
func (h *Helper) Keys() <-chan Key { return h.keys }

// KeyProblems delivers why the keyboard can't be listened to, if it can't.
func (h *Helper) KeyProblems() <-chan string { return h.probs }

// Done is closed when the helper has exited.
func (h *Helper) Done() <-chan struct{} { return h.done }

// Record starts recording mic into the WAV file at path.
func (h *Helper) Record(mic, path string) error {
	return h.command("start "+h.ffmpeg+"\t"+mic+"\t"+path, "recording")
}

// Stop ends the recording; the file is then complete.
func (h *Helper) Stop() error { return h.command("stop", "stopped") }

// Discard ends the recording and deletes the file.
func (h *Helper) Discard() error { return h.command("discard", "discarded") }

func (h *Helper) command(cmd, want string) error {
	select {
	case <-h.done:
		return errors.New("the voice helper stopped")
	default:
	}
	// Replies carry no command id, so a reply left over from an earlier
	// command would be read as the answer to this one. Drop any.
	for drained := false; !drained; {
		select {
		case <-h.replies:
		default:
			drained = true
		}
	}
	if _, err := io.WriteString(h.in, cmd+"\n"); err != nil {
		return fmt.Errorf("voice helper: %w", err)
	}
	select {
	case reply := <-h.replies:
		if reply == want {
			return nil
		}
		return errors.New(strings.TrimPrefix(reply, "error "))
	case <-h.done:
		return errors.New("the voice helper stopped")
	case <-time.After(h.timeout):
		// We no longer know what state the helper is in (it may still be
		// recording). Stop it: closing its input makes it exit and discard
		// any recording, and Done then tells the console.
		go h.Close()
		return errors.New("the voice helper did not answer")
	}
}

// Close stops the helper: it exits when its input closes, discarding any
// recording.
func (h *Helper) Close() {
	h.close.Do(func() {
		h.in.Close()
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
		}
		go h.wait()
	})
}
