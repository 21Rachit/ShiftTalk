// autoreply's voice helper, run as its own small app ("ShiftTalk") so
// macOS asks permission for it, whatever terminal started autoreply.
// (Some terminals, such as Termius, can never get the microphone.)
//
// It listens to the keyboard and records the microphone; autoreply talks to
// it line by line.
//
// It prints:
//   down             Left Shift pressed
//   up               Left Shift released
//   key              any other key or modifier
//   recording        a recording started
//   stopped          the recording finished and its file is complete
//   discarded        the recording was thrown away
//   error <text>     a recording command failed
//   keyerror <text>  the keyboard cannot be listened to (Shift will not work)
// It reads:
//   start <ffmpeg path>\t<microphone>\t<wav path>
//   stop
//   discard
// It only listens to keys (it cannot change or block them), never reports
// which key was typed beyond "not Left Shift", and exits when its input
// closes (autoreply stopped).
//
// Built by autoreply itself: cc -O2 -framework ApplicationServices keys.c

#include <ApplicationServices/ApplicationServices.h>
#include <fcntl.h>
#include <pthread.h>
#include <signal.h>
#include <spawn.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

extern char **environ;

static const int64_t kLeftShiftKeyCode = 56;
static const uint64_t kLeftShiftDeviceMask = 0x02; // NX_DEVICELSHIFTKEYMASK
static CFMachPortRef tap;
static pthread_mutex_t outLock = PTHREAD_MUTEX_INITIALIZER;

// say prints one line to autoreply.
static void say(const char *format, ...) {
    pthread_mutex_lock(&outLock);
    va_list ap;
    va_start(ap, format);
    vprintf(format, ap);
    va_end(ap);
    putchar('\n');
    fflush(stdout);
    pthread_mutex_unlock(&outLock);
}

static CGEventRef onEvent(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *info) {
    switch (type) {
    case kCGEventFlagsChanged:
        if (CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode) == kLeftShiftKeyCode) {
            say((CGEventGetFlags(event) & kLeftShiftDeviceMask) ? "down" : "up");
        } else {
            say("key");
        }
        break;
    case kCGEventKeyDown:
        say("key");
        break;
    case kCGEventTapDisabledByTimeout:
    case kCGEventTapDisabledByUserInput:
        CGEventTapEnable(tap, true);
        break;
    default:
        break;
    }
    return event;
}

// The current recording: ffmpeg, and the pipe to its stdin.
static pid_t rec = 0;
static int recIn = -1;
static char recPath[4096];

static void startRecording(char *args) {
    if (rec) {
        say("error already recording");
        return;
    }
    char *ffmpeg = strsep(&args, "\t");
    char *mic = strsep(&args, "\t");
    char *path = args;
    if (!ffmpeg || !mic || !path) {
        say("error bad start command");
        return;
    }
    char input[512];
    snprintf(input, sizeof input, ":%s", mic);
    snprintf(recPath, sizeof recPath, "%s", path);
    int fds[2];
    if (pipe(fds) != 0) {
        say("error pipe failed");
        return;
    }
    posix_spawn_file_actions_t fa;
    posix_spawn_file_actions_init(&fa);
    posix_spawn_file_actions_adddup2(&fa, fds[0], 0);
    posix_spawn_file_actions_addclose(&fa, fds[1]);
    posix_spawn_file_actions_addopen(&fa, 1, "/dev/null", O_WRONLY, 0);
    char *argv[] = {ffmpeg, "-hide_banner", "-loglevel", "error", "-nostats",
                    "-f", "avfoundation", "-i", input,
                    "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-y", recPath, NULL};
    int err = posix_spawn(&rec, ffmpeg, &fa, NULL, argv, environ);
    posix_spawn_file_actions_destroy(&fa);
    close(fds[0]);
    if (err != 0) {
        close(fds[1]);
        rec = 0;
        say("error could not start ffmpeg (%s)", strerror(err));
        return;
    }
    recIn = fds[1];
    say("recording");
}

static int endRecording(int keep) {
    if (!rec) {
        return -1;
    }
    if (keep) {
        write(recIn, "q", 1); // ffmpeg's own quit: it finishes the file properly
    } else {
        kill(rec, SIGKILL);
    }
    close(recIn);
    int status = 0;
    waitpid(rec, &status, 0);
    rec = 0;
    recIn = -1;
    if (!keep) {
        unlink(recPath);
    }
    return status;
}

// readCommands carries out autoreply's commands until its input closes.
static void *readCommands(void *arg) {
    char line[8192];
    while (fgets(line, sizeof line, stdin)) {
        line[strcspn(line, "\n")] = 0;
        if (strncmp(line, "start ", 6) == 0) {
            startRecording(line + 6);
        } else if (strcmp(line, "stop") == 0) {
            int status = endRecording(1);
            if (status == 0) {
                say("stopped");
            } else {
                say("error recording failed (ffmpeg status %d)", status);
            }
        } else if (strcmp(line, "discard") == 0) {
            endRecording(0);
            say("discarded");
        }
    }
    endRecording(0); // autoreply went away
    exit(0);
}

int main(void) {
    signal(SIGPIPE, SIG_IGN);
    if (!CGPreflightListenEventAccess()) {
        CGRequestListenEventAccess();
        say("keyerror needs Input Monitoring permission: System Settings > Privacy & Security > "
            "Input Monitoring, turn on ShiftTalk, then restart autoreply");
    } else {
        CGEventMask mask = CGEventMaskBit(kCGEventFlagsChanged) | CGEventMaskBit(kCGEventKeyDown);
        tap = CGEventTapCreate(kCGSessionEventTap, kCGHeadInsertEventTap, kCGEventTapOptionListenOnly,
                               mask, onEvent, NULL);
        if (!tap) {
            say("keyerror could not listen to the keyboard (Input Monitoring permission?)");
        } else {
            CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(NULL, tap, 0);
            CFRunLoopAddSource(CFRunLoopGetMain(), src, kCFRunLoopCommonModes);
            CGEventTapEnable(tap, true);
        }
    }
    // Commands are read on a second thread; keys arrive on the main run loop.
    pthread_t t;
    pthread_create(&t, NULL, readCommands, NULL);
    CFRunLoopRun();
    return 0;
}
