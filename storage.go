package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type point struct {
	At      time.Time          `json:"at"`
	Repo    string             `json:"repo"`
	Metrics map[string]float64 `json:"metrics"`
}

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `
 CREATE TABLE IF NOT EXISTS runwatch_migrations(version int PRIMARY KEY, applied_at timestamptz DEFAULT now());
 CREATE TABLE IF NOT EXISTS runwatch_observations(
 repo text NOT NULL, observed_at timestamptz NOT NULL, metrics jsonb NOT NULL,
 PRIMARY KEY(repo,observed_at));
 CREATE TABLE IF NOT EXISTS runwatch_attempts(
 repo text NOT NULL, run_id bigint NOT NULL, attempt int NOT NULL,
 observed_at timestamptz NOT NULL, payload jsonb NOT NULL,
 PRIMARY KEY(repo,run_id,attempt));
 CREATE INDEX IF NOT EXISTS runwatch_attempt_time ON runwatch_attempts(repo,observed_at);
 CREATE TABLE IF NOT EXISTS runwatch_history(repo text PRIMARY KEY, through_at timestamptz NOT NULL);
 INSERT INTO runwatch_migrations(version) VALUES(1),(2) ON CONFLICT DO NOTHING;`)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	return initAlerts(ctx, db)
}

func persist(ctx context.Context, db *pgxpool.Pool, p point, records map[int64]record) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	batch := &pgx.Batch{}
	batch.Queue(`INSERT INTO runwatch_observations VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, p.Repo, p.At, p.Metrics)
	for id, rec := range records {
		payload, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		// Refresh the timestamp on every active attempt so restart can distinguish
		// current runs from previously observed, now missing GitHub records.
		batch.Queue(`INSERT INTO runwatch_attempts AS a VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(repo,run_id,attempt) DO UPDATE SET payload=CASE WHEN excluded.payload->'Jobs'='null'::jsonb
 AND a.payload->'Run'->>'Status'=excluded.payload->'Run'->>'Status'
 THEN jsonb_set(excluded.payload,'{Jobs}',a.payload->'Jobs') ELSE excluded.payload END,observed_at=excluded.observed_at
 WHERE excluded.payload->'Run'->>'Status' <> 'completed' OR a.payload IS DISTINCT FROM excluded.payload
 OR a.observed_at < excluded.observed_at-interval '1 hour'`, p.Repo, id, rec.Run.Attempt, p.At, payload)
	}
	batch.Queue(`DELETE FROM runwatch_observations WHERE repo=$1 AND observed_at<now()-interval '30 days'`, p.Repo)
	batch.Queue(`DELETE FROM runwatch_attempts WHERE repo=$1 AND observed_at<now()-interval '30 days'`, p.Repo)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func restore(ctx context.Context, db *pgxpool.Pool, repo string) (map[int64]record, error) {
	rows, err := db.Query(ctx, `WITH latest AS (
 SELECT DISTINCT ON(run_id) payload,observed_at FROM runwatch_attempts
 WHERE repo=$1 AND observed_at>now()-interval '24 hours' AND NOT (payload ? 'Historical')
 ORDER BY run_id,attempt DESC
 )
 SELECT payload FROM latest WHERE payload->'Run'->>'Status'='completed'
 OR observed_at=(SELECT max(observed_at) FROM runwatch_observations
 WHERE repo=$1 AND COALESCE(metrics->>'stale','0')='0')`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := map[int64]record{}
	for rows.Next() {
		var r record
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		if r.Run.Status != statusCompleted || time.Since(r.Run.Updated) < 24*time.Hour {
			records[r.Run.ID] = r
		}
	}
	return records, rows.Err()
}

func history(ctx context.Context, db *pgxpool.Pool, repos []string) ([]point, error) {
	rows, err := db.Query(ctx, `SELECT repo,observed_at,metrics FROM runwatch_observations
 WHERE repo=ANY($1) AND observed_at>now()-interval '24 hours' ORDER BY observed_at`, repos)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []point{}
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.Repo, &p.At, &p.Metrics); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}
