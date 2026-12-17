#!/usr/bin/env python3
"""Drive Zunft end to end against the local dev setup, with its model.

It logs in through the same OIDC flow the browser uses and drives the API
as a person would, against throwaway local repositories, then waits for
the agents and checks what they produced. Each scenario exercises the
whole path: the model proxy, Zunft's MCP tools, runs in their sandboxes,
cases and their decisions.

Scenarios (--scenario, default qa):
  qa         QA reviews a branch (a review case).
  engineer   A change to a service and the repository that deploys it. The
             Architect plans it first, as it does every change (D112); the
             Engineer builds the plan's tickets; QA reviews each change
             before the ack (D102); the acks push to both repositories.
  architect  The same path, looked at for the plan: its options, the
             evidence Zunft found, and one ticket per repository (D103).
  finding    The Auditor audits a repository with a planted flaw; the case
             from its finding gets planned, fixed, pushed and merged; the
             Auditor checks the finding again and the case ends (D104).
  all        All of them, one after another.

A plan whose every quote Zunft found starts on its own. One with a quote
it didn't find waits for a person: the script approves it then, as someone
would who read it.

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
# Throwaway repositories, in a temp dir; Zunft pushes to them like remotes.
# ---------------------------------------------------------------------------

def git(args, cwd):
    return subprocess.run(["git"] + args, cwd=cwd, check=True,
                          capture_output=True, text=True).stdout.strip()


def git_commit(cwd, message):
    env = dict(os.environ, GIT_AUTHOR_NAME="Zunft E2E", GIT_AUTHOR_EMAIL="e2e@zunft.local",
               GIT_COMMITTER_NAME="Zunft E2E", GIT_COMMITTER_EMAIL="e2e@zunft.local")
    subprocess.run(["git", "commit", "-q", "-m", message], cwd=cwd, env=env,
                   check=True, capture_output=True, text=True)


def make_repo(name, files, branches=None):
    """A repository with files on main, and optionally branches that change some of them."""
    path = os.path.join(tempfile.mkdtemp(prefix="zunft-e2e-"), name)
    os.makedirs(path)

    def write(fs):
        for rel, content in fs.items():
            full = os.path.join(path, rel)
            os.makedirs(os.path.dirname(full), exist_ok=True)
            with open(full, "w") as f:
                f.write(content)

    write(files)
    git(["init", "-q", "-b", "main"], path)
    git(["add", "-A"], path)
    git_commit(path, "initial")
    for branch, (message, fs) in (branches or {}).items():
        git(["checkout", "-q", "-b", branch, "main"], path)
        write(fs)
        git(["add", "-A"], path)
        git_commit(path, message)
    git(["checkout", "-q", "main"], path)
    return path


QA_MAIN = {
    "go.mod": "module example.com/zunft-e2e\n\ngo 1.22\n",
    "cmd/app/main.go": 'package main\n\nimport "fmt"\n\nfunc main() {\n\thello()\n}\n\n'
                       'func hello() {\n\tfmt.Println("hello")\n}\n',
}
QA_HEAD = {
    "cmd/app/main.go": 'package main\n\nimport "fmt"\n\nfunc main() {\n\tgreet("world")\n}\n\n'
                       'func hello() {\n\tfmt.Println("hello")\n}\n\n'
                       'func greet(name string) {\n\tfmt.Printf("greet %s\\n", name)\n}\n',
}

GREETER = {
    "go.mod": "module example.com/greeter\n\ngo 1.22\n",
    "main.go": "\n".join([
        "package main",
        "",
        "import (",
        '\t"fmt"',
        '\t"os"',
        ")",
        "",
        "func main() {",
        "\tfmt.Println(greeting())",
        "}",
        "",
        "// greeting is what the greeter says: GREETING, or hello.",
        "func greeting() string {",
        '\tif g := os.Getenv("GREETING"); g != "" {',
        "\t\treturn g",
        "\t}",
        '\treturn "hello"',
        "}",
        "",
    ]),
    "main_test.go": "\n".join([
        "package main",
        "",
        'import "testing"',
        "",
        "func TestGreeting(t *testing.T) {",
        '\tt.Setenv("GREETING", "hi")',
        '\tif got := greeting(); got != "hi" {',
        '\t\tt.Errorf("greeting() = %q, want hi", got)',
        "\t}",
        "}",
        "",
    ]),
    "README.md": "# greeter\n\nPrints a greeting. Set GREETING to change it. Deployed by the deploy repository.\n",
}

GREETER_DEPLOY = {
    "deploy/greeter.yaml": "\n".join([
        "apiVersion: apps/v1",
        "kind: Deployment",
        "metadata:",
        "  name: greeter",
        "spec:",
        "  template:",
        "    spec:",
        "      containers:",
        "        - name: greeter",
        "          image: registry.example.com/greeter:1.0",
        "          env:",
        "            - name: GREETING",
        '              value: "hi from the cluster"',
        "",
    ]),
    "README.md": "# greeter-deploy\n\nKubernetes manifests for the greeter service.\n",
}

# A small service with an obvious flaw for the Auditor: a query built from user input.
LEDGER = {
    "go.mod": "module example.com/ledger\n\ngo 1.22\n",
    "store.go": "\n".join([
        "package ledger",
        "",
        'import "database/sql"',
        "",
        "// Store keeps accounts in Postgres.",
        "type Store struct{ db *sql.DB }",
        "",
        "// Balance returns an account's balance. The name comes straight from the HTTP request.",
        "func (s *Store) Balance(name string) (int, error) {",
        "\tvar cents int",
        "\terr := s.db.QueryRow(\"SELECT cents FROM accounts WHERE name = '\" + name + \"'\").Scan(&cents)",
        "\treturn cents, err",
        "}",
        "",
    ]),
    "README.md": "# ledger\n\nAccount balances, read by the billing API over HTTP.\n",
}


# ---------------------------------------------------------------------------
# Helpers around the API.
# ---------------------------------------------------------------------------

class Failed(Exception):
    pass


def must(code, body, what):
    if code >= 400:
        raise Failed("%s failed (%d): %s" % (what, code, json.dumps(body)[:600]))
    return body


def repo_of(call, repo_id):
    code, repos = call("GET", "/api/repos")
    if code != 200 or not isinstance(repos, list):
        return None
    return next((x for x in repos if x.get("id") == repo_id), None)


def add_repo(call, path, default_branch="main"):
    name = os.path.basename(os.path.normpath(path))
    repo = must(*call("POST", "/api/repos", {"name": name, "remote": path, "defaultBranch": default_branch}), "add-repo")
    sync(call, repo["id"])
    log("repository %s ready" % name)
    return repo


def sync(call, repo_id, timeout=120):
    before = (repo_of(call, repo_id) or {}).get("syncedAt")
    must(*call("POST", "/api/repos/%s/sync" % repo_id), "sync")
    deadline = time.time() + timeout
    while time.time() < deadline:
        r = repo_of(call, repo_id)
        if r and r.get("syncError"):
            raise Failed("repo sync error: %s" % r["syncError"])
        if r and r.get("syncedAt") and r.get("syncedAt") != before:
            return
        time.sleep(2)
    raise Failed("the repository wasn't fetched in %ds" % timeout)


ENGINEER_ANSWER = "Do what the ticket says, in every repository it names; then commit and submit."


SEEN = {}  # per case: the timeline events printed already, and the last state


def watch_case(call, case_id, until, timeout):
    """Polls a case, printing what happens in it, until until(case) returns something truthy.
    It answers the Engineer's questions on the way, as a person would."""
    seen, answered = SEEN.setdefault(case_id, set()), set()
    last = None
    deadline = time.time() + timeout
    while time.time() < deadline:
        code, c = call("GET", "/api/cases/%s" % case_id)
        if code == 200 and isinstance(c, dict):
            for ev in reversed(c.get("timeline", [])):
                key = (ev["at"], ev["who"], ev["text"])
                if key not in seen:
                    seen.add(key)
                    detail = (" — " + ev["detail"][:140]) if ev.get("detail") else ""
                    log("  %s %s %s%s" % (ev["at"][11:19], ev["who"], ev["text"][:160], detail))
            state = "%s: %s" % (c.get("state"), c.get("summary"))
            if state != last:
                log("  case: %s (column %s)" % (state, c.get("column")))
                last = state
            for g in c.get("gates", []):
                if g["kind"] == "question" and g["id"] not in answered:
                    answered.add(g["id"])
                    log("  answering the Engineer: %s" % ENGINEER_ANSWER)
                    must(*call("POST", "/api/change-sets/%s/answer" % g["id"], {"answer": ENGINEER_ANSWER}), "answer")
            got = until(c)
            if got:
                return c, got
        time.sleep(5)
    raise Failed("timed out after %ds waiting on case %s" % (timeout, case_id))


def gate(kind):
    return lambda c: next((g for g in c.get("gates", []) if g["kind"] == kind), None)


def stuck(c):
    """Stops waiting on a case that failed."""
    if c.get("state") == "failed":
        raise Failed("the case failed: %s" % c.get("summary"))
    return None


def either(*fns):
    def f(c):
        for fn in fns:
            got = fn(c)
            if got:
                return got
        return None
    return f


def ack(call, g, repos):
    """Acks a push, waits for it, and shows which repositories got the branch."""
    item = must(*call("GET", "/api/outbox/%s" % g["id"]), "get-outbox-item")
    cs = must(*call("GET", "/api/change-sets/%s" % item["changeSetId"]), "get-change-set")
    show_qa(cs)
    log("ack: %s" % item.get("title"))
    must(*call("POST", "/api/outbox/%s/ack" % g["id"]), "ack")
    deadline = time.time() + 300
    while time.time() < deadline:
        item = must(*call("GET", "/api/outbox/%s" % g["id"]), "get-outbox-item")
        if item["status"] in ("done", "failed"):
            break
        time.sleep(3)
    if item["status"] != "done":
        raise Failed("the push %s: %s" % (item["status"], item.get("error") or item.get("result")))
    log("pushed: %s" % item.get("result"))
    for name, path in repos.items():
        log("  %s has %s" % (name, git(["branch", "--list", "zunft/*"], path).strip() or "no zunft/ branch"))
    return cs, g["id"]


def show_qa(cs):
    qa = cs.get("qa") or {}
    rv = qa.get("review")
    if not rv:
        log("QA before the ack: no review (its run %s)" % qa.get("runStatus"))
        return None
    log("QA before the ack: %s after %d revision(s) — %s" % (rv["verdict"], cs.get("qaRounds", 0), rv["summary"][:300]))
    for cm in rv.get("comments", [])[:5]:
        log("  [%s:%s] %s: %s" % (cm.get("path"), cm.get("line"), cm.get("severity"), cm.get("body", "")[:200]))
    return rv


# ---------------------------------------------------------------------------
# Scenarios.
# ---------------------------------------------------------------------------

def scenario_qa(call, a):
    if a.repo:
        path, base, head = a.repo, a.base, a.head
    else:
        path, base, head = make_repo("e2e-qa-%s" % a.suffix, QA_MAIN, {
            "feature/test": ("add greeting, keep unused hello", QA_HEAD)}), "main", "feature/test"
    repo = add_repo(call, path, base)
    rr = must(*call("POST", "/api/review-requests", {
        "repoId": repo["id"], "title": "Review " + head, "base": base, "head": head}), "create-review-request")
    log("review case %s" % rr["caseId"])
    reviewed = lambda c: c if (c.get("reviews") and c["reviews"][0].get("review")) else None
    c, _ = watch_case(call, rr["caseId"], either(reviewed, stuck), a.timeout)
    rv = c["reviews"][0]["review"]
    log("review: %s — %s" % (rv["verdict"], rv["summary"][:300]))
    for cm in rv.get("comments", [])[:5]:
        log("  [%s:%s] %s: %s" % (cm.get("path"), cm.get("line"), cm.get("severity"), cm.get("body", "")[:200]))


def greeter_pair(call, a):
    svc = make_repo("e2e-greeter-%s" % a.suffix, GREETER)
    dep = make_repo("e2e-greeter-deploy-%s" % a.suffix, GREETER_DEPLOY)
    rs, rd = add_repo(call, svc), add_repo(call, dep)
    must(*call("POST", "/api/repo-links", {"from": rd["id"], "to": rs["id"], "kind": "deploys"}), "add-repo-link")
    log("linked: %s deploys %s" % (rd["name"], rs["name"]))
    return (svc, rs), (dep, rd)


def ask(call, repo, title, description, finding=None):
    """Asks for a change, as New task does: a case opens, and the Architect plans it."""
    body = {"repoId": repo["id"], "title": title, "description": description}
    if finding:
        body["findingId"] = finding
    opened = must(*call("POST", "/api/cases", body), "open-case")
    log("case %s%s" % (opened["caseId"], ", design %s" % opened["designId"] if opened.get("designId") else ""))
    return opened["caseId"]


def planned(call, case_id, timeout):
    """Waits for the Architect's plan of a case and shows it. Returns its newest version, or None
    when the Architect produced none and the Engineer started from the task as asked."""
    decided = lambda c: c if (c.get("design") or {}).get("status") in ("approved", "skipped") else None
    c, _ = watch_case(call, case_id, either(gate("design"), decided, stuck), timeout)
    d = c["design"]
    if d["status"] == "skipped":
        log("no plan: the Architect's runs ended without one; the Engineer works from the task as asked")
        return None
    v = d["versions"][0]
    log("plan v%d: %s" % (v["version"], v["summary"][:400]))
    for i, o in enumerate(v["options"]):
        found = sum(1 for e in o["evidence"] if e.get("found"))
        log("  option %d%s: %s — evidence found %d of %d" % (
            i, " (recommended)" if i == v["recommended"] else "", o["title"], found, len(o["evidence"])))
        for e in o["evidence"]:
            log("    %s %s/%s:%s %s" % ("found" if e.get("found") else "NOT FOUND", e["repo"], e["path"], e["line"],
                                       (e.get("excerpt") or e["quote"])[:100]))
    for t in v["tickets"]:
        log("  ticket: %s (%s) — done when: %s" % (t["title"], t["repo"], "; ".join(t["done"])[:200]))
    if d["status"] == "proposed":
        log("the plan waits: Zunft didn't find every quote. Approving it, as a person who read it would")
        must(*call("POST", "/api/designs/%s/approve" % d["id"], {"option": v["recommended"]}), "approve-design")
    else:
        log("the plan started without an approval: Zunft found every quote")
    return v


def changed_repos(call, case_id, pushed):
    """The repositories the pushed change sets changed: a task changes one (D112)."""
    c = must(*call("GET", "/api/cases/%s" % case_id), "get-case")
    own = {t["id"]: t["repo"]["name"] for t in c.get("tickets", [])}
    return [own[cs["workItemId"]] for cs in pushed if cs.get("bundleSize") and own.get(cs.get("workItemId"))]


def scenario_engineer(call, a):
    (svc, rs), (dep, rd) = greeter_pair(call, a)
    case_id = ask(call, rs, "Rename GREETING to APP_GREETING",
                  "Rename the environment variable GREETING to APP_GREETING everywhere: in this service's code, "
                  "its test and README, and in the deployment manifest deploy/greeter.yaml of the repository %s, "
                  "which deploys this service and sets the variable. Both repositories must change together, "
                  "or the deployed service loses its greeting." % rd["name"])
    planned(call, case_id, a.timeout)
    pushed = ship_tickets(call, case_id, a.timeout)
    spans = changed_repos(call, case_id, pushed)
    log("the change spans: %s" % ", ".join(spans))
    if rd["name"] not in spans:
        raise Failed("nothing changed %s, so the change doesn't span both repositories" % rd["name"])
    if not git(["branch", "--list", "zunft/*"], dep):
        raise Failed("%s didn't get the branch" % rd["name"])


def local_repos(call):
    """The repositories Zunft knows by name, with their local paths, for the e2e ones."""
    code, repos = call("GET", "/api/repos")
    return {r["name"]: r["remote"] for r in (repos if isinstance(repos, list) else []) if os.path.isdir(r.get("remote", ""))}


def shipped(t):
    """A ticket Zunft has nothing more to do on: done, or its change is pushed and waits for
    someone to merge the branch (D111), which nobody does in these throwaway repositories."""
    return t["stage"] == "done" or (t["stage"] == "ship" and t["state"] == "ci")


def ship_tickets(call, case_id, timeout):
    """Takes each of the case's tickets as far as Zunft takes it: acks every push it waits for,
    until all its tickets are pushed or need no change. Returns the change sets pushed."""
    acked, pushed = set(), []
    while True:
        pick = lambda c: next((g for g in c.get("gates", []) if g["kind"] == "ack" and g["id"] not in acked), None)
        all_done = lambda c: c if c.get("tickets") and all(shipped(t) for t in c["tickets"]) else None
        c, got = watch_case(call, case_id, either(pick, all_done, stuck), timeout)
        if got is c:
            for t in c["tickets"]:
                log("  ticket %s: %s" % (t["title"], t["status"]))
            return pushed
        cs, _ = ack(call, got, local_repos(call))
        acked.add(got["id"])
        pushed.append(cs)


def scenario_architect(call, a):
    if a.case:
        # Continue a case whose plan started: its tickets.
        pushed = ship_tickets(call, a.case, a.timeout)
        log("%d change(s) pushed" % len(pushed))
        return
    (svc, rs), (dep, rd) = greeter_pair(call, a)
    case_id = ask(call, rs, "Greet by name",
                  "The greeter prints one fixed greeting. It should greet a name: the first command-line "
                  "argument, or 'world' without one, keeping GREETING as the greeting word. Plan where the "
                  "change goes and the tickets for it.")
    v = planned(call, case_id, a.timeout)
    if v is None:
        raise Failed("the Architect produced no plan")
    repos = [t["repo"] for t in v["tickets"]]
    if len(set(repos)) != len(repos):
        raise Failed("the plan has more than one ticket for a repository: %s" % ", ".join(repos))
    n = len(v["tickets"])
    c, _ = watch_case(call, case_id, lambda c: c if len(c.get("tickets", [])) == n else None, 120)
    for t in c["tickets"]:
        log("  ticket %s in %s: %s" % (t["title"], t["repo"]["name"], t["status"]))
    # Each ticket goes through the Engineer and QA to the ack, or ends without a change.
    pushed = ship_tickets(call, case_id, a.timeout)
    log("%d change(s) pushed for %d ticket(s)" % (len(pushed), n))
    if not pushed:
        raise Failed("none of the plan's tickets led to a change")


def scenario_finding(call, a):
    path = make_repo("e2e-ledger-%s" % a.suffix, LEDGER)
    repo = add_repo(call, path)
    must(*call("POST", "/api/repos/%s/audit" % repo["id"]), "audit-repo")
    log("the Auditor audits %s" % repo["name"])
    deadline, status, last = time.time() + a.timeout, None, None
    while time.time() < deadline:
        code, au = call("GET", "/api/repos/%s/audit" % repo["id"])
        au = au if isinstance(au, dict) else {}
        current = au.get("pending") or au.get("latest") or {}
        status = current.get("status")
        if status != last:
            log("  audit: %s" % status)
            last = status
        if status in ("done", "failed"):
            break
        time.sleep(10)
    code, fs = call("GET", "/api/findings?status=new&limit=500")
    found = [f for f in (fs if isinstance(fs, list) else []) if f.get("repo") == repo["name"]]
    if not found:
        raise Failed("the audit (%s) reported no finding" % status)
    rank = {"high": 0, "medium": 1, "low": 2}
    f = sorted(found, key=lambda f: rank.get(f["severity"], 3))[0]
    log("finding: %s (%s) — %s" % (f["title"], f["severity"], f["explanation"][:200]))
    case_id = ask(call, repo, ("Fix: " + f["title"])[:200], f["explanation"] + "\n\n" + (f.get("fix") or ""), f["id"])
    planned(call, case_id, a.timeout)
    pushed = ship_tickets(call, case_id, a.timeout)
    if not pushed:
        raise Failed("the case's tickets led to no change")
    # A person merges the branches, as on GitHub; then Zunft fetches the default branch.
    for cs in pushed:
        git(["merge", "-q", "--ff-only", cs["branch"]], path)
        log("merged %s into main" % cs["branch"])
    sync(call, repo["id"])
    checked = lambda c: c.get("check") if (c.get("check") or {}).get("status") in ("resolved", "holds", "failed") else None
    c, chk = watch_case(call, case_id, either(checked, stuck), a.timeout)
    log("check: %s — %s" % (chk["status"], chk["reason"][:300]))
    if chk["status"] != "resolved":
        raise Failed("the Auditor says the finding %s after the merge" % chk["status"])
    c, _ = watch_case(call, case_id, lambda c: c if c.get("status") == "done" else None, 180)
    got = must(*call("GET", "/api/findings/%s" % f["id"]), "get-finding")
    log("the case is %s; the finding is %s" % (c["status"], got["status"]))


def scenario_sources(call, a):
    """The GitHub App lists a GitHub source's repositories (D128): add the fake's organisation
    without a token, and the worker lists it through the App, which Settings shows."""
    deadline = time.time() + 60
    while time.time() < deadline:
        code, app = call("GET", "/api/sources/app")
        if code == 200 and app.get("configured") and app.get("server"):
            break
        time.sleep(2)
    else:
        raise Failed("no GitHub App in Settings (%s)" % (app,))
    server = app["server"]
    code, body = call("POST", "/api/sources",
                      {"kind": "github", "url": server, "scope": "example-org", "token": ""})
    if code not in (200, 422):
        raise Failed("adding example-org: %s (%s)" % (code, body))
    src = None
    deadline = time.time() + 180
    while time.time() < deadline:
        code, srcs = call("GET", "/api/sources")
        src = next((s for s in srcs if s.get("scope") == "example-org"), None)
        if src and src.get("repos", 0) > 0 and not src.get("syncError"):
            break
        time.sleep(3)
    else:
        raise Failed("the source never gained its repositories through the App: %s" % (src,))
    code, app = call("GET", "/api/sources/app")
    ins = app["installations"][0] if app.get("installations") else {}
    if not (ins.get("org") == "example-org" and ins.get("repos", 0) > 0):
        raise Failed("the App card doesn't show example-org's repositories: %s" % (app,))
    log("the GitHub App listed example-org's %d repositories (the App card: %d)"
        % (src.get("repos"), ins.get("repos")))


SCENARIOS = {"qa": scenario_qa, "engineer": scenario_engineer, "architect": scenario_architect, "finding": scenario_finding, "sources": scenario_sources}


def main():
    ap = argparse.ArgumentParser(description="Drive Zunft end to end against the local dev setup.")
    ap.add_argument("--base-url", default="http://localhost:5175")
    ap.add_argument("--username", default="lena")
    ap.add_argument("--password", default="password")
    ap.add_argument("--scenario", default="qa", choices=sorted(SCENARIOS) + ["all"])
    ap.add_argument("--timeout", type=int, default=3600, help="seconds to wait for each step that waits for agents")
    ap.add_argument("--case", help="architect: continue the tickets of a case whose plan started")
    ap.add_argument("--repo", help="qa: an existing local git repository to review (default: a fresh temp one)")
    ap.add_argument("--base", default="main", help="qa, with --repo: the branch the change starts from")
    ap.add_argument("--head", default="feature/test", help="qa, with --repo: the branch to review")
    args = ap.parse_args()

    log("logging in as %s ..." % args.username)
    call = make_api(args.base_url, login(args.base_url, args.username, args.password))
    names = ["qa", "engineer", "architect", "finding", "sources"] if args.scenario == "all" else [args.scenario]
    results = {}
    for name in names:
        log("\n=== %s ===" % name)
        # Each scenario gets repositories of its own.
        args.suffix = time.strftime("%m%d-%H%M%S")
        start = time.time()
        try:
            SCENARIOS[name](call, args)
            results[name] = "passed"
        except Failed as e:
            results[name] = "failed: %s" % e
        log("--- %s %s in %d min" % (name, results[name], (time.time() - start) // 60))
    log("")
    for name, r in results.items():
        log("%-10s %s" % (name, r))
    sys.exit(0 if all(r == "passed" for r in results.values()) else 1)


if __name__ == "__main__":
    main()
