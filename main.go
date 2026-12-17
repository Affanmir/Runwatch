package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed web/dist
var dist embed.FS

func (a *app) handler(auth dashboardAuth) http.Handler {
	mux := http.NewServeMux()
	assets, _ := fs.Sub(dist, "web/dist")
	mux.Handle("GET /", http.FileServer(http.FS(assets)))
	mux.HandleFunc("GET /api/trends", a.trendHandler())
	mux.HandleFunc("GET /api/dashboard", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		view := a.view
		a.mu.RUnlock()
		if r.URL.Query().Get("view") == "summary" {
			view.Points = view.latestHealth()
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(view); err != nil {
			return
		}
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		v := a.view
		a.mu.RUnlock()
		latest := map[string]point{}
		for _, p := range v.Points {
			latest[p.Repo] = p
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		for repo, p := range latest {
			fmt.Fprintf(w, "runwatch_observed_timestamp_seconds{repository=%q} %d\n", repo, p.At.Unix())
			if v.Updated.IsZero() || time.Since(p.At) > 3*interval {
				fmt.Fprintf(w, "runwatch_stale{repository=%q} 1\n", repo)
				continue
			}
			for k, n := range p.Metrics {
				fmt.Fprintf(w, "runwatch_%s{repository=%q} %g\n", k, repo, n)
			}
		}
		if time.Since(v.Updated) > 3*interval {
			return
		}
		for _, pool := range v.Pools {
			for _, k := range []string{statusQueued, "running", "wait", "execution", "longest", "oldest"} {
				fmt.Fprintf(w, "runwatch_pool_%s{repository=%q,pool=%q} %v\n", k, pool["repo"], pool["name"], pool[k])
			}
		}
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		v := a.view
		a.mu.RUnlock()
		if len(v.Errors) > 0 || time.Since(v.Updated) > 3*interval || a.db.Ping(r.Context()) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	registerAlerts(mux, a.db)
	return protect(mux, auth)
}

func authorized(r *http.Request, password, reader string) bool {
	_, pass, ok := r.BasicAuth()
	if !ok {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(password), []byte(pass)) == 1 {
		return true
	}
	return r.URL.Path == "/metrics" && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		len(reader) >= 16 && subtle.ConstantTimeCompare([]byte(reader), []byte(pass)) == 1
}

func protect(mux http.Handler, auth dashboardAuth) http.Handler {
	local := regexp.MustCompile(`^(127\.0\.0\.1|localhost|\[::1\])(:[0-9]+)?$`)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().
			Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'")
		if r.URL.Path == "/livez" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path == "/readyz" {
			mux.ServeHTTP(w, r)
			return
		}
		switch {
		case auth.verifier != nil:
			if !auth.allowIAP(w, r) {
				http.Error(
					w,
					"Runwatch access denied. Open the dashboard through Google IAP with an authorized account.",
					http.StatusForbidden,
				)
				return
			}
		case auth.password != "":
			if !authorized(r, auth.password, auth.reader) {
				w.Header().Set("WWW-Authenticate", `Basic realm="Runwatch"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		case !local.MatchString(r.Host):
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			origin := r.Header.Get("Origin")
			if r.Header.Get("X-Runwatch") != "1" ||
				(origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 16384)
		}
		mux.ServeHTTP(w, r)
	})
}

const sourceDemo = "demo"

func main() {
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}

func serve() error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	mode := os.Getenv("SOURCE")
	if mode == "" {
		mode = sourceDemo
	}
	if !slices.Contains([]string{sourceDemo, "gh", "app", "token"}, mode) {
		return errors.New("invalid SOURCE")
	}
	repos := strings.Split(os.Getenv("REPOSITORIES"), ",")
	if mode == sourceDemo {
		repos = []string{"example/frontend", "example/services"}
		if os.Getenv("LOCAL_CAPTURE") != enabledValue {
			if err := os.Unsetenv("WEBHOOK_TARGETS"); err != nil {
				return err
			}
		}
	}
	if len(repos) > 10 {
		return errors.New("maximum of ten repositories")
	}
	if err := validateConfig(repos); err != nil {
		return err
	}
	jobAlerts, err := parseJobAlerts(mode)
	if err != nil {
		return err
	}
	if os.Getenv("DATABASE_URL") == "" {
		return errors.New("set DATABASE_URL")
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer db.Close()
	if err = migrate(ctx, db); err != nil {
		return errors.New("database bootstrap failed, check connectivity and schema permissions")
	}
	a := &app{db: db, mode: mode, repos: repos, jobAlerts: jobAlerts}
	if err = a.load(ctx); err != nil {
		return errors.New("cannot load database history")
	}
	address, auth, err := serverConfig()
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              address,
		Handler:           a.handler(auth),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      20 * time.Second,
		ReadTimeout:       10 * time.Second,
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := a.refresh(ctx); err != nil {
				log.Printf("refresh failure (%T)", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	go func() {
		<-ctx.Done()
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if err := server.Shutdown(stop); err != nil {
			log.Print("server shutdown interrupted")
		}
	}()
	log.Print("Runwatch serving at ", address)
	if err = server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return errors.New("unable to start HTTP server")
	}
	return nil
}

func validateConfig(repos []string) error {
	for i, repo := range repos {
		if !alertRepo.MatchString(repo) || slices.Contains(repos[:i], repo) {
			return errors.New("invalid or duplicate repository")
		}
	}
	labels := runnerPools()
	for i, label := range labels {
		if !targetAlias.MatchString(label) || len(labels) > 34 || slices.Contains(labels[:i], label) {
			return errors.New("invalid runner pool")
		}
	}
	return nil
}

func serverConfig() (string, dashboardAuth, error) {
	address := "127.0.0.1:17891"
	container := os.Getenv("CONTAINER") == enabledValue
	if container {
		address = ":17891"
	}
	reader := fileValue("METRICS_PASSWORD_FILE")
	switch os.Getenv("DASHBOARD_AUTH") {
	case "iap":
		auth, err := iapConfig(reader)
		return address, auth, err
	case "", "basic":
		if os.Getenv("IAP_AUDIENCE") != "" || os.Getenv("IAP_ADMIN_EMAILS") != "" {
			return "", dashboardAuth{}, errors.New("IAP settings require DASHBOARD_AUTH=iap")
		}
	default:
		return "", dashboardAuth{}, errors.New("invalid DASHBOARD_AUTH")
	}
	password := fileValue("ADMIN_PASSWORD_FILE")
	if os.Getenv("ADMIN_PASSWORD_FILE") == "" {
		password = os.Getenv("ADMIN_PASSWORD")
	}
	if (os.Getenv("ADMIN_PASSWORD_FILE") != "" || password != "") && len(password) < 16 {
		return "", dashboardAuth{}, errors.New("admin password must be at least 16 characters")
	}
	if os.Getenv("METRICS_PASSWORD_FILE") != "" {
		if password == "" || len(reader) < 16 || reader == password {
			return "", dashboardAuth{}, errors.New(
				"metrics access requires distinct admin and reader passwords of at least 16 characters",
			)
		}
	}
	if container && len(password) < 16 {
		return "", dashboardAuth{}, errors.New("container mode requires an admin password of at least 16 characters")
	}
	return address, dashboardAuth{password: password, reader: reader}, nil
}
