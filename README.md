# ShiftTalk

Control your Instagram DMs with your voice, on a Mac.

Hold **Left Shift**, speak, let go:

- *"Send a message to Alex saying I'll be late"*: it reads the message back, and sends it only after you say **yes**.
- *"Did she reply?"*: it reads out her latest message.

You can also type the same commands in the terminal.

## How it works

```
Left Shift held ─► microphone (ffmpeg) ─► Whisper (speech to text)
                                              │
                                  Claude CLI (what did they mean?)
                                              │
                      Firefox (Playwright) reads / sends the Instagram DM
                                              │
                                      spoken answer (macOS `say`)
```

Everything except the Claude call runs on your machine. Claude sees the names in your chat list, never the contents of your chats. It uses its own copy of a Firefox profile, so your normal Firefox is never touched.

## What you need

macOS only (it uses the microphone, the Shift key and `say`). Apple Silicon or Intel.

| Needed | Why | Install |
|---|---|---|
| Homebrew | installs the rest | https://brew.sh |
| Xcode Command Line Tools | `cc` and `codesign` build the Shift-key helper app | `xcode-select --install` |
| Go 1.26+ | builds the tool | `brew install go` |
| Node.js + npm | Playwright's driver | `brew install node` |
| ffmpeg | records the microphone | `brew install ffmpeg` |
| whisper-cpp | speech to text (`whisper-cli`) | `brew install whisper-cpp` |
| Claude Code CLI, logged in | understands the commands | https://claude.com/claude-code, then run `claude` once and sign in |
| Firefox, logged in to Instagram | the account the tool acts on | https://www.firefox.com |

Check that everything is there:

```sh
go version && node -v && npm -v && ffmpeg -version | head -1 && which whisper-cli && claude --version && cc --version | head -1
```

## Setup (once)

### 1. Get the code and build

```sh
git clone <this-repo-url> shifttalk
cd shifttalk
go build -o shifttalk ./cmd/shifttalk
```

The first build downloads the Go libraries, so it needs internet.

### 2. Install Playwright's driver and its Firefox

The tool drives its own copy of Firefox through Playwright (pinned to version 1.60.0). Paste this whole block:

```sh
mkdir -p ~/Library/Caches/ms-playwright-go/1.60.0 && cd "$(mktemp -d)" &&
npm pack playwright-core@1.60.0 &&
tar -xzf playwright-core-1.60.0.tgz -C ~/Library/Caches/ms-playwright-go/1.60.0 &&
node ~/Library/Caches/ms-playwright-go/1.60.0/package/cli.js install firefox
cd -
```

### 3. Download the Whisper model

```sh
mkdir -p ~/.config/autoreply
curl -L -o ~/.config/autoreply/ggml-small.bin \
  https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin
```

About 470 MB. `small` is a good balance; a bigger model is more accurate but slower. To use another, set `AUTOREPLY_WHISPER_MODEL` (see Settings).

### 4. Log in to Instagram

Quit Firefox first, so the copy has your latest cookies, then:

```sh
./shifttalk login
```

Choose your Firefox profile that is logged in to Instagram. It is copied to `~/.config/autoreply/firefox-profile`. Choose `0` instead to start empty and log in by hand in the window that opens. The command ends with `Logged in: the bot can read N chats`.

### 5. Test the voice parts

```sh
./shifttalk voice-check
```

The first run builds a small helper app called **ShiftTalk**. macOS then needs you to allow it:

1. **Left Shift test.** Press Left Shift a few times. If none is seen, go to *System Settings > Privacy & Security > Input Monitoring*, turn on **ShiftTalk**, and run the check again.
2. **Microphone test.** Say the sample sentence for 5 seconds. If the level shows about -91 dB (silence), turn on **ShiftTalk** under *Privacy & Security > Microphone*.
3. **Whisper test.** It prints what it heard. Fix this before going on.

## Run it

```sh
./shifttalk voice
```

1. Hold **Left Shift**, say a command, release.
2. For a send, it repeats the message and the recipient. Say **yes** (or type it) to send; anything else cancels.
3. Stop with **Ctrl-C**.

Try the first send with a friend who knows you're testing. Only people you already chat with can be messaged.

## Settings

All optional, set as environment variables, for example `AUTOREPLY_HEADLESS=0 ./shifttalk voice`.

| Variable | Default | Meaning |
|---|---|---|
| `AUTOREPLY_HEADLESS` | on | `0` shows the Firefox window |
| `AUTOREPLY_SPEAK` | on | `0` stops it reading answers aloud |
| `AUTOREPLY_MIC` | `default` | microphone name |
| `AUTOREPLY_WHISPER_MODEL` | `~/.config/autoreply/ggml-small.bin` | Whisper model file |
| `AUTOREPLY_WHISPER_LANG` | `en` | spoken language |
| `WHISPER_BIN` | `whisper-cli` | Whisper program |
| `CLAUDE_BIN` | `claude` | Claude CLI program |
| `LLM_MODEL` | `claude-sonnet-5-5` | Claude model |
| `LLM_TIMEOUT` | `90s` | how long to wait for Claude |
| `AUTOREPLY_PROFILE` | `~/.config/autoreply/firefox-profile` | the tool's Firefox profile |
| `AUTOREPLY_DB` | `~/.local/share/autoreply/autoreply.db` | local database |

## Troubleshooting

| Symptom | Fix |
|---|---|
| `start playwright` / `start firefox` error | Redo step 2. Node must be installed. |
| `whisper-cli not found` | `brew install whisper-cpp` |
| `no Whisper model at ...` | Redo step 3. |
| `ffmpeg not found` | `brew install ffmpeg` |
| `the tool has no Firefox profile yet` | Run `./shifttalk login`. |
| Shift or microphone does nothing | Redo step 5 and enable **ShiftTalk** in both Privacy panes. |
| `Instagram logged the bot out` | Run `./shifttalk login` again. |
| Instagram asks to confirm it's you | Finish it in the Firefox window that `login` opens. |
| Firefox profile in use | Only one shifttalk can run at a time. Close the other. |

## Privacy

- Your Firefox login copy, the database and the Whisper model live under `~/.config/autoreply` and `~/.local/share/autoreply`. The profile contains your Instagram session, so delete `~/.config/autoreply/firefox-profile` when you stop using the tool.
- Audio is transcribed locally and recordings are deleted.
- Claude gets the spoken command and the list of chat names only.
- Automating Instagram may go against its terms. Use it on your own account, at your own risk.

## Project layout

```
cmd/shifttalk/       the three commands: login, voice, voice-check
internal/voice/       Shift key, recording, Whisper, spoken answers, command handling
  keyhelper/keys.c    the small macOS helper app that watches Left Shift
internal/inbox/       reads and sends Instagram DMs through Firefox (Playwright)
internal/brain/       calls the Claude CLI
internal/ledger/      small SQLite log of seen messages and sends
internal/app/         settings and Firefox profile copying
```

## Development

```sh
go test ./...
```

Tests use a fake inbox and a scripted Claude, so they need no Instagram login. `TestClaudeCLITimesOut` in `internal/brain` currently fails: the timeout takes about 5 seconds, longer than the test allows. Everything else passes.
