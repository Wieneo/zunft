{{- define "zunft.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 50 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 50 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "zunft.labels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{/* Selector labels of one component: server, worker, mem0, presidio, searxng, migrate. */}}
{{- define "zunft.selector" -}}
app.kubernetes.io/name: {{ .root.Chart.Name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* The images' tag: image.tag, or the chart's appVersion. Mem0's and the runner's images are
     published with the same tags, so they follow it unless set on their own. */}}
{{- define "zunft.tag" -}}
{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}

{{- define "zunft.image" -}}
{{ .Values.image.repository }}:{{ include "zunft.tag" . }}
{{- end -}}

{{- define "zunft.secretName" -}}
{{ .Values.existingSecret | default (include "zunft.fullname" .) }}
{{- end -}}

{{- define "zunft.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{ .Values.serviceAccount.name | default (include "zunft.fullname" .) }}
{{- else -}}
{{ .Values.serviceAccount.name | default "default" }}
{{- end -}}
{{- end -}}

{{/* The settings server, worker and migration share: the ConfigMap and the Secret. */}}
{{- define "zunft.envFrom" -}}
- configMapRef:
    name: {{ include "zunft.fullname" . }}
- secretRef:
    name: {{ include "zunft.secretName" . }}
{{- end -}}

{{/* Restarts pods when their settings change (generated tokens don't, they're kept). */}}
{{- define "zunft.checksums" -}}
checksum/config: {{ include (print $.Template.BasePath "/config.yaml") . | sha256sum }}
checksum/secrets: {{ printf "%s%s" (toJson .Values.secrets) .Values.existingSecret | sha256sum }}
{{- end -}}

{{/* Agent runs' pods, in their own namespace, as a NetworkPolicy peer. */}}
{{- define "zunft.runPods" -}}
{{- if eq .Values.runs.backend "kubernetes" -}}
- namespaceSelector:
    matchLabels: { kubernetes.io/metadata.name: {{ .Values.runs.namespace }} }
  podSelector:
    matchLabels: { app.kubernetes.io/name: zunft-run }
{{- end -}}
{{- end -}}

{{/* Fetch sandboxes' pods (D99): they reach only the worker, to read their request and send their result. */}}
{{- define "zunft.fetchPods" -}}
{{- if eq .Values.runs.backend "kubernetes" -}}
- namespaceSelector:
    matchLabels: { kubernetes.io/metadata.name: {{ .Values.runs.namespace }} }
  podSelector:
    matchLabels: { app.kubernetes.io/name: zunft-fetch }
{{- end -}}
{{- end -}}

{{/* The CloudNativePG cluster's name, when the chart creates the database. */}}
{{- define "zunft.dbCluster" -}}
{{ include "zunft.fullname" . }}-db
{{- end -}}

{{/* Where the database URL comes from: the CloudNativePG cluster's app secret, which the
     operator writes, or the chart's (or the existing) Secret. */}}
{{- define "zunft.databaseURLFrom" -}}
{{- if .Values.postgres.cnpg.enabled -}}
{ secretKeyRef: { name: {{ include "zunft.dbCluster" . }}-app, key: uri } }
{{- else -}}
{ secretKeyRef: { name: {{ include "zunft.secretName" . }}, key: ZUNFT_DATABASE_URL } }
{{- end -}}
{{- end -}}

{{/* Spread a component's replicas over nodes where the cluster can; never blocks scheduling. */}}
{{- define "zunft.spread" -}}
topologySpreadConstraints:
  - maxSkew: 1
    topologyKey: kubernetes.io/hostname
    whenUnsatisfiable: ScheduleAnyway
    labelSelector:
      matchLabels: {{- include "zunft.selector" (dict "root" .root "component" .component) | nindent 8 }}
{{- end -}}

{{/* A PodDisruptionBudget keeping one replica of a component up during drains and upgrades, when
     it has more than one. Call with dict "root" . "component" "mem0" "replicas" n. */}}
{{- define "zunft.pdb" -}}
{{- if gt (int .replicas) 1 }}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ include "zunft.fullname" .root }}-{{ .component }}
  labels:
    {{- include "zunft.labels" .root | nindent 4 }}
    app.kubernetes.io/component: {{ .component }}
spec:
  minAvailable: 1
  selector:
    matchLabels: {{- include "zunft.selector" (dict "root" .root "component" .component) | nindent 6 }}
{{- end }}
{{- end -}}
