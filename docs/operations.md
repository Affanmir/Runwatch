# Runwatch operator guide

[Quickstart](../README.md) · [Helm chart](../charts/runwatch/README.md) · [Contributing](../CONTRIBUTING.md)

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

## Google IAP single sign-on

Use this mode behind a global Google Cloud HTTPS load balancer with IAP enabled.
Grant the intended users IAP access and restrict direct traffic to the backend.
For Helm, see the [chart settings](../charts/runwatch/README.md). For a native or
container installation, set these environment variables.

```sh
export DASHBOARD_AUTH=iap
export IAP_AUDIENCE=/projects/123456789/global/backendServices/987654321
export IAP_ADMIN_EMAILS=ops@example.org
```

Use the numeric project number and backend service ID from the
[IAP signed header settings](https://cloud.google.com/iap/docs/signed-headers-howto).
Update the audience if the backend is recreated. Remove both dashboard password
settings in this mode. Allow HTTPS to `www.gstatic.com` for Google's rotating public keys.
Runwatch verifies the signature, issuer, audience, subject and validity period on every dashboard request.

Users admitted by IAP can view the dashboard. Only individual addresses in
`IAP_ADMIN_EMAILS` can view or change alert settings and test deliveries.
Leave it empty for a read-only deployment. Existing alert evaluations continue.
Prometheus still uses its own `METRICS_PASSWORD_FILE` on the internal service.
Without that credential the metrics endpoint is closed in IAP mode.

Open the HTTPS dashboard and confirm a single Google sign-in. An expired session
stops automatic polling and offers a manual reload. A persistent 403 warrants
checking IAP access, backend ID, clock synchronization and outbound access to Google
keys. Keep assertion headers out of logs.

## What the dashboard measures

- **Workflow activity** groups runs by creation time. Canceled, neutral and skipped outcomes do not count toward success rate. Mean successful first-attempt duration uses the last update as a proxy for completion. Reruns keep their own attempt records and do not extend the original baseline. Downstream release work counts only while GitHub waits for it.
- **Queues** count queued jobs. Waiting workflows and pending or requested workflows have separate gauges. Runner pickup delay uses job creation to start and may include dependency preparation. Execution is start to completion. Only successful jobs enter duration means. Five queued jobs, two successive increases reaching three, or five minutes of waiting trigger findings.
- **Abnormal jobs** include missing completion data, one-hour running jobs, two-hour nonterminal workflows and recent failures or timeouts. Failure findings expire after 15 minutes. A workflow with zero jobs can remain nonterminal without occupying a runner.
- **Regressions** compare the five latest successful durations with the preceding fifteen, requiring an increase of at least 50% and 60 seconds and a recent sample within one hour. Job series match exact job name, workflow ID and pool. Sparse series have no regression signal.
- **GitHub service health** uses the public Actions component when `GITHUB_STATUS_ENABLED=true`. API latency, remaining quota, incomplete results, backfill and freshness are separate signals. Unknown service status is inconclusive.
- **Runner pools** are bounded by `RUNNER_POOLS` plus hosted and other buckets. For real capacity data, supply trusted, reachable, distinct controller and listener Prometheus endpoints in `ARC_METRICS_URLS`, separated by commas. Do not put credentials in URLs. The dashboard aggregates observed ARC capacity, desired, registered, busy, idle, failed and pending runners, listeners, jobs, startup and execution means and scrape failures. Histogram means span the listener lifetime. Counters reset on restart. Missing endpoints are unknown, not evidence of idle capacity.

Polls run every two minutes, with a maximum of 40 API requests per repository and 120 across up to ten repositories per poll. Active states are queried separately. Older workflow summaries and attempt jobs fill in over subsequent polls. The dashboard discloses missing details. Bursts, page changes, retries between polls and provider search limits can leave gaps. The latest 24 hours are a rolling sample. Historical timings can change while backfill runs.

## CI health trends

In **Metrics**, choose a repository or all repositories, then select 1 hour, 6 hours, 24 hours, 7 days or 14 days. Each chart compares the selected window with the immediately preceding window of the same length. Select a point or focus the chart and use the arrow keys to see its interval. Gaps are missing samples. A real zero remains visible.

- Pass rate counts observed successful attempts divided by successes plus failures, including timeouts. Changes are in percentage points. Workflow duration measures creation to final update for successful first attempts.
- Job pickup measures creation to start, which can include preparation time. Runtime measures start to completion. Averages use individual successful jobs with valid timestamps and complete job lists on qualifying attempts.
- Trends group attempts and their jobs by workflow update time as a proxy for completion. This differs from the live activity view, which groups the latest attempt of each run by creation time. Longer time ranges apply to Metrics only.
- Comparisons need coverage for every selected repository and at least five measurements in each period. With missing job lists, timing changes are labeled estimates. If more than 5% of attempts lack job details in either period, those changes are hidden. A change describes the workload observed and does not establish a regression for a specific workflow.

On startup and after a polling gap over six minutes, Runwatch uses spare GitHub requests to import up to 28 days of workflow history. Each poll allows up to three older summary pages and ten seconds of import work within the existing request and poll budgets. Job details follow gradually. Busy repositories may take days to fill in. GitHub lists the latest attempt per run. Previous attempts are included when Runwatch observed them live. Deleted runs, moving pages and reruns can limit coverage. Historical imports do not fire alerts.

The read-only `/api/trends?hours=336` endpoint accepts 1, 6, 24, 168 or 336 hours and an optional configured `repo` filter. Responses contain aggregated buckets only. Results are shared until the next poll. The bootstrap migration adds `runwatch_history` to track completed imports. Trend coverage uses PostgreSQL 14 or newer. The demo generates synthetic samples across both windows.

## Notifications

Rules use a greater-than-or-equal threshold per selected repository. Any repository evaluates independently. A destination is optional. A continuous breach fires once per rule and repository. Failed sends can retry after five minutes. An observed recovery rearms the rule. Partial job coverage cannot resolve existing job alerts based on missing observations.

Set `WEBHOOK_TARGETS` in the process environment from a trusted secret store as a JSON object mapping public aliases to operator-approved HTTPS URLs. No destination URL is accepted from the browser. Google Chat requires a Chat endpoint and receives a text payload. Generic webhooks receive JSON. Receivers may see a repository name, rule name, metric, threshold and observed value. Only use approved recipients. The test button makes a real request to the chosen endpoint. For isolated tests use `LOCAL_CAPTURE=true` and a mock receiver on `http://127.0.0.1:17892/capture`. This mode excludes external targets.

Use `/livez` for liveness, `/readyz` for recent database and collection health, `/metrics` for Prometheus, and `/api/dashboard` for current JSON. The UI refreshes every 30 seconds. Alert on exporter absence separately because a stopped process cannot deliver its own notification.

### Per-job Google Chat alerts

To receive a link to each job that exceeds a limit, create a dedicated incoming Google Chat webhook. Store the URL under an alias such as `oncall` in `WEBHOOK_TARGETS`. Keep the URL out of Git, command arguments and logs. Give dashboard administrators access only to destinations they may use. Set `JOB_ALERTS_JSON` to a JSON object like this and restart Runwatch.

```json
{
  "target": "oncall",
  "queueSeconds": 600,
  "runtimeSeconds": 2700,
  "pools": ["linux", "build"],
  "overrides": {"build": {"queueSeconds": 1200, "runtimeSeconds": 3600}}
}
```

Register custom labels such as `linux,build` in `RUNNER_POOLS`. Omit `pools` to include every pool, including `github` and `other`. Each override must supply both positive limits. Omit `JOB_ALERTS_JSON` to disable this feature. Demo mode ignores it. These settings are independent of dashboard rules.

- A job must still be queued or running at a fresh poll. For queued jobs, age starts at GitHub job creation and may include earlier dependency or approval time. Running time starts at job start. A job that finishes between polls can be missed. History imports never send alerts.
- Messages include the repository, pool, sanitized job name, job link, age, limit and UTC observation time. Choose a space whose members can see those details.
- PostgreSQL remembers each repository, job ID and phase for 30 days across restarts. A single job can alert once in each phase. A rerun with a new job ID is independent. Runwatch attempts at most eight sends per poll, most overdue first, with at least one second between sends. Watch logs for delivery failures.
- To avoid duplicates, a claim precedes delivery. Only an explicit HTTP 429 allows a retry after five minutes if the breach is still active. A crash, timeout or other error can lose a notification. For webhook rotation, update the secret and restart the process.
