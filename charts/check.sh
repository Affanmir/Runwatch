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
container_env() {
  yq ".containers[0].env[] as \$entry ireduce ({}; .[\$entry.name] = \$entry)"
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
iap=(--set iap.enabled=true --set-string iap.audience=/projects/123/global/backendServices/456)
reject "${app[@]}" --set-string iap.enabled=false
reject "${app[@]}" --set iap.enabled=true
reject "${app[@]}" "${iap[@]}" --set-string iap.audience=/projects/example/global/backendServices/456
reject "${app[@]}" "${iap[@]}" --set-string iap.audience=/projects/123/global/backendServices/name
reject "${app[@]}" "${iap[@]}" --set-string iap.audience=/projects/123/global/backendServices/0
reject "${app[@]}" "${iap[@]}" --set-string iap.adminEmails=admin@example.org
reject "${app[@]}" "${iap[@]}" --set-string 'iap.adminEmails[0]=*@example.org'
reject "${app[@]}" "${iap[@]}" --set-string 'iap.adminEmails[0]=one@example.org\,two@example.org'
reject "${app[@]}" "${iap[@]}" --set metricsSecret=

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
envs=$(yq '.template.spec' <<<"$workload" | container_env)
yq -e '.REPOSITORIES.value == "example/backend" and .SOURCE.value == "app" and
  .ADMIN_PASSWORD_FILE.value == "/var/run/runwatch/admin-password" and
  .DASHBOARD_AUTH == null and .IAP_AUDIENCE == null and .IAP_ADMIN_EMAILS == null and
  .WEBHOOK_TARGETS.valueFrom.secretKeyRef.name == "hooks" and
  .PGPASSWORD.valueFrom.secretKeyRef.key == "postgres-password" and
  .METRICS_PASSWORD_FILE.value == "/var/run/runwatch/metrics-password"' <<<"$envs" >/dev/null
auth=$(yq 'select(.kind=="PodMonitoring") | .spec.endpoints[0].basicAuth' <<<"$manifest")
yq -e '.username == "metrics" and .password.secret.name == "scrape" and
  .password.secret.key == "metrics-password"' <<<"$auth" >/dev/null

iap_manifest=$(render "${app[@]}" "${iap[@]}" \
  --set-string 'iap.adminEmails[0]=dev+ci@example.org,iap.adminEmails[1]=ops.lead@example.org')
if grep -Eq 'ADMIN_PASSWORD|admin-password' <<<"$iap_manifest"; then
  echo 'IAP deployment must not load the admin password' >&2
  exit 1
fi
iap_pod=$(yq 'select(.kind=="Deployment") | .spec.template.spec' <<<"$iap_manifest")
iap_env=$(container_env <<<"$iap_pod")
yq -e '.DASHBOARD_AUTH.value == "iap" and .IAP_AUDIENCE.value == "/projects/123/global/backendServices/456" and
  .IAP_ADMIN_EMAILS.value == "dev+ci@example.org,ops.lead@example.org" and
  .METRICS_PASSWORD_FILE.value == "/var/run/runwatch/metrics-password"' <<<"$iap_env" >/dev/null
test "$(yq '.volumes[0].projected.sources[].secret.items[].key' <<<"$iap_pod" | paste -sd, -)" = app-key,postgres-ca,metrics-password
iap_demo=$(render "${common[@]}" "${iap[@]}" --set source=demo,databaseCA=false)
yq -e '.spec.template.spec.volumes == null and .spec.template.spec.containers[0].volumeMounts == null' <<<"$iap_demo" >/dev/null
yq -e '.spec.template.spec.containers[0].env[] | select(.name == "IAP_ADMIN_EMAILS") | .value == ""' <<<"$iap_demo" >/dev/null
jobs=(--set 'jobAlerts.target=ops,jobAlerts.queueSeconds=600,jobAlerts.runtimeSeconds=3000,jobAlerts.pools[0]=linux')
reject "${app[@]}" "${jobs[@]}" --set webhookSecret=
reject "${app[@]}" "${jobs[@]}" --set source=demo
reject "${app[@]}" "${jobs[@]}" --set jobAlerts.queueSeconds=0
reject "${app[@]}" "${jobs[@]}" --set jobAlerts.target=https://example.org
reject "${app[@]}" "${jobs[@]}" --set jobAlerts.overrides.linux.runtimeSeconds=100
reject "${app[@]}" "${jobs[@]}" --set jobAlerts.pools[0]=unknown
reject "${app[@]}" "${jobs[@]}" --set jobAlerts.overrides.other.queueSeconds=20,jobAlerts.overrides.other.runtimeSeconds=40
yq -e '.JOB_ALERTS_JSON == null' <<<"$iap_env" >/dev/null
job_config=$(render "${app[@]}" "${iap[@]}" "${jobs[@]}" \
  --set jobAlerts.overrides.linux.queueSeconds=300,jobAlerts.overrides.linux.runtimeSeconds=900 |
  yq 'select(.kind=="Deployment") | .spec.template.spec.containers[0].env[] | select(.name=="JOB_ALERTS_JSON") | .value')
yq -e '.target=="ops" and .queueSeconds==600 and .runtimeSeconds==3000 and .overrides.linux.runtimeSeconds==900' <<<"$job_config" >/dev/null
echo 'Runwatch chart tests passed'
