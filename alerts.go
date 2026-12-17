package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	enabledValue = "true"
	timedOut     = "timed_out"
	googleChat   = "google_chat"
	httpsScheme  = "https"
)

func alertMetrics() []string {
	return []string{
		statusQueued, "running", "wait", "execution", "duration", "oldest", "longest",
		"failed", "stuck", "active", "approval", "pending", "regressions",
		"failed_workflow", timedOut, "incomplete", "stuck_job", "stuck_workflow",
		"backlog", "queue_growth", "long_wait", "slow_pickup", "execution_regression", "workflow_regression",
		"api_latency", "service_issue", "stale", "gaps", "count_drift", "backfill",
		"arc_pending", "arc_failed", "arc_scrape_failures", "arc_startup_seconds", "arc_execution_seconds",
	}
}

type alertRule struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Repo        string  `json:"repo"`
	Metric      string  `json:"metric"`
	Threshold   float64 `json:"threshold"`
	Enabled     bool    `json:"enabled"`
	Destination int64   `json:"destination"`
	Firing      bool    `json:"firing"`
}

type alertDestination struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Status string `json:"status"`
}

type alertNotification struct {
	Event     string  `json:"event"`
	Name      string  `json:"name"`
	Repo      string  `json:"repo"`
	Metric    string  `json:"metric"`
	Threshold float64 `json:"threshold"`
	Value     float64 `json:"value"`
}

func initAlerts(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `
 CREATE TABLE IF NOT EXISTS alert_destinations (
  id bigserial PRIMARY KEY,
  name varchar(80) NOT NULL,
  kind text NOT NULL CHECK (kind IN ('google_chat','webhook')),
  target varchar(64) NOT NULL,
  status text NOT NULL DEFAULT 'Never sent'
 );
 CREATE TABLE IF NOT EXISTS alert_rules (
  id bigserial PRIMARY KEY,
  name varchar(80) NOT NULL,
  repo text NOT NULL,
  metric text NOT NULL,
  threshold double precision NOT NULL CHECK (threshold >= 0),
  enabled boolean NOT NULL,
  destination bigint REFERENCES alert_destinations(id)
 );
 CREATE TABLE IF NOT EXISTS alert_firings (
  id bigserial PRIMARY KEY,
  rule_id bigint NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
  repo text NOT NULL,
  started_at timestamptz NOT NULL DEFAULT now(),
  retry_at timestamptz,
  UNIQUE (rule_id, repo)
 );
 CREATE TABLE IF NOT EXISTS job_alert_deliveries (
  repo text NOT NULL,
  job_id bigint NOT NULL,
  phase text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  retry_at timestamptz,
  PRIMARY KEY (repo, job_id, phase)
 );`)
	return err
}

var targetAlias = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var alertRepo = regexp.MustCompile(`^[a-zA-Z0-9_-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

// Only an operator can set URLs. Editing a destination selects a public alias.
func alertTargets() map[string]string {
	var config map[string]string
	targets := map[string]string{}
	if json.Unmarshal([]byte(os.Getenv("WEBHOOK_TARGETS")), &config) != nil {
		return targets
	}
	for name, raw := range config {
		u, err := url.Parse(raw)
		if !targetAlias.MatchString(name) || err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			continue
		}
		if os.Getenv("LOCAL_CAPTURE") == enabledValue {
			if u.Scheme == "http" && u.Host == "127.0.0.1:17892" {
				targets[name] = raw
			}
			continue
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		ip := net.ParseIP(host)
		if u.Scheme != httpsScheme || host == "localhost" || strings.HasSuffix(host, ".localhost") ||
			ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate()) {
			continue
		}
		targets[name] = raw
	}
	return targets
}

func (d alertDestination) endpoint() string {
	raw := alertTargets()[d.Target]
	if d.Kind == googleChat && os.Getenv("LOCAL_CAPTURE") != enabledValue &&
		!strings.HasPrefix(raw, "https://chat.googleapis.com/") {
		return ""
	}
	return raw
}

type alertService struct {
	db     *pgxpool.Pool
	client *http.Client
}

func newAlertService(db *pgxpool.Pool) alertService {
	return alertService{
		db: db,
		client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (s alertService) postAlert(ctx context.Context, endpoint, kind string, msg alertNotification) (string, bool) {
	var payload any = msg
	if kind == googleChat {
		text := "Runwatch test notification"
		if msg.Event == "firing" {
			text = fmt.Sprintf(
				"Runwatch · %s\n%s · %s %g ≥ %g",
				msg.Name,
				msg.Repo,
				msg.Metric,
				msg.Value,
				msg.Threshold,
			)
		}
		payload = map[string]string{"text": text}
	}
	status, code := s.postPayload(ctx, endpoint, payload)
	return status, code >= 200 && code < 300
}

func (s alertService) postPayload(ctx context.Context, endpoint string, payload any) (string, int) {
	body, err := json.Marshal(payload)
	if err != nil || endpoint == "" {
		return "Unavailable", 0
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "Unavailable", 0
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(req)
	// Transport errors can contain the full URL, including webhook secrets.
	if err != nil {
		return "Delivery failed", 0
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Sprintf("Failed (HTTP %d)", response.StatusCode), response.StatusCode
	}
	return "Delivered", response.StatusCode
}

func (s alertService) sendAlert(ctx context.Context, d alertDestination, msg alertNotification) (bool, error) {
	status, ok := s.postAlert(ctx, d.endpoint(), d.Kind, msg)
	_, err := s.db.Exec(
		ctx,
		"UPDATE alert_destinations SET status=$1 WHERE id=$2 AND target=$3 AND kind=$4",
		status,
		d.ID,
		d.Target,
		d.Kind,
	)
	return ok, err
}

func alertJSON(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(data)
}

func alertError(w http.ResponseWriter, code int, message string) {
	alertJSON(w, code, map[string]string{"error": message})
}

func alertDBError(w http.ResponseWriter, err error) {
	var dbErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		alertError(w, 404, "No matching rule or destination")
	case errors.As(err, &dbErr) && dbErr.Code == "23503":
		alertError(w, 409, "Check destination and linked rules")
	default:
		alertError(w, 503, "Alert storage unavailable")
	}
}

func alertInput(w http.ResponseWriter, r *http.Request, v any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v) == nil && decoder.Decode(&struct{}{}) == io.EOF
}

func validAlertName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 80 && !strings.ContainsAny(name, "<>\r\n\x00") &&
		!strings.Contains(name, "://")
}

func validAlertRepo(repo string) bool {
	if repo == "" {
		return true
	}
	if !alertRepo.MatchString(repo) {
		return false
	}
	configured := strings.TrimSpace(os.Getenv("REPOSITORIES"))
	if configured == "" {
		return true
	}
	return slices.ContainsFunc(
		strings.Split(configured, ","),
		func(s string) bool { return strings.TrimSpace(s) == repo },
	)
}

func listAlertRules(ctx context.Context, db *pgxpool.Pool) ([]alertRule, error) {
	rows, err := db.Query(ctx, `SELECT id,name,repo,metric,threshold,enabled,coalesce(destination,0),
 EXISTS(SELECT 1 FROM alert_firings f WHERE f.rule_id=r.id)
 FROM alert_rules r ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[alertRule])
}

func saveAlertRule(ctx context.Context, db *pgxpool.Pool, rule *alertRule) error {
	rule.Firing = false
	if rule.ID == 0 {
		return db.QueryRow(ctx, `INSERT INTO alert_rules(name,repo,metric,threshold,enabled,destination)
 VALUES ($1,$2,$3,$4,$5,nullif($6::bigint,0)) RETURNING id`,
			rule.Name, rule.Repo, rule.Metric, rule.Threshold, rule.Enabled, rule.Destination).Scan(&rule.ID)
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE alert_rules SET name=$1, repo=$2, metric=$3, threshold=$4,
 enabled=$5, destination=nullif($6::bigint,0) WHERE id=$7 RETURNING id`, rule.Name, rule.Repo, rule.Metric, rule.Threshold, rule.Enabled, rule.Destination, rule.ID).Scan(&rule.ID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM alert_firings WHERE rule_id=$1", rule.ID)
		return err
	})
}

func registerAlerts(mux *http.ServeMux, db *pgxpool.Pool) {
	newAlertService(db).register(mux)
}

func (s alertService) register(mux *http.ServeMux) {
	db := s.db
	mux.HandleFunc("GET /api/alerts", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		rules, err := listAlertRules(ctx, db)
		if err != nil {
			alertDBError(w, err)
			return
		}
		rows, err := db.Query(ctx, "SELECT id,name,kind,target,status FROM alert_destinations ORDER BY id")
		if err != nil {
			alertDBError(w, err)
			return
		}
		dests, err := pgx.CollectRows(rows, pgx.RowToStructByPos[alertDestination])
		if err != nil {
			alertDBError(w, err)
			return
		}
		targets := []string{}
		for name := range alertTargets() {
			targets = append(targets, name)
		}
		slices.Sort(targets)
		alertJSON(
			w,
			200,
			map[string]any{"rules": rules, "destinations": dests, "targets": targets, "metrics": alertMetrics()},
		)
	})
	mux.HandleFunc("POST /api/rules", s.saveRule)
	mux.HandleFunc("POST /api/destinations", s.saveDestination)
	for route, query := range map[string]string{
		"DELETE /api/rules/{id}":        "DELETE FROM alert_rules WHERE id=$1",
		"DELETE /api/destinations/{id}": "DELETE FROM alert_destinations WHERE id=$1",
	} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			result, err := db.Exec(r.Context(), query, id)
			if err != nil {
				alertDBError(w, err)
				return
			}
			if result.RowsAffected() == 0 {
				alertDBError(w, pgx.ErrNoRows)
				return
			}
			alertJSON(w, 200, map[string]bool{"ok": true})
		})
	}
	mux.HandleFunc("POST /api/destinations/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		d, err := getDestination(r.Context(), db, id)
		if err != nil {
			alertDBError(w, err)
			return
		}
		ok, err := s.sendAlert(r.Context(), d, alertNotification{Event: "test", Name: "Runwatch test"})
		if err != nil {
			alertDBError(w, err)
			return
		}
		if !ok {
			alertError(w, 502, "Delivery failed. Check the target configuration.")
			return
		}
		alertJSON(w, 200, map[string]bool{"ok": true})
	})
}

func getDestination(ctx context.Context, db *pgxpool.Pool, id int64) (alertDestination, error) {
	d := alertDestination{ID: id}
	err := db.QueryRow(ctx, "SELECT target,kind FROM alert_destinations WHERE id=$1", id).Scan(&d.Target, &d.Kind)
	return d, err
}

// An incomplete count can still prove a breach, but it cannot prove a recovery.
func usableSample(metric string, values map[string]float64, breached bool) bool {
	switch metric {
	case statusQueued, "running", "oldest", "longest", "backlog", "long_wait", "stuck_job", "stuck", "queue_growth":
		return breached || values["gaps"] == 0
	case "failed", timedOut, "slow_pickup", "incomplete":
		return breached || (values["gaps"] == 0 && values["backfill"] == 0)
	case "wait", "execution", "regressions", "execution_regression":
		return values["gaps"] == 0 && values["backfill"] == 0
	}
	return true
}

// A firing represents one continuous breach per rule and repository. Missing samples
// leave its state unchanged. Claims expire after five minutes if delivery fails.
func evaluateAlerts(ctx context.Context, db *pgxpool.Pool, metrics map[string]map[string]float64) error {
	return newAlertService(db).evaluate(ctx, metrics)
}

func (s alertService) evaluate(ctx context.Context, metrics map[string]map[string]float64) error {
	rules, err := listAlertRules(ctx, s.db)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		for repo, observed := range metrics {
			if rule.Repo != "" && repo != rule.Repo {
				continue
			}
			value, ok := observed[rule.Metric]
			if !ok || math.IsNaN(value) || math.IsInf(value, 0) ||
				!usableSample(rule.Metric, observed, value >= rule.Threshold) {
				continue
			}
			if err := s.apply(ctx, rule, repo, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s alertService) saveRule(w http.ResponseWriter, r *http.Request) {
	db := s.db
	var rule alertRule
	if !alertInput(w, r, &rule) {
		alertError(w, 400, "Invalid rule")
		return
	}
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.ID < 0 || rule.Destination < 0 || !validAlertName(rule.Name) || !validAlertRepo(rule.Repo) ||
		!slices.Contains(alertMetrics(), rule.Metric) ||
		rule.Threshold < 0 {
		alertError(w, 400, "Check the name, repository, metric and threshold")
		return
	}
	if err := saveAlertRule(r.Context(), db, &rule); err != nil {
		alertDBError(w, err)
		return
	}
	alertJSON(w, 200, rule)
}

func (s alertService) saveDestination(w http.ResponseWriter, r *http.Request) {
	db := s.db
	var d alertDestination
	if !alertInput(w, r, &d) {
		alertError(w, 400, "Invalid destination")
		return
	}
	d.Name = strings.TrimSpace(d.Name)
	if d.ID < 0 || !validAlertName(d.Name) || (d.Kind != googleChat && d.Kind != "webhook") ||
		d.endpoint() == "" {
		alertError(w, 400, "Select a configured target compatible with this destination")
		return
	}
	var err error
	if d.ID == 0 {
		err = db.QueryRow(r.Context(), "INSERT INTO alert_destinations(name,kind,target) VALUES($1,$2,$3) RETURNING id,status", d.Name, d.Kind, d.Target).
			Scan(&d.ID, &d.Status)
	} else {
		err = db.QueryRow(r.Context(), "UPDATE alert_destinations SET name=$1,kind=$2,target=$3,status='Never sent' WHERE id=$4 RETURNING status", d.Name, d.Kind, d.Target, d.ID).
			Scan(&d.Status)
	}
	if err != nil {
		alertDBError(w, err)
		return
	}
	alertJSON(w, 200, d)
}

func (s alertService) apply(ctx context.Context, rule alertRule, repo string, value float64) error {
	db := s.db
	if value < rule.Threshold {
		if _, err := db.Exec(
			ctx,
			"DELETE FROM alert_firings WHERE rule_id=$1 AND repo=$2",
			rule.ID,
			repo,
		); err != nil {
			return err
		}
		return nil
	}
	var firing int64
	err := db.QueryRow(ctx, `INSERT INTO alert_firings(rule_id,repo,retry_at)
 SELECT id,$2,CASE WHEN destination IS NOT NULL THEN now()+interval '5 minutes' END
 FROM alert_rules WHERE id=$1 AND enabled AND metric=$3 AND threshold=$4
 AND repo=$5 AND coalesce(destination,0)=$6
 ON CONFLICT(rule_id,repo) DO UPDATE SET retry_at=excluded.retry_at
 WHERE alert_firings.retry_at <= now() RETURNING id`,
		rule.ID, repo, rule.Metric, rule.Threshold, rule.Repo, rule.Destination).Scan(&firing)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if rule.Destination == 0 {
		return nil
	}
	d, err := getDestination(ctx, db, rule.Destination)
	if err != nil {
		return err
	}
	sent, err := s.sendAlert(
		ctx,
		d,
		alertNotification{
			Event:     "firing",
			Name:      rule.Name,
			Repo:      repo,
			Metric:    rule.Metric,
			Threshold: rule.Threshold,
			Value:     value,
		},
	)
	if err != nil {
		return err
	}
	if sent {
		if _, err := db.Exec(ctx, "UPDATE alert_firings SET retry_at=NULL WHERE id=$1", firing); err != nil {
			return err
		}
	}
	return nil
}
