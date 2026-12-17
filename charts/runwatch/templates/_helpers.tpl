{{- define "runwatch.labels" -}}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
app.kubernetes.io/name: runwatch
{{- end }}

{{- define "runwatch.validate" -}}
{{- if not (regexMatch "^[a-zA-Z0-9][a-zA-Z0-9._:/-]*@sha256:[0-9a-f]{64}$" .image) }}
  {{- fail "image must be an image reference pinned by sha256 digest" }}
{{- end }}
{{- if not (has .source (list "app" "demo")) }}
  {{- fail "source must be app or demo" }}
{{- end }}
{{- if eq .source "app" }}
  {{- if or (empty .repositories) (gt (len .repositories) 10) (ne (len .repositories) (len (uniq .repositories))) }}
    {{- fail "app mode requires one to ten distinct repositories" }}
  {{- end }}
  {{- range .repositories }}
    {{- if not (regexMatch "^[a-zA-Z0-9_-]+/[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$" .) }}
      {{- fail "repository names must be in owner/name format" }}
    {{- end }}
  {{- end }}
{{- end }}
{{- if not .existingSecret }}
  {{- fail "existingSecret must name a Secret in the release namespace" }}
{{- end }}
{{- if not (kindIs "bool" .iap.enabled) }}
  {{- fail "iap.enabled must be a boolean" }}
{{- end }}
{{- if .iap.enabled }}
  {{- if not (regexMatch "^/projects/[1-9][0-9]*/global/backendServices/[1-9][0-9]*$" .iap.audience) }}
    {{- fail "iap.audience must identify the numeric project and global backend service" }}
  {{- end }}
  {{- if not (kindIs "slice" .iap.adminEmails) }}
    {{- fail "iap.adminEmails must be a list" }}
  {{- end }}
  {{- range .iap.adminEmails }}
    {{- if not (regexMatch "^[a-zA-Z0-9_+%-]+([.][a-zA-Z0-9_+%-]+)*@[a-zA-Z0-9]+(-[a-zA-Z0-9]+)*([.][a-zA-Z0-9]+(-[a-zA-Z0-9]+)*)+$" .) }}
      {{- fail "iap.adminEmails must contain individual email addresses" }}
    {{- end }}
  {{- end }}
{{- end }}
{{- if or (not (regexMatch "^postgres(ql)?://([a-zA-Z0-9_.-]+@)?[a-zA-Z0-9_.-]+(:[0-9]+)?/[^@?# ]+([?].*)?$" .databaseURL)) (regexMatch "(?i)[?&]password=" .databaseURL) }}
  {{- fail "databaseURL must be a password-free PostgreSQL URI with a database name" }}
{{- end }}
{{- if and .monitoring.enabled (or (empty .metricsSecret) (eq .metricsSecret .existingSecret)) }}
  {{- fail "monitoring requires a separate metricsSecret" }}
{{- end }}
{{- if and .monitoring.alerts (not .monitoring.enabled) }}
  {{- fail "monitoring.alerts requires monitoring.enabled" }}
{{- end }}
{{- range .arcMetricsUrls }}
  {{- if not (regexMatch "^https?://[^@?#, ]+$" .) }}
    {{- fail "ARC endpoints must be HTTP(S) URLs without credentials, queries or fragments" }}
  {{- end }}
{{- end }}
{{- end }}

{{- define "runwatch.validateJobAlerts" -}}
{{- if .jobAlerts }}
  {{- if or (ne .source "app") (empty .webhookSecret) }}
    {{- fail "jobAlerts requires app mode and webhookSecret" }}
  {{- end }}
  {{- $known := concat .runnerPools (list "github" "other") }}
  {{- $selected := default $known .jobAlerts.pools }}
  {{- range $selected }}
    {{- if not (has . $known) }}{{ fail "unknown pool in jobAlerts" }}{{ end }}
  {{- end }}
  {{- range $name, $_ := .jobAlerts.overrides }}
    {{- if not (has $name $selected) }}{{ fail "jobAlerts override must name a selected pool" }}{{ end }}
  {{- end }}
{{- end }}
{{- end }}
