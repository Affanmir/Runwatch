Runwatch 1.3.0 adds [per-job Google Chat alerts](https://github.com/Affanmir/Runwatch/blob/v1.3.0/docs/operations.md#per-job-google-chat-alerts).

- Open a slow job directly from a Chat message. Set separate limits for queued job age and running time, with optional overrides by runner pool.
- Receive at most one notification per job and phase across polls and restarts. A rerun with a new job ID can alert again.
- Only active jobs observed during live collection qualify. Queued age starts at job creation and can include earlier waits. Short breaches between polls may be missed.

### Upgrade

Upgrade the chart and image together. PostgreSQL 14 or newer is required. Startup creates the job delivery table automatically. Alerts are opt-in through `jobAlerts` or `JOB_ALERTS_JSON` and a secret-backed Google Chat target. Existing dashboard rules continue to work. A failed send may be lost because only explicit rate limits allow retries.

### Packages


- [Start the Docker Compose demo](https://github.com/Affanmir/Runwatch/tree/v1.3.0#try-it-locally) or pull `ghcr.io/affanmir/runwatch:1.3.0` for Linux AMD64 or ARM64.
- [Install the Helm chart](https://github.com/Affanmir/Runwatch/tree/v1.3.0/charts/runwatch) with an image digest from the release manifest. The chart defaults to disabled and requires PostgreSQL and existing secrets.
- Download the archives and manifest alongside `SHA256SUMS` and run `shasum -a 256 -c SHA256SUMS` in the download directory to verify them.
