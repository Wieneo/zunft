#!/usr/bin/env python3
"""Render the chart with the GitHub App's ID in every form it can come in, check the server's
config carries it as a plain integer (D33, D128), and check the server Service keeps its clients
on one replica for MCP sessions (D129).

Helm turns a YAML number into a float, so `appID: 6262729` once rendered ZUNFT_GITHUB_APP_ID:
"6.262729e+06", which Zunft's config refuses (an int64 parse). The chart must render a plain
integer from the number form, the quoted form and --set, and leave the ID out when it's empty.

The MCP server keeps a session in the process that answered its first request, so the server
Service must pin each client to one pod: `sessionAffinity: ClientIP`, and nothing else removes it.

Run: scripts/chart-render-check.py  (with helm on PATH, in the repository root)
"""

import os
import subprocess
import tempfile

CHART = "deploy/helm/zunft"
# The kind values render the whole chart in CI; they carry the required settings (baseURL,
# oidc.issuer, ...) and no github.appID, so a second values file or --set varies only the ID.
BASE = "deploy/kind/values.yaml"


def render(values=None, extra=(), show="templates/config.yaml"):
    """The rendered template(s) named by show, for the chart plus these values and helm args."""
    args = ["helm", "template", "zunft", CHART, "-f", BASE, "--show-only", show]
    if values is not None:
        with tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False) as f:
            f.write(values)
            path = f.name
        args += ["-f", path]
    args += [*extra, "--api-versions", "postgresql.cnpg.io/v1/Cluster"]
    try:
        out = subprocess.run(args, capture_output=True, text=True, check=True)
        return out.stdout
    finally:
        if values is not None:
            os.remove(path)


def app_id(config):
    """The rendered ZUNFT_GITHUB_APP_ID value, None for no App."""
    for line in config.splitlines():
        if line.strip().startswith("ZUNFT_GITHUB_APP_ID:"):
            return line.split(":", 1)[1].strip().strip('"')
    return None


def affinity(manifests):
    """The Service's sessionAffinity in the rendered server.yaml, None if absent."""
    for line in manifests.splitlines():
        if line.strip().startswith("sessionAffinity:"):
            return line.split(":", 1)[1].strip()
    return None


def check(name, want, config):
    got = app_id(config)
    if got == "6.262729e+06" or "e+" in config:
        raise SystemExit("%s rendered a float (%.40s…): the App's ID must be a plain integer"
                         % (name, [l for l in config.splitlines() if "GITHUB_APP_ID" in l][0].strip()))
    if got != want:
        raise SystemExit("%s: ZUNFT_GITHUB_APP_ID = %r, want %r" % (name, got, want))
    print("ok  %s -> %r" % (name, got))


def check_affinity(name, want, config):
    got = affinity(config)
    if got != want:
        raise SystemExit("%s: sessionAffinity = %r, want %r" % (name, got, want))
    print("ok  %s -> %r" % (name, got))


check("number in values", "6262729", render("github:\n  appID: 6262729\n  existingSecret: zunft-github\n"))
check("quoted in values", "6262729", render('github:\n  appID: "6262729"\n  existingSecret: zunft-github\n'))
check("--set", "6262729", render(extra=["--set", "github.appID=6262729", "--set", "github.existingSecret=zunft-github"]))
check("unset", None, render())
print("the chart renders the GitHub App's ID as a plain integer")
check_affinity("server Service default", "ClientIP", render(show="templates/server.yaml"))
check_affinity("server Service off", "None", render(values="service:\n  sessionAffinity: None\n", show="templates/server.yaml"))
print("the server Service pins each client to one replica (D129)")
