package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPoll(t *testing.T) {
	var pages int
	done := success(10, time.Minute, time.Minute)
	active := run{ID: 20, Attempt: 2, Status: "queued", Created: ago(48 * time.Hour), Started: now}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("missing authorization")
		}
		switch r.URL.Path {
		case "/repos/org/repo/actions/runs":
			runs := []run{}
			switch r.URL.Query().Get("status") {
			case "queued":
				runs = append(runs, active)
			case "":
				runs = append(runs, done.Run)
			}
			json.NewEncoder(w).Encode(map[string]any{"workflow_runs": runs, "total_count": len(runs)})
		case "/repos/org/repo/actions/runs/20/attempts/2/jobs":
			fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":2,"status":"queued","created_at":"2026-12-15T11:00:00Z"}]}`)
		case "/repos/org/repo/actions/runs/10/attempts/1/jobs":
			pages++
			jobs := []job{}
			for i := range 100 {
				j := done.Jobs[0]
				j.ID = int64(i + 1)
				jobs = append(jobs, j)
			}
			if r.URL.Query().Get("page") == "2" {
				jobs = []job{{ID: 101, Status: "completed", Conclusion: "skipped", Completed: now}}
			}
			json.NewEncoder(w).Encode(map[string]any{"jobs": jobs, "total_count": 101})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	var state collector
	for i := range 2 {
		api := client{base: server.URL + "/repos/org/repo/actions/runs", token: "test", remaining: 30}
		report, err := state.poll(context.Background(), &api, now.Add(time.Duration(i)*time.Minute))
		if err != nil || report.Runs != 2 || report.Counts["long_wait"] != 1 || len(state.records[10].Jobs) != 101 {
			t.Fatalf("%+v %v", report, err)
		}
	}
	if state.archive.rescan {
		t.Fatal("scheduled an unnecessary recovery scan")
	}
	next := client{base: server.URL + "/repos/org/repo/actions/runs", token: "test", remaining: 30}
	if _, err := state.poll(t.Context(), &next, now.Add(10*time.Minute)); err != nil || !state.archive.rescan {
		t.Fatal("recovery did not schedule an import", err)
	}
	if pages != 2 {
		t.Fatal("did not cache completed attempt")
	}
}

func TestFailedPollPreservesHistory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "private response", http.StatusForbidden)
	}))
	defer server.Close()
	state := collector{records: map[int64]record{10: success(10, time.Minute, time.Minute)}}
	for _, budget := range []int{0, 10} {
		api := client{base: server.URL, token: "test", remaining: budget}
		_, err := state.poll(context.Background(), &api, now)
		if err == nil || strings.Contains(err.Error(), "private") || len(state.records) != 1 {
			t.Fatal(err)
		}
	}
}

func TestSurgeAndDeletedRun(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			runs := []run{}
			total := 0
			if r.URL.Query().Get("status") == "" {
				runs = append(
					runs,
					run{
						ID:         77,
						Attempt:    1,
						Status:     "completed",
						Conclusion: "failure",
						Created:    ago(time.Minute),
						Updated:    now,
					},
				)
				total = 1
			}
			if r.URL.Query().Get("status") == "queued" {
				for i := range 35 {
					runs = append(
						runs,
						run{
							ID:      int64(i + 1),
							Attempt: 1,
							Status:  "queued",
							Created: ago(time.Duration(i+1) * time.Minute),
						},
					)
				}
				total = 36 // API count can be higher than the actual page
			}
			json.NewEncoder(w).Encode(map[string]any{"total_count": total, "workflow_runs": runs})
		case "/99":
			http.NotFound(w, r)
		default:
			fmt.Fprint(w, `{"total_count":1,"jobs":[{"id":1,"status":"queued","created_at":"2026-12-15T11:30:00Z"}]}`)
		}
	}))
	defer server.Close()
	state := collector{records: map[int64]record{99: {Run: run{ID: 99, Status: "queued"}}}}
	api := client{base: server.URL, remaining: 40}
	result, err := state.poll(t.Context(), &api, now)
	if err != nil || result.Counts["failed_workflow"] != 1 || result.Backfill != 1 || result.Active != 35 ||
		result.Gaps != 3 ||
		result.CountDrift != 1 ||
		result.Pools["other"].Queued != 33 ||
		len(state.records[35].Jobs) != 1 ||
		len(state.records[1].Jobs) != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	if _, ok := state.records[99]; ok {
		t.Fatal("deleted run retained")
	}
}

func TestRateLimitReserve(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ratelimit-Remaining", "50")
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	api := client{base: server.URL, remaining: 40}
	if api.get(t.Context(), "", new(page)) == nil || api.remaining != 0 {
		t.Fatal("must stop polling on low quota")
	}
}

func TestEmptyJobListDoesNotStarveBackfill(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_count":0,"jobs":[]}`)
	}))
	defer server.Close()
	api := client{base: server.URL, remaining: 1}
	jobs, err := api.jobs(t.Context(), run{ID: 1, Attempt: 1})
	if err != nil || !complete(record{Jobs: jobs}) || complete(record{}) {
		t.Fatalf("empty job list confused with uncollected jobs: %v", err)
	}
}

func TestHistoryIncludesOlderSummariesWithoutOverwritingCurrent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "2" {
			t.Error("expected page two")
		}
		json.NewEncoder(w).
			Encode(map[string]any{"total_count": 102, "workflow_runs": []run{success(4, time.Hour, time.Minute).Run, success(5, 25*time.Hour, time.Minute).Run, success(6, time.Hour, time.Minute).Run}})
	}))
	defer server.Close()
	var s collector
	pending := map[int64]run{4: {ID: 4, Status: "queued"}}
	s.olderRuns(t.Context(), &client{base: server.URL, remaining: 40}, now, pending)
	if len(pending) != 2 || pending[4].Status != "queued" || pending[6].Status != "completed" || s.historyPage != -1 {
		t.Fatal(pending)
	}
}

func TestStopAfterCLIError(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		stop                 bool
	}{
		{"removed run", "", "gh: Not Found (HTTP 404)", false},
		{"invalid resource", "HTTP/2.0 422 Unprocessable Entity\r\n", "", false},
		{"transient response", "", "gh: Service Unavailable (HTTP 503)", false},
		{"invalid auth", "HTTP/1.1 401 Unauthorized\n", "", true},
		{"forbidden", "", "gh: Forbidden (HTTP 403)", true},
		{"rate limited", "HTTP/2.0 429 Too Many Requests\r\n", "", true},
		{"network failure", "", "error connecting to api.github.com", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if stopAfterCLIError([]byte(tc.stdout), &exec.ExitError{Stderr: []byte(tc.stderr)}) != tc.stop {
				t.Errorf("expected stop=%v", tc.stop)
			}
		})
	}
}
