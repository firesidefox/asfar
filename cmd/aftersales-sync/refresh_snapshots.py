"""Publish a pair of read-only client and issue projections.

Refresh with --root DIR --vm USER@HOST [--client-sources DIR] [--gateway-sources DIR].
Supply each source mounted by the bot. Do not omit a previously published source.
Resolve DIR/current once when starting the bot. After a successful reload use
--root DIR --ack-loaded SHA with the same source directories as the published
snapshot. Use --root DIR --status to inspect the last run.
"""

import argparse
import contextlib
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys
import tempfile

import fetch_client_sources as mirrors


def digest(value):
    return hashlib.sha256(json.dumps(value, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def fetch(source, vm, stage):
    # Both exporters already implement the restricted read-only SSH protocol.
    script = Path(__file__).resolve().with_name("fetch_" + source + ".py")
    output = stage / "knowledge.sqlite" if source == "client" else stage
    subprocess.run([sys.executable, "-B", script, vm, output], check=True, timeout=240,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def revision(directory, source):
    client = source == "client"
    file = directory / ("knowledge.sqlite" if client else "nsag-redmine.json")
    if (file.is_symlink() or not file.is_file() or file.stat().st_mode & 0o077
            or file.stat().st_size > (128 << 20 if client else 2 << 20)):
        raise ValueError("bad projection")
    if client:
        with contextlib.closing(sqlite3.connect(file.as_uri() + "?mode=ro&immutable=1", uri=True)) as db:
            db.execute("PRAGMA query_only=ON")
            kinds = {row[0] for row in db.execute("SELECT DISTINCT kind FROM entries")}
            if (db.execute("PRAGMA quick_check").fetchall() != [("ok",)]
                    or not {"catalog", "support", "card", "history"} <= kinds):
                raise ValueError("incomplete client projection")
        return hashlib.sha256(file.read_bytes()).hexdigest()
    record = file.read_text().strip()
    data = json.loads(record)
    rows = data["rows"]
    raw = json.dumps(rows, separators=(",", ":"))
    if (not isinstance(rows, list) or not all(isinstance(row, dict) for row in rows)
            or record != '{"sha256":"' + hashlib.sha256(raw.encode()).hexdigest() + '","rows":' + raw + '}'
            or not any(r.get("role") in ("support", "research") for r in rows)
            or not any(r.get("kind") in ("fix", "change", "feature") for r in rows)):
        raise ValueError("incomplete scope projection")
    return data["sha256"]


def verify_sources(root, projects, gaps):
    # Never invoke the inventory install, probe or fetch paths.
    active = root / "manifest.json"
    pins = mirrors.read_pins(active, projects)
    gaps.extend(sorted(projects.keys() - pins.keys()))
    for name, sha in pins.items():
        try:
            mirrors.verify(root / (name + "-" + sha + ".git"), sha)
        except (OSError, subprocess.SubprocessError, ValueError):
            gaps.append(name)
            raise
    if mirrors.read_pins(active, projects) != pins:
        raise ValueError("changed inventory")
    return digest(pins)


def timestamp():
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")


def save(root, state):
    state["needs_reload"] = bool(state.get("version") and state["version"] != state.get("loaded_version"))
    prefix = datetime.date.today().strftime("tmp-%Y%m%d-refresh-status-")
    with tempfile.NamedTemporaryFile(mode="w", dir=root, prefix=prefix, delete=False) as out:
        try:
            json.dump(state, out, sort_keys=True)
            out.flush()
            os.fsync(out.fileno())
            os.replace(out.name, root / "status.json")
        finally:
            Path(out.name).unlink(missing_ok=True)
    return state


def projection_pair(versions):
    return {k: versions[k] for k in ("client", "scope")}


def publish(root, stage, versions, state):
    # A single symlink publishes both completed files. Previously loaded
    # readers retain their old directory. A source-only change needs a reload
    # but leaves the two unchanged projection files alone.
    pair = projection_pair(versions)
    target = root / digest(pair)
    if target.is_symlink():
        raise ValueError("invalid generation")
    if target.exists():
        if any(revision(target, key) != value for key, value in pair.items()):
            raise ValueError("invalid generation")
    else:
        stage.rename(target)
    active = root / "current"
    old = os.readlink(active) if active.is_symlink() else None
    changed = old != target.name
    link = root / (stage.name + "-link")
    try:
        if changed:
            link.symlink_to(target.name)
            os.replace(link, active)
        try:
            return save(root, {**state, "version": digest(versions), "versions": versions,
                               "last_success_at": timestamp(), "error_source": ""})
        except OSError:
            if changed:
                if old is None:
                    active.unlink()
                else:
                    link.symlink_to(old)
                    os.replace(link, active)
            raise
    finally:
        link.unlink(missing_ok=True)


def run(root, vm=None, client_sources=None, gateway_sources=None, *, ack_loaded=None):
    sources = {}
    if client_sources is not None:
        sources["client_sources"] = (client_sources, mirrors.CLIENTS)
    if gateway_sources is not None:
        sources["gateway_sources"] = (gateway_sources, mirrors.GATEWAY)
    paths = [root, *(directory for directory, _ in sources.values())]
    if vm is not None:
        if not re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_.-]*@[a-zA-Z0-9][a-zA-Z0-9_.-]*", vm):
            raise ValueError("invalid VM")
    if any(p is None or not p.is_absolute() or ".." in p.parts or p.is_symlink() for p in paths):
        raise ValueError("absolute paths required")
    if vm is not None:
        root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if root.stat().st_mode & 0o077:
        raise ValueError("private directory required")
    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        status = root / "status.json"
        if status.is_symlink():
            raise ValueError("invalid status")
        state = json.loads(status.read_text()) if status.exists() else {}
        if not isinstance(state, dict) or not state.keys() <= {
            "attempted_at", "last_success_at", "versions", "version", "loaded_version",
            "loaded_at", "needs_reload", "source_gaps", "error_source",
        }:
            raise ValueError("invalid status")
        if vm is None and ack_loaded is None:
            return state

        # A refresh may add a new mount, but an omitted flag must never drop
        # a published inventory. Acknowledgement requires the exact set.
        active = root / "current"
        versions = state.get("versions")
        required = {"client", "scope"}
        configured = required | sources.keys()
        if ack_loaded is not None or "version" in state or "versions" in state or active.is_symlink():
            if (not isinstance(versions, dict) or not required <= versions.keys() <= configured
                    or not all(isinstance(v, str) and re.fullmatch("[0-9a-f]{64}", v)
                               for v in versions.values())
                    or state.get("version") != digest(versions)):
                raise ValueError("invalid snapshot or missing mounted source")
        if ack_loaded is not None:
            if (versions.keys() != configured or state["version"] != ack_loaded
                    or not active.is_symlink() or not active.is_dir()
                    or os.readlink(active) != digest(projection_pair(versions))):
                raise ValueError("wrong loaded version")
            # The source inventories live outside current and can change independently.
            # Compare the complete set so omitting a mounted source cannot skip its check.
            actual = {key: revision(active, key) for key in projection_pair(versions)}
            for key, (directory, projects) in sources.items():
                actual[key] = verify_sources(directory, projects, [])
            if actual != versions:
                raise ValueError("wrong loaded version")
            return save(root, {**state, "loaded_version": ack_loaded, "loaded_at": timestamp()})
        state["attempted_at"] = timestamp()
        gaps = []
        source = "storage"
        try:
            prefix = datetime.date.today().strftime("tmp-%Y%m%d-refresh-")
            with tempfile.TemporaryDirectory(dir=root, prefix=prefix) as work:
                stage = Path(work)
                versions = {}
                for source in ("client", "scope"):
                    fetch(source, vm, stage)
                    versions[source] = revision(stage, source)
                state["source_gaps"] = gaps
                for source, (directory, projects) in sources.items():
                    versions[source] = verify_sources(directory, projects, gaps)
                source = "storage"
                return publish(root, stage, versions, state)
        except (OSError, subprocess.SubprocessError, sqlite3.Error, ValueError, KeyError, TypeError):
            # Neither exception strings nor subprocess output belong in status.
            return save(root, {**state, "error_source": source})
    finally:
        os.close(fd)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--vm")
    mode.add_argument("--ack-loaded")
    mode.add_argument("--status", action="store_true")
    parser.add_argument("--client-sources", type=Path)
    parser.add_argument("--gateway-sources", type=Path)
    args = parser.parse_args()
    try:
        state = run(args.root, args.vm, args.client_sources, args.gateway_sources,
                    ack_loaded=args.ack_loaded)
    except BlockingIOError:
        state = {"error_source": "busy"}
    except (OSError, subprocess.SubprocessError, ValueError, sqlite3.Error, TypeError, KeyError):
        state = {"error_source": "configuration"}
    print(json.dumps(state, sort_keys=True))
    return int(not state.get("version") or bool(state.get("error_source")))


if __name__ == "__main__":
    sys.exit(main())
