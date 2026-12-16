package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHistoryScanKeepsLiveStateAndFillsPendingJobs(t *testing.T) {
	db := alertTestDB(t)
	ctx := t.Context()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	const repo = "example/history"
	at := time.Now().UTC().Truncate(time.Second)
	runAt := func(id int64, age time.Duration) run {
		return run{
			ID:         id,
			Attempt:    1,
			Created:    at.Add(-age - time.Minute),
			Updated:    at.Add(-age),
			Status:     statusCompleted,
			Conclusion: statusSuccess,
		}
	}
	live := record{Run: runAt(9, time.Hour), Jobs: []job{}}
	if err := persist(
		ctx,
		db,
		point{Repo: repo, At: at, Metrics: map[string]float64{"stale": 0}},
		map[int64]record{9: live},
	); err != nil {
		t.Fatal(err)
	}
	active := runAt(7, 48*time.Hour)
	active.Status = statusRunning
	retry := runAt(5, 48*time.Hour)
	retry.Attempt = 2
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			runs := []run{
				live.Run,
				runAt(8, time.Hour),
				active,
				runAt(6, 40*time.Hour),
				retry,
				retry,
				runAt(5, 49*time.Hour),
				runAt(4, historyDepth),
				runAt(3, historyDepth+time.Hour),
			}
			json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
		case "/6/attempts/1/jobs":
			http.NotFound(w, r)
		case "/5/attempts/2/jobs":
			fmt.Fprint(w, `{"total_count":0,"jobs":[]}`)
		case "/5/attempts/1/jobs":
			json.NewEncoder(w).
				Encode(map[string]any{"total_count": 1, "jobs": []job{{ID: 1, Status: statusCompleted, Conclusion: statusSuccess, Completed: at.Add(-49 * time.Hour)}}})
		default:
			t.Errorf("unexpected history path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var scan historyScan
	advance := func(budget int, tick time.Time) {
		t.Helper()
		api := client{base: server.URL, remaining: budget}
		if err := scan.advance(ctx, db, repo, &api, tick); err != nil || api.remaining != 0 || api.requests != budget {
			t.Fatalf("budget %d, remaining %d, requests %d, err %v", budget, api.remaining, api.requests, err)
		}
	}
	advance(0, at)
	advance(2, at)
	advance(2, at.Add(interval))
	var watermark time.Time
	if err := db.QueryRow(ctx, "SELECT through_at FROM runwatch_history WHERE repo=$1", repo).
		Scan(&watermark); err != nil ||
		!watermark.Equal(at) {
		t.Fatalf("coverage %v, err %v", watermark, err)
	}
	var count, missing, empty, jobLists int
	err := db.QueryRow(ctx, `SELECT count(*),
 count(*) FILTER (WHERE payload->'Jobs'='null'::jsonb),
 count(*) FILTER (WHERE payload->'Jobs'='[]'::jsonb),
 count(*) FILTER (WHERE payload->'Jobs'->0->>'ID'='1')
 FROM runwatch_attempts WHERE repo=$1`, repo).
		Scan(&count, &missing, &empty, &jobLists)
	if err != nil || count != 6 || missing != 3 || empty != 2 || jobLists != 1 {
		t.Fatalf("total=%d missing=%d empty=%d jobs=%d err=%v", count, missing, empty, jobLists, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM runwatch_observations").Scan(&count); err != nil || count != 1 {
		t.Fatal("history polluted live observations", count, err)
	}
	restored, err := restore(ctx, db, repo)
	if err != nil || len(restored) != 1 || !complete(restored[9]) {
		t.Fatal("history polluted live state", restored, err)
	}
	// The boundary attempt has aged out of the window. Wait before retrying
	// deleted runs, and skip both successful lookups and live jobs.
	api := client{base: server.URL, remaining: 1}
	for _, tick := range []time.Time{at.Add(2 * interval), at.Add(3 * interval)} {
		if err := scan.advance(ctx, db, repo, &api, tick); err != nil || api.requests != 0 {
			t.Fatal("retried missing jobs too early", err)
		}
	}
	advance(1, at.Add(2*time.Hour))
	// Rescanning after a restart must not clobber complete job lists.
	scan = historyScan{}
	advance(1, at.Add(interval))
	if err := db.QueryRow(ctx, `SELECT count(*) FROM runwatch_attempts WHERE payload->'Jobs'='null'::jsonb`).
		Scan(&count); err != nil ||
		count != 3 {
		t.Fatal("rescan changed pending count", count, err)
	}
}

func TestHistoryScanCapsPagesAndRetriesInterruptedScan(t *testing.T) {
	ctx := t.Context()
	db := alertTestDB(t)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	const repo = "example/large"
	var pageFour int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs := make([]run, 100)
		for i := range runs {
			runs[i] = success(int64(i+1), 23*time.Hour, time.Minute).Run
		}
		switch r.URL.Query().Get("page") {
		case "1", "2", "3":
		case "4":
			pageFour++
			switch pageFour {
			case 1:
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			case 2:
				runs = []run{}
			case 3:
				runs = []run{{}}
			default:
				runs = []run{success(101, 23*time.Hour, time.Minute).Run}
			}
		default:
			t.Error("unexpected page")
		}
		json.NewEncoder(w).Encode(map[string]any{"total_count": 301, "workflow_runs": runs})
	}))
	defer server.Close()
	var scan historyScan
	poll := func(budget int, tick time.Time) error {
		return scan.advance(ctx, db, repo, &client{base: server.URL, remaining: budget}, tick)
	}
	if err := poll(40, now); err != nil || scan.page != 4 {
		t.Fatal(err, scan.page)
	}
	for range 3 {
		if err := poll(1, now.Add(interval)); err == nil || scan.page != 4 {
			t.Fatal("invalid response advanced scan", err)
		}
		var count int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM runwatch_history").Scan(&count); err != nil || count != 0 {
			t.Fatal("published partial coverage", count, err)
		}
	}
	if err := poll(1, now.Add(4*interval)); err != nil || scan.page != -1 {
		t.Fatal(err, scan.page)
	}
	var through time.Time
	if err := db.QueryRow(ctx, "SELECT through_at FROM runwatch_history").Scan(&through); err != nil ||
		!through.Equal(now) {
		t.Fatal("changed history boundary", through, err)
	}
}

func TestArchiveRepairsMissedCompletions(t *testing.T) {
	ctx := t.Context()
	db := alertTestDB(t)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	repo := "example/recovery"
	old := at.Add(-48 * time.Hour)
	r := trendAttempt(old)
	active := trendAttempt(old)
	active.Run.Status = statusRunning
	active.Run.Conclusion = ""
	active.Jobs[0].Status = statusRunning
	active.Jobs[0].Completed = time.Time{}
	incomplete := active
	incomplete.Run = r.Run
	incomplete.Run.ID = 2
	if err := persist(
		ctx,
		db,
		point{old, repo, map[string]float64{}},
		map[int64]record{1: active, 2: incomplete},
	); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/" {
			json.NewEncoder(w).Encode(map[string]any{"total_count": 2, "workflow_runs": []run{r.Run, incomplete.Run}})
			return
		}
		r.Jobs[0].ID = 1
		json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "jobs": r.Jobs})
	}))
	defer server.Close()
	a := app{db: db, repos: []string{repo}}
	scan := historyScan{page: -1, through: old, retryAfter: at.Add(time.Hour), rescan: true}
	api := client{base: server.URL, remaining: 3}
	if err := scan.advance(ctx, db, repo, &api, at); err != nil {
		t.Fatal(err)
	}
	d, err := a.readTrends(ctx, a.repos, newTrendWindow(at, 168))
	if err != nil || api.requests != 3 || !d.Current.Complete || d.Current.Runs != 2 || d.Current.Pending != 0 ||
		d.Current.Jobs != 2 {
		t.Fatalf("did not recover completed attempts and job arrays: %+v %v", d.Current, err)
	}
}
