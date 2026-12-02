package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/the-maldridge/vsync/config"
)

// fakeClock advances only when the scheduler sleeps, and cancels the
// context once total virtual time passes limit.
type fakeClock struct {
	t      time.Time
	start  time.Time
	limit  time.Duration
	cancel context.CancelFunc
}

func (f *fakeClock) clock() clock {
	return clock{
		now: func() time.Time { return f.t },
		sleep: func(ctx context.Context, d time.Duration) error {
			if d > 0 {
				f.t = f.t.Add(d)
			}
			if f.t.Sub(f.start) > f.limit {
				f.cancel()
				return ctx.Err()
			}
			return nil
		},
	}
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func prefixes(m map[string]time.Duration, order ...string) []config.PrefixConfig {
	var out []config.PrefixConfig
	for _, n := range order {
		out = append(out, config.PrefixConfig{Path: n, SyncInterval: m[n]})
	}
	return out
}

func paths(due []config.PrefixConfig) []string {
	var out []string
	for _, p := range due {
		out = append(out, p.Path)
	}
	return out
}

func TestRunScheduleFiresEachPrefixOnItsOwnInterval(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := time.Unix(1_000_000, 0)
	fc := &fakeClock{t: base, start: base, limit: 10 * time.Minute, cancel: cancel}

	type call struct {
		at   time.Duration
		keys []string
	}
	var calls []call
	err := runSchedule(ctx, discard(), fc.clock(),
		prefixes(map[string]time.Duration{"fast": time.Minute, "slow": 5 * time.Minute}, "fast", "slow"),
		func(due []config.PrefixConfig) error {
			calls = append(calls, call{fc.t.Sub(base), paths(due)})
			return nil
		})
	if err != nil {
		t.Fatalf("runSchedule: %v", err)
	}

	want := []call{
		{0, []string{"fast", "slow"}}, // everything runs at startup
		{1 * time.Minute, []string{"fast"}},
		{2 * time.Minute, []string{"fast"}},
		{3 * time.Minute, []string{"fast"}},
		{4 * time.Minute, []string{"fast"}},
		{5 * time.Minute, []string{"fast", "slow"}}, // due together, one call
		{6 * time.Minute, []string{"fast"}},
		{7 * time.Minute, []string{"fast"}},
		{8 * time.Minute, []string{"fast"}},
		{9 * time.Minute, []string{"fast"}},
		{10 * time.Minute, []string{"fast", "slow"}},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls =\n%v\nwant\n%v", calls, want)
	}
}

func TestRunScheduleErrorsDoNotStopLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := time.Unix(1_000_000, 0)
	fc := &fakeClock{t: base, start: base, limit: 3 * time.Minute, cancel: cancel}

	n := 0
	err := runSchedule(ctx, discard(), fc.clock(),
		prefixes(map[string]time.Duration{"a": time.Minute}, "a"),
		func([]config.PrefixConfig) error { n++; return errors.New("boom") })
	if err != nil {
		t.Fatalf("runSchedule returned %v, want nil on cancel", err)
	}
	if n != 4 { // t=0,1,2,3m
		t.Errorf("fn called %d times, want 4", n)
	}
}

func TestRunScheduleDropsMissedRunsAfterSlowPass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base := time.Unix(1_000_000, 0)
	fc := &fakeClock{t: base, start: base, limit: 5 * time.Minute, cancel: cancel}

	var at []time.Duration
	err := runSchedule(ctx, discard(), fc.clock(),
		prefixes(map[string]time.Duration{"a": time.Minute}, "a"),
		func([]config.PrefixConfig) error {
			at = append(at, fc.t.Sub(base))
			if len(at) == 1 {
				fc.t = fc.t.Add(150 * time.Second) // first pass takes 2.5 intervals
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	// Runs due at 1m and 2m were missed; the next is the 3m slot, not a burst.
	want := []time.Duration{0, 3 * time.Minute, 4 * time.Minute, 5 * time.Minute}
	if !reflect.DeepEqual(at, want) {
		t.Errorf("run times = %v, want %v", at, want)
	}
}

func TestRunScheduleStopsOnCancelWithRealClock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runSchedule(ctx, discard(), realClock,
			prefixes(map[string]time.Duration{"a": time.Hour}, "a"),
			func([]config.PrefixConfig) error { return nil })
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runSchedule = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runSchedule did not stop after cancel")
	}
}
