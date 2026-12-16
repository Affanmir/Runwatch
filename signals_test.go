package main

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type fakeSignalTransport func(*http.Request) (*http.Response, error)

func (f fakeSignalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func signalFixture(body string, code int) (*http.Response, error) {
	return &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), StatusCode: code}, nil
}

func TestReadSignalsDisabled(t *testing.T) {
	t.Setenv("GITHUB_STATUS_ENABLED", "false")
	t.Setenv("ARC_METRICS_URLS", "")
	status, arc := readSignals(t.Context())
	if status != "unknown" || arc == nil || len(arc) != 0 {
		t.Fatalf("disabled sources yielded %q %v", status, arc)
	}
}

func TestSignalsAggregateARC(t *testing.T) {
	t.Setenv("GITHUB_STATUS_ENABLED", "true")
	t.Setenv(
		"ARC_METRICS_URLS",
		"http://controller/metrics, http://listener/metrics, http://second/metrics, http://listener/metrics",
	)
	transport := fakeSignalTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.Header.Get("Authorization") != "" {
			t.Error("signal requests must be unauthenticated GETs")
		}
		switch req.URL.Host {
		case "www.githubstatus.com":
			if req.URL.Path != "/api/v2/components.json" {
				t.Error("incorrect status API path")
			}
			return signalFixture(
				`{"components":[{"name":"Git Operations","status":"operational"},{"name":"Actions","status":"partial_outage"}]}`,
				200,
			)
		case "controller":
			return signalFixture(`# TYPE gha_controller_running_listeners gauge
gha_controller_running_listeners 2
gha_controller_pending_ephemeral_runners{set="x"} 4
gha_controller_running_ephemeral_runners 6
gha_controller_failed_ephemeral_runners 1`, 200)
		case "listener":
			return signalFixture(`gha_registered_runners 6
gha_assigned_jobs 7
gha_running_jobs 6
gha_min_runners 0
gha_max_runners 12
gha_desired_runners 10
gha_busy_runners{set="x"} 5 1640000000000
gha_idle_runners{set="x"} 1
gha_started_jobs_total{job_name="test {} #1"} 1e2
gha_completed_jobs_total 80
gha_job_startup_duration_seconds_bucket{le="1"} 5
gha_job_startup_duration_seconds_sum{job_name="test {} #1"} 15
gha_job_startup_duration_seconds_count{job_name="test {} #1"} 3
gha_job_execution_duration_seconds_sum 60
gha_job_execution_duration_seconds_count 2
unknown_secret_metric 1`, 200)
		case "second":
			return signalFixture(`gha_busy_runners 3
gha_idle_runners 0
gha_max_runners 5
gha_job_execution_duration_seconds_count 10
gha_job_startup_duration_seconds_sum 1
gha_job_startup_duration_seconds_count 1`, 200)
		default:
			t.Errorf("unexpected source %q", req.URL.Host)
			return signalFixture("", 404)
		}
	})
	status, arc := collectSignals(t.Context(), transport)
	want := map[string]float64{
		"scrape_targets": 3, "scrape_failures": 0, "pending": 4, "running": 6,
		"failed": 1, "listeners": 2, "registered": 6, "assigned_jobs": 7, "running_jobs": 6,
		"minimum": 0, "capacity": 17, "requested": 10, "busy": 8, "idle": 1,
		"started_total": 100, "completed_total": 80, "startup_seconds": 4, "execution_seconds": 30,
	}
	if status != "partial_outage" || !reflect.DeepEqual(arc, want) {
		t.Fatalf("got status %q, metrics %#v", status, arc)
	}
}

func TestSignalsPartialFailure(t *testing.T) {
	t.Setenv("GITHUB_STATUS_ENABLED", "true")
	t.Setenv(
		"ARC_METRICS_URLS",
		"http://redirect,http://empty,http://bad,http://offline,http://ok,http://u:p@private,http://private?token=abc",
	)
	tr := fakeSignalTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "www.githubstatus.com":
			return signalFixture(`{"components":[{"name":"Actions","status":"untrusted"}]}`, 200)
		case "redirect":
			res, _ := signalFixture("", 302)
			res.Header.Set("Location", "https://unexpected")
			return res, nil
		case "empty":
			return signalFixture("go_threads 22", 200)
		case "bad":
			return signalFixture("gha_busy_runners NaN\ngha_idle_runners +Inf", 200)
		case "offline":
			return signalFixture("gha_busy_runners 2", 503)
		case "ok":
			return signalFixture("gha_busy_runners 0\ngha_job_startup_duration_seconds_count 0", 200)
		default:
			t.Error("unexpected request")
			return signalFixture("", 400)
		}
	})
	service, arc := collectSignals(context.Background(), tr)
	want := map[string]float64{"scrape_targets": 7, "scrape_failures": 6, "busy": 0}
	if service != "unknown" || !reflect.DeepEqual(arc, want) {
		t.Fatalf("got %q, %v", service, arc)
	}
}
