package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
)

func githubHTTPClient() *http.Client {
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type client struct {
	base, token     string
	remaining       int
	countDrift      int
	cli             bool
	latency         time.Duration
	requests, quota int
}

func (c *client) get(ctx context.Context, path string, out any) error {
	if c.remaining <= 0 {
		return errors.New("poll request budget exhausted")
	}
	c.remaining--
	start := time.Now()
	defer func() { c.latency += time.Since(start); c.requests++ }()
	if c.cli {
		return c.gh(ctx, path, out)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return errors.New("invalid request")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-Github-Api-Version", "2022-11-28")
	resp, err := githubHTTPClient().Do(req)
	if err != nil {
		return errors.New("GitHub request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if stopOnStatus(resp.StatusCode) {
			c.remaining = 0
		}
		return fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	c.quota, _ = strconv.Atoi(resp.Header.Get("X-Ratelimit-Remaining"))
	if n, err := strconv.Atoi(resp.Header.Get("X-Ratelimit-Remaining")); err == nil && n < 100 {
		c.remaining = 0
		return errors.New("GitHub rate limit reserve reached")
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return errors.New("invalid GitHub response")
	}
	return nil
}

func stopOnStatus(status int) bool {
	return status == http.StatusForbidden || status == http.StatusUnauthorized || status == http.StatusTooManyRequests
}

type page struct {
	Total *int  `json:"total_count"`
	Runs  []run `json:"workflow_runs"`
	Jobs  []job `json:"jobs"`
}

func (c *client) runs(ctx context.Context, status string) ([]run, error) {
	var all []run
	for n := 1; ; n++ {
		path := fmt.Sprintf("?per_page=100&page=%d", n)
		if status != "" {
			path += "&status=" + status
		}
		var p page
		if err := c.get(ctx, path, &p); err != nil {
			return nil, err
		}
		if p.Total == nil || p.Runs == nil {
			return nil, errors.New("missing runs")
		}
		for _, w := range p.Runs {
			if w.ID <= 0 || w.Attempt < 1 || w.Status == "" || w.Created.IsZero() {
				return nil, errors.New("invalid run")
			}
		}
		all = append(all, p.Runs...)
		// The unfiltered page is only for recent history. Never truncate active searches.
		if status == "" || len(all) >= *p.Total {
			return all, nil
		}
		if len(p.Runs) < 100 || n >= 10 {
			// GitHub total_count can lag the actual page as jobs finish. Keep usable results.
			c.countDrift += *p.Total - len(all)
			return all, nil
		}
	}
}

func (c *client) jobs(ctx context.Context, w run) ([]job, error) {
	// A non-nil empty slice means GitHub confirmed zero jobs. Nil means unresolved.
	all := []job{}
	seen := map[int64]bool{}
	for n := 1; ; n++ {
		path := fmt.Sprintf("/%d/attempts/%d/jobs?per_page=100&page=%d", w.ID, w.Attempt, n)
		var p page
		if err := c.get(ctx, path, &p); err != nil {
			return nil, err
		}
		if p.Total == nil || p.Jobs == nil {
			return nil, errors.New("missing jobs")
		}
		for _, j := range p.Jobs {
			if j.ID <= 0 || seen[j.ID] || j.Status == "" {
				return nil, errors.New("invalid or duplicate job")
			}
			seen[j.ID] = true
		}
		all = append(all, p.Jobs...)
		if len(all) >= *p.Total {
			return all, nil
		}
		if len(p.Jobs) < 100 {
			return nil, errors.New("incomplete jobs")
		}
	}
}

type collector struct {
	records     map[int64]record
	previous    *report
	historyPage int
	archive     historyScan
}

// Walk older run summaries over several polls without spending the live job budget.
// Unfiltered pages avoid the 1,000-result search cap on busy repositories.
func (s *collector) olderRuns(ctx context.Context, c *client, now time.Time, pending map[int64]run) {
	if s.historyPage < 0 {
		return
	}
	if s.historyPage == 0 {
		s.historyPage = 2
	}
	for i := 0; i < 4 && c.remaining > 12; i++ {
		var p page
		if err := c.get(ctx, fmt.Sprintf("?per_page=100&page=%d", s.historyPage), &p); err != nil || p.Runs == nil {
			return
		}
		for _, w := range p.Runs {
			if w.Status != statusCompleted || w.ID < 1 || w.Attempt < 1 || w.Created.IsZero() ||
				now.Sub(w.Created) > 24*time.Hour {
				continue
			}
			if _, ok := pending[w.ID]; !ok {
				pending[w.ID] = w
			}
		}
		if len(p.Runs) < 100 || now.Sub(p.Runs[len(p.Runs)-1].Created) > 24*time.Hour {
			s.historyPage = -1
			return
		}
		s.historyPage++
	}
}

func (s *collector) listRuns(ctx context.Context, c *client, now time.Time) (map[int64]run, error) {
	// Read active states first. The latest page wins if a run transitioned while listing.
	pending := map[int64]run{}
	for _, status := range []string{"requested", "waiting", "pending", statusQueued, "in_progress"} {
		runs, err := c.runs(ctx, status)
		if err != nil {
			return nil, err
		}
		for _, w := range runs {
			pending[w.ID] = w
		}
	}
	recent, err := c.runs(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, w := range recent {
		pending[w.ID] = w
	}
	if len(recent) == 100 {
		s.olderRuns(ctx, c, now, pending)
	}
	return pending, nil
}

func (s *collector) reconcile(
	ctx context.Context,
	c *client,
	now time.Time,
	pending map[int64]run,
) (map[int64]record, int) {
	next := map[int64]record{}
	gaps := 0
	for id, old := range s.records {
		if old.Run.Status == statusCompleted {
			if now.Sub(old.Run.Updated) < 24*time.Hour {
				next[id] = old
				if _, exists := pending[id]; !exists && !complete(old) {
					pending[id] = old.Run
				}
			}
			continue
		}
		if _, ok := pending[id]; !ok {
			// A long-running job can finish outside the newest page, or be deleted.
			var w run
			if c.remaining < 10 || c.get(ctx, fmt.Sprintf("/%d", id), &w) != nil || w.ID != id || w.Attempt < 1 ||
				w.Status == "" {
				gaps++
				continue
			}
			pending[id] = w
		}
	}
	return next, gaps
}

func prioritizeRuns(pending map[int64]run) []run {
	ordered := make([]run, 0, len(pending))
	for _, w := range pending {
		ordered = append(ordered, w)
	}
	// Always cover live runs before historical backfill. Prefer older live and newer finished runs.
	slices.SortFunc(ordered, func(a, b run) int {
		if a.Status == statusCompleted && b.Status == statusCompleted {
			return cmp.Or(b.Updated.Compare(a.Updated), cmp.Compare(b.ID, a.ID))
		}
		if a.Status == statusCompleted {
			return 1
		}
		if b.Status == statusCompleted {
			return -1
		}
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID))
	})
	return ordered
}

func (s *collector) poll(ctx context.Context, c *client, now time.Time) (report, error) {
	pending, err := s.listRuns(ctx, c, now)
	if err != nil {
		return report{}, err
	}
	next, gaps := s.reconcile(ctx, c, now, pending)
	ordered := prioritizeRuns(pending)
	active, missing := 0, 0
	for _, w := range ordered {
		if w.Status == statusCompleted {
			if now.Sub(w.Updated) >= 24*time.Hour {
				continue
			}
			if old, ok := next[w.ID]; ok && old.Run.Attempt == w.Attempt && old.Run.Updated.Equal(w.Updated) &&
				complete(old) {
				continue
			}
			if deadline, ok := ctx.Deadline(); c.remaining == 0 || (ok && time.Until(deadline) < 15*time.Second) {
				missing++
				next[w.ID] = record{Run: w}
				continue
			}
		} else {
			active++
		}
		jobs, err := c.jobs(ctx, w)
		if err != nil {
			gaps++
			// Keep workflow age and activity visible even if job details cannot be fetched.
			next[w.ID] = record{Run: w}
			continue
		}
		next[w.ID] = record{w, jobs}
	}
	previous := s.previous
	if previous != nil && now.Sub(previous.At) > 3*interval {
		s.archive.rescan = true
	}
	if gaps > 0 || previous != nil && (previous.Gaps > 0 || now.Sub(previous.At) > 2*interval) {
		previous = nil
	}
	r := analyze(next, now, previous)
	r.Active = active
	r.Gaps = gaps
	r.CountDrift = c.countDrift
	r.Backfill = missing
	s.records = next
	s.previous = &r
	return r, nil
}

func complete(rec record) bool {
	if rec.Jobs == nil {
		return false
	}
	for _, j := range rec.Jobs {
		if j.Status != statusCompleted || j.Conclusion == "" || j.Completed.IsZero() {
			return false
		}
	}
	return true
}
