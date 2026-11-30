// Package schedule starts the scheduled analyses of repositories. Every
// worker runs the loop; the claim query lets only one of them start each
// due analysis.
package schedule

import (
	"context"
	"log/slog"
	"time"

	"github.com/ammarkarimi/usie/internal/store"
)

// Run checks for due repositories every interval until ctx ends.
func Run(ctx context.Context, st *store.Store, log *slog.Logger, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := Tick(ctx, st); err != nil {
			log.Error("starting scheduled analyses failed", "error", err.Error())
		} else if n > 0 {
			log.Info("scheduled analyses started", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick starts the analyses that are due and returns how many it started.
func Tick(ctx context.Context, st *store.Store) (int, error) {
	due, err := st.ClaimDueSchedules(ctx, 20)
	if err != nil {
		return 0, err
	}
	for _, d := range due {
		if _, _, err := st.CreateVersionAndJobFor(ctx, d.OrgID, "", d.RepoID, "", "", store.Trigger{Kind: "schedule", Branch: d.DefaultRef}, nil); err != nil {
			return 0, err
		}
	}
	return len(due), nil
}
