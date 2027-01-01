package main

import (
	"context"

	"time"

	dbjobs "github.com/antonybholmes/go-jobs/db"
	"github.com/antonybholmes/go-sys/env"
)

type Relay struct {
	db       *dbjobs.PostgresJobStore
	duration time.Duration
}

func NewRelay(db *dbjobs.PostgresJobStore, duration time.Duration) *Relay {
	return &Relay{db: db, duration: duration}
}

// Start runs the background relay loop until ctx is canceled.
func (r *Relay) Start(ctx context.Context) {
	// if r.duration <= 0 {
	// 	r.duration = 10 * time.Second
	// }

	env.Debug().Msgf("Starting outbox relay (every %s)...", r.duration)

	ticker := time.NewTicker(r.duration)
	defer ticker.Stop()

	// Flush immediately rather than waiting for the first tick.
	r.Flush(ctx)

	for {
		select {
		case <-ctx.Done():
			env.Debug().Msgf("Stopping outbox relay...")
			return
		case <-ticker.C:
			r.Flush(ctx)
		}
	}
}

// Flush fetches up to 20 pending outbox rows and sends them one by one.
func (r *Relay) Flush(ctx context.Context) {
	env.Debug().Msgf("Flushing outbox...")

	if err := r.db.FlushJobs(ctx); err != nil {
		env.Debug().Msgf("Error flushing outbox: %v", err)
	}
}
