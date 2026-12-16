package main

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// readSignals only contacts sources explicitly enabled by the operator.
// List each controller and listener once. Replica scrapes would double count.
func readSignals(ctx context.Context) (string, map[string]float64) {
	return collectSignals(ctx, http.DefaultTransport)
}

func collectSignals(ctx context.Context, rt http.RoundTripper) (string, map[string]float64) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: rt, Timeout: 4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	status := serviceUnknown
	if enabled, _ := strconv.ParseBool(os.Getenv("GITHUB_STATUS_ENABLED")); enabled {
		status = actionsStatus(signalBody(ctx, client, "https://www.githubstatus.com/api/v2/components.json"))
	}

	arc := make(map[string]float64)
	seen := make(map[string]bool)
	failures := 0
	for raw := range strings.SplitSeq(os.Getenv("ARC_METRICS_URLS"), ",") {
		target := strings.TrimSpace(raw)
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		values := parseARC(signalBody(ctx, client, target))
		if len(values) == 0 {
			failures++
			continue
		}
		for name, value := range values {
			arc[name] += value
		}
	}
	if len(seen) > 0 {
		arc["scrape_targets"] = float64(len(seen))
		arc["scrape_failures"] = float64(failures)
	}

	// Combine histogram sums and counts across all series before dividing.
	// The window is each listener's lifetime, independent of the Actions poll.
	for _, key := range []string{"startup_seconds", "execution_seconds"} {
		sum, ok := arc[key+"_sum"]
		if count := arc[key+"_count"]; ok && count > 0 {
			arc[key] = sum / count
		}
		delete(arc, key+"_sum")
		delete(arc, key+"_count")
	}
	for key, value := range arc {
		if math.IsInf(value, 0) || math.IsNaN(value) {
			delete(arc, key)
		}
	}
	return status, arc
}

func signalBody(ctx context.Context, client *http.Client, target string) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || req.URL.Host == "" || req.URL.User != nil || req.URL.RawQuery != "" ||
		req.URL.Fragment != "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	const limit = 8 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return nil
	}
	return body
}

func actionsStatus(body []byte) string {
	var page struct {
		Components []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"components"`
	}
	if json.Unmarshal(body, &page) != nil {
		return serviceUnknown
	}
	for _, component := range page.Components {
		if component.Name == "Actions" || component.Name == "GitHub Actions" {
			switch component.Status {
			case "operational", "degraded_performance", "partial_outage", "major_outage", "under_maintenance":
				return component.Status
			}
		}
	}
	return serviceUnknown
}

// Whitelist only ARC samples. Labels can contain workflow names and other
// private or high-cardinality values, so never publish them as dimensions.
func parseARC(body []byte) map[string]float64 {
	arcMetrics := map[string]string{
		"gha_controller_pending_ephemeral_runners": "pending",
		"gha_controller_running_ephemeral_runners": "running",
		"gha_controller_failed_ephemeral_runners":  "failed",
		"gha_controller_running_listeners":         "listeners",
		"gha_assigned_jobs":                        "assigned_jobs",
		"gha_running_jobs":                         "running_jobs",
		"gha_registered_runners":                   "registered",
		"gha_busy_runners":                         "busy",
		"gha_idle_runners":                         "idle",
		"gha_min_runners":                          "minimum",
		"gha_max_runners":                          "capacity",
		"gha_desired_runners":                      "requested",
		"gha_started_jobs_total":                   "started_total",
		"gha_completed_jobs_total":                 "completed_total",
		"gha_job_startup_duration_seconds_sum":     "startup_seconds_sum",
		"gha_job_startup_duration_seconds_count":   "startup_seconds_count",
		"gha_job_execution_duration_seconds_sum":   "execution_seconds_sum",
		"gha_job_execution_duration_seconds_count": "execution_seconds_count",
	}

	out := make(map[string]float64)
	for line := range strings.Lines(string(body)) {
		line = strings.TrimSpace(line)
		end := strings.IndexAny(line, "{ \t")
		if end < 1 {
			continue
		}
		key, ok := arcMetrics[line[:end]]
		if !ok {
			continue
		}
		if line[end] == '{' {
			// Prometheus text format allows spaces and braces in label values.
			end = strings.LastIndexByte(line, '}') + 1
		}
		if end == 0 || end == len(line) || (line[end] != ' ' && line[end] != '\t') {
			continue
		}
		fields := strings.Fields(line[end:])
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err == nil && v >= 0 && !math.IsInf(v, 0) {
			out[key] += v
		}
	}
	// A partial histogram from one listener must not skew another's mean.
	for _, key := range []string{"startup_seconds", "execution_seconds"} {
		_, hasSum := out[key+"_sum"]
		if !hasSum || out[key+"_count"] == 0 {
			delete(out, key+"_sum")
			delete(out, key+"_count")
		}
	}
	return out
}
