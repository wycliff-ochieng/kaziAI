package database

import (
	"context"
	"database/sql"
	"time"

	"erpagent-backend/internal/config"
	_ "github.com/lib/pq"
)

// startupAttempts bounds how long a production process waits for Postgres to
// become reachable at boot. Managed databases and NetworkPolicy rules (which
// kube-router programs just after a pod's IP appears) can briefly refuse the
// first connection; without this retry a one-shot migration Job would fail
// before the policy allows it.
const startupAttempts = 30

// OpenPostgres opens the shared Postgres pool (pgvector image in compose).
// Callers fall back to in-memory stores when this errors (local dev without PG).
func OpenPostgres(cfg *config.Config) (*sql.DB, error) {
	db, err := sql.Open("postgres", cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	attempts := 1
	if cfg.Environment == "production" {
		attempts = startupAttempts
	}

	var pingErr error
	for attempt := 0; attempt < attempts; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		pingErr = db.PingContext(ctx)
		cancel()
		if pingErr == nil {
			return db, nil
		}
		if attempt+1 < attempts {
			time.Sleep(time.Second)
		}
	}

	_ = db.Close()
	return nil, pingErr
}
