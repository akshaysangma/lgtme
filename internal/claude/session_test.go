package claude

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeClaude writes script as an executable `claude` and starts a session on it.
func fakeClaude(t *testing.T, script string) *Session {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	s, err := Start(Options{Binary: bin, Dir: t.TempDir(), SessionID: NewSessionID()})
	if err != nil {
		t.Fatal(err)
	}
	s.interruptGrace = 500 * time.Millisecond
	s.stopGrace = 300 * time.Millisecond
	t.Cleanup(func() {
		// Bounded, so a regression fails the test instead of hanging it.
		closed := make(chan struct{})
		go func() { _ = s.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(15 * time.Second):
			_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
			t.Error("Close hung")
		}
	})
	return s
}

// closeWithin fails the test if Close doesn't return within d.
func closeWithin(t *testing.T, s *Session, d time.Duration) {
	t.Helper()
	closed := make(chan struct{})
	go func() { _ = s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(d):
		t.Fatalf("Close still blocked after %s", d)
	}
}

const delta = `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"}}}`

// A model that answers with a long stream and ignores the interrupt. Before
// the fix, the abandoned turn filled the event buffer, the reader blocked,
// cmd.Wait never ran, and Close hung forever even after SIGKILL.
func TestAbandonedTurnKillsSession(t *testing.T) {
	s := fakeClaude(t, `read line
while :; do
  echo '`+delta+`'
done
`)
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	_, err := s.Turn(ctx, "hello", func(Event) {
		if n++; n == 10 {
			cancel() // the user presses Stop
		}
	})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Turn err = %v, want ErrClosed", err)
	}
	if !strings.Contains(err.Error(), "interrupt") {
		t.Errorf("Turn err = %v, want it to mention the interrupt", err)
	}

	// The old turn's result is still outstanding, so the session must refuse
	// new questions rather than write mid-turn.
	if _, err := s.Turn(context.Background(), "again", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("second Turn err = %v, want ErrClosed", err)
	}
	select {
	case <-s.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("killed process never exited")
	}
	closeWithin(t, s, 5*time.Second)
}

// Events produced while no turn reads them must never stall the reader:
// Close has to finish even when the buffer is full.
func TestCloseWithFullEventBuffer(t *testing.T) {
	s := fakeClaude(t, `i=0
while [ $i -lt 5000 ]; do
  echo '`+delta+`'
  i=$((i+1))
done
cat >/dev/null
`)
	deadline := time.Now().Add(10 * time.Second)
	for len(s.events) < cap(s.events) {
		if time.Now().After(deadline) {
			t.Fatalf("buffer never filled (%d/%d)", len(s.events), cap(s.events))
		}
		time.Sleep(10 * time.Millisecond)
	}
	closeWithin(t, s, 5*time.Second)
	if _, err := s.Turn(context.Background(), "hi", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("Turn after Close err = %v, want ErrClosed", err)
	}
}

// A process that ignores stdin EOF and SIGTERM is SIGKILLed together with its
// children.
func TestCloseKillsProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	s := fakeClaude(t, `trap '' TERM
sleep 600 &
echo $! > `+pidFile+`
while :; do sleep 1; done
`)
	var child int
	deadline := time.Now().Add(5 * time.Second)
	for child == 0 {
		b, _ := os.ReadFile(pidFile) // #nosec G304 -- test temp file
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		if time.Now().After(deadline) {
			t.Fatal("fake never started its child")
		}
		time.Sleep(10 * time.Millisecond)
	}
	closeWithin(t, s, 5*time.Second)
	deadline = time.Now().Add(5 * time.Second)
	for {
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(child)).Output() // #nosec G204 -- test
		if err != nil || strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			return // gone, or a zombie waiting to be reaped
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived Close (state %q)", child, strings.TrimSpace(string(out)))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestOverlongLineKillsSession(t *testing.T) {
	s := fakeClaude(t, `read line
head -c `+strconv.Itoa(maxLineBytes+1)+` /dev/zero | tr '\0' x
echo
cat >/dev/null
`)
	_, err := s.Turn(context.Background(), "hello", nil)
	if !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("Turn err = %v, want ErrClosed for an overlong line", err)
	}
	closeWithin(t, s, 5*time.Second)
}

// A model that honours interrupts: the session stays usable afterwards.
const politeClaude = `while read line; do
  case "$line" in
  *'"interrupt"'*)
    echo '{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":1}' ;;
  *'"user"'*)
    echo '` + delta + `'
    case "$line" in
    *long*) ;;
    *) echo '{"type":"result","subtype":"success","result":"done","num_turns":1}' ;;
    esac ;;
  esac
done
`

func TestInterruptKeepsSessionUsable(t *testing.T) {
	s := fakeClaude(t, politeClaude)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := s.Turn(ctx, "a long answer please", func(Event) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted Turn err = %v, want context.Canceled", err)
	}
	res, err := s.Turn(context.Background(), "short", nil)
	if err != nil || res.Result != "done" {
		t.Fatalf("Turn after interrupt = %q, %v; want \"done\", nil", res.Result, err)
	}
	closeWithin(t, s, 5*time.Second)
}

func TestProcessExitIsClosed(t *testing.T) {
	s := fakeClaude(t, `read line
echo boom >&2
exit 3
`)
	_, err := s.Turn(context.Background(), "hello", nil)
	if !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Turn err = %v, want ErrClosed with stderr", err)
	}
	if _, err := s.Turn(context.Background(), "again", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("Turn after exit err = %v, want ErrClosed", err)
	}
}

func TestTruncateKeepsRunes(t *testing.T) {
	if got := truncate("héllo", 2); got != "h…" {
		t.Fatalf("truncate = %q, want %q", got, "h…")
	}
	if got := truncate("abc", 3); got != "abc" {
		t.Fatalf("truncate = %q", got)
	}
}
