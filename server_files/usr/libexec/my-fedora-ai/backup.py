"""Private, consistent SQLite snapshots and versioned server settings."""
from contextlib import closing
import datetime
import fcntl
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys
import tempfile

from gateway import CONFIG

ROOT = Path("/var/backups/my-fedora-ai")
DB = Path("/var/lib/ai-gateway/new-api.db")
STATE = Path("/var/lib/my-fedora-ai")
LOCK = Path("/var/lib/ai-router/gpu.lock")
SETTINGS = ("management.json", "gateway.env", "internal", "ca.crt", "ca.key",
            "profiles.json", "downloads.json")


def database_copy(src, dest):
    with (closing(sqlite3.connect(src.as_uri() + "?mode=ro", uri=True)) as db,
          closing(sqlite3.connect(dest)) as out):
        db.backup(out)
        if out.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
            raise RuntimeError("Backup integrity check failed")


def verify(directory):
    for name in SETTINGS:
        if not (directory / name).is_file():
            raise ValueError(f"Missing setting {name}")
        if name.endswith(".json"):
            json.loads((directory / name).read_bytes())
    db = directory / DB.name
    with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as conn:
        if conn.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
            raise ValueError("Invalid database")
        conn.execute("SELECT id FROM tokens LIMIT 1")


def snapshot():
    os.umask(0o077)
    ROOT.mkdir(mode=0o700, parents=True, exist_ok=True)
    name = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S.%fZ")
    with tempfile.TemporaryDirectory(dir=ROOT) as temp:
        dest = Path(temp)
        for setting in SETTINGS:
            shutil.copyfile(CONFIG / setting, dest / setting)
        for key in ("ready", "tuning"):
            if (STATE / key).exists():
                shutil.copytree(STATE / key, dest / key)
        database_copy(DB, dest / DB.name)
        verify(dest)
        dest.rename(ROOT / name)
    for old in sorted(ROOT.glob("20??????T??????.??????Z"))[:-7]:
        shutil.rmtree(old)
    return ROOT / name


def replace_database(directory):
    target = DB.with_suffix(".restore")
    target.unlink(missing_ok=True)
    database_copy(directory / DB.name, target)
    shutil.chown(target, user="ai-gateway", group="ai-gateway")
    target.chmod(0o600)
    for suffix in ("-wal", "-shm", "-journal"):
        Path(str(DB) + suffix).unlink(missing_ok=True)
    target.replace(DB)
    subprocess.run(["restorecon", DB], check=True)


def services(action):
    names = ["ai-router", "ai-bootstrap", "ai-gateway"]
    subprocess.run(["systemctl", action, *names], check=True)


def restore(directory):
    verify(directory)
    with LOCK.open("r") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        # Keep the requested snapshot even when it is oldest and retention rotates.
        with tempfile.TemporaryDirectory(dir=ROOT) as temp:
            source = Path(temp) / "copy"
            shutil.copytree(directory, source)
            services("stop")
            try:
                previous = snapshot()
                try:
                    apply(source)
                    services("start")
                except Exception:
                    services("stop")
                    apply(previous)
                    raise
            finally:
                services("start")


def apply(directory):
    replace_database(directory)
    for name in SETTINGS:
        target = CONFIG / name
        tmp = CONFIG / ("." + name)
        shutil.copyfile(directory / name, tmp)
        tmp.chmod(0o644 if name in ("ca.crt", "profiles.json", "downloads.json") else 0o600)
        tmp.replace(target)
    (CONFIG / "server.addresses").unlink(missing_ok=True)
    for key in ("ready", "tuning"):
        if (STATE / key).exists():
            shutil.rmtree(STATE / key)
        if (directory / key).exists():
            shutil.copytree(directory / key, STATE / key)
    subprocess.run(["restorecon", "-R", CONFIG, STATE], check=True)


if __name__ == "__main__":
    os.umask(0o077)
    ROOT.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (ROOT / ".lock").open("a") as guard:
        fcntl.flock(guard, fcntl.LOCK_EX)
        if len(sys.argv) == 1:
            print(snapshot())
        elif len(sys.argv) == 3 and sys.argv[1] == "restore":
            target = Path(sys.argv[2]).resolve()
            if target.parent != ROOT.resolve() or not target.name.startswith("20"):
                sys.exit("Expected a local backup directory")
            restore(target)
        else:
            sys.exit("Usage: aictl backup | aictl restore /var/backups/my-fedora-ai/NAME")
