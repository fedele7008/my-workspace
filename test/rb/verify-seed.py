# Verifies the seed of the local Review Board through its REST API (run inside the
# reviewboard container by test/rb/stack.sh; python3 standard library only).
#
# Checks, in order; the first failure prints
#     seed check failed: GET <path> -> <HTTP status or reason>
# and exits 1. On success it prints exactly one line
#     seed ok: dev=<id> alice=<id>
# User checks name the users (never a user total): Review Board 8.1 ships a system user.
import base64
import json
import sys
import urllib.error
import urllib.request

BASE = "http://127.0.0.1:8080/api"
AUTH = "Basic " + base64.b64encode(b"admin:admin").decode()


def fail(path, why):
    print("seed check failed: GET %s -> %s" % (path, why))
    sys.exit(1)


def get(path):
    """GET BASE+path, return the decoded JSON, or fail naming the path."""
    req = urllib.request.Request(BASE + path, headers={"Authorization": AUTH})
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            body = resp.read()
    except urllib.error.HTTPError as e:
        fail(path, e.code)
    except (urllib.error.URLError, OSError) as e:
        fail(path, getattr(e, "reason", e))
    try:
        return json.loads(body)
    except ValueError:
        fail(path, "not JSON")


def names(doc, key, field):
    return [item.get(field) for item in doc.get(key, [])]


for user in ("admin", "dev", "alice"):
    get("/users/%s/" % user)

get("/groups/core/")
path = "/groups/core/users/"
members = names(get(path), "users", "username")
for user in ("dev", "alice"):
    if user not in members:
        fail(path, "no member %s (members: %s)" % (user, ", ".join(members) or "none"))

path = "/repositories/"
repos = names(get(path), "repositories", "name")
for repo in ("demo-core", "demo-tools"):
    if repo not in repos:
        fail(path, "no repository %s (repositories: %s)" % (repo, ", ".join(repos) or "none"))

ids = {}
for user in ("dev", "alice"):
    path = "/review-requests/?from-user=%s&status=all&max-results=200" % user
    found = [
        rr["id"]
        for rr in get(path).get("review_requests", [])
        if rr.get("summary", "").startswith("Seeded:")
    ]
    if not found:
        fail(path, "no review request whose summary starts with 'Seeded:'")
    ids[user] = min(found)

print("seed ok: dev=%d alice=%d" % (ids["dev"], ids["alice"]))
