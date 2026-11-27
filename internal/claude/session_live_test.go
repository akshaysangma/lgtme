//go:build live

// Live tests run the real `claude` CLI and use the logged-in account's quota.
// Run with: go test -tags live -v ./internal/claude/
package claude

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func liveOpts(t *testing.T, id string, resume bool) Options {
	return Options{
		Dir:            t.TempDir(),
		SessionID:      id,
		Resume:         resume,
		SettingSources: "user",
		Model:          "haiku",
	}
}

func TestLiveStreamAndResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	id := NewSessionID()

	s, err := Start(liveOpts(t, id, false))
	if err != nil {
		t.Fatal(err)
	}
	var deltas int
	res, err := s.Turn(ctx, "Remember this codeword: PINEAPPLE-42. Reply with just OK.", func(ev Event) {
		if _, ok := ev.TextDelta(); ok {
			deltas++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("turn 1 error: %s", res.Result)
	}
	if res.SessionID != id {
		t.Fatalf("session id = %q, want %q", res.SessionID, id)
	}
	t.Logf("turn 1: %q (%d text deltas, $%.4f)", res.Result, deltas, res.TotalCostUSD)
	if deltas == 0 {
		t.Error("expected streamed text deltas")
	}
	_ = s.Close()

	// New process, same session: Claude must remember.
	s2, err := Start(liveOpts(t, id, true))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	res, err = s2.Turn(ctx, "What was the codeword? Reply with only the codeword.", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("turn 2 after resume: %q", res.Result)
	if !strings.Contains(res.Result, "PINEAPPLE-42") {
		t.Fatalf("resumed session forgot the codeword: %q", res.Result)
	}
	if res.SessionID != id {
		t.Fatalf("resume changed session id to %q", res.SessionID)
	}
}

func TestLiveResumeMissing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := Start(liveOpts(t, NewSessionID(), true))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Turn(ctx, "hi", nil)
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("err = %v, want ErrSessionNotFound", err)
	}
}

func TestLiveInterrupt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	s, err := Start(liveOpts(t, NewSessionID(), false))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	turnCtx, stop := context.WithCancel(ctx)
	var got strings.Builder
	start := time.Now()
	res, err := s.Turn(turnCtx, "Count from 1 to 400, one number per line, no other text.", func(ev Event) {
		if d, ok := ev.TextDelta(); ok {
			got.WriteString(d)
			if got.Len() > 40 {
				stop()
			}
		}
	})
	t.Logf("interrupted after %s: err=%v subtype=%s, streamed %d chars", time.Since(start).Round(time.Millisecond), err, res.Subtype, got.Len())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if strings.Contains(got.String(), "\n399\n") {
		t.Fatal("turn was not interrupted")
	}

	// The session must still be usable after an interrupt.
	res, err = s.Turn(ctx, "Reply with just the word READY.", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after interrupt: %q", res.Result)
	if !strings.Contains(res.Result, "READY") {
		t.Fatalf("unexpected reply after interrupt: %q", res.Result)
	}
}
