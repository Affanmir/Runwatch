package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTargetValidation(t *testing.T) {
	t.Setenv("LOCAL_CAPTURE", "true")
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"local":"http://127.0.0.1:17892/test","wrongport":"http://127.0.0.1:8080","remote":"https://chat.googleapis.com/test","bad name":"http://127.0.0.1:17892/x"}`,
	)
	targets := alertTargets()
	if len(targets) != 1 || targets["local"] == "" {
		t.Fatalf("local capture accepted an unexpected destination")
	}
	t.Setenv("LOCAL_CAPTURE", "false")
	targets = alertTargets()
	if len(targets) != 1 || targets["remote"] == "" {
		t.Fatal("non-HTTPS or invalid destinations permitted")
	}
	t.Setenv(
		"WEBHOOK_TARGETS",
		`{"a":"https://127.0.0.1/","b":"https://user:pw@example.org/","c":"http://example.org/"}`,
	)
	if len(alertTargets()) != 0 {
		t.Fatal("unsafe targets permitted")
	}
}

func TestDelivery(t *testing.T) {
	var hits atomic.Int32
	service := newAlertService(nil)
	service.client.Transport = alertRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		hits.Add(1)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected request")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid payload")
		}
		switch r.URL.Path {
		case "/chat":
			if len(body) != 1 || body["text"] == nil {
				t.Error("expected text message")
			}
		case "/hook":
			if body["metric"] != "queued" || body["value"] != float64(7) {
				t.Error("missing metric")
			}
		case "/redirect":
			http.Redirect(w, r, "/hook", http.StatusTemporaryRedirect)
		case "/fail":
			http.Error(w, "PRIVATE", http.StatusServiceUnavailable)
		default:
			t.Error("unexpected delivery")
		}
		return w.Result(), nil
	})
	msg := alertNotification{
		Event:     "firing",
		Metric:    "queued",
		Value:     7,
		Repo:      "owner/project",
		Name:      "Queue",
		Threshold: 5,
	}
	for _, test := range []struct {
		kind, path string
		ok         bool
	}{{"google_chat", "/chat", true}, {"webhook", "/hook", true}, {"webhook", "/redirect", false}, {"webhook", "/fail", false}} {
		status, ok := service.postAlert(
			t.Context(),
			"https://webhooks.invalid"+test.path+"?token=PRIVATE",
			test.kind,
			msg,
		)
		if ok != test.ok || strings.Contains(status, "PRIVATE") {
			t.Error("wrong or unsafe delivery status")
		}
	}
	if hits.Load() != 4 {
		t.Error("redirect followed")
	}
}

// Integration tests use a fresh, isolated schema and a dedicated local database.
func alertTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("RUNWATCH_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("set RUNWATCH_TEST_DATABASE_URL to a local test database")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	host := cfg.ConnConfig.Host
	if !strings.HasPrefix(host, "/") && host != "127.0.0.1" && host != "localhost" {
		t.Fatal("test database must be local")
	}
	schema := pgx.Identifier{fmt.Sprintf("alerts_test_%d", time.Now().UnixNano())}.Sanitize()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("test pool failed")
	}
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		db.Close()
	})
	for range 2 {
		if err := initAlerts(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestAlertLifecycle(t *testing.T) {
	db := alertTestDB(t)
	t.Setenv("REPOSITORIES", "org/demo")
	t.Setenv("LOCAL_CAPTURE", "true")
	t.Setenv("WEBHOOK_TARGETS", `{"sink":"http://127.0.0.1:17892/capture?token=PRIVATE"}`)
	// Substitute an in-process transport, never touch an existing local receiver.
	service := newAlertService(db)
	var hits atomic.Int32
	var fail atomic.Bool
	service.client.Transport = alertRoundTrip(func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		if fail.Load() {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("PRIVATE")),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})
	mux := http.NewServeMux()
	service.register(mux)
	call := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/"+path, strings.NewReader(body)))
		if w.Code != code || strings.Contains(w.Body.String(), "PRIVATE") {
			t.Fatalf("%s %s failed with %d", method, path, w.Code)
		}
		return w.Body.String()
	}
	call("POST", "destinations", `{"name":"Test","kind":"webhook","target":"https://example.org"}`, 400)
	call("POST", "destinations", `{"name":"Test","kind":"google_chat","target":"sink"}`, 200)
	call("POST", "destinations/1/test", "", 200)
	call(
		"POST",
		"rules",
		`{"name":"Wrong repo","repo":"org/missing","enabled":true,"metric":"queued","threshold":5}`,
		400,
	)
	call("POST", "rules", `{"name":"Queue","enabled":true,"metric":"queued","threshold":5,"destination":1}`, 200)
	call("DELETE", "destinations/1", "", 409)
	poll := func(repo string, n float64) {
		if err := service.evaluate(t.Context(), map[string]map[string]float64{repo: {"queued": n}}); err != nil {
			t.Fatal(err)
		}
	}
	poll("one", 5)
	poll("one", 7)
	poll("two", 6)
	poll("one", 4)
	if hits.Load() != 3 {
		t.Fatal("did not dedupe per repository")
	}
	if !strings.Contains(call("GET", "alerts", "", 200), `"firing":true`) {
		t.Fatal("missing persistent firing state")
	}
	poll("two", 0)
	poll("one", 5)
	if hits.Load() != 4 {
		t.Fatal("missing subsequent alert")
	}
	fail.Store(true)
	poll("three", 9)
	poll("three", 10)
	if hits.Load() != 5 || !strings.Contains(call("GET", "alerts", "", 200), "503") {
		t.Fatal("expected persistent failure and retry backoff")
	}
	fail.Store(false)
	if _, err := db.Exec(t.Context(), "UPDATE alert_firings SET retry_at=now() WHERE repo='three'"); err != nil {
		t.Fatal(err)
	}
	poll("three", 10)
	if hits.Load() != 6 || !strings.Contains(call("GET", "alerts", "", 200), "Delivered") {
		t.Fatal("missing successful retry")
	}
	call(
		"POST",
		"rules",
		`{"id":1,"name":"Edited","enabled":false,"metric":"queued","threshold":2,"destination":0}`,
		200,
	)
	if strings.Contains(call("GET", "alerts", "", 200), `"firing":true`) {
		t.Error("disabled rule still firing")
	}
	call("DELETE", "rules/1", "", 200)
	call("DELETE", "destinations/1", "", 200)
}

type alertRoundTrip func(*http.Request) (*http.Response, error)

func (f alertRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
