# Runwatch

A single Go process serves the React dashboard, reads GitHub Actions, stores time series and workflow attempts in PostgreSQL, and evaluates threshold rules. The image embeds the compiled frontend. Node is only required to build the UI. Use one collector process per database.

## Local Docker demo

Docker Compose builds the app and starts PostgreSQL 17 on a separate internal network. Only the web port is published, on loopback. Choose different random passwords and keep them in your password manager for future restarts. In Bash or Zsh, enter them without echoing them.

```sh
read -rs RUNWATCH_DB_PASSWORD
read -rs RUNWATCH_ADMIN_PASSWORD
export RUNWATCH_DB_PASSWORD RUNWATCH_ADMIN_PASSWORD
docker compose -p runwatch-demo up --build -d
```

Use at least 16 characters for the admin password. Open [Runwatch](http://127.0.0.1:17891) with username `admin` and the admin password. Set `RUNWATCH_PORT` before startup to use a different host port. The default demo uses generated workflows with no GitHub access or external notifications. Use `docker compose -p runwatch-demo down` to stop while retaining the named database volume. Use the original database password when reusing that volume.

## Collect real workflows

Prefer a dedicated GitHub App installed on only the repositories to monitor, with repository Actions read permission and no inbound webhook. Mount its RSA private key outside the source tree. The app uses an installation token scoped to the configured repository names and Actions read permission. Each poll obtains a fresh token. Use one installation and owner per instance. See [GitHub installation authentication](https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/authenticating-as-a-github-app-installation).

Use the passwords above, a separate Compose project and these environment variables. Supply the actual numeric IDs, key path and comma-separated repositories. Make the mounted key readable by the container user (UID 65532) without making it public.

```sh
export GITHUB_APP_ID=1234 GITHUB_INSTALLATION_ID=5678
export GITHUB_APP_KEY_FILE=/secure/location/github-app.pem
export REPOSITORIES=example/frontend,example/services
export RUNNER_POOLS=build-pool,deploy-pool
docker compose -p runwatch-live -f compose.yaml -f compose.github.yaml up --build -d
```

For local development, `SOURCE=gh` delegates only GET requests to an already signed-in GitHub CLI on the host. It never extracts an access token. `SOURCE=token` reads an operator-mounted, fine-grained Actions read token from `GITHUB_TOKEN_FILE`. The image has no shell or GitHub CLI. It supports App, token and demo modes. Keep real and synthetic data in separate databases.

### Existing PostgreSQL and native build

Set `DATABASE_URL` to a pgx connection string for a dedicated existing database or schema, with permission to create tables and indexes. Use `PGPASSWORD` or an appropriate password provider separately. Require verified TLS for remote PostgreSQL. The process never creates a database on an existing server. The Compose PostgreSQL entrypoint creates one when its volume is empty. Use workload identity for platform access to your organization's managed database connector or secret store where available. GitHub API authentication is separate.

```sh
(cd web && npm ci && npm test && npm run build)
go test -race ./...
go vet ./...
go build -o runwatch .
SOURCE=gh REPOSITORIES=example/frontend GITHUB_STATUS_ENABLED=true ./runwatch
```

Use Go 1.25.5+ and Node 24+. For database tests set `RUNWATCH_TEST_DATABASE_URL` to a separate local test database before testing. Each test creates and drops only its temporary schema. Migrations run at boot and are idempotent. The app retains durable observations and observed attempts for 30 days per configured repository, restoring the latest attempt for its 24-hour view. Removed repositories require separate retention management.

By default the native process trusts local users on loopback. Configure `ADMIN_PASSWORD_FILE` or `ADMIN_PASSWORD` (minimum 16 characters) to require HTTP Basic credentials. Container mode requires authentication. Keep it private and use TLS if serving beyond localhost. Write requests require the same origin and the Runwatch request header used by the UI. Only the health probes are public when a password is set. Optionally mount a separate password of at least 16 characters via `METRICS_PASSWORD_FILE` for read-only access to `/metrics`. Restart after rotating either password.

## What the dashboard measures

- **Workflow activity** groups runs by creation time. Canceled, neutral and skipped outcomes do not count toward success rate. Mean successful first-attempt duration uses the last update as a proxy for completion. Reruns keep their own attempt records and do not extend the original baseline. Downstream release work counts only while GitHub waits for it.
- **Queues** count queued jobs. Waiting workflows and pending or requested workflows have separate gauges. Runner pickup delay uses job creation to start and may include dependency preparation. Execution is start to completion. Only successful jobs enter duration means. Five queued jobs, two successive increases reaching three, or five minutes of waiting trigger findings.
- **Abnormal jobs** include missing completion data, one-hour running jobs, two-hour nonterminal workflows and recent failures or timeouts. Failure findings expire after 15 minutes. A workflow with zero jobs can remain nonterminal without occupying a runner.
- **Regressions** compare the five latest successful durations with the preceding fifteen, requiring an increase of at least 50% and 60 seconds and a recent sample within one hour. Job series match exact job name, workflow ID and pool. Sparse series have no regression signal.
- **GitHub service health** uses the public Actions component when `GITHUB_STATUS_ENABLED=true`. API latency, remaining quota, incomplete results, backfill and freshness are separate signals. Unknown service status is inconclusive.
- **Runner pools** are bounded by `RUNNER_POOLS` plus hosted and other buckets. For real capacity data, supply trusted, reachable, distinct controller and listener Prometheus endpoints in `ARC_METRICS_URLS`, separated by commas. Do not put credentials in URLs. The dashboard aggregates observed ARC capacity, desired, registered, busy, idle, failed and pending runners, listeners, jobs, startup and execution means and scrape failures. Histogram means span the listener lifetime. Counters reset on restart. Missing endpoints are unknown, not evidence of idle capacity.

Polls run every two minutes, with a maximum of 40 API requests per repository and 120 across up to ten repositories per poll. Active states are queried separately. Older workflow summaries and attempt jobs fill in over subsequent polls. The dashboard discloses missing details. Bursts, page changes, retries between polls and provider search limits can leave gaps. The latest 24 hours are a rolling sample. Historical timings can change while backfill runs.

## Notifications

Rules use a greater-than-or-equal threshold per selected repository. Any repository evaluates independently. A destination is optional. A continuous breach fires once per rule and repository. Failed sends can retry after five minutes. An observed recovery rearms the rule. Partial job coverage cannot resolve existing job alerts based on missing observations.

Set `WEBHOOK_TARGETS` in the process environment from a trusted secret store as a JSON object mapping public aliases to operator-approved HTTPS URLs. No destination URL is accepted from the browser. Google Chat requires a Chat endpoint and receives a text payload. Generic webhooks receive JSON. Receivers may see a repository name, rule name, metric, threshold and observed value. Only use approved recipients. The test button makes a real request to the chosen endpoint. For isolated tests use `LOCAL_CAPTURE=true` and a mock receiver on `http://127.0.0.1:17892/capture`. This mode excludes external targets.

Use `/livez` for liveness, `/readyz` for recent database and collection health, `/metrics` for Prometheus, and `/api/dashboard` for current JSON. The UI refreshes every 30 seconds. Alert on exporter absence separately because a stopped process cannot deliver its own notification.

## Release status

This is a private release candidate. A successful build does not establish image release approval. The proposed MIT license in LICENSE.proposed requires the rights holder's approval before distribution. The frontend bundles third-party notices. Review dependencies and notices before publication. Keep private runtime configuration, logs, screenshots and database volumes outside any source distribution.

## Kubernetes

The [Helm chart](charts/runwatch/README.md), templates, default values and tests live alongside the app. Run the chart checks with Helm 3 and yq v4.

```sh
bash charts/check.sh
helm package charts/runwatch
helm template runwatch charts/runwatch
```

By default the chart renders a disabled marker. To run it, supply a verified digest for the image built from this revision and reference existing credentials and PostgreSQL. Keep private values outside this repository. Pin a chart release or Git commit in consuming environments. No cluster credentials are required for packaging or testing.

## Contributing

Build the UI before running Go tests so that the embedded files are available. Use a separate local PostgreSQL test database. Run `golangci-lint run` with v2.11.3 and the tests above. Use synthetic workflows and local receivers in tests. Exclude private telemetry, repository names, screenshots and credentials from issues and commits.
