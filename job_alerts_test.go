package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestJobAlertConfig(t *testing.T) {
	t.Setenv("LOCAL_CAPTURE", "")
	t.Setenv("RUNNER_POOLS", "large,deploy")
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"runner":"https://chat.googleapis.com/v1/spaces/fake/messages?token=PRIVATE&key=value","invalid":"https://example.org/"}`,
	)
	const valid = `{"target":"runner","queueSeconds":300,"runtimeSeconds":900,"pools":["deploy"]}`
	for _, raw := range []string{
		valid + " {}",
		strings.Replace(valid, "runner", "invalid", 1),
		strings.Replace(valid, "deploy", "other-runner", 1),
		strings.Replace(valid, "300", "0", 1),
		strings.Replace(valid, "900", "-1", 1),
		strings.Replace(valid, "runtimeSeconds", "typo", 1),
		strings.Replace(valid, `"deploy"`, `"deploy","deploy"`, 1),
	} {
		t.Setenv("JOB_ALERTS_JSON", raw)
		if _, err := parseJobAlerts("app"); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Error("invalid or unsafe job alert config accepted")
		}
	}
	t.Setenv("JOB_ALERTS_JSON", valid)
	cfg, err := parseJobAlerts("app")
	if err != nil || cfg.Target != "runner" || cfg.QueueSeconds != 300 || cfg.RuntimeSeconds != 900 ||
		len(cfg.Pools) != 1 {
		t.Fatal("valid config not parsed")
	}
	if demo, err := parseJobAlerts(sourceDemo); err != nil || demo.Target != "" {
		t.Fatal("demo enabled per-job alerts")
	}
	t.Setenv("JOB_ALERTS_JSON", "")
	if off, err := parseJobAlerts("app"); err != nil || off.Target != "" {
		t.Fatal("job alerts enabled by default")
	}
}

func TestJobAlertEligibility(t *testing.T) {
	t.Setenv("RUNNER_POOLS", "large,deploy")
	at := time.Now().UTC()
	cfg := jobAlertConfig{Target: "mock", QueueSeconds: 300, RuntimeSeconds: 900, Pools: []string{"large"}}
	queued := job{
		ID:      1,
		Name:    "build\n<users/all> <https://invalid|alert>",
		Status:  statusQueued,
		Labels:  []string{"large"},
		Created: at.Add(-5 * time.Minute),
	}
	running := job{
		ID:      2,
		Name:    "tests",
		Status:  statusRunning,
		Labels:  []string{"large"},
		Created: at.Add(-time.Hour),
		Started: at.Add(-15 * time.Minute),
	}
	r := record{Run: run{ID: 8, Status: statusRunning}, Jobs: []job{queued, running}}
	records := map[int64]record{8: r}
	hits := cfg.collect(nil, "org/demo", records, at)
	if len(hits) != 2 || hits[0].age != 5*time.Minute || hits[1].age != 15*time.Minute || hits[0].pool != "large" {
		t.Fatalf("bad breaches %#v", hits)
	}
	if msg := hits[0].message(); !strings.Contains(msg, "https://github.com/org/demo/actions/runs/8/job/1") ||
		strings.Contains(msg, "<users/") ||
		strings.Contains(msg, "invalid|") {
		t.Fatal("unsafe or missing Chat job link")
	}
	if len(cfg.collect(nil, "org/demo", records, at.Add(-time.Second))) > 0 {
		t.Fatal("fired early")
	}
	for _, state := range []string{statusCompleted, "waiting", "pending", "requested", ""} {
		if len(
			cfg.collect(nil, "org/demo", map[int64]record{8: {Run: run{ID: 8, Status: state}, Jobs: r.Jobs}}, at),
		) > 0 {
			t.Fatal("alerted on inactive workflow", state)
		}
	}
	for _, modify := range []func(*job){
		func(j *job) { j.Labels = []string{"deploy"} },
		func(j *job) { j.ID = 0 },
		func(j *job) { j.Created = time.Time{} },
		func(j *job) { j.Created = at.Add(time.Second) },
		func(j *job) { j.Completed = at },
		func(j *job) { j.Conclusion = "cancelled" },
		func(j *job) { j.Status = statusRunning },
		func(j *job) { j.Status = statusRunning; j.Started = j.Created.Add(-time.Minute) },
		func(j *job) { j.Status = "waiting" },
		func(j *job) { j.Status = "pending" },
	} {
		j := queued
		modify(&j)
		r.Jobs = []job{j}
		records[8] = r
		if len(cfg.collect(nil, "org/demo", records, at)) > 0 {
			t.Errorf("unexpected alert for %#v", j)
		}
	}
	if _, ok := (jobLimits{RuntimeSeconds: 900}).breach(job{ID: 2, Status: statusRunning}, at); ok {
		t.Fatal("missing start time was treated as measured")
	}
}

func TestJobAlertDurability(t *testing.T) {
	db := alertTestDB(t)
	ctx := t.Context()
	t.Setenv("LOCAL_CAPTURE", "")
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"mock":"https://chat.googleapis.com/v1/spaces/fake/messages?token=PRIVATE&key=value"}`,
	)
	cfg := jobAlertConfig{Target: "mock", QueueSeconds: 300, RuntimeSeconds: 900}
	b := jobBreach{
		repo:     "org/demo",
		pool:     "large",
		phase:    statusQueued,
		jobID:    20,
		runID:    8,
		observed: time.Now(),
		age:      5 * time.Minute,
		limit:    5 * time.Minute,
	}
	var messages []string
	code := http.StatusOK
	send := func(candidates ...jobBreach) error {
		service := newAlertService(db)
		service.client.Transport = alertRoundTrip(func(req *http.Request) (*http.Response, error) {
			query := req.URL.Query()
			if query.Get("key") != "value" || query.Get("token") != "PRIVATE" || len(query) != 2 {
				t.Error("query parameters lost")
			}
			var body map[string]string
			if json.NewDecoder(req.Body).Decode(&body) != nil || len(body) != 1 ||
				strings.Contains(body["text"], "PRIVATE") {
				t.Error("bad Chat body")
			}
			messages = append(messages, body["text"])
			if code == 0 {
				return nil, errors.New("PRIVATE")
			}
			response := httptest.NewRecorder()
			response.WriteHeader(code)
			return response.Result(), nil
		})
		return service.deliverJobs(ctx, cfg, candidates)
	}
	mustSend := func(candidate jobBreach) {
		t.Helper()
		if err := send(candidate); err != nil {
			t.Fatal(err)
		}
	}
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx = short
	mustSend(b)
	if len(messages) != 0 {
		t.Fatal("claimed a job too close to the refresh deadline")
	}
	ctx = t.Context()
	stale := b
	stale.observed = time.Now().Add(-interval)
	mustSend(stale)
	if len(messages) != 0 {
		t.Fatal("stale job sent")
	}
	mustSend(b)
	if err := initAlerts(ctx, db); err != nil {
		t.Fatal(err)
	}
	b.age += time.Minute
	mustSend(b)
	if len(messages) != 1 || !strings.Contains(messages[0], "Waiting for a runner · job age") {
		t.Fatal("queue alert did not persist")
	}
	b.phase = statusRunning
	mustSend(b)
	mustSend(b)
	if len(messages) != 2 || !strings.Contains(messages[1], "Still running") {
		t.Fatal("runtime should fire independently")
	}
	// A crash after claiming the job must not allow a delayed duplicate.
	b.jobID++
	if _, err := db.Exec(
		ctx,
		"INSERT INTO job_alert_deliveries(repo,job_id,phase) VALUES($1,$2,$3)",
		b.repo,
		b.jobID,
		b.phase,
	); err != nil {
		t.Fatal(err)
	}
	mustSend(b)
	if len(messages) != 2 {
		t.Fatal("retried a job claimed before a crash")
	}
	for _, response := range []int{0, 500, 400, 429} {
		b.jobID++
		code = response
		before := len(messages)
		if err := send(b); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("failed request not safely reported")
		}
		code = http.StatusOK
		mustSend(b)
		if len(messages) != before+1 {
			t.Fatal("immediate retry")
		}
		result, err := db.Exec(ctx, "UPDATE job_alert_deliveries SET retry_at=now() WHERE retry_at IS NOT NULL")
		if err != nil || (result.RowsAffected() == 1) != (response == 429) {
			t.Fatal("only rate limits should arm a retry", err)
		}
		if err := send(); err != nil || len(messages) != before+1 {
			t.Fatal("retry without a fresh breach", err)
		}
		mustSend(b)
		mustSend(b)
		expected := before + 1
		if response == 429 {
			expected++
		}
		if len(messages) != expected {
			t.Fatal("unexpected retry count", response)
		}
	}
	before := len(messages)
	b.repo = "org/other"
	mustSend(b)
	if len(messages) != before+1 {
		t.Fatal("deduplication crossed repository boundaries")
	}
	older := b
	older.jobID++
	older.age += time.Minute
	b.jobID += 2
	start := time.Now()
	if err := send(b, older); err != nil {
		t.Fatal(err)
	}
	if len(messages) != before+3 || time.Since(start) < time.Second ||
		!strings.Contains(messages[before+1], "Open job 26") {
		t.Fatal("expected both jobs, longest breach first, paced for Chat")
	}
}

func TestJobAlertClaimConcurrency(t *testing.T) {
	db := alertTestDB(t)
	service := newAlertService(db)
	t.Setenv("LOCAL_CAPTURE", "")
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"sink":"https://chat.googleapis.com/v1/spaces/fake/messages?key=value&token=PRIVATE"}`,
	)
	cfg := jobAlertConfig{Target: "sink"}
	var count atomic.Int32
	service.client.Transport = alertRoundTrip(func(req *http.Request) (*http.Response, error) {
		count.Add(1)
		return httptest.NewRecorder().Result(), nil
	})
	b := jobBreach{repo: "org/demo", phase: statusRunning, jobID: 20, runID: 8, observed: time.Now()}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := service.deliverJobs(t.Context(), cfg, []jobBreach{b}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("overlapping pollers sent duplicates")
	}
}

func TestJobAlertOverrides(t *testing.T) {
	t.Setenv("RUNNER_POOLS", "large,deploy,excluded")
	t.Setenv("LOCAL_CAPTURE", "")
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"mock":"https://chat.googleapis.com/v1/spaces/fake/messages?key=value&token=PRIVATE"}`,
	)
	const valid = `{"target":"mock","queueSeconds":300,"runtimeSeconds":900,"pools":["large","deploy"],"overrides":{"deploy":{"queueSeconds":60,"runtimeSeconds":120}}}`
	for _, raw := range []string{
		strings.Replace(valid, `"deploy":{`, `"excluded":{`, 1),
		strings.Replace(valid, `"deploy":{`, `"unknown":{`, 1),
		strings.Replace(valid, `"queueSeconds":60,`, "", 1),
		strings.Replace(valid, `,"runtimeSeconds":120`, "", 1),
		strings.Replace(valid, "120", "-1", 1),
	} {
		t.Setenv("JOB_ALERTS_JSON", raw)
		if _, err := parseJobAlerts("app"); err == nil {
			t.Fatal("invalid override accepted")
		}
	}
	t.Setenv("JOB_ALERTS_JSON", valid)
	cfg, err := parseJobAlerts("app")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	r := record{Run: run{ID: 10, Status: statusRunning}, Jobs: []job{
		{ID: 1, Status: statusQueued, Labels: []string{"large"}, Created: at.Add(-time.Minute)},
		{ID: 2, Status: statusRunning, Labels: []string{"large"}, Started: at.Add(-2 * time.Minute)},
		{ID: 3, Status: statusQueued, Labels: []string{"deploy"}, Created: at.Add(-time.Minute)},
		{ID: 4, Status: statusRunning, Labels: []string{"deploy"}, Started: at.Add(-2 * time.Minute)},
	}}
	hits := cfg.collect(nil, "org/demo", map[int64]record{10: r}, at)
	if len(hits) != 2 || hits[0].jobID != 3 || hits[1].jobID != 4 || hits[0].limit != time.Minute ||
		hits[1].limit != 2*time.Minute {
		t.Fatal("wrong overrides", hits)
	}
}

func TestJobAlertDestination(t *testing.T) {
	t.Setenv("LOCAL_CAPTURE", "")
	t.Setenv("JOB_ALERTS_JSON", `{"target":"mock","queueSeconds":300,"runtimeSeconds":900}`)
	const good = "https://chat.googleapis.com/v1/spaces/fake/messages?key=value&token=PRIVATE"
	for _, endpoint := range []string{
		strings.Replace(good, "https:", "http:", 1),
		strings.Replace(good, ".com/", ".com.example/", 1),
		strings.Replace(good, ".com/", ".com:443/", 1),
		strings.Replace(good, "/fake/", "/fake%2fother/", 1),
		strings.Replace(good, "/fake/", "/../", 1),
		strings.Replace(good, "messages", "users", 1),
		strings.Replace(good, "key=value", "key=", 1),
		strings.Replace(good, "&token=PRIVATE", "", 1),
		good + "&key=extra", good + "&another=true",
	} {
		t.Setenv("WEBHOOK_TARGETS", `{"mock":"`+endpoint+`"}`)
		if _, err := parseJobAlerts("app"); err == nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal("invalid chat endpoint or unsafe error")
		}
	}
}
