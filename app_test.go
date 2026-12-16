package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestMetricsReader(t *testing.T) {
	const reader = "read-only-test-password"
	file := t.TempDir() + "/reader"
	if err := os.WriteFile(file, []byte(reader), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_PASSWORD_FILE", "")
	t.Setenv("ADMIN_PASSWORD", reader)
	t.Setenv("METRICS_PASSWORD_FILE", file)
	if _, _, err := serverConfig(); err == nil {
		t.Fatal("accepted shared password")
	}
	t.Setenv("ADMIN_PASSWORD", "separate-admin-password")
	_, auth, err := serverConfig()
	if err != nil {
		t.Fatal(err)
	}
	a := app{view: emptyView("demo", nil)}
	h := a.handler(auth)
	for _, tc := range []struct {
		path, password string
		want           int
	}{
		{"/metrics", reader, 200},
		{"/metrics", "", 401},
		{"/api/dashboard", reader, 401},
		{"/api/dashboard", auth.password, 200},
		{"/livez", "", 200},
		{"/readyz", "", 503},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.password != "" {
			req.SetBasicAuth("tester", tc.password)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%s got status %d, want %d", tc.path, w.Code, tc.want)
		}
	}
}

func TestLocalAccess(t *testing.T) {
	a := app{view: emptyView("demo", nil)}
	tests := []struct {
		method, path, host, origin, password string
		want                                 int
	}{
		{"GET", "/", "localhost", "", "", 200},
		{"GET", "/api/dashboard", "untrusted.invalid", "", "", 403},
		{"GET", "/api/dashboard", "localhost", "", "long-test-password", 401},
		{"POST", "/api/rules", "localhost", "https://untrusted.invalid", "", 403},
		{"POST", "/api/destinations", "127.0.0.1", "", "", 403},
	}
	for _, test := range tests {
		req := httptest.NewRequest(test.method, test.path, nil)
		req.Host = test.host
		if test.origin != "" {
			req.Header.Set("Origin", test.origin)
			req.Header.Set("X-Runwatch", "1")
		}
		w := httptest.NewRecorder()
		a.handler(dashboardAuth{password: test.password}).ServeHTTP(w, req)
		if w.Code != test.want {
			t.Errorf("%s %s got %d", test.method, test.path, w.Code)
		}
	}
}

func TestStoreRestartAndFailedRefresh(t *testing.T) {
	ctx := t.Context()
	db := alertTestDB(t)
	for range 2 {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	a := app{db: db, repos: []string{"example/tests"}, mode: "demo"}
	if err := a.load(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if len(a.view.Runs) != 65 || len(a.view.Points) != 1 || a.view.Points[0].Metrics["running"] != 1 {
		t.Fatal("bad demo data")
	}
	b := app{db: db, repos: a.repos, mode: "token"}
	if err := b.load(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.view.Runs) != 65 || len(b.view.Points) != 1 {
		t.Fatal("restart lost data")
	}
	if len(b.view.Pools) != 0 || len(b.view.Findings) != 0 || !b.view.Updated.IsZero() {
		t.Fatal("restored rows presented as current before the first poll")
	}
	t.Setenv("GITHUB_TOKEN_FILE", "")
	if err := b.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if len(b.view.Errors) != 1 || len(b.view.Pools) > 0 || len(b.view.Findings) > 0 ||
		b.view.Points[1].Metrics["stale"] != 1 {
		t.Fatal("old data marked live")
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/readyz", nil)
	b.handler(dashboardAuth{}).ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatalf("unhealthy collector returned %d", w.Code)
	}
	restarted := app{db: db, repos: a.repos, mode: b.mode}
	if err := restarted.load(ctx); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	restarted.handler(dashboardAuth{}).ServeHTTP(w, req)
	if w.Code != 503 || len(restarted.view.Pools) != 0 || len(restarted.view.Findings) != 0 ||
		len(restarted.view.Runs) != 65 {
		t.Fatal("restart masked failed collection or lost history")
	}
}

func TestAttemptDurability(t *testing.T) {
	db := alertTestDB(t)
	ctx := t.Context()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	data := demoData(time.Now(), 0)
	var rec record
	for _, r := range data {
		rec = r
		break
	}
	for i := range 3 {
		if i == 1 {
			rec.Jobs = nil
		}
		if i == 2 {
			rec.Run.Attempt = 2
		}
		err := persist(
			ctx,
			db,
			point{time.Now(), "example/demo", map[string]float64{"active": 1}},
			map[int64]record{rec.Run.ID: rec},
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	var n, j int
	if err := db.QueryRow(ctx, `SELECT count(*),sum(jsonb_array_length(nullif(payload->'Jobs','null'::jsonb))) FROM runwatch_attempts`).
		Scan(&n, &j); err != nil ||
		n != 2 ||
		j != 1 {
		t.Fatal(n, j, err)
	}
	restored, err := restore(ctx, db, "example/demo")
	if err != nil || restored[rec.Run.ID].Run.Attempt != 2 {
		t.Fatal("did not select latest attempt", err)
	}
}

func TestRestoreActiveMembership(t *testing.T) {
	db := alertTestDB(t)
	ctx := t.Context()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	const repo = "example/membership"
	first := time.Now().Add(-time.Minute)
	active := map[int64]record{
		1: {Run: run{ID: 1, Attempt: 1, Status: "queued"}},
		2: {Run: run{ID: 2, Attempt: 1, Status: "queued"}},
	}
	for i := range 3 {
		if i == 1 {
			delete(active, 1)
		}
		metrics := map[string]float64{"stale": 0}
		if i == 2 {
			metrics["stale"] = 1
			active = nil
		}
		if err := persist(
			ctx,
			db,
			point{first.Add(time.Duration(i) * time.Second), repo, metrics},
			active,
		); err != nil {
			t.Fatal(err)
		}
	}
	got, err := restore(ctx, db, repo)
	if err != nil || len(got) != 1 || got[2].Run.ID != 2 {
		t.Fatal("expected only the active attempt from the last successful poll", err)
	}
}

func TestReportAverages(t *testing.T) {
	d := emptyView("demo", nil)
	records := map[int64]record{
		1: success(1, time.Minute, 60*time.Second),
		2: success(2, time.Minute, 120*time.Second),
		3: {Run: run{Status: "waiting", Created: ago(time.Minute)}},
	}
	m := d.add("example/test", analyze(records, now, nil), records)
	for name, want := range map[string]float64{"approval": 1, "queued": 0, "wait": 30, "execution": 90, "duration": 120, "success_rate": 100} {
		if m[name] != want {
			t.Fatal(name, m[name])
		}
	}
}

func TestPartialSamples(t *testing.T) {
	partial := map[string]float64{"gaps": 1, "backfill": 14}
	if usableSample("failed", partial, false) || !usableSample("failed", partial, true) ||
		usableSample("execution", partial, true) ||
		!usableSample("stuck_workflow", partial, true) {
		t.Fatal("incorrect partial sample decision")
	}
}
