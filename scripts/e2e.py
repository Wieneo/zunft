#!/usr/bin/env python3
"""Drive a headless end-to-end QA review against the local dev setup.

It logs in through the same OIDC flow the browser uses, adds a repository,
starts a QA review and polls until the run reaches a terminal state, then
prints the drafted review. This exercises the whole path — model proxy,
Zunft MCP, run lifecycle — without the UI, so it can verify an image or
config change end to end.

The dev stack must already be running: make dev-services, make dev-api and
make dev-web. Stdlib only; no third-party packages.
"""

import argparse
import json
import html as htmlmod
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request


def log(msg):
    print(msg, flush=True)


# ---------------------------------------------------------------------------
# Headless OIDC login.
#
# Three things make this fragile, all handled below:
#   1. The cookie must travel to every localhost hop (Zunft via Vite on
#      :5175 and Keycloak on :8182). A cookiejar keyed by hostname splits
#      them, so we keep one flat bag and send every cookie to every host.
#   2. urllib's default opener follows redirects and discards the
#      intermediate Set-Cookie headers (Zunft sets zunft_session on the
#      302 into the callback). We follow 3xx manually to keep each hop.
#   3. Keycloak's form action is HTML-escaped (&amp;), so it must be
#      unescaped before it is used as a URL.
# ---------------------------------------------------------------------------

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def make_http():
    opener = urllib.request.build_opener(NoRedirect)
    cookies = {}

    def parse_set_cookie(headers):
        for key, val in headers.items():
            if key.lower() != "set-cookie":
                continue
            part = val.split(";")[0]
            if "=" in part:
                name, value = part.split("=", 1)
                name = name.strip()
                if name:
                    cookies[name] = value.strip()

    def do(url, data=None, ctype=None):
        headers = {"User-Agent": "zunft-e2e"}
        if cookies:
            headers["Cookie"] = "; ".join("%s=%s" % (k, v) for k, v in cookies.items())
        if ctype:
            headers["Content-Type"] = ctype
        req = urllib.request.Request(url, data=data, headers=headers)
        try:
            resp = opener.open(req)
        except urllib.error.HTTPError as err:
            resp = err
        parse_set_cookie(resp.headers)
        return resp

    def follow(resp, limit=10):
        seen, cur, url = 0, resp, resp.geturl()
        while True:
            code = getattr(cur, "code", cur.status)
            if code in (301, 302, 303, 307, 308) and seen < limit:
                loc = cur.headers.get("Location")
                if not loc:
                    break
                loc = urllib.parse.urljoin(url, loc)
                cur = do(loc)
                url = loc
                seen += 1
            else:
                break
        return url, cur

    return do, follow, cookies


def parse_form(html):
    m = re.search(r'<form[^>]*action=["\']([^"\']+)["\']', html, re.I)
    action = m.group(1) if m else ""
    fields = {}
    for hm in re.finditer(r'<input[^>]*name=["\']([^"\']+)["\'][^>]*>', html, re.I):
        tag = hm.group(0)
        name = hm.group(1)
        vm = re.search(r'value=["\']([^"\']*)["\']', tag, re.I)
        tm = re.search(r'type=["\']([^"\']+)["\']', tag, re.I)
        t = tm.group(1).lower() if tm else "text"
        if t in ("hidden", "submit", "checkbox", "radio"):
            fields[name] = vm.group(1) if vm else ("on" if t == "checkbox" else "")
    return action, fields


def login(base, user, password):
    do, follow, cookies = make_http()

    resp = do(base + "/auth/oidc/login")
    _, resp = follow(resp)
    body = resp.read().decode("utf-8", "replace")
    action, fields = parse_form(body)
    action = htmlmod.unescape(action)
    if not action:
        raise SystemExit("login: could not find the Keycloak form in the login page")

    data = {k: v for k, v in fields.items() if v != ""}
    data["username"] = user
    data["password"] = password
    data["login"] = ""
    r2 = do(action, data=urllib.parse.urlencode(data).encode(),
            ctype="application/x-www-form-urlencoded")
    # Follow the callback through to the app. The zunft_session cookie is set on the
    # callback hop, which do() captures even though follow() then proceeds to "/" —
    # so its presence, not the code in the final URL, is the success signal.
    follow(r2)
    if "zunft_session" not in cookies:
        raise SystemExit("login: no zunft_session cookie was set (Keycloak may have rejected the credentials)")
    return cookies["zunft_session"]


# ---------------------------------------------------------------------------
# REST calls with the session cookie (all /api endpoints are sessionOnly).
# ---------------------------------------------------------------------------

def make_api(base, session):
    def call(method, path, body=None):
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(base + path, data=data, method=method, headers={
            "Cookie": "zunft_session=" + session,
            "Content-Type": "application/json",
            "Accept": "application/json",
            "User-Agent": "zunft-e2e",
        })
        try:
            r = urllib.request.urlopen(req)
            code, text = r.code, r.read().decode()
        except urllib.error.HTTPError as e:
            code, text = e.code, e.read().decode()
        try:
            return code, json.loads(text)
        except Exception:
            return code, text
    return call


# ---------------------------------------------------------------------------
# A throwaway repository to review: main has hello(); feature/test adds
# greet() and leaves hello() unused, which is the review target.
# ---------------------------------------------------------------------------

MAIN_GO = """package main

import "fmt"

func main() {
\thello()
}

func hello() {
\tfmt.Println("hello")
}
"""

HEAD_GO = """package main

import "fmt"

func main() {
\tgreet("world")
}

func hello() {
\tfmt.Println("hello")
}

func greet(name string) {
\tfmt.Printf("greet %s\\n", name)
}
"""

GO_MOD = "module example.com/zunft-e2e\n\ngo 1.22\n"


def git(args, cwd):
    subprocess.run(["git"] + args, cwd=cwd, check=True,
                   capture_output=True, text=True)


def git_commit(cwd, message, files):
    env = dict(os.environ, GIT_AUTHOR_NAME="Zunft E2E", GIT_AUTHOR_EMAIL="e2e@zunft.local",
               GIT_COMMITTER_NAME="Zunft E2E", GIT_COMMITTER_EMAIL="e2e@zunft.local")
    subprocess.run(["git", "commit", "-m", message] + files, cwd=cwd, env=env,
                   check=True, capture_output=True, text=True)


def make_repo():
    path = tempfile.mkdtemp(prefix="zunft-e2e-")
    app = os.path.join(path, "cmd", "app")
    os.makedirs(app)
    with open(os.path.join(path, "go.mod"), "w") as f:
        f.write(GO_MOD)
    with open(os.path.join(app, "main.go"), "w") as f:
        f.write(MAIN_GO)

    git(["init", "-q", "-b", "main"], path)
    git(["add", "-A"], path)
    git_commit(path, "initial", [])

    with open(os.path.join(app, "main.go"), "w") as f:
        f.write(HEAD_GO)
    git(["checkout", "-q", "-b", "feature/test"], path)
    git(["add", "-A"], path)
    git_commit(path, "add greeting, keep unused hello", [])
    return path


def main():
    ap = argparse.ArgumentParser(description="Headless end-to-end QA review of a local repo.")
    ap.add_argument("--base-url", default="http://localhost:5175")
    ap.add_argument("--username", default="lena")
    ap.add_argument("--password", default="password")
    ap.add_argument("--repo", help="an existing local git repo to review (default: a fresh temp one)")
    ap.add_argument("--base", default="main")
    ap.add_argument("--head", default="feature/test")
    ap.add_argument("--timeout", type=int, default=420, help="seconds to wait for the run")
    args = ap.parse_args()

    repo_path = args.repo or make_repo()
    if args.repo is None:
        log("created temp repo at %s" % repo_path)

    log("logging in as %s ..." % args.username)
    session = login(args.base_url, args.username, args.password)
    log("logged in")

    call = make_api(args.base_url, session)

    name = os.path.basename(os.path.normpath(repo_path))
    code, repo = call("POST", "/api/repos",
                      {"name": name, "remote": repo_path, "defaultBranch": args.base})
    if code >= 400:
        raise SystemExit("add-repo failed (%d): %s" % (code, json.dumps(repo)))
    repo_id = repo["id"]
    log("repo id: %s" % repo_id)

    code, _ = call("POST", "/api/repos/%s/sync" % repo_id)
    if code >= 400:
        raise SystemExit("sync failed (%d)" % code)
    log("syncing repo ...")

    deadline = time.time() + 60
    while time.time() < deadline:
        code, repos = call("GET", "/api/repos")
        if code == 200 and isinstance(repos, list):
            r = next((x for x in repos if x.get("id") == repo_id), None)
            if r and r.get("syncedAt") and not r.get("syncError"):
                break
            if r and r.get("syncError"):
                raise SystemExit("repo sync error: %s" % r["syncError"])
        time.sleep(2)
    else:
        raise SystemExit("repo did not become ready in time")
    log("repo ready")

    code, rr = call("POST", "/api/review-requests", {
        "repoId": repo_id, "title": "Review %s" % args.head,
        "base": args.base, "head": args.head})
    if code >= 400:
        raise SystemExit("create-review-request failed (%d): %s" % (code, json.dumps(rr)))
    rr_id = rr["id"]
    log("review request id: %s — waiting for the run to finish" % rr_id)

    terminal = {"succeeded", "failed", "cancelled", "timed_out"}
    poll_every = 3
    start = time.time()
    last_status = None
    while time.time() - start < args.timeout:
        code, rr = call("GET", "/api/review-requests/%s" % rr_id)
        if code == 200 and isinstance(rr, dict):
            run = rr.get("latestRun") or {}
            case = rr.get("case") or {}
            status = run.get("status")
            case_status = case.get("status")
            if status != last_status:
                log("run: %s (case: %s)" % (status, case_status))
                last_status = status
            if status in terminal or case_status in terminal:
                print_final(rr)
                sys.exit(0 if status == "succeeded" else 1)
        time.sleep(poll_every)
    log("run did not finish within %ds — it is still going; check Guild → Runs" % args.timeout)
    sys.exit(2)


def print_final(rr):
    run = rr.get("latestRun") or {}
    review = rr.get("review")
    log("")
    log("=== run ===")
    log("status: %s  tokens: %s  backend: %s  harness: %s" % (
        run.get("status"), run.get("tokensUsed"), run.get("backend"), run.get("harness")))
    if run.get("error"):
        log("error: %s" % run["error"])
    log("")
    log("=== review ===")
    if review:
        log("verdict: %s" % review.get("verdict"))
        log("summary: %s" % review.get("summary"))
        for c in review.get("comments", []):
            log("  [%s:%s] %s: %s" % (c.get("path"), c.get("line"), c.get("severity"), c.get("body")))
        for m in review.get("missingTests", []):
            log("  missing test: %s" % m)
    else:
        log("no review drafted")


if __name__ == "__main__":
    main()
