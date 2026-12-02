package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/the-maldridge/vsync/config"
)

// clock abstracts time so the scheduler can be tested without sleeping.
type clock struct {
	now func() time.Time
	// sleep blocks for d or until ctx is done, returning ctx's error in
	// the latter case.
	sleep func(ctx context.Context, d time.Duration) error
}

var realClock = clock{
	now: time.Now,
	sleep: func(ctx context.Context, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	},
}

// runSchedule syncs each prefix on its own SyncInterval until ctx is
// cancelled. Every prefix runs immediately at start. Prefixes that are
// due at the same moment run together in one call to fn, and calls are
// strictly sequential, so a slow pass delays later ones rather than
// overlapping them. Runs missed during a slow pass are dropped, not
// queued. Errors from fn are logged and do not stop the loop.
func runSchedule(ctx context.Context, logger *slog.Logger, clk clock, prefixes []config.PrefixConfig, fn func(due []config.PrefixConfig) error) error {
	if len(prefixes) == 0 {
		<-ctx.Done()
		return nil
	}

	next := make([]time.Time, len(prefixes))
	start := clk.now()
	for i := range next {
		next[i] = start
	}

	for {
		if ctx.Err() != nil {
			logger.Info("shutting down")
			return nil
		}

		began := clk.now()
		var due []config.PrefixConfig
		var dueIdx []int
		for i, p := range prefixes {
			if !next[i].After(began) {
				due = append(due, p)
				dueIdx = append(dueIdx, i)
			}
		}

		if len(due) > 0 {
			if err := fn(due); err != nil {
				logger.Error("sync failed", "error", err)
			}
			finished := clk.now()
			for _, i := range dueIdx {
				step := prefixes[i].SyncInterval
				next[i] = next[i].Add(step)
				for !next[i].After(finished) {
					next[i] = next[i].Add(step)
				}
			}
		}

		earliest := next[0]
		for _, n := range next[1:] {
			if n.Before(earliest) {
				earliest = n
			}
		}
		if err := clk.sleep(ctx, earliest.Sub(clk.now())); err != nil {
			logger.Info("shutting down")
			return nil
		}
	}
}
