package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type jobLimits struct {
	QueueSeconds   int32 `json:"queueSeconds"`
	RuntimeSeconds int32 `json:"runtimeSeconds"`
}

type jobAlertConfig struct {
	Overrides      map[string]jobLimits `json:"overrides"`
	Target         string               `json:"target"`
	QueueSeconds   int32                `json:"queueSeconds"`
	RuntimeSeconds int32                `json:"runtimeSeconds"`
	Pools          []string             `json:"pools"`
}

var chatHookPath = regexp.MustCompile("^/v1/spaces/[A-Za-z0-9_-]+/messages$")

func (c jobAlertConfig) endpoint() string {
	raw := alertDestination{Target: c.Target, Kind: googleChat}.endpoint()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != httpsScheme || u.Host != "chat.googleapis.com" ||
		!chatHookPath.MatchString(u.EscapedPath()) {
		return ""
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(params) != 2 || len(params["key"]) != 1 || len(params["token"]) != 1 ||
		params.Get("key") == "" || params.Get("token") == "" {
		return ""
	}
	return raw
}

func parseJobAlerts(mode string) (jobAlertConfig, error) {
	raw := os.Getenv("JOB_ALERTS_JSON")
	if raw == "" || mode == sourceDemo {
		return jobAlertConfig{}, nil
	}
	var c jobAlertConfig
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) ||
		c.QueueSeconds <= 0 || c.RuntimeSeconds <= 0 || c.endpoint() == "" {
		return jobAlertConfig{}, errors.New(
			"JOB_ALERTS_JSON requires positive queueSeconds, runtimeSeconds and a configured Google Chat target",
		)
	}
	pools := runnerPools()
	for i, p := range c.Pools {
		if !slices.Contains(pools, p) || slices.Contains(c.Pools[:i], p) {
			return jobAlertConfig{}, errors.New("invalid or duplicate JOB_ALERTS_JSON runner pool")
		}
	}
	if len(c.Pools) > 0 {
		pools = c.Pools
	}
	for p, limits := range c.Overrides {
		if !slices.Contains(pools, p) || limits.QueueSeconds <= 0 || limits.RuntimeSeconds <= 0 {
			return jobAlertConfig{}, errors.New(
				"JOB_ALERTS_JSON overrides require an included runner pool and positive queueSeconds and runtimeSeconds",
			)
		}
	}
	return c, nil
}

type jobBreach struct {
	repo, pool, phase, name string
	runID, jobID            int64
	age, limit              time.Duration
	observed                time.Time
}

func (c jobAlertConfig) collect(out []jobBreach, repo string, records map[int64]record, now time.Time) []jobBreach {
	if c.Target == "" {
		return out
	}
	pools := runnerPools()
	for _, rec := range records {
		w := rec.Run
		if w.ID <= 0 || w.Conclusion != "" || (w.Status != statusRunning && w.Status != statusQueued) {
			continue
		}
		for _, j := range rec.Jobs {
			pool := runner(j.Labels, pools)
			if len(c.Pools) > 0 && !slices.Contains(c.Pools, pool) {
				continue
			}
			limits, found := c.Overrides[pool]
			if !found {
				limits = jobLimits{QueueSeconds: c.QueueSeconds, RuntimeSeconds: c.RuntimeSeconds}
			}
			if b, ok := limits.breach(j, now); ok {
				b.repo, b.pool, b.runID = repo, pool, w.ID
				out = append(out, b)
			}
		}
	}
	return out
}

func (c jobLimits) breach(j job, now time.Time) (jobBreach, bool) {
	if j.ID <= 0 || j.Conclusion != "" || !j.Completed.IsZero() {
		return jobBreach{}, false
	}
	var from time.Time
	var seconds int32
	switch j.Status {
	case statusQueued:
		from, seconds = j.Created, c.QueueSeconds
	case statusRunning:
		from, seconds = j.Started, c.RuntimeSeconds
		if !j.Created.IsZero() && from.Before(j.Created) {
			return jobBreach{}, false
		}
	default:
		return jobBreach{}, false
	}
	limit := time.Duration(seconds) * time.Second
	age := now.Sub(from).Truncate(time.Second)
	if from.IsZero() || age < limit {
		return jobBreach{}, false
	}
	return jobBreach{jobID: j.ID, name: j.Name, phase: j.Status, age: age, limit: limit, observed: now}, true
}

// Workflow authors control job names. Keep Chat link and mention syntax out of them.
var unsafeJobText = regexp.MustCompile("[^a-zA-Z0-9 ._()/-]+")

func (b jobBreach) message() string {
	name := strings.TrimSpace(unsafeJobText.ReplaceAllString(b.name, " "))
	if len(name) > 100 {
		name = name[:100] + "…"
	}
	phase := "Waiting for a runner · job age"
	if b.phase == statusRunning {
		phase = "Still running · runtime"
	}
	return fmt.Sprintf(
		"Runwatch · %s %s (limit %s)\n%s · %s · %s\n<https://github.com/%s/actions/runs/%d/job/%d|Open job %d> · %s",
		phase,
		b.age,
		b.limit,
		b.repo,
		b.pool,
		name,
		b.repo,
		b.runID,
		b.jobID,
		b.jobID,
		b.observed.UTC().Format("02 Jan 15:04 UTC"),
	)
}

// Commit the claim before sending. Incoming webhooks cannot deduplicate
// retries after a crash or ambiguous transport failure. Only an explicit
// rate-limit rejection allows a retry on a future, still-active breach.
func (s alertService) deliverJob(ctx context.Context, endpoint string, b jobBreach) (bool, error) {
	claim, err := s.db.Exec(ctx, `INSERT INTO job_alert_deliveries(repo,job_id,phase)
 VALUES($1,$2,$3)
 ON CONFLICT(repo,job_id,phase) DO UPDATE SET retry_at=NULL
 WHERE job_alert_deliveries.retry_at<=now()`, b.repo, b.jobID, b.phase)
	if err != nil || claim.RowsAffected() == 0 {
		return false, err
	}
	status, code := s.postPayload(ctx, endpoint, map[string]string{"text": b.message()})
	log.Printf("job notification repo=%s job=%d phase=%s status=%s", b.repo, b.jobID, b.phase, status)
	if code == http.StatusTooManyRequests {
		_, err = s.db.Exec(ctx, `UPDATE job_alert_deliveries SET retry_at=now()+interval '5 minutes'
 WHERE repo=$1 AND job_id=$2 AND phase=$3`, b.repo, b.jobID, b.phase)
		if err != nil {
			return true, err
		}
	}
	if code < 200 || code >= 300 {
		return true, errors.New("job alert delivery failed")
	}
	return true, nil
}

func (s alertService) deliverJobs(ctx context.Context, c jobAlertConfig, breaches []jobBreach) error {
	if c.Target == "" {
		return nil
	}
	if _, err := s.db.Exec(
		ctx,
		`DELETE FROM job_alert_deliveries WHERE created_at<now()-interval '30 days'`,
	); err != nil {
		return err
	}
	if len(breaches) == 0 {
		return nil
	}
	endpoint := c.endpoint()
	if endpoint == "" {
		return errors.New("job notification target unavailable")
	}
	slices.SortFunc(breaches, func(a, b jobBreach) int {
		return cmp.Or(cmp.Compare(b.age-b.limit, a.age-a.limit), cmp.Compare(a.jobID, b.jobID))
	})
	// Leave time for the next poll and respect Chat's one write per second quota.
	var next time.Time
	sent := 0
	for _, b := range breaches {
		if delay := time.Until(next); delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		// A claim is durable. Defer it if this poll cannot budget a full
		// webhook attempt plus a second for the database round trip.
		deadline, bounded := ctx.Deadline()
		if time.Since(b.observed) >= interval || (bounded && time.Until(deadline) < s.client.Timeout+time.Second) {
			break
		}
		attempted, err := s.deliverJob(ctx, endpoint, b)
		if err != nil {
			return err
		}
		if attempted {
			sent++
			if sent >= 8 {
				break
			}
			next = time.Now().Add(time.Second)
		}
	}
	return nil
}
