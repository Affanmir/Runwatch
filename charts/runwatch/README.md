# Runwatch Helm chart

The default release renders one disabled marker ConfigMap. Enable it to run a single replica with a Recreate upgrade strategy. The chart expects a pre-existing PostgreSQL database and Kubernetes Secrets in the release namespace. It creates no database, secret controller or public endpoint.

## Prepare the release

Build and verify a Runwatch image and use its full reference with a lowercase SHA-256 digest. Create a database and a role with permission to create tables and indexes in its schema. For a trial choose a separate database and set `source: demo`. Demo uses synthetic workflow data and omits GitHub, ARC and webhook integration.

Prepare the following Secrets outside Helm. Use independent random passwords of at least 16 characters without trailing whitespace for dashboard and metrics access. Restart the deployment after rotation.

| Value naming the Secret | Required keys |
| --- | --- |
| `existingSecret` | `postgres-password` plus `admin-password` for the default Basic login. Add `postgres-ca` with a PEM CA bundle when `databaseCA` is true. |
| `existingSecret` in app mode | Also supply numeric `app-id` and `installation-id` and an RSA PEM `app-key`. Grant the GitHub App Actions read access on just the selected repositories. |
| `metricsSecret` | Optional separate Secret containing `metrics-password` for access to `/metrics`. Required for managed scraping. |
| `webhookSecret` | Optional `targets` JSON map of destination aliases to approved HTTPS webhook URLs. Setting this allows real deliveries from configured rules. |

Example values for a real installation follow. Replace the image placeholder, server and repository. Keep the database URI password-free. The chart sets `PGPASSWORD` separately.

```yaml
enabled: true
image: "registry.example.org/observability/runwatch@sha256:<verified-digest>"
source: app
repositories:
  - example/backend
runnerPools:
  - linux
existingSecret: runwatch-access
databaseCA: true
databaseURL: "postgresql://runwatch@db.example.org:5432/runwatch?sslmode=verify-full&sslrootcert=/var/run/runwatch/postgres-ca"
```

App mode accepts up to ten repositories on one installation. GitHub status polling defaults to enabled. Set `githubStatusEnabled: false` to disable it. For ARC, list trusted, distinct controller and listener metrics endpoints in `arcMetricsUrls`. Leave this list empty to use only GitHub observations.

## Optional Google IAP sign-in

Use a digest-pinned Runwatch 1.1.0 or newer image. Configure Google Identity-Aware Proxy (IAP) on the global HTTPS load balancer backend, grant access to the intended users, and restrict ingress to the load balancer and approved scrapers. Allow outbound HTTPS to `www.gstatic.com` for signing keys. The chart does not create the load balancer or grant Google permissions.

Add these values to enable sign-in through IAP. Replace the sample numbers with the [signed header audience](https://cloud.google.com/iap/docs/signed-headers-howto) for your project and backend service.

```yaml
iap:
  enabled: true
  audience: "/projects/123456789012/global/backendServices/1234567890123456789"
  adminEmails: []
```

An empty list gives every authorized IAP user read-only dashboard access. To grant alert administration, add individual email addresses to `iap.adminEmails`, for example `["ops@example.org"]`. Matching is case-insensitive. Each administrator also needs access through IAP.

Runwatch validates the IAP assertion and the chart omits the dashboard password mount. Keep the separate metrics credential for scrapers. To switch back to Basic login, restore `admin-password` in the existing Secret before disabling IAP mode.

## Verify

From the repository root, run `bash charts/check.sh` with Helm and Mike Farah yq v4. It tests synthetic values and needs no cluster. Preview your own values with `helm template runwatch charts/runwatch -f values.local.yaml`.

For IAP, open the HTTPS dashboard through the load balancer. Verify that Google sign-in opens the dashboard without a second password prompt and that a viewer cannot access alert administration. A direct port-forward lacks the signed assertion and should be denied.

For the default Basic login, forward the deployment port to loopback and open the dashboard at http://127.0.0.1:17891 with the admin password.

```sh
kubectl port-forward deployment/runwatch 17891:17891
```

The deployment name follows the Helm release name. Check `/livez` for HTTP availability and `/readyz` for a successful poll and database access. Set `service.enabled: true` for an internal ClusterIP on 17891. Use a trusted network and terminate TLS before allowing remote dashboard access.

## Optional monitoring

With Google Cloud Managed Service for Prometheus installed, set `monitoring.enabled: true` and configure a separate `metricsSecret`. The PodMonitoring resource uses the `metrics` user and reads only the scraper password. Verify the collector can read that Secret, internal HTTP scraping is permitted and the reported job matches the release name. Set `monitoring.alerts: true` to render optional Rules for data gaps, unfinished history and workflow health. Check the existing alert routing before enabling. The chart installs no receiver.

Disable the release to remove the workload and chart-managed monitoring resources on the next Helm upgrade. The existing Secrets and database remain.

## Versioned packages

Use a chart archive from [GitHub Releases](https://github.com/Affanmir/Runwatch/releases), or add the Helm repository hosted on GitHub Pages.

```sh
helm repo add runwatch https://affanmir.github.io/Runwatch/charts
helm repo update runwatch
helm show values runwatch/runwatch
```

[Preview the dashboard](../../docs/images/overview.jpg) · [Configure alerts](../../docs/operations.md#notifications)

## Optional per-job Google Chat alerts

In app mode, add these values to the installation above. Supply an existing Secret with a `targets` key whose JSON map contains the `oncall` alias and the corresponding Google Chat incoming webhook URL. Keep the URL outside values files.

```yaml
webhookSecret: runwatch-webhooks
jobAlerts:
  target: oncall
  pools: [linux]
  queueSeconds: 600
  runtimeSeconds: 2700
```

Use `jobAlerts: {}` to disable these notifications. See [per-pool overrides and delivery behavior](https://github.com/Affanmir/Runwatch/blob/main/docs/operations.md#per-job-google-chat-alerts).
