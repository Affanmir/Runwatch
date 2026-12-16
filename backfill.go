package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const historyDepth = 28 * 24 * time.Hour

// Scan on startup and after live polling gaps. Keep completed records and
// replace stale active records only when GitHub confirms completion.
type historyScan struct {
	through    time.Time
	rescan     bool
	page       int // -1 after the final page commits
	before     attemptRef
	retryAfter time.Time
}

type attemptRef struct {
	ID      int64
	Attempt int
}

func (s *historyScan) advance(ctx context.Context, db *pgxpool.Pool, repo string, api *client, now time.Time) error {
	if s.rescan && s.page < 0 {
		*s = historyScan{}
	}
	if api.remaining <= 0 || now.Before(s.retryAfter) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if s.page == 0 {
		s.page, s.through = 1, now
	}
	for i := 0; i < 3 && s.page > 0 && api.remaining > 0; i++ {
		if err := s.importPage(ctx, db, repo, api); err != nil {
			return err
		}
	}
	if api.remaining == 0 {
		return nil
	}
	return s.fillJobs(ctx, db, repo, api, now)
}

// Unfiltered pages avoid GitHub's filtered search cap. Keep the initial poll
// time fixed across pages so the two-week window and its baseline meet live
// observations even when importing a busy repository takes several hours.
func (s *historyScan) importPage(ctx context.Context, db *pgxpool.Pool, repo string, api *client) error {
	var p page
	if err := api.get(ctx, fmt.Sprintf("?per_page=100&page=%d", s.page), &p); err != nil {
		return err
	}
	if p.Total == nil || *p.Total < 0 || p.Runs == nil || (len(p.Runs) < 100 && *p.Total > (s.page-1)*100+len(p.Runs)) {
		return errors.New("incomplete run history page")
	}
	start := s.through.Add(-historyDepth)
	batch := &pgx.Batch{}
	for _, w := range p.Runs {
		if w.ID < 1 || w.Attempt < 1 || w.Created.IsZero() || w.Status == "" ||
			(w.Status == statusCompleted && (w.Updated.Before(w.Created) || w.Conclusion == "")) {
			return errors.New("invalid historical run")
		}
		if w.Status != statusCompleted || w.Updated.Before(start) || w.Updated.After(s.through) {
			continue
		}
		// The marker keeps newly imported summaries out of live restart state.
		payload := object{"Run": w, "Jobs": nil, "Historical": true}
		batch.Queue(`INSERT INTO runwatch_attempts(repo,run_id,attempt,observed_at,payload)
 VALUES ($1,$2,$3,$4,$5) ON CONFLICT(repo,run_id,attempt) DO UPDATE
 SET observed_at=excluded.observed_at,payload=excluded.payload
 WHERE runwatch_attempts.payload->'Run'->>'Status' <> 'completed'`, repo, w.ID, w.Attempt, w.Updated, payload)
	}
	last := len(p.Runs) < 100 || p.Runs[len(p.Runs)-1].Created.Before(start)
	if last {
		// Commit coverage with the last page, never on an incomplete scan.
		batch.Queue(`INSERT INTO runwatch_history(repo,through_at) VALUES($1,$2)
 ON CONFLICT(repo) DO UPDATE SET through_at=greatest(runwatch_history.through_at,excluded.through_at)`, repo, s.through)
	}
	if batch.Len() > 0 {
		if err := db.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
	}
	s.page++
	if last {
		s.page = -1
	}
	return nil
}

// Mirror complete(record) for older rows whose final job request failed.
// An earlier poll may have preserved an active job list on a finished run.
const needsJobHistory = `(payload->'Jobs'='null'::jsonb OR EXISTS (
 SELECT FROM jsonb_array_elements(nullif(payload->'Jobs','null'::jsonb)) AS j
 WHERE j->>'Status' IS DISTINCT FROM 'completed' OR COALESCE(j->>'Conclusion','')=''
 OR COALESCE(j->>'completed_at','0001-01-01T00:00:00Z')='0001-01-01T00:00:00Z'
))`

// Leave the latest 24h to the live collector. Walk older attempts in descending
// key order so a deleted workflow can't starve all the attempts behind it.
func (s *historyScan) fillJobs(ctx context.Context, db *pgxpool.Pool, repo string, api *client, now time.Time) error {
	if s.before.ID == 0 {
		s.before.ID = math.MaxInt64
	}
	rows, err := db.Query(ctx, `SELECT run_id,attempt FROM runwatch_attempts
 WHERE repo=$1 AND (run_id,attempt)<($2,$3) AND observed_at >= $4
 AND `+needsJobHistory+` AND payload->'Run'->>'Status'='completed'
 AND payload->'Run'->>'Conclusion' NOT IN ('cancelled','skipped','neutral')
 AND (payload->'Run'->>'updated_at')::timestamptz BETWEEN $4 AND $5
 ORDER BY run_id DESC,attempt DESC LIMIT $6`,
		repo, s.before.ID, s.before.Attempt, now.Add(-historyDepth), now.Add(-24*time.Hour), api.remaining)
	if err != nil {
		return err
	}
	refs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[attemptRef])
	if err != nil {
		return err
	}
	if len(refs) == 0 {
		s.before = attemptRef{}
		if s.page < 0 {
			s.retryAfter = now.Add(time.Hour)
		}
	}
	for _, ref := range refs {
		// Leave room for the last GitHub response and database write.
		deadline, limited := ctx.Deadline()
		if api.remaining == 0 || ctx.Err() != nil || (limited && time.Until(deadline) < time.Second) {
			break
		}
		jobs, err := api.jobs(ctx, run{ID: ref.ID, Attempt: ref.Attempt})
		s.before = ref
		if err != nil || !complete(record{Jobs: jobs}) {
			continue
		}
		if _, err := db.Exec(ctx, `UPDATE runwatch_attempts SET payload=jsonb_set(payload,'{Jobs}',$4::jsonb)
 WHERE repo=$1 AND run_id=$2 AND attempt=$3 AND `+needsJobHistory,
			repo, ref.ID, ref.Attempt, jobs); err != nil {
			return err
		}
	}
	return ctx.Err()
}
