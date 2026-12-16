package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func trendAttempt(end time.Time) record {
	start := end.Add(-time.Minute)
	return record{
		Run: run{
			ID:         1,
			Attempt:    1,
			Status:     statusCompleted,
			Conclusion: statusSuccess,
			Created:    end.Add(-90 * time.Second),
			Updated:    end,
		},
		Jobs: []job{
			{Status: statusCompleted, Conclusion: statusSuccess, Created: start, Started: start, Completed: end},
		},
	}
}

func TestTrendWindows(t *testing.T) {
	for hours, count := range map[int]int{1: 12, 6: 24, 24: 24, 168: 14, 336: 14} {
		end := time.Now().UTC()
		w := newTrendWindow(end, hours)
		for _, at := range []time.Time{w.from.Add(-1), w.from, w.start.Add(-1), w.start, w.start.Add(w.width), w.end.Add(-1), w.end} {
			w.add(trendAttempt(at))
		}
		d := w.result(true, false)
		if d.Previous.Runs != 2 || d.Current.Runs != 3 || len(d.Buckets) != count || d.Buckets[0].Runs != 1 ||
			d.Buckets[1].Runs != 1 || d.Buckets[count-1].Runs != 1 || d.Buckets[2].Wait != nil || d.Buckets[2].Pass != nil ||
			*d.Buckets[0].Wait != 0 || !d.Buckets[count-1].At.Equal(end.Add(-w.width)) {
			t.Errorf("incorrect partition for %dh: %+v", hours, d)
		}
	}
}

func TestTrendOutcomes(t *testing.T) {
	w := newTrendWindow(time.Now().UTC(), 1)
	r := trendAttempt(w.start)
	w.add(r)
	r.Run.Attempt = 2
	r.Jobs[0].Created = time.Time{}
	r.Jobs[0].Started = r.Run.Updated.Add(-10 * time.Second)
	w.add(r)
	r.Run.Conclusion = timedOut
	r.Jobs[0].Conclusion = conclusionFailure
	w.add(r)
	r.Run.Conclusion = conclusionFailure
	r.Jobs = nil
	w.add(r)
	for _, outcome := range []string{"skipped", "cancelled", "neutral", ""} {
		r.Run.Conclusion = outcome
		w.add(r)
	}
	r.Run.Conclusion = statusSuccess
	r.Run.Status = statusRunning
	w.add(r)
	b := w.result(true, true).Current
	if b.Runs != 4 || b.Failures != 2 || *b.Pass != 50 || b.Pending != 1 {
		t.Fatal("incorrect run outcomes")
	}
	if b.DurationSamples != 1 || *b.Duration != 90 ||
		b.Jobs != 2 ||
		*b.Execution != 35 ||
		b.WaitSamples != 1 ||
		*b.Wait != 0 {
		t.Fatalf("invalid timing or outcome denominator: %+v", b)
	}
}

func TestTrendsAPI(t *testing.T) {
	a := app{mode: sourceDemo, repos: []string{"example/frontend", "example/services"}}
	h := a.handler(dashboardAuth{password: "private-test"})
	request := func(path string, status int) trendResponse {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost/api/trends?"+path, nil)
		req.SetBasicAuth("admin", "private-test")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s status %d", path, out.Code)
		}
		var d trendResponse
		if status == http.StatusOK {
			if err := json.Unmarshal(out.Body.Bytes(), &d); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	for _, query := range []string{"", "hours=-1", "hours=48", "hours=336&repo=unknown%2Fprivate"} {
		request(query, 400)
	}
	for _, hours := range []int{1, 6, 24, 168, 336} {
		q := "hours=" + strconv.Itoa(hours)
		d := request(q, 200)
		one := request(q+"&repo=example%2Ffrontend", 200)
		again := request(q, 200)
		if !d.End.Equal(again.End) || !d.Current.Complete || !d.Previous.Complete ||
			d.Current.Runs <= one.Current.Runs ||
			one.Current.Runs == 0 ||
			d.End.Sub(d.Start) != time.Duration(hours)*time.Hour {
			t.Fatal("bad demo, cache or repo filter for", q)
		}
	}
}

func TestTrendPersistence(t *testing.T) {
	ctx := t.Context()
	db := alertTestDB(t)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	repo := "example/team"
	a := app{mode: "app", db: db, repos: []string{repo, "example/idle"}}
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-10 * 24 * time.Hour)
	r := trendAttempt(at)
	for _, repoName := range []string{repo, repo, "unconfigured/repo"} {
		if err := persist(ctx, db, point{now, repoName, map[string]float64{}}, map[int64]record{1: r}); err != nil {
			t.Fatal(err)
		}
	}
	r.Run.Attempt = 2
	r.Run.Updated = now.Add(-18 * 24 * time.Hour)
	r.Run.Conclusion = conclusionFailure
	r.Jobs = nil
	if err := persist(ctx, db, point{now, repo, map[string]float64{}}, map[int64]record{1: r}); err != nil {
		t.Fatal(err)
	}
	read := func(repos []string, hours int) trendResponse {
		t.Helper()
		got, err := a.readTrends(ctx, repos, newTrendWindow(now, hours))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	d := read(a.repos, 336)
	if d.Current.Runs != 1 || d.Previous.Failures != 1 || d.Previous.Pending != 1 || d.Current.Complete ||
		d.Previous.Complete ||
		*d.Current.Pass != 100 ||
		*d.Previous.Pass != 0 ||
		d.Buckets[4].Runs != 1 ||
		read(a.repos, 168).Current.Runs != 0 {
		t.Fatal("incorrect durable history", d)
	}
	if _, err := db.Exec(ctx, `INSERT INTO runwatch_history VALUES($1,$2)`, repo, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	d = read([]string{repo}, 336)
	if !d.Current.Complete || !d.Previous.Complete || read(a.repos, 336).Current.Complete {
		t.Fatal("coverage must include every selected repo")
	}
	if _, err := db.Exec(ctx, `INSERT INTO runwatch_observations
 SELECT 'example/idle',ts,'{"stale":0}'::jsonb FROM generate_series($1::timestamptz-interval '2 hours',$1-interval '2 minutes',interval '2 minutes') ts`, now); err != nil {
		t.Fatal(err)
	}
	d = read(a.repos, 1)
	if !d.Current.Complete || !d.Previous.Complete || d.Current.Pass != nil {
		t.Fatal("idle period must have coverage but no data")
	}
	if _, err := db.Exec(
		ctx,
		`UPDATE runwatch_observations SET metrics='{"stale":1}' WHERE repo='example/idle' AND observed_at BETWEEN $1::timestamptz-interval '30 minutes' AND $1::timestamptz-interval '20 minutes'`,
		now,
	); err != nil {
		t.Fatal(err)
	}
	d = read(a.repos, 1)
	if d.Current.Complete || !d.Previous.Complete {
		t.Fatal("poll gap not identified")
	}
	if _, err := db.Exec(ctx, `DROP TABLE runwatch_history`); err != nil {
		t.Fatal(err)
	}
	out := httptest.NewRecorder()
	a.handler(dashboardAuth{}).ServeHTTP(out, httptest.NewRequest("GET", "http://localhost/api/trends?hours=1", nil))
	if out.Code != 503 || out.Body.String() != "History unavailable\n" {
		t.Error("failed history request returned misleading data")
	}
}

func TestCompactDashboard(t *testing.T) {
	now := time.Now()
	a := app{view: emptyView("demo", []string{"example/one", "example/two"})}
	a.view.Points = []point{
		{now.Add(-time.Minute), "example/one", map[string]float64{"stale": 1}},
		{now, "example/two", map[string]float64{"stale": 1}},
		{now, "example/one", map[string]float64{"queued": 2, "backfill": 4}},
	}
	h := a.handler(dashboardAuth{})
	read := func(query string) []point {
		t.Helper()
		out := httptest.NewRecorder()
		h.ServeHTTP(out, httptest.NewRequest("GET", "http://localhost/api/dashboard"+query, nil))
		var result dashboard
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Points
	}
	p := read("?view=summary")
	if len(p) != 2 || len(p[0].Metrics) != 2 || p[0].Metrics["stale"] != 0 || p[0].Metrics["backfill"] != 4 ||
		p[1].Metrics["stale"] != 1 {
		t.Fatal("missing latest health status", p)
	}
	if all := read(""); len(all) != 3 || all[2].Metrics["queued"] != 2 {
		t.Fatal("summary altered history")
	}
}
