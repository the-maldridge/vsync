package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestRunLoopRunsImmediatelyThenOnTickAndSurvivesErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calls := 0
	done := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		done <- runLoop(ctx, logger, 5*time.Millisecond, func() error {
			calls++
			if calls >= 3 {
				cancel()
			}
			return errors.New("boom")
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runLoop returned %v, want nil on cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runLoop did not stop after cancel")
	}
	if calls < 3 {
		t.Errorf("fn called %d times, want at least 3 (errors must not stop the loop)", calls)
	}
}
