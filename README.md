# Runwatch

[![Runwatch CI](https://github.com/Affanmir/Runwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/Affanmir/Runwatch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Affanmir/Runwatch)](https://github.com/Affanmir/Runwatch/releases)
[![MIT license](https://img.shields.io/badge/license-MIT-3c8977)](LICENSE)

**Where did your GitHub Actions time go?** Runwatch shows how long jobs wait for a runner, how long they run and when a workflow starts taking longer than usual.

[Quickstart](#try-it-locally) · [Connect GitHub](docs/operations.md#collect-real-workflows) · [Helm](charts/runwatch) · [Contribute](CONTRIBUTING.md)

![Runwatch demo showing 130 workflow runs, ten failures, a 92.2% success rate and two active jobs](docs/images/overview.jpg)

## Try it locally

With Docker Compose, Git and a Bash or Zsh terminal, start a demo with synthetic workflows. It needs no GitHub credentials and sends no notifications. Choose two different passwords of at least 16 characters and save them for restarts.

```sh
git clone https://github.com/Affanmir/Runwatch.git
cd Runwatch
{
  echo "Database password"
  read -rs RUNWATCH_DB_PASSWORD
  echo "Dashboard password"
  read -rs RUNWATCH_ADMIN_PASSWORD
  export RUNWATCH_DB_PASSWORD RUNWATCH_ADMIN_PASSWORD
  docker compose -p runwatch-demo up --build -d
}
```

Open [localhost:17891](http://127.0.0.1:17891) as `admin` with your dashboard password. Stop with `docker compose -p runwatch-demo down` to keep your history.

## Explore the dashboard

| Question | Where to look |
| --- | --- |
| Are runners backed up? | **Runner pools** shows queued jobs, oldest wait and mean execution time. |
| Which build slowed down? | **Findings** compares the latest five successful timings with the preceding fifteen. |
| Is a job stuck? | **Workflow runs** filters by repository, status, workflow name or run ID. |
| Is CI getting better or worse? | **Metrics** charts pass rate, workflow duration, job pickup and runtime over 1 hour to 14 days. Compare any repository with the previous period. |

![Four CI health charts compare the last 14 days of synthetic runs with the previous 14 days](docs/images/metrics.jpg)

## How it works

```mermaid
flowchart LR
    A[GitHub Actions] -->|Read every 2 minutes| R[Runwatch]
    B[Optional ARC metrics] -.-> R
    R <-->|History and rules| P[(PostgreSQL)]
    R --> D[Web dashboard]
    R --> M[Prometheus]
    R -.-> W[Google Chat or webhook]
```

One Go process serves the React dashboard and evaluates alerts. [Connect a read-only GitHub App](docs/operations.md#collect-real-workflows) to monitor your repositories. Enable [per-job Google Chat alerts](docs/operations.md#per-job-google-chat-alerts) for slow pickup or long-running jobs. Optional Actions Runner Controller metrics add runner capacity and startup time.

<details>
<summary><strong>Example alert</strong> · Flag jobs waiting at least five minutes</summary>

Under **Alert rules**, choose **New rule**, select **Oldest queue age** and enter **300** seconds. Leave delivery on **Dashboard only** or [configure a destination](docs/operations.md#notifications).

![Creating a dashboard-only alert with a 300-second queue threshold](docs/images/alert.jpg)

</details>

## Install and contribute

- [Releases](https://github.com/Affanmir/Runwatch/releases) include versioned packages and checksums.
- [Operator guide](docs/operations.md) covers existing PostgreSQL databases, metric definitions and notifications.
- [Helm chart](charts/runwatch/README.md) covers Kubernetes configuration and monitoring.
- [Contribution guide](CONTRIBUTING.md) explains how to run tests and open a pull request.

Released under the [MIT license](LICENSE). See [third-party notices](web/public/THIRD-PARTY-NOTICES.txt).
