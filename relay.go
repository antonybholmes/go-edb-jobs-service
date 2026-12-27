package main

import (
	"context"

	"time"

	dbjobs "github.com/antonybholmes/go-jobs/db"
	"github.com/antonybholmes/go-sys/log"
)

type Relay struct {
	db       *dbjobs.PostgresRunStore
	duration time.Duration
}

func NewRelay(db *dbjobs.PostgresRunStore, duration time.Duration) *Relay {
	return &Relay{db: db, duration: duration}
}

// Start runs the background relay loop until ctx is canceled.
func (r *Relay) Start(ctx context.Context) {
	// if r.duration <= 0 {
	// 	r.duration = 10 * time.Second
	// }

	log.Debug().Msgf("Starting outbox relay (every %s)...", r.duration)

	ticker := time.NewTicker(r.duration)
	defer ticker.Stop()

	// Flush immediately rather than waiting for the first tick.
	r.Flush(ctx)

	for {
		select {
		case <-ctx.Done():
			log.Debug().Msgf("Stopping outbox relay...")
			return
		case <-ticker.C:
			r.Flush(ctx)
		}
	}
}

// Flush fetches up to 20 pending outbox rows and sends them one by one.
func (r *Relay) Flush(ctx context.Context) {
	log.Debug().Msgf("Flushing outbox...")

	if err := r.db.FlushJobs(ctx); err != nil {
		log.Debug().Msgf("Error flushing outbox: %v", err)
	}
}
