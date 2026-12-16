package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

func success(id int64, offset, runtime time.Duration) record {
	end := ago(offset)
	start := end.Add(-runtime)
	created := start.Add(-30 * time.Second)
	return record{
		Run: run{
			ID:         id,
			Workflow:   10,
			Status:     "completed",
			Conclusion: "success",
			Attempt:    1,
			Created:    created,
			Updated:    end,
		},
		Jobs: []job{
			{
				ID:         id,
				Name:       "build",
				Status:     "completed",
				Conclusion: "success",
				Created:    created,
				Started:    start,
				Completed:  end,
				Labels:     []string{"ubuntu-latest"},
			},
		},
	}
}

func TestDurations(t *testing.T) {
	records := map[int64]record{}
	for i := range 20 {
		d := 100 * time.Second
		if i < 5 {
			d = 200 * time.Second
		}
		records[int64(i+1)] = success(int64(i+1), time.Duration(i)*time.Minute, d)
	}
	r := analyze(records, now, nil)
	p := r.Pools["github"]
	if p.Wait.Mean() != 30 || p.Execution.Mean() != 125 || r.Workflow.Mean() != 155 {
		t.Fatalf("bad durations: %+v %+v", p, r.Workflow)
	}
	if r.Counts["execution_regression"] != 1 || r.Counts["workflow_regression"] != 1 {
		t.Fatal(r)
	}
	delete(records, 20)
	if len(analyze(records, now, nil).Findings) != 0 {
		t.Fatal("short baseline")
	}
	records[20] = success(20, time.Hour, 100*time.Second)
	records[20].Jobs[0].Name = "lint"
	if analyze(records, now, nil).Counts["execution_regression"] != 0 {
		t.Fatal("mixed job types")
	}
}

func TestActiveAndConclusions(t *testing.T) {
	active := record{Run: run{Status: "in_progress", Created: ago(3 * time.Hour)}, Jobs: []job{
		{ID: 1, Status: "queued", Created: ago(5 * time.Minute), Labels: []string{"ubuntu-latest"}},
		{ID: 2, Status: "waiting", Created: ago(time.Hour)},
		{ID: 3, Status: "in_progress", Started: ago(time.Hour)},
		{ID: 4, Status: "completed", Conclusion: "failure", Completed: now},
		{ID: 5, Status: "completed", Conclusion: "timed_out", Completed: now},
		{ID: 6, Status: "completed", Conclusion: "cancelled", Completed: now},
		{ID: 7, Status: "completed", Conclusion: "skipped", Completed: now},
		{ID: 8, Status: "completed", Conclusion: "success"},
	}}
	r := analyze(map[int64]record{1: active}, now, nil)
	for _, kind := range []string{"long_wait", "stuck_job", "stuck_workflow", "failed_job", "timed_out", "incomplete"} {
		if r.Counts[kind] != 1 {
			t.Errorf("%s: %v", kind, r.Counts)
		}
	}
	if r.Pools["github"].Queued != 1 || r.Pools["other"].Queued != 0 || r.Pools["other"].Running != 1 {
		t.Fatal(r)
	}
}

func TestGrowth(t *testing.T) {
	a := record{Run: run{Status: "queued", Created: now}}
	var prev *report
	for n := 1; n <= 5; n++ {
		a.Jobs = append(a.Jobs, job{ID: int64(n), Status: "queued", Created: now})
		r := analyze(map[int64]record{1: a}, now, prev)
		prev = &r
	}
	if prev.Counts["queue_growth"] != 1 || prev.Counts["backlog"] != 1 {
		t.Fatal(prev)
	}
	if analyze(map[int64]record{1: a}, now, prev).Counts["queue_growth"] != 0 {
		t.Fatal("no growth")
	}
}

func TestRerunAndLatePickup(t *testing.T) {
	item := success(1, time.Minute, time.Minute)
	item.Run.Attempt = 2
	item.Jobs[0].Created = ago(12 * time.Minute)
	r := analyze(map[int64]record{1: item}, now, nil)
	if r.Workflow.Samples != 0 || r.Counts["slow_pickup"] != 1 || r.Pools["github"].Wait.Mean() != 600 {
		t.Fatal(r)
	}
	item.Jobs[0].Conclusion = "failure"
	if analyze(map[int64]record{1: item}, now.Add(time.Hour), nil).Counts["failed_job"] != 0 {
		t.Fatal("old failure should expire")
	}
}

func TestRunnerPools(t *testing.T) {
	t.Setenv("RUNNER_POOLS", "build,,release,")
	names := runnerPools()
	if !slices.Equal(names, []string{"github", "other", "build", "release"}) {
		t.Fatal(names)
	}
	for _, test := range []struct {
		labels []string
		want   string
	}{
		{[]string{"ubuntu-latest", "build"}, "build"},
		{[]string{"self-hosted", "ubuntu-latest"}, "other"},
		{[]string{"windows-latest"}, "github"},
		{[]string{"unconfigured"}, "other"},
	} {
		if got := runner(test.labels, names); got != test.want {
			t.Errorf("%v: got %s, want %s", test.labels, got, test.want)
		}
	}
}

func TestStoredRecordCompatibility(t *testing.T) {
	const existing = `{"Run":{"Name":"CI","ID":9,"workflow_id":3,"run_attempt":1,"Status":"completed","Conclusion":"success","created_at":"2026-12-15T10:00:00Z","run_started_at":"2026-12-15T10:00:11Z","updated_at":"2026-12-15T10:02:00Z"},"Jobs":[{"ID":16,"Name":"compile","Status":"completed","Conclusion":"success","Labels":["ubuntu-latest"],"created_at":"2026-12-15T10:00:11Z","started_at":"2026-12-15T10:00:14Z","completed_at":"2026-12-15T10:02:00Z"}]}`
	var rec record
	if err := json.Unmarshal([]byte(existing), &rec); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(rec)
	if err != nil || string(encoded) != existing {
		t.Fatalf("storage representation changed: %s %v", encoded, err)
	}
	var apiJob job
	if err := json.Unmarshal(
		[]byte(`{"id":16,"name":"compile","status":"completed","conclusion":"success","labels":["ubuntu-latest"]}`),
		&apiJob,
	); err != nil {
		t.Fatal(err)
	}
	stored := rec.Jobs[0]
	if apiJob.ID != stored.ID || apiJob.Name != stored.Name || apiJob.Status != stored.Status ||
		apiJob.Conclusion != stored.Conclusion ||
		!slices.Equal(apiJob.Labels, stored.Labels) {
		t.Fatal("API and persistence fields diverged")
	}
}
