#!/bin/sh
# Checks that agent run pods reach Zunft's internal port and nothing else (D76): a pod in the
# runs' namespace, labelled like a run pod, tries the internet, Mem0 and Zunft's server.
#   KUBE_CONTEXT (kind-zunft), RUNS_NAMESPACE (zunft-runs), ZUNFT_NAMESPACE (zunft), RELEASE (zunft)
set -eu
ctx=${KUBE_CONTEXT:-kind-zunft}
runs=${RUNS_NAMESPACE:-zunft-runs}
ns=${ZUNFT_NAMESPACE:-zunft}
release=${RELEASE:-zunft}
# It waits a moment first: some policy engines (kind's among them) let a new pod's first
# connections through until they know the pod. The runner itself waits that out (its isolation
# check); this checks the policy as it holds for the rest of the run.
script="sleep 5; curl -m 5 -s -o /dev/null https://example.com; echo internet=\$?;
curl -m 5 -s -o /dev/null http://$release-mem0.$ns.svc:8000/; echo mem0=\$?;
curl -m 5 -s -o /dev/null http://$release.$ns.svc:8071/; echo zunft=\$?"
overrides=$(printf '{"spec":{"securityContext":{"runAsNonRoot":true,"runAsUser":10001,"seccompProfile":{"type":"RuntimeDefault"}},"containers":[{"name":"check","image":"curlimages/curl:8.11.1","args":["sh","-c",%s],"securityContext":{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]}}}]}}' \
	"$(printf '%s' "$script" | tr '\n' ' ' | sed 's/"/\\"/g; s/^/"/; s/$/"/')")
out=$(kubectl --context "$ctx" -n "$runs" run "check-runs-$$" --rm -i --restart=Never --quiet \
	--image=curlimages/curl:8.11.1 --labels=app.kubernetes.io/name=zunft-run --overrides="$overrides")
echo "$out"
fail=0
echo "$out" | grep -qx 'internet=0' && { echo "FAIL: run pods reach the internet"; fail=1; }
echo "$out" | grep -qx 'mem0=0' && { echo "FAIL: run pods reach Mem0"; fail=1; }
echo "$out" | grep -qx 'zunft=0' || { echo "FAIL: run pods don't reach Zunft's internal port"; fail=1; }
[ "$fail" = 0 ] && echo "OK: run pods reach only Zunft"
exit "$fail"
