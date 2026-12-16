Runwatch 1.2.0 replaces the Metrics table with [four interactive CI health charts](https://github.com/Affanmir/Runwatch/blob/v1.2.0/docs/operations.md#ci-health-trends).

![Two weeks of synthetic CI health data](https://raw.githubusercontent.com/Affanmir/Runwatch/v1.2.0/docs/images/metrics.jpg)

- Compare workflow pass rate, workflow duration, job pickup time and job runtime with the preceding period. Choose one repository or all repositories and a window of 1 hour, 6 hours, 24 hours, 7 days or 14 days.
- Inspect individual intervals by pointer, touch or keyboard. Missing measurements appear as gaps. Comparisons pause or show an estimate when coverage is incomplete.
- Import up to 28 days of GitHub history gradually using spare request capacity. GitHub lists the latest attempt per run. Earlier attempts are included when observed live. History imports do not trigger alerts.

### Upgrade

Use PostgreSQL 14 or newer. Runwatch creates the history tracking table on startup. Upgrade the chart and image together. Existing IAP, dashboard, alert and Prometheus settings carry over. Larger repositories may take days to fill in job timings.

### Packages

- [Start the Docker Compose demo](https://github.com/Affanmir/Runwatch/tree/v1.2.0#try-it-locally) or pull `ghcr.io/affanmir/runwatch:1.2.0` for Linux AMD64 or ARM64.
- [Install the Helm chart](https://github.com/Affanmir/Runwatch/tree/v1.2.0/charts/runwatch) with an image digest from the release manifest. The chart defaults to disabled and requires PostgreSQL and existing secrets.
- Download the archives and manifest alongside `SHA256SUMS` and run `shasum -a 256 -c SHA256SUMS` in the download directory to verify them.
