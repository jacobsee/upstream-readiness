{{- define "ur.fullname" -}}
{{- if contains "upstream-readiness" .Release.Name -}}
{{- .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-upstream-readiness" .Release.Name | trunc 40 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/* dict "root" . "component" "orchestrator" */}}
{{- define "ur.selectorLabels" -}}
app.kubernetes.io/name: upstream-readiness
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* dict "root" . "component" "orchestrator" */}}
{{- define "ur.labels" -}}
{{ include "ur.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
helm.sh/chart: {{ printf "%s-%s" .root.Chart.Name .root.Chart.Version }}
{{- end -}}

{{/* dict "root" . "name" "orchestrator" */}}
{{- define "ur.image" -}}
{{- $v := .root.Values.image -}}
{{- $ref := printf "upstream-readiness-%s:%s" .name (default .root.Chart.AppVersion $v.tag) -}}
{{- if $v.registry -}}
{{- printf "%s/%s" (trimSuffix "/" $v.registry) $ref -}}
{{- else -}}
{{- $ref -}}
{{- end -}}
{{- end -}}

{{/*
Pod-level settings every workload shares. Plugins run third-party make
targets, so no pod gets a Kubernetes API token or service-link env vars.
dict "root" . "uid" 65532
*/}}
{{- define "ur.podCommon" -}}
serviceAccountName: {{ include "ur.fullname" .root }}
automountServiceAccountToken: false
enableServiceLinks: false
{{- with .root.Values.image.pullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
securityContext:
  runAsNonRoot: true
  seccompProfile:
    type: RuntimeDefault
  {{- if not .root.Values.openshift.enabled }}
  runAsUser: {{ int .uid }}
  runAsGroup: {{ int .uid }}
  fsGroup: {{ int .uid }}
  {{- end }}
{{- end -}}

{{/* dict "readOnly" true */}}
{{- define "ur.containerSecurityContext" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: {{ if .readOnly }}true{{ else }}false{{ end }}
  capabilities:
    drop: ["ALL"]
{{- end -}}

{{/* Keys match .Values.plugins. */}}
{{- define "ur.pluginTable" -}}
genericGoDep: { name: generic-go-dep, image: plugin-generic-go-dep, port: 9100, uid: 1000, workDirEnv: GODEP_WORK_DIR }
greeter: { name: greeter, image: plugin-greeter, port: 9000, uid: 65532 }
upstreamRebase: { name: upstream-rebase, image: plugin-upstream-rebase, port: 9200, uid: 1000, workDirEnv: REBASE_WORK_DIR }
{{- end -}}

{{/* Keys match .Values.postgres.databases. The owner is the component allowed to connect. */}}
{{- define "ur.postgresTable" -}}
genericGoDep: { name: postgres-generic-go-dep, user: godep, owner: generic-go-dep }
orchestrator: { name: postgres-orchestrator, user: orchestrator, owner: orchestrator }
temporal: { name: postgres-temporal, user: temporal, owner: temporal }
upstreamRebase: { name: postgres-upstream-rebase, user: rebase, owner: upstream-rebase }
{{- end -}}

{{/* Renders "true" when the chart runs this database. dict "root" . "key" "orchestrator" */}}
{{- define "ur.postgresBundled" -}}
{{- $db := index .root.Values.postgres.databases .key -}}
{{- $needed := true -}}
{{- if eq .key "temporal" -}}
{{- $needed = .root.Values.temporal.enabled -}}
{{- else if ne .key "orchestrator" -}}
{{- $needed = (index .root.Values.plugins .key).enabled -}}
{{- end -}}
{{- if and $db.enabled $needed -}}true{{- end -}}
{{- end -}}

{{/*
PG_DSN for a database's owner. PG_PASSWORD has to come first for the
$(PG_PASSWORD) reference to expand.
dict "root" . "key" "orchestrator"
*/}}
{{- define "ur.postgresEnv" -}}
{{- $db := index .root.Values.postgres.databases .key -}}
{{- if include "ur.postgresBundled" . -}}
{{- $t := index (include "ur.postgresTable" .root | fromYaml) .key -}}
{{- $svc := printf "%s-%s" (include "ur.fullname" .root) $t.name -}}
- name: PG_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ $svc }}
      key: password
- name: PG_DSN
  value: {{ printf "postgres://%s:$(PG_PASSWORD)@%s:5432/%s?sslmode=disable" $t.user $svc $t.user | quote }}
{{- else if $db.externalDsnSecret.name -}}
- name: PG_DSN
  valueFrom:
    secretKeyRef:
      name: {{ $db.externalDsnSecret.name }}
      key: {{ $db.externalDsnSecret.key | default "dsn" }}
{{- else -}}
{{- fail (printf "postgres.databases.%s: set enabled=true or externalDsnSecret.name" .key) -}}
{{- end -}}
{{- end -}}

{{- define "ur.temporalAddress" -}}
{{- if .Values.temporal.enabled -}}
{{- printf "%s-temporal:7233" (include "ur.fullname" .) -}}
{{- else if .Values.temporal.address -}}
{{- .Values.temporal.address -}}
{{- else -}}
{{- fail "temporal.enabled=false requires temporal.address" -}}
{{- end -}}
{{- end -}}
