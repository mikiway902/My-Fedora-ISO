"""Private New API management. Called by systemd and the local admin CLI only."""
import argparse
import json
import re
import secrets
import sys
import time
import urllib.request
from pathlib import Path

import backend

BASE = "http://127.0.0.1:13000"
UPSTREAM = "http://127.0.0.1:18089"
CONFIG = Path("/etc/my-fedora-ai")


class Client:
    def __init__(self):
        self.http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        self.headers = {"Content-Type": "application/json"}

    def call(self, method, path, **body):
        req = urllib.request.Request(BASE + "/api/" + path,
            json.dumps(body).encode() if body else None, self.headers, method=method)
        with self.http.open(req, timeout=10) as response:
            result = json.load(response)
        if not result.get("success"):
            raise RuntimeError(f"New API rejected {method} {path}")
        return result.get("data")

    def login(self, account):
        user = self.call("POST", "user/login", **account)
        self.headers["Authorization"] = "Bearer " + user["access_token"]
        return self.call("GET", "user/self")


def bootstrap(credentials, aliases):
    client = Client()
    for attempt in range(60):
        try:
            setup = client.call("GET", "setup")
            break
        except OSError:
            if attempt == 59:
                raise
            time.sleep(1)
    if not setup["status"] and not setup["root_init"]:
        admin = credentials["admin"]
        client.call("POST", "setup", **admin, confirmPassword=admin["password"],
                    SelfUseModeEnabled=True)
    client.login(credentials["admin"])
    channel = dict(name="local-ai", type=1, group="default",
                   base_url=UPSTREAM, models=",".join(sorted(aliases)))
    channels = client.call("GET", "channel/")
    if not channels["total"]:
        client.call("POST", "channel/", mode="single",
                    channel=dict(channel, status=1, key=credentials["internal"]))
    elif channels["total"] != 1 or channels["items"][0]["name"] != channel["name"]:
        raise RuntimeError("Unexpected gateway database")
    elif channels["items"][0]["models"] != channel["models"]:
        client.call("PUT", "channel/", **channel, id=channels["items"][0]["id"])
    options = {o["key"]: o["value"] for o in client.call("GET", "option/")}
    # Saturating CPU cores is expected during local inference. Leave the memory
    # and disk guards intact and respect non-default administrator thresholds.
    cpu_limit = "performance_setting.monitor_cpu_threshold"
    if str(options.get(cpu_limit)) == "90":
        client.call("PUT", "option/", key=cpu_limit, value="100")
    for name in ("ModelRatio", "CompletionRatio"):
        values = json.loads(options[name])
        if any(values.get(alias) != 1 for alias in aliases):
            values.update(dict.fromkeys(aliases, 1))
            client.call("PUT", "option/", key=name, value=json.dumps(values))
    account = credentials["owner"]
    users = client.call("GET", "user/")["items"]
    if not any(u["username"] == account["username"] for u in users):
        client.call("POST", "user/", **account, role=1)
    owner = Client().login(account)
    if owner["role"] != 1:
        raise RuntimeError("Expected ordinary model owner")
    if not owner["quota"] and not owner["used_quota"]:
        client.call("POST", "user/manage", id=owner["id"], action="add_quota",
                    mode="override", value=1000000000)


def issue(client, name, models, days, quota):
    label = name + "-" + secrets.token_hex(5)
    allowed = ",".join(sorted(set(models)))
    client.call("POST", "token/", name=label, expired_time=int(time.time()) + days * 86400,
                remain_quota=quota, unlimited_quota=quota == 0,
                model_limits_enabled=True, model_limits=allowed)
    row = next(t for t in tokens(client) if t["name"] == label)
    path = f"token/{row['id']}"
    try:
        if not row["model_limits_enabled"] or row["model_limits"] != allowed:
            raise RuntimeError("Invalid token permissions")
        value = client.call("POST", path + "/key")["key"]
        if not re.fullmatch(r"[a-zA-Z0-9_-]{20,}", value):
            raise RuntimeError("Invalid token format")
        return "sk-" + value.removeprefix("sk-")
    except Exception:
        client.call("DELETE", path)
        raise


def tokens(client):
    page = 1
    while True:
        data = client.call("GET", f"token/?p={page}&page_size=50")
        yield from data["items"]
        if not data["items"] or page * 50 >= data["total"]:
            return
        page += 1


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=["bootstrap", "list", "revoke", "create"])
    parser.add_argument("name", nargs="?", default="")
    parser.add_argument("--models", help="comma-separated profiles, default: all ready")
    parser.add_argument("--days", type=int, default=365)
    parser.add_argument("--quota", type=int, default=0)
    args = parser.parse_args()
    credentials = json.loads((CONFIG / "management.json").read_text())
    catalog = json.loads(backend.CATALOG.read_text())
    if args.action == "bootstrap":
        bootstrap(credentials, set(catalog))
        return
    client = Client()
    owner = client.login(credentials["owner"])
    if owner["role"] != 1:
        raise RuntimeError("Expected ordinary model owner")
    if args.action == "create":
        ready = backend.ready_names(catalog, backend.mode())
        models = set(args.models.split(",")) if args.models else ready
        if not models or not models <= ready:
            parser.error("Choose prepared profiles. Run aictl models.")
        if not (re.fullmatch(r"[A-Za-z0-9_.-]{1,24}", args.name)
                and 1 <= args.days <= 365 and 0 <= args.quota <= 100000000):
            parser.error("Invalid name, days or quota")
        print(issue(client, args.name, models, args.days, args.quota))
    elif args.action == "list":
        for row in tokens(client):
            print(row["id"], row["name"], row["model_limits"], row["expired_time"])
    elif args.name.isdecimal():
        client.call("DELETE", "token/" + args.name)
    else:
        parser.error("Expected token ID")


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, StopIteration) as error:
        sys.exit(f"Gateway operation failed ({type(error).__name__}): {error}")
