#!/usr/bin/env bash
set -euo pipefail
chart=$(cd "$(dirname "$0")" && pwd)/runwatch
common=(
  --set 'enabled=true,existingSecret=app-files'
  --set-string "image=registry.example.org:5000/example/runwatch@sha256:$(printf '%064d' 7)"
  --set-string 'databaseURL=postgresql://app@db:5432/history?sslmode=verify-full&sslrootcert=/var/run/runwatch/postgres-ca'
  --set databaseCA=true
)
app=(
  "${common[@]}"
  --set 'repositories[0]=example/backend,runnerPools[0]=linux,arcMetricsUrls[0]=http://listener/metrics'
  --set 'metricsSecret=scrape,webhookSecret=hooks,monitoring.enabled=true,monitoring.alerts=true'
  --set 'service.enabled=true,nodeSelector.pool=tools'
)
render() {
  helm template test-watch "$chart" "$@"
}
reject() {
  if render "$@" >/dev/null 2>&1; then
    echo "Invalid configuration accepted: $*" >&2
    exit 1
  fi
}
helm lint --strict "$chart"
helm lint --strict "$chart" "${app[@]}"
test "$(render | yq '.kind')" = ConfigMap
reject "${common[@]}"
reject "${app[@]}" --set source=unknown
reject "${app[@]}" --set-string image=example/runwatch:latest
reject "${app[@]}" --set metricsSecret=
reject "${app[@]}" --set existingSecret=
reject "${app[@]}" --set-string databaseURL=postgresql://user:dummy@db/history
reject "${app[@]}" --set monitoring.enabled=false

demo=$(render "${common[@]}" --set source=demo,webhookSecret=unused)
test "$(yq '.kind' <<<"$demo")" = Deployment
if grep -Eq 'GITHUB_|WEBHOOK_TARGETS|app-key|metrics-password' <<<"$demo"; then
  echo 'Demo mode loaded external integrations' >&2
  exit 1
fi
manifest=$(render "${app[@]}")
test "$(yq -N '.kind' <<<"$manifest" | sort | paste -sd, -)" = Deployment,PodMonitoring,Rules,Service
workload=$(yq 'select(.kind=="Deployment") | .spec' <<<"$manifest")
yq -e '.replicas == 1 and .strategy.type == "Recreate" and
  .template.spec.automountServiceAccountToken == false and
  .template.spec.containers[0].ports[0].containerPort == 17891 and
  .template.spec.nodeSelector.pool == "tools"' <<<"$workload" >/dev/null
envs=$(yq ".template.spec.containers[0].env | map({(.name): .}) | .[] as \$entry ireduce ({}; . * \$entry)" <<<"$workload")
yq -e '.REPOSITORIES.value == "example/backend" and .SOURCE.value == "app" and
  .WEBHOOK_TARGETS.valueFrom.secretKeyRef.name == "hooks" and
  .PGPASSWORD.valueFrom.secretKeyRef.key == "postgres-password" and
  .METRICS_PASSWORD_FILE.value == "/var/run/runwatch/metrics-password"' <<<"$envs" >/dev/null
auth=$(yq 'select(.kind=="PodMonitoring") | .spec.endpoints[0].basicAuth' <<<"$manifest")
yq -e '.username == "metrics" and .password.secret.name == "scrape" and
  .password.secret.key == "metrics-password"' <<<"$auth" >/dev/null
echo 'Runwatch chart tests passed'
