package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

type trendBucket struct {
	At              time.Time `json:"at"`
	Pass            *float64  `json:"pass"`
	Duration        *float64  `json:"duration"`
	Wait            *float64  `json:"wait"`
	Execution       *float64  `json:"execution"`
	Runs            int       `json:"runs"`
	Failures        int       `json:"failures"`
	DurationSamples int       `json:"durationSamples"`
	Jobs            int       `json:"jobs"`
	WaitSamples     int       `json:"waitSamples"`
	Pending         int       `json:"pending"`
}

type trendSummary struct {
	trendBucket
	Complete bool `json:"complete"`
}

type trendResponse struct {
	Start    time.Time     `json:"start"`
	End      time.Time     `json:"end"`
	Buckets  []trendBucket `json:"buckets"`
	Current  trendSummary  `json:"current"`
	Previous trendSummary  `json:"previous"`
}

type trendTotals struct {
	runs, failures, pending   int
	duration, wait, execution average
}

// Each persisted attempt contributes once, including any successful jobs on
// failed workflows. Keep the entire attempt in its workflow completion bucket.
func (t *trendTotals) add(rec record) {
	switch {
	case rec.Run.Conclusion == statusSuccess:
		if d, ok := elapsed(rec.Run.Created, rec.Run.Updated); ok && rec.Run.Attempt == 1 {
			t.duration.add(d)
		}
	case failed(rec.Run.Conclusion):
		t.failures++
	default:
		return
	}
	t.runs++
	if !complete(rec) {
		t.pending++
		return
	}
	for _, j := range rec.Jobs {
		if j.Status != statusCompleted || j.Conclusion != statusSuccess {
			continue
		}
		if d, ok := elapsed(j.Started, j.Completed); ok {
			t.execution.add(d)
			if w, valid := elapsed(j.Created, j.Started); valid {
				t.wait.add(w)
			}
		}
	}
}

func measuredMean(a average) *float64 {
	if a.Samples == 0 {
		return nil
	}
	value := a.Mean()
	return &value
}

func (t trendTotals) bucket(at time.Time) trendBucket {
	b := trendBucket{At: at, Runs: t.runs, Failures: t.failures, Pending: t.pending,
		Duration: measuredMean(t.duration), DurationSamples: t.duration.Samples,
		Wait: measuredMean(t.wait), WaitSamples: t.wait.Samples,
		Execution: measuredMean(t.execution), Jobs: t.execution.Samples}
	if t.runs > 0 {
		rate := 100 * float64(t.runs-t.failures) / float64(t.runs)
		b.Pass = &rate
	}
	return b
}

type trendWindow struct {
	from, start, end  time.Time
	width             time.Duration
	buckets           []trendTotals
	current, previous trendTotals
}

var trendCounts = map[int]int{1: 12, 6: 24, 24: 24, 168: 14, 336: 14}

func newTrendWindow(end time.Time, hours int) *trendWindow {
	span := time.Duration(hours) * time.Hour
	n := trendCounts[hours]
	return &trendWindow{
		from:    end.Add(-2 * span),
		start:   end.Add(-span),
		end:     end,
		width:   span / time.Duration(n),
		buckets: make([]trendTotals, n),
	}
}

func (w *trendWindow) add(rec record) {
	at := rec.Run.Updated
	if rec.Run.Status != statusCompleted || at.Before(w.from) || !at.Before(w.end) {
		return
	}
	if at.Before(w.start) {
		w.previous.add(rec)
		return
	}
	w.current.add(rec)
	w.buckets[at.Sub(w.start)/w.width].add(rec)
}

func (w *trendWindow) result(current, previous bool) trendResponse {
	result := trendResponse{
		Start: w.start, End: w.end, Buckets: make([]trendBucket, len(w.buckets)),
		Current:  trendSummary{w.current.bucket(w.start), current},
		Previous: trendSummary{w.previous.bucket(w.from), previous},
	}
	for i, t := range w.buckets {
		result.Buckets[i] = t.bucket(w.start.Add(time.Duration(i) * w.width))
	}
	return result
}

// Use actual poll continuity and finished imports, independent of workflow
// volume. An idle repository can have full coverage and no timing samples.
const trendCoverage = `
WITH spans AS (
 SELECT repo,tstzrange(observed_at-interval '2 minutes',observed_at+interval '4 minutes','[]') AS span
 FROM runwatch_observations WHERE repo=ANY($1::text[]) AND observed_at BETWEEN $2::timestamptz - interval '4 minutes' AND $4
 AND COALESCE(metrics->>'stale','0')='0'
 UNION ALL
 SELECT repo,tstzrange(through_at-interval '672 hours',through_at,'[]')
 FROM runwatch_history WHERE repo=ANY($1)
), coverage AS (SELECT repo,range_agg(span) AS covered FROM spans GROUP BY repo)
SELECT count(*) FILTER(WHERE covered @> tstzrange($3,$4)) = cardinality($1),
       count(*) FILTER(WHERE covered @> tstzrange($2,$3)) = cardinality($1)
FROM coverage`

func (a *app) readTrends(ctx context.Context, repos []string, w *trendWindow) (trendResponse, error) {
	if a.mode == sourceDemo {
		base := w.end.Truncate(20 * time.Minute)
		for _, repo := range repos {
			index := slices.Index(a.repos, repo)
			for i := 1; base.Add(-time.Duration(i)*20*time.Minute).Compare(w.from) >= 0; i++ {
				w.add(demoAttempt(base, index, i))
			}
		}
		return w.result(true, true), nil
	}
	var current, previous bool
	if err := a.db.QueryRow(ctx, trendCoverage, repos, w.from, w.start, w.end).Scan(&current, &previous); err != nil {
		return trendResponse{}, err
	}
	// observed_at can be refreshed by subsequent polls. The actual partition
	// uses updated_at inside add, never the number or time of observations.
	rows, err := a.db.Query(ctx, `SELECT payload FROM runwatch_attempts
 WHERE repo=ANY($1) AND observed_at >= $2 AND payload->'Run'->>'Status'='completed'`, repos, w.from)
	if err != nil {
		return trendResponse{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec record
		if err := rows.Scan(&rec); err != nil {
			return trendResponse{}, err
		}
		w.add(rec)
	}
	return w.result(current, previous), rows.Err()
}

type trendKey struct {
	repo  string
	hours int
}

type trendEntry struct {
	mu   sync.Mutex
	data trendResponse
}

// Share one calculation for concurrent viewers. The validated key space is
// capped at five periods times (ten configured repositories + all).
func (a *app) trendHandler() http.HandlerFunc {
	cache := make(map[trendKey]*trendEntry)
	for hours := range trendCounts {
		cache[trendKey{"", hours}] = &trendEntry{}
		for _, repo := range a.repos {
			cache[trendKey{repo, hours}] = &trendEntry{}
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		hours, err := strconv.Atoi(q.Get("hours"))
		repo := q.Get("repo")
		cached := cache[trendKey{repo, hours}]
		if err != nil || cached == nil {
			http.Error(w, "Unknown period or repository", http.StatusBadRequest)
			return
		}
		repos := a.repos
		if repo != "" {
			repos = []string{repo}
		}
		data, err := cached.get(r.Context(), a, repos, hours)
		if err != nil {
			http.Error(w, "History unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(data); err != nil {
			return
		}
	}
}

func (e *trendEntry) get(ctx context.Context, a *app, repos []string, hours int) (trendResponse, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Keep filter results on the same clock until the next published poll.
	a.mu.RLock()
	end := a.view.Updated
	a.mu.RUnlock()
	if time.Since(end) > 3*interval {
		end = time.Now().UTC().Truncate(time.Minute)
	}
	if end.Equal(e.data.End) {
		return e.data, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := a.readTrends(ctx, repos, newTrendWindow(end, hours))
	if err == nil {
		e.data = data
	}
	return data, err
}
