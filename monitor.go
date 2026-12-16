package main

import (
	"cmp"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	statusCompleted   = "completed"
	statusQueued      = "queued"
	conclusionFailure = "failure"
	statusSuccess     = "success"
	statusRunning     = "in_progress"
	recentWindow      = 15 * time.Minute
	waitLimit         = 300
)

type run struct {
	Name       string    `json:"Name"`
	ID         int64     `json:"ID"`
	Workflow   int64     `json:"workflow_id"`
	Attempt    int       `json:"run_attempt"`
	Status     string    `json:"Status"`
	Conclusion string    `json:"Conclusion"`
	Created    time.Time `json:"created_at"`
	Started    time.Time `json:"run_started_at"`
	Updated    time.Time `json:"updated_at"`
}

type job struct {
	ID         int64     `json:"ID"`
	Name       string    `json:"Name"`
	Status     string    `json:"Status"`
	Conclusion string    `json:"Conclusion"`
	Labels     []string  `json:"Labels"`
	Created    time.Time `json:"created_at"`
	Started    time.Time `json:"started_at"`
	Completed  time.Time `json:"completed_at"`
}

type record struct {
	Run  run   `json:"Run"`
	Jobs []job `json:"Jobs"`
}

type average struct {
	TotalSeconds float64
	Samples      int
}

func (a *average) add(v float64) { a.TotalSeconds += v; a.Samples++ }
func (a *average) Mean() float64 {
	if a.Samples == 0 {
		return 0
	}
	return a.TotalSeconds / float64(a.Samples)
}

type pool struct {
	Queued, Running, Growth      int
	OldestWait, LongestExecution float64
	Wait, Execution              average
}
type finding struct {
	Kind, Pool      string
	RunID, JobID    int64
	Value, Baseline float64
}
type report struct {
	Active, Gaps, CountDrift int
	Backfill                 int
	At                       time.Time
	Runs                     int
	Pools                    map[string]*pool
	Workflow                 average
	Counts                   map[string]int
	Findings                 []finding
}

func runnerPools() []string {
	names := []string{"github", "other"}
	for label := range strings.SplitSeq(os.Getenv("RUNNER_POOLS"), ",") {
		if label != "" {
			names = append(names, label)
		}
	}
	return names
}

func runner(labels, pools []string) string {
	for _, label := range labels {
		if slices.Contains(pools[2:], label) {
			return label
		}
	}
	for _, label := range labels {
		if !slices.Contains(labels, "self-hosted") &&
			(strings.HasPrefix(label, "ubuntu-") || strings.HasPrefix(label, "macos-") || strings.HasPrefix(label, "windows-")) {
			return "github"
		}
	}
	return "other"
}

type series struct {
	workflow   int64
	pool, name string
}
type sample struct {
	at           time.Time
	seconds      float64
	runID, jobID int64
}

func elapsed(start, end time.Time) (float64, bool) {
	if start.IsZero() || end.Before(start) {
		return 0, false
	}
	return end.Sub(start).Seconds(), true
}

func (r *report) flag(kind, p string, runID, jobID int64, value, baseline float64) {
	r.Counts[kind]++
	r.Findings = append(r.Findings, finding{kind, p, runID, jobID, value, baseline})
}

func analyze(records map[int64]record, now time.Time, previous *report) report {
	r := report{At: now, Runs: len(records), Pools: map[string]*pool{}, Counts: map[string]int{}}
	pools := runnerPools()
	for _, name := range pools {
		r.Pools[name] = &pool{}
	}
	history := map[series][]sample{}
	for id, rec := range records {
		r.observeRun(id, rec.Run, history)
		for _, j := range rec.Jobs {
			r.observeJob(id, rec.Run, j, runner(j.Labels, pools), history)
		}
	}
	for name, p := range r.Pools {
		if previous != nil && previous.Pools[name] != nil && p.Queued > previous.Pools[name].Queued {
			p.Growth = previous.Pools[name].Growth + 1
		}
		if p.Queued >= 5 {
			r.flag("backlog", name, 0, 0, float64(p.Queued), 0)
		}
		if p.Growth >= 2 && p.Queued >= 3 {
			r.flag("queue_growth", name, 0, 0, float64(p.Queued), 0)
		}
	}
	for key, points := range history {
		r.regression(key, points)
	}
	return r
}

func (r *report) observeRun(id int64, w run, history map[series][]sample) {
	switch {
	case w.Status != statusCompleted:
		start := w.Created
		if w.Attempt > 1 {
			start = w.Started
		}
		if age, ok := elapsed(start, r.At); ok && age >= 7200 {
			r.flag("stuck_workflow", "", id, 0, age, 0)
		}
	case w.Conclusion == statusSuccess && w.Attempt == 1:
		// updated_at approximates completion. Retries retain the original creation time.
		if d, ok := elapsed(w.Created, w.Updated); ok {
			r.Workflow.add(d)
			key := series{workflow: w.Workflow}
			history[key] = append(history[key], sample{w.Updated, d, id, 0})
		}
	case failed(w.Conclusion) && r.At.Sub(w.Updated) <= recentWindow:
		r.flag("failed_workflow", "", id, 0, 0, 0)
	}
}

func (r *report) observeJob(id int64, w run, j job, name string, history map[series][]sample) {
	p := r.Pools[name]
	flag := func(kind string, value float64) {
		if kind == "incomplete" && w.Status == statusCompleted && r.At.Sub(w.Updated) > recentWindow {
			return
		}
		r.flag(kind, name, id, j.ID, value, 0)
	}
	if (j.Status == statusRunning || (j.Status == statusCompleted && j.Conclusion == statusSuccess)) &&
		r.At.Sub(j.Started) <= recentWindow {
		if wait, ok := elapsed(j.Created, j.Started); ok && wait >= waitLimit {
			flag("slow_pickup", wait)
		}
	}
	if j.Status != statusCompleted && w.Status == statusCompleted {
		flag("incomplete", 0)
		return
	}
	switch j.Status {
	case statusQueued:
		p.Queued++
		if wait, ok := elapsed(j.Created, r.At); ok {
			p.OldestWait = max(p.OldestWait, wait)
			if wait >= waitLimit {
				flag("long_wait", wait)
			}
		} else if j.Created.IsZero() {
			flag("incomplete", 0)
		}
	case statusRunning:
		p.Running++
		if age, ok := elapsed(j.Started, r.At); ok {
			p.LongestExecution = max(p.LongestExecution, age)
			if age >= 3600 {
				flag("stuck_job", age)
			}
		} else if j.Started.IsZero() {
			flag("incomplete", 0)
		}
	case statusCompleted:
		if d, ok := r.completedJob(j, p, flag); ok {
			key := series{w.Workflow, name, j.Name}
			history[key] = append(history[key], sample{j.Completed, d, id, j.ID})
		}
	}
}

func (r *report) completedJob(j job, p *pool, flag func(string, float64)) (float64, bool) {
	switch j.Conclusion {
	case "skipped", "cancelled", "neutral":
		return 0, false
	}
	if j.Completed.IsZero() || j.Conclusion == "" {
		flag("incomplete", 0)
		return 0, false
	}
	if failed(j.Conclusion) && r.At.Sub(j.Completed) <= recentWindow {
		if j.Conclusion == timedOut {
			flag(timedOut, 0)
		} else {
			flag("failed_job", 0)
		}
	}
	if j.Conclusion != statusSuccess {
		return 0, false
	}
	d, ok := elapsed(j.Started, j.Completed)
	if !ok {
		flag("incomplete", 0)
		return 0, false
	}
	p.Execution.add(d)
	if wait, valid := elapsed(j.Created, j.Started); valid {
		p.Wait.add(wait)
	}
	return d, true
}

func failed(conclusion string) bool {
	switch conclusion {
	case conclusionFailure, timedOut, "startup_failure", "stale", "action_required":
		return true
	}
	return false
}

func (r *report) regression(key series, points []sample) {
	if len(points) < 20 {
		return
	}
	slices.SortFunc(points, func(a, b sample) int {
		return cmp.Or(b.at.Compare(a.at), cmp.Compare(b.runID, a.runID), cmp.Compare(b.jobID, a.jobID))
	})
	latest := points[0]
	if r.At.Sub(latest.at) > time.Hour {
		return
	}
	var recent, baseline average
	for i, p := range points[:20] {
		if i < 5 {
			recent.add(p.seconds)
		} else {
			baseline.add(p.seconds)
		}
	}
	if recent.Mean() >= max(baseline.Mean()*1.5, baseline.Mean()+60) {
		kind := "execution_regression"
		if key.pool == "" {
			kind = "workflow_regression"
		}
		r.flag(kind, key.pool, latest.runID, latest.jobID, recent.Mean(), baseline.Mean())
	}
}
