#!/usr/bin/env python3
"""Render the chart with the GitHub App's ID in every form it can come in, and check the server's
config carries it as a plain integer (D33, D128).

Helm turns a YAML number into a float, so `appID: 6262729` once rendered ZUNFT_GITHUB_APP_ID:
"6.262729e+06", which Zunft's config refuses (an int64 parse). The chart must render a plain
integer from the number form, the quoted form and --set, and leave the ID out when it's empty.

Run: scripts/chart-render-check.py  (with helm on PATH, in the repository root)
"""

import os
import subprocess
import sys
import tempfile

CHART = "deploy/helm/zunft"
# The kind values render the whole chart in CI; they carry the required settings (baseURL,
# oidc.issuer, ...) and no github.appID, so a second values file or --set varies only the ID.
BASE = "deploy/kind/values.yaml"


def render(values=None, extra=()):
    """The server's ConfigMap for the chart with these values (plus extra helm args)."""
    args = ["helm", "template", "zunft", CHART, "-f", BASE]
    if values is not None:
        with tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False) as f:
            f.write(values)
            path = f.name
        args += ["-f", path]
    args += [*extra, "--api-versions", "postgresql.cnpg.io/v1/Cluster",
             "--show-only", "templates/config.yaml"]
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


def check(name, want, config):
    got = app_id(config)
    if got == "6.262729e+06" or "e+" in config:
        raise SystemExit("%s rendered a float (%.40s…): the App's ID must be a plain integer"
                         % (name, [l for l in config.splitlines() if "GITHUB_APP_ID" in l][0].strip()))
    if got != want:
        raise SystemExit("%s: ZUNFT_GITHUB_APP_ID = %r, want %r" % (name, got, want))
    print("ok  %s -> %r" % (name, got))


check("number in values", "6262729", render("github:\n  appID: 6262729\n  existingSecret: zunft-github\n"))
check("quoted in values", "6262729", render('github:\n  appID: "6262729"\n  existingSecret: zunft-github\n'))
check("--set", "6262729", render(extra=["--set", "github.appID=6262729", "--set", "github.existingSecret=zunft-github"]))
check("unset", None, render())
print("the chart renders the GitHub App's ID as a plain integer")
