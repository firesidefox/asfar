"""Run the NSAG service's scheduled fetch and full publication as one attempt."""

import argparse
from datetime import datetime
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

import fetch_nsag

FETCH_ERRORS = ("connect_timeout", "process_timeout", "host_key", "permission", "git_error")


def timestamp():
    return datetime.now().astimezone().isoformat(timespec="seconds")


def save(path, state):
    prefix = datetime.now().strftime("tmp-%Y%m%d-git-sync-")
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, prefix=prefix, delete=False) as out:
        try:
            json.dump(state, out)
            out.flush()
            os.fsync(out.fileno())
            os.replace(out.name, path)
        finally:
            Path(out.name).unlink(missing_ok=True)


def previous_success(path, binding, now):
    # A damaged record must not prevent the next scheduled fetch. A symlink
    # or non-private file, however, is never a valid deployment location.
    if path.is_symlink():
        raise ValueError("invalid status file")
    if not path.exists():
        return {}
    if not path.is_file() or path.stat().st_mode & 0o077:
        raise ValueError("invalid status file")
    if path.stat().st_size > 65536:
        return {}
    try:
        previous = json.loads(path.read_text())
        if not isinstance(previous, dict) or any(previous.get(k) != v for k, v in binding.items()):
            return {}
        sha = previous["last_success_commit"]
        when = datetime.fromisoformat(previous["last_success_at"])
        attempted = datetime.fromisoformat(previous["attempted_at"])
        if (not re.fullmatch("[0-9a-f]{40}", sha) or when.tzinfo is None or attempted.tzinfo is None
                or max(when, attempted) > datetime.fromisoformat(now)):
            return {}
        # Match the admin API's state transitions. An invalid record must
        # not regain a trusted success timestamp on the next failed fetch.
        state = previous["state"]
        stage, reason = previous.get("stage", ""), previous.get("reason", "")
        if state == "ready":
            if stage != "" or reason != "" or when < attempted:
                return {}
        elif state in ("started", "failed"):
            if when > attempted or stage not in ("list_source_modules", "fetch_knowledge", "fetch_sources", "publish_full"):
                return {}
            if reason not in (("",) if state == "started" else FETCH_ERRORS + ("invalid", "failed")):
                return {}
        else:
            return {}
        return {"last_success_at": when.isoformat(), "last_success_commit": sha}
    except (ValueError, KeyError, TypeError, RecursionError):
        return {}


def attempt(home, path, binding):
    state = dict(binding, state="started", attempted_at=timestamp())
    state.update(previous_success(path, binding, state["attempted_at"]))

    def stage(name):
        state["stage"] = name
        save(path, state)

    cmd = [str(home / "bin/aftersales-sync"), "-db", str(home / "state/weknora.sqlite"),
           "-tenant", binding["tenant_id"]]
    root = home / "git"

    def select_versions(commit):
        return json.loads(subprocess.check_output(
            [*cmd, "-root", str(root), "-expected-commit", commit, "-list-source-versions"], timeout=30))

    stage("list_source_modules")
    try:
        modules = json.loads(subprocess.check_output([*cmd, "-list-source-modules"], timeout=30))
        if not isinstance(modules, list) or not all(
                isinstance(m, str) and m in fetch_nsag.SOURCES for m in modules):
            raise ValueError()
        stage("fetch_knowledge")
        sha = fetch_nsag.fetch(root, modules, on_sources=lambda: stage("fetch_sources"),
                               select_versions=select_versions)
        if not re.fullmatch("[0-9a-f]{40}", sha):
            raise ValueError()
        stage("publish_full")
        output = subprocess.check_output([*cmd, "-root", str(root), "-kb", binding["kb_id"],
                                          "-expected-commit", sha, "-publish-full"])
        report = json.loads(output)
        # A successful no-op also verifies the full publication. A different
        # local HEAD (e.g. a concurrent import) must not count for this fetch.
        if (not isinstance(report, dict) or report.get("commit") != sha or report.get("kb_id") != binding["kb_id"]
                or type(report.get("published_git_documents")) is not int or report["published_git_documents"] <= 0
                or type(report.get("git_references")) is not int or report["git_references"] < 0
                or not isinstance(report.get("publication_changed"), bool)):
            raise ValueError()
    except fetch_nsag.FetchError as exc:
        reason = str(exc)
        if reason not in FETCH_ERRORS:
            reason = "failed"
    except subprocess.TimeoutExpired:
        reason = "process_timeout"
    except (ValueError, TypeError, KeyError, AttributeError):
        reason = "invalid"
    except (OSError, subprocess.SubprocessError):
        reason = "failed"
    else:
        del state["stage"]
        save(path, dict(state, state="ready", last_success_at=timestamp(), last_success_commit=sha))
        print(output.decode().strip(), flush=True)
        return True

    save(path, dict(state, state="failed", reason=reason))
    print(timestamp(), f"stage={state['stage']} reason={reason}", file=sys.stderr, flush=True)
    return False


def refresh_online_sources(home, directory, tenant, hosts):
    state = {"tenant_id": tenant, "attempted_at": timestamp(), "state": "started"}
    path = directory / "online-sources.json"
    save(path, state)
    try:
        output = subprocess.check_output([str(home / "bin/aftersales-sync"), "-db", str(home / "state/weknora.sqlite"),
                                          "-tenant", tenant, "-root", str(home / "git"), "-pull-configured-sources",
                                          "-source-hosts", hosts], timeout=620)
        rows = json.loads(output)
        if not isinstance(rows, list) or any(not isinstance(row, dict) or row.get("status") not in
                                            ("ready", "failed", "not_configured") for row in rows):
            raise ValueError()
        state.update(state="failed" if any(row["status"] == "failed" for row in rows) else "ready", repositories=rows)
    except (OSError, ValueError, subprocess.SubprocessError):
        state.update(state="failed", reason="unavailable")
    save(path, dict(state, finished_at=timestamp()))
    print(timestamp(), f"stage=online_sources state={state['state']}", flush=True)
    return state["state"] == "ready"


def refresh_workflow_indexes(home, directory, tenant, kb):
    # Derived indexes have an independent readiness state. A failure cannot
    # invalidate the already published originals.
    path = directory / "workflow-indexes.json"
    state = {"tenant_id": tenant, "kb_id": kb, "attempted_at": timestamp()}
    cmd = [str(home / "bin/aftersales-sync"), "-db", str(home / "state/weknora.sqlite"),
           "-tenant", tenant, "-kb", kb]
    for name, args in (("vector", ["-index-vectors", "-vector-limit", "512"]),
                       ("wiki", ["-build-wiki", "-wiki-limit", "8"])):
        try:
            result = subprocess.check_output([*cmd, *args], timeout=900)
            state[name] = {"state": "ready", "progress": result.decode().strip().splitlines()[-1]}
        except (OSError, subprocess.SubprocessError, ValueError, IndexError):
            state[name] = {"state": "failed"}
        save(path, dict(state, updated_at=timestamp()))
    return all(state[name]["state"] == "ready" for name in ("vector", "wiki"))


def run(home, tenant, channel, kb, online_hosts="", workflow_indexes=False):
    root = home / "state/git-sync"
    root.mkdir(mode=0o700, exist_ok=True)
    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        if os.fstat(fd).st_mode & 0o077:
            raise ValueError("private directory required")
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        binding = dict(tenant_id=tenant, channel_id=channel, product_id="nsag", kb_id=kb)
        knowledge_ready = attempt(home, root / "status.json", binding)
        sources_ready = refresh_online_sources(home, root, tenant, online_hosts) if online_hosts else True
        indexes_ready = refresh_workflow_indexes(home, root, tenant, kb) if knowledge_ready and workflow_indexes else True
        return knowledge_ready and sources_ready and indexes_ready
    finally:
        os.close(fd)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("home", type=Path)
    parser.add_argument("--tenant", required=True)
    parser.add_argument("--channel", required=True)
    parser.add_argument("--kb", required=True)
    parser.add_argument("--online-source-hosts", default="")
    parser.add_argument("--workflow-indexes", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        if not run(args.home, args.tenant, args.channel, args.kb, args.online_source_hosts, args.workflow_indexes):
            sys.exit(1)
    except (OSError, ValueError, KeyError):
        print(timestamp(), "stage=git_sync_status reason=unavailable", file=sys.stderr, flush=True)
        sys.exit(1)
