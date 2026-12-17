#!/usr/bin/env python3
"""Drive the GitHub App discovery through the dev stack (fake GitHub): add the example-org
source without a token, let the worker list it through the App, and check the UI state."""

import json
import sys
import time

sys.path.insert(0, "scripts")
import e2e  # login, make_api

BASE = "http://localhost:8070"


def show(api, method, path, body=None):
    code, out = api(method, path, body) if body is not None else api(method, path)
    print(f"{method} {path} -> {code}")
    return code, out


def wait_for(api, method, path, check, what, tries=30):
    for i in range(tries):
        code, out = api(method, path)
        if code == 200 and check(out):
            print(f"[ok] {what}")
            return out
        time.sleep(2)
    raise SystemExit(f"[fail] timed out waiting for {what}: last answer {code} {out!r}")


session = e2e.login(BASE, "lena", "password")
api = e2e.make_api(BASE, session)
print("logged in as lena")

code, before = api("GET", "/api/sources/app")
print("app status before:", json.dumps(before, indent=1))

# Add the example-org source without a token: the App covers it (D128). A previous run may
# already have stored it.
code, src = show(api, "POST", "/api/sources",
                 {"kind": "github", "url": "http://localhost:8071/fake-github", "scope": "example-org"})
if code not in (200, 422):
    raise SystemExit(f"adding the source failed: {src!r}")

# The worker lists it through the App: the source gains its repositories and the App marker.
src = wait_for(api, "GET", "/api/sources",
               lambda out: any(s.get("scope") == "example-org" and s.get("repos", 0) >= 1 and s.get("app") for s in out),
               "the source is listed by the GitHub App, with its repositories")
print("source:", json.dumps([s for s in src if s["scope"] == "example-org"], indent=1))

# The App card's state.
app = wait_for(api, "GET", "/api/sources/app",
               lambda out: out.get("configured") and out.get("installations") and
               out["installations"][0].get("org") == "example-org" and out["installations"][0].get("repos") >= 1,
               "the App card shows example-org with its repositories")
print("app status:", json.dumps(app, indent=1))

# The repository itself.
repos = api("GET", "/api/repos")[1]
names = [r["name"] for r in repos if r.get("archivedAt") is None]
print("repos:", names)
if "example-org/payments-api" not in names:
    raise SystemExit("[fail] the App-listed repository was not added")
print("[ok] example-org/payments-api is in Zunft, discovered by the GitHub App")
