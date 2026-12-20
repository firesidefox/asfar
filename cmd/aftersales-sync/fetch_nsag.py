"""Fetch knowledge main and only explicitly selected local NSAG mirrors."""
import argparse
import concurrent.futures
from datetime import datetime
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys

HOST = "git@git.koal.com:"
KB = HOST + "gw-cloud/gw-public-kits/agents/nsag-agent-kernel.git"
INDEX = ".agents/skills/nsag-version-capability-verification/references/release-component-index.json"
# Remote paths are deployment policy. A document cannot choose a Git host or repository.
SOURCES = {
    "nsag": "gw-cloud/NSAG",
    "console": "gw-cloud/frontend/gateway-console",
    "trp": "gw-cloud/backend/gw-cloud-trp",
    "vpn": "gw-cloud/backend/gw-cloud-vpn",
    "rms": "gw-cloud/backend/gw-cloud-rms",
    "pps": "gw-cloud/backend/gw-cloud-pps",
    "kms": "gw-cloud/backend/kms-agent",
    "netman": "gw-cloud/backend/netman",
    "dms": "gw-cloud/backend/gw-cloud-dms",
    "tunnel-proxy": "gw-cloud/backend/gw-cloud-tunnelproxy",
    "ipsecvpn": "gw-ipsec/ipsec-rms",
}


class FetchError(RuntimeError):
    """A fetch stopped before the offline import could begin."""


def git(repo, *args, stdin=None, retain_main=False):
    cmd = ["git", "-c", "core.hooksPath=/dev/null", "-c", "protocol.allow=never",
           "-c", "protocol.ssh.allow=always", "--git-dir=" + str(repo), *args]
    if args[0] != "fetch":
        return subprocess.check_output(cmd, timeout=1200, input=stdin).decode().strip()
    if not retain_main:
        return fetch_remote(repo, cmd)
    # Serialize command-line and scheduled fetches through the ref update.
    fd = os.open(repo, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        retain_knowledge_main(repo)
        return fetch_remote(repo, cmd)
    finally:
        os.close(fd)


def fetch_remote(repo, cmd):
    # Repeat only a failed SSH connection, never a rejected tag, trust
    # check, authentication or an interrupted transfer.
    for attempt in (1, 2):
        try:
            return subprocess.check_output(cmd, timeout=1200, stderr=subprocess.PIPE).decode().strip()
        except subprocess.TimeoutExpired:
            reason = "process_timeout"
        except subprocess.CalledProcessError as exc:
            err = (exc.stderr or b"").lower()
            if b"host key verification failed" in err:
                reason = "host_key"
            elif b"permission denied" in err:
                reason = "permission"
            elif re.search(rb"(?m)^ssh: connect to host git\.koal\.com port \d+: (?:operation|connection) timed out\r?$", err):
                reason = "connect_timeout"
            else:
                reason = "git_error"
        retry = reason == "connect_timeout" and attempt == 1
        print(datetime.now().astimezone().isoformat(timespec="seconds"),
              f"stage=fetch repo={repo.stem} attempt={attempt} reason={reason} retry={int(retry)}",
              file=sys.stderr, flush=True)
        if not retry:
            raise FetchError(reason)


def direct_ref(repo, ref):
    # --no-deref alone can still replace a dangling symbolic ref.
    path = repo
    for component in ref.split("/"):
        path /= component
        if path.is_symlink():
            raise ValueError("知识镜像不允许引用路径为链接")
    try:
        git(repo, "symbolic-ref", "--quiet", "--no-recurse", ref)
    except subprocess.CalledProcessError as exc:
        if exc.returncode != 1:
            raise
    else:
        raise ValueError("知识镜像不允许符号引用")
    try:
        return git(repo, "rev-parse", "--verify", "--quiet", ref)
    except subprocess.CalledProcessError as exc:
        if exc.returncode != 1:
            raise
        return None


def retain_knowledge_main(repo):
    # A depth-one update can orphan the previous tree. Retention alone
    # never grants permission to publish a commit.
    main = "refs/heads/main"
    sha = direct_ref(repo, main)
    if sha is None:
        return
    if not re.fullmatch("[0-9a-f]{40}", sha) or git(repo, "--no-replace-objects", "cat-file", "-t", sha) != "commit":
        raise ValueError("知识镜像 main 必须指向有效提交")
    pin = "refs/weknora/knowledge/" + sha
    existing = direct_ref(repo, pin)
    if existing is not None and existing != sha:
        raise ValueError("知识镜像留存引用与提交不符")
    operation = "verify" if existing else "create"
    git(repo, "update-ref", "--no-deref", "--stdin",
        stdin=f"verify {main} {sha}\n{operation} {pin} {sha}\n".encode())


def prepare(repo):
    if repo.is_symlink():
        raise ValueError("拒绝镜像链接")
    if not repo.exists():
        git(repo, "init", "-q", "--bare")
    if git(repo, "rev-parse", "--is-bare-repository") != "true":
        raise ValueError("需要独立的 bare 仓库")


def pins(index, module):
    result = {}
    for version, item in index["releases"].items():
        if module == "nsag":
            ref, sha = item["product_ref"], item["product_commit"]
            if ref != "refs/tags/" + version or not re.fullmatch(r"7\.0\.[0-9]+\.[0-9]+", version):
                raise ValueError("部署标签与 NSAG 版本不符")
        else:
            component = item["components"].get(module, {})
            if component.get("status") != "resolved":
                continue
            ref, sha = component["source_ref"], component["source_commit"]
        if (not re.fullmatch(r"refs/tags/[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}", ref)
                or ref.endswith((".", ".lock"))
                or ".." in ref or not re.fullmatch("[0-9a-f]{40}", sha)
                or result.setdefault(ref, sha) != sha):
            raise ValueError("版本索引存在无效或冲突的标签")
    return result


def sync_source(root, index, module):
    refs = pins(index, module)
    if not refs:
        return
    url = HOST + SOURCES[module] + ".git"
    metadata = index["deployment"] if module == "nsag" else index["component_definitions"][module]
    if metadata["source_remote"] != url:
        raise ValueError("仓库地址与本地清单不同: " + module)
    repo = root / "sources" / (module + ".git")
    prepare(repo)
    # Never force-update a previously fetched release tag.
    present = set(git(repo, "for-each-ref", "--format=%(refname)", "refs/tags").splitlines())
    missing = sorted(refs.keys() - present)
    if missing:
        print(module, "fetching", len(missing), "tags", flush=True)
        git(repo, "fetch", "-q", "--atomic", "--depth=1", "--no-tags", "--no-recurse-submodules",
            url, *(ref + ":" + ref for ref in missing))
    # The subsequent offline import verifies commit IDs and trees before
    # accepting any release. Existing local tags are never overwritten.
    print(module, "cached", len(refs), "tags", flush=True)


def scoped_indexes(index, modules, selection):
    # Validate the whole response before starting any worker. An empty
    # selection means no fetch, never all releases.
    if not isinstance(selection, dict) or selection.keys() != set(modules) or not selection.keys() <= SOURCES.keys():
        raise ValueError("源码仓库清单已变化或无效")
    releases = index["releases"]
    selected = {}
    for module, versions in selection.items():
        if (not isinstance(versions, list)
                or not all(isinstance(v, str) and v in releases for v in versions)
                or len(set(versions)) != len(versions)):
            raise ValueError("源码适用版本清单无效")
        if versions:
            selected[module] = dict(index, releases={v: releases[v] for v in versions})
    return selected


def fetch(root, modules=(), *, on_sources=None, select_versions=None):
    os.umask(0o077)
    os.environ.update(GIT_TERMINAL_PROMPT="0", GIT_SSH_COMMAND=(
        "ssh -o BatchMode=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=yes -o UpdateHostKeys=no"))
    root.mkdir(parents=True, exist_ok=True)
    kb = root / "knowledge.git"
    prepare(kb)
    git(kb, "fetch", "-q", "--depth=1", "--no-tags", "--no-recurse-submodules", KB,
        "+refs/heads/main:refs/heads/main", retain_main=True)
    sha = git(kb, "rev-parse", "refs/heads/main")
    if modules:
        if on_sources:
            on_sources()
        index = json.loads(git(kb, "show", sha + ":" + INDEX))
        indexes = (scoped_indexes(index, modules, select_versions(sha))
                   if select_versions is not None else dict.fromkeys(modules, index))
        if indexes:
            (root / "sources").mkdir(exist_ok=True)
            with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
                list(pool.map(lambda m: sync_source(root, indexes[m], m), indexes))
    print("knowledge", sha, flush=True)
    return sha


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--module", action="append", choices=SOURCES, default=[],
                        help="Local mirror to update. Repeat per module. Default: knowledge only.")
    args = parser.parse_args()
    try:
        fetch(args.root.resolve(), args.module)
    except FetchError:
        sys.exit(1)
