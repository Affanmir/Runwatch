package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const serviceUnknown = "unknown"

const interval = 2 * time.Minute

type object map[string]any
type dashboard struct {
	Mode     string             `json:"mode"`
	Updated  time.Time          `json:"updated"`
	Repos    []string           `json:"repos"`
	Points   []point            `json:"points"`
	Pools    []object           `json:"pools"`
	Runs     []object           `json:"runs"`
	Findings []object           `json:"findings"`
	Errors   map[string]string  `json:"errors"`
	Service  string             `json:"service"`
	ARC      map[string]float64 `json:"arc"`
}

type app struct {
	db         *pgxpool.Pool
	repos      []string
	mode       string
	collectors map[string]*collector
	jobAlerts  jobAlertConfig
	mu         sync.RWMutex
	view       dashboard
}

func emptyView(mode string, repos []string) dashboard {
	return dashboard{
		Mode:     mode,
		Repos:    repos,
		Errors:   map[string]string{},
		ARC:      map[string]float64{},
		Service:  serviceUnknown,
		Runs:     []object{},
		Pools:    []object{},
		Findings: []object{},
		Points:   []point{},
	}
}

func (d *dashboard) add(repo string, r report, records map[int64]record) map[string]float64 {
	values := map[string]float64{
		statusQueued:  0,
		"running":     0,
		"approval":    0,
		"pending":     0,
		"oldest":      0,
		"longest":     0,
		"active":      float64(r.Active),
		"gaps":        float64(r.Gaps),
		"count_drift": float64(r.CountDrift),
		"backfill":    float64(r.Backfill),
		"stale":       0,
		"failed":      float64(r.Counts["failed_job"] + r.Counts["timed_out"]),
		"stuck":       float64(r.Counts["stuck_job"] + r.Counts["stuck_workflow"]),
		"regressions": float64(r.Counts["execution_regression"] + r.Counts["workflow_regression"]),
	}
	for _, kind := range []string{"failed_workflow", "queue_growth", "timed_out", "incomplete", "long_wait", "slow_pickup", "stuck_job", "stuck_workflow", "backlog", "execution_regression", "workflow_regression"} {
		values[kind] = float64(r.Counts[kind])
	}
	var wait, execution average
	for _, name := range runnerPools() {
		p := r.Pools[name]
		if p == nil {
			continue
		}
		values[statusQueued] += float64(p.Queued)
		values["running"] += float64(p.Running)
		values["oldest"] = max(values["oldest"], p.OldestWait)
		values["longest"] = max(values["longest"], p.LongestExecution)
		wait.TotalSeconds += p.Wait.TotalSeconds
		wait.Samples += p.Wait.Samples
		execution.TotalSeconds += p.Execution.TotalSeconds
		execution.Samples += p.Execution.Samples
		if p.Execution.Samples+p.Running+p.Queued > 0 {
			d.Pools = append(
				d.Pools,
				object{
					"name":        name,
					"repo":        repo,
					statusQueued:  p.Queued,
					"running":     p.Running,
					"wait":        p.Wait.Mean(),
					"waitSamples": p.Wait.Samples,
					"execution":   p.Execution.Mean(),
					"oldest":      p.OldestWait,
					"longest":     p.LongestExecution,
					"samples":     p.Execution.Samples,
				},
			)
		}
	}
	for k, a := range map[string]average{"wait": wait, "execution": execution, "duration": r.Workflow} {
		if a.Samples > 0 {
			values[k] = a.Mean()
		}
		values[k+"_samples"] = float64(a.Samples)
	}
	var successes, failures int
	for _, rec := range records {
		w := rec.Run
		if w.Status == "waiting" {
			values["approval"]++
		}
		if w.Status == "pending" || w.Status == "requested" {
			values["pending"]++
		}
		if w.Status == statusCompleted {
			if w.Conclusion == statusSuccess {
				successes++
			} else if failed(w.Conclusion) {
				failures++
			}
		}
		start := w.Created
		if w.Attempt > 1 {
			start = w.Started
		}
		end := w.Updated
		if w.Status != statusCompleted {
			end = r.At
		}
		duration, measured := elapsed(start, end)
		d.Runs = append(
			d.Runs,
			object{
				"repo":       repo,
				"id":         w.ID,
				"workflow":   w.Name,
				"status":     w.Status,
				"conclusion": w.Conclusion,
				"created":    w.Created,
				"duration":   duration,
				"measured":   measured,
				"attempt":    w.Attempt,
			},
		)
	}
	if successes+failures > 0 {
		values["success_rate"] = float64(successes) * 100 / float64(successes+failures)
	}
	for _, f := range r.Findings {
		d.Findings = append(
			d.Findings,
			object{
				"repo":     repo,
				"kind":     f.Kind,
				"pool":     f.Pool,
				"runId":    f.RunID,
				"jobId":    f.JobID,
				"value":    f.Value,
				"baseline": f.Baseline,
			},
		)
	}
	return values
}

func (a *app) publish(d dashboard) {
	slices.SortFunc(d.Runs, func(x, y object) int {
		left, _ := x["created"].(time.Time)
		right, _ := y["created"].(time.Time)
		return right.Compare(left)
	})
	a.mu.Lock()
	a.view = d
	a.mu.Unlock()
}

func (a *app) load(ctx context.Context) error {
	d := emptyView(a.mode, a.repos)
	var err error
	d.Points, err = history(ctx, a.db, a.repos)
	if err != nil {
		return err
	}
	a.collectors = map[string]*collector{}
	for _, repo := range a.repos {
		rec, err := restore(ctx, a.db, repo)
		if err != nil {
			return err
		}
		a.collectors[repo] = &collector{records: rec}
		// Attempt history can contain jobs no longer returned by GitHub.
		// Only a fresh poll can establish current workload and findings.
		if len(rec) > 0 {
			d.add(repo, report{At: time.Now()}, rec)
		}
	}
	a.publish(d)
	return nil
}

type observation struct {
	report report
	api    client
	err    error
}

func (a *app) refresh(ctx context.Context) error {
	ctx, cancelRound := context.WithTimeout(ctx, 110*time.Second)
	defer cancelRound()
	d := emptyView(a.mode, a.repos)
	now := time.Now().UTC()
	token := fileValue("GITHUB_TOKEN_FILE")
	if a.mode == "app" {
		var err error
		token, err = appToken(ctx, a.repos)
		if err != nil {
			log.Print("GitHub App credentials unavailable")
		}
	}
	items := make([]observation, len(a.repos))
	var wg sync.WaitGroup
	for i, repo := range a.repos {
		wg.Go(func() {
			a.observe(ctx, repo, token, now, i, &items[i])
		})
	}
	if a.mode != sourceDemo {
		d.Service, d.ARC = readSignals(ctx)
	}
	wg.Wait()
	metrics := map[string]map[string]float64{}
	var breaches []jobBreach
	for i, repo := range a.repos {
		item := items[i]
		records := a.collectors[repo].records
		var values map[string]float64
		if item.err != nil {
			d.Errors[repo] = item.err.Error()
			d.add(repo, report{At: now}, records)
			values = map[string]float64{"stale": 1}
			records = nil
		} else {
			values = d.add(repo, item.report, records)
			breaches = a.jobAlerts.collect(breaches, repo, records, now)
			if item.report.Gaps > 0 {
				d.Errors[repo] = fmt.Sprintf("Incomplete job data · %d affected", item.report.Gaps)
			}
		}
		if item.api.requests > 0 {
			values["api_latency"] = item.api.latency.Seconds() / float64(item.api.requests)
			values["rate_remaining"] = float64(item.api.quota)
		}
		if d.Service != serviceUnknown {
			values["service_issue"] = 0
			if d.Service != "operational" {
				values["service_issue"] = 1
			}
		}
		for k, v := range d.ARC {
			values["arc_"+k] = v
		}
		if err := persist(ctx, a.db, point{now, repo, values}, records); err != nil {
			return err
		}
		metrics[repo] = values
		log.Printf(
			"poll %s runs=%d active=%g gaps=%g stale=%g",
			repo,
			len(records),
			values["active"],
			values["gaps"],
			values["stale"],
		)
	}
	points, err := history(ctx, a.db, a.repos)
	if err != nil {
		return err
	}
	d.Points = points
	d.Updated = now
	a.publish(d)
	aggregateErr := evaluateAlerts(ctx, a.db, metrics)
	return errors.Join(aggregateErr, newAlertService(a.db).deliverJobs(ctx, a.jobAlerts, breaches))
}

func demoData(at time.Time, index int) map[int64]record {
	data := map[int64]record{}
	base := at.Truncate(20 * time.Minute)
	for i := range 65 {
		rec := demoAttempt(base, index, i)
		data[rec.Run.ID] = rec
	}
	return data
}

func demoAttempt(base time.Time, index, i int) record {
	id := base.Unix()/1200 - int64(i)
	end := base.Add(-time.Duration(i*20+index) * time.Minute)
	start := end.Add(-time.Duration(75+id%120) * time.Second)
	created := start.Add(-time.Duration(5+id%25) * time.Second)
	status, conclusion := statusCompleted, statusSuccess
	if id%13 == 0 {
		conclusion = conclusionFailure
	}
	if i == 0 {
		status = statusRunning
		conclusion = ""
		end = time.Time{}
	}
	return record{
		Run: run{
			ID:         id,
			Name:       []string{"Build and test", "Release"}[i%2],
			Workflow:   id%2 + 1,
			Attempt:    1,
			Created:    created,
			Updated:    end,
			Status:     status,
			Conclusion: conclusion,
		},
		Jobs: []job{
			{
				ID:         id,
				Name:       "build",
				Labels:     []string{"ubuntu-latest"},
				Created:    created,
				Started:    start,
				Completed:  end,
				Status:     status,
				Conclusion: conclusion,
			},
		},
	}
}

func (a *app) observe(ctx context.Context, repo, token string, now time.Time, i int, item *observation) {
	cc := a.collectors[repo]

	if a.mode == sourceDemo {
		cc.records = demoData(now, i)
		item.report = analyze(cc.records, now, cc.previous)
		for _, rec := range cc.records {
			if rec.Run.Status != statusCompleted {
				item.report.Active++
			}
		}
		cc.previous = &item.report
		return
	}
	if token == "" && a.mode != "gh" {
		item.err = errors.New("GitHub authorization unavailable")
		return
	}
	item.api = client{
		base:      "https://api.github.com/repos/" + repo + "/actions/runs",
		token:     token,
		cli:       a.mode == "gh",
		remaining: min(40, 120/len(a.repos)),
	}
	poll, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	item.report, item.err = cc.poll(poll, &item.api, now)
	if item.err == nil && item.report.Backfill == 0 && item.api.remaining > 0 {
		if err := cc.archive.advance(poll, a.db, repo, &item.api, now); err != nil {
			log.Printf("history import deferred for %s (%T)", repo, err)
		}
	}
}

// The UI needs only the latest health flags. Keep the full observation series
// available to API clients and the Prometheus exporter.
func (d dashboard) latestHealth() []point {
	latest := make(map[string]point, len(d.Repos))
	for _, p := range d.Points {
		latest[p.Repo] = p
	}
	result := make([]point, 0, len(latest))
	for _, name := range d.Repos {
		p, ok := latest[name]
		if !ok {
			continue
		}
		p.Metrics = map[string]float64{"stale": p.Metrics["stale"], "backfill": p.Metrics["backfill"]}
		result = append(result, p)
	}
	return result
}
