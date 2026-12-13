#!/usr/bin/env python3
"""Add the example repositories to the local Zunft, and let Zunft take over.

The examples are upstream open-source repositories, each pinned to a commit: podinfo, a small
Go web service, at a release with problems upstream fixed later (see EXAMPLES), and Flux's
kustomize-helm example, a GitOps repository that deploys podinfo.
Each is cloned once into the user cache directory (zunft/examples/upstream). Every run makes
a fresh bare repository at the pinned commit (zunft/examples/<owner>/<name>.git), and Zunft
uses that as the remote: it can push its branches there, and nothing goes back upstream.

The repositories are added through the API, the way the Add button in Settings adds them.
Nothing else is written: the Indexer summarises them, the Auditor audits them and the Fixer
takes on what the Auditor finds, all on their own.

make dev-fresh runs this with --wait next to a fresh dev-api; it needs dev-services and
dev-web. Run on its own, it needs the whole dev stack, and it refuses when Zunft already has
one of these repositories, since it would replace the remote under it.
"""

import argparse
import os
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request
from collections import namedtuple

from e2e import login, make_api

Example = namedtuple("Example", "name url commit branch ref")

# podinfo is pinned to 6.11.2, from before upstream fixed four problems, so the Auditor has real
# findings to make, and upstream's fixes are the answer key for its findings and the Fixer's work:
#   - /echo writes the body back without a Content-Type: MIME-sniffing XSS, CVE-2026-43644
#     (pkg/api/http/echo.go; fixed in cbebb20, 6.12.0)
#   - no cap on request bodies and websocket messages (pkg/api/http/echo.go, echows.go, store.go,
#     cache.go, token.go; fixed in 5037bed, 6.14.0)
#   - /env returns os.Environ() with every secret in it (pkg/api/http/env.go; fixed in bfe5a6e,
#     7.0.0)
#   - a hard-coded default jwt-secret, so anyone can sign tokens (cmd/podinfo/main.go; fixed in
#     87d9580, 7.0.0)
# podinfo is a demo app: /panic, /store, /fault_injection and /readyz/disable are risky on purpose.
EXAMPLES = [
    Example("stefanprodan/podinfo", "https://github.com/stefanprodan/podinfo.git",
            "b501abd1f0f2acf49c39f2d9cd47b460578d87f0", "master", "tag 6.11.2"),
    Example("fluxcd/flux2-kustomize-helm-example", "https://github.com/fluxcd/flux2-kustomize-helm-example.git",
            "4f1a5b1051b469108d1bdf0ebec6c814427e3834", "main", "main of 2026-07-08"),
]


def log(msg):
    print("examples: " + msg, flush=True)


def cache_dir():
    """Where Go's os.UserCacheDir is, so the examples sit next to Zunft's repo cache."""
    if sys.platform == "darwin":
        return os.path.expanduser("~/Library/Caches")
    return os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")


def git(*args):
    subprocess.run(["git"] + list(args), check=True, capture_output=True, text=True)


def has_commit(path, commit):
    return subprocess.run(["git", "-C", path, "cat-file", "-e", commit + "^{commit}"],
                          capture_output=True).returncode == 0


def upstream(base, ex):
    """The upstream clone, fetched again only when it lacks the pinned commit."""
    path = os.path.join(base, "upstream", *ex.name.split("/")) + ".git"
    if not os.path.isdir(path):
        log("cloning %s ..." % ex.url)
        git("clone", "--bare", "--quiet", ex.url, path)
    elif not has_commit(path, ex.commit):
        log("fetching %s ..." % ex.url)
        git("-C", path, "fetch", "--quiet", "origin", "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
    if not has_commit(path, ex.commit):
        raise SystemExit("examples: %s has no commit %s" % (ex.url, ex.commit))
    return path


def fresh_remote(base, ex, upstream_path):
    """A new bare repository whose default branch is the pinned commit."""
    path = os.path.join(base, *ex.name.split("/")) + ".git"
    shutil.rmtree(path, ignore_errors=True)
    git("init", "--bare", "--quiet", "-b", ex.branch, path)
    git("-C", upstream_path, "push", "--quiet", path, "%s:refs/heads/%s" % (ex.commit, ex.branch))
    return path


def wait_for(url, seconds, up):
    """Waits until url answers with a status up accepts; tries once when seconds is 0."""
    deadline = time.time() + seconds
    while True:
        try:
            with urllib.request.urlopen(url, timeout=2) as r:
                status = r.status
        except urllib.error.HTTPError as e:
            status = e.code
        except (urllib.error.URLError, OSError):
            status = None
        if status is not None and up(status):
            return
        if time.time() >= deadline:
            raise SystemExit("examples: nothing answered at %s%s" % (url, " within %d s" % seconds if seconds else ""))
        if os.getppid() == 1:
            sys.exit(0)  # what started us (make dev-fresh) is gone
        time.sleep(1)


def main():
    ap = argparse.ArgumentParser(description="Add the example repositories to the local Zunft.")
    ap.add_argument("--base-url", default="http://localhost:5175", help="the dev web server, for the login")
    ap.add_argument("--api-url", default="http://localhost:8070")
    ap.add_argument("--username", default="lena")
    ap.add_argument("--password", default="password")
    ap.add_argument("--dir", default=os.path.join(cache_dir(), "zunft", "examples"))
    ap.add_argument("--wait", type=int, default=0, help="seconds to wait for Zunft and the dev web server")
    args = ap.parse_args()

    # Cloning is the slow part; it happens while Zunft starts.
    ups = [upstream(args.dir, ex) for ex in EXAMPLES]
    wait_for(args.api_url + "/readyz", args.wait, lambda s: s == 200)
    wait_for(args.base_url + "/", args.wait, lambda s: s < 500)
    call = make_api(args.base_url, login(args.base_url, args.username, args.password))

    code, repos = call("GET", "/api/repos")
    if code != 200:
        raise SystemExit("examples: listing the repositories failed (%d): %s" % (code, repos))
    have = {r["name"] for r in repos}
    clash = [ex.name for ex in EXAMPLES if ex.name in have]
    if clash:
        raise SystemExit("examples: Zunft has %s already; make dev-fresh starts from an empty database" % ", ".join(clash))

    for ex, up in zip(EXAMPLES, ups):
        remote = fresh_remote(args.dir, ex, up)
        code, body = call("POST", "/api/repos", {"name": ex.name, "remote": remote, "defaultBranch": ex.branch})
        if code >= 300:
            raise SystemExit("examples: adding %s failed (%d): %s" % (ex.name, code, body))
        log("added %s (%s), remote %s" % (ex.name, ex.ref, remote))
    log("Zunft takes over: the next sweeps (every 5 min) start the Indexer's summaries, then the "
        "Auditor's audits. Follow them in Guild > Runs.")


if __name__ == "__main__":
    main()
