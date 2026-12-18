"""Install pinned client or auxiliary gateway snapshots, never a release claim.

Pass an absolute client mirror root and --pins pointing to a complete JSON
{repository: 40-character commit} inventory. Omit --pins for an offline check.
From WeKnora/ with DATA set to the absolute private service directory:

    python3 -B cmd/aftersales-sync/fetch_client_sources.py "$DATA/git/client-sources"
    python3 -B cmd/aftersales-sync/fetch_client_sources.py "$DATA/git/client-sources" \
        --pins "$DATA/git/client-source-pins.json" --only sslclient PMEngine
    python3 -B cmd/aftersales-sync/fetch_client_sources.py "$DATA/git/gateway-sources" \
        --gateway --pins "$DATA/git/gateway-source-pins.json" --only apisix

Run one importer per root. --only adds/replaces selected verified pins while
preserving others. Without --only the complete inventory must verify before
activation. Existing repositories are never updated in place. A new Reader
loads the active manifest. Old readers retain their original commits.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import date
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


# Deployment policy. The input inventory cannot select an endpoint or ref.
CLIENTS = {
    "AutoUpdate": "gw-windows/AutoUpdate",
    "FixMeister": "gw_win_client_plugins/FixMeister",
    "LicenseAgent": "license/LicenseAgent",
    "PMEngine": "gw-pm/PMEngine",
    "PM_USBkey": "gw-pm/PM_USBkey",
    "SKF-CSPAdapter": "cbb-crypto/SKF-CSPAdapter",
    "SSLProxy": "gw-windows/SSLProxy",
    "StreamDivert": "gw-client/StreamDivert",
    "cert-sso-client": "gw-client/cert-sso-client",
    "cmake-base": "cbb-windows/cmake-base",
    "codesign": "gw_win_client_plugins/codesign",
    "context-parser": "svs/gx/context-parser",
    "data-provider": "gw_win_client_plugins/data-provider",
    "desktop-web-v2": "gw-cloud/frontend/desktop-web-v2",
    "health_check": "gw-client/seaworth/health_check",
    "net_blocker": "gw_win_client_plugins/net_blocker",
    "nsag-client-desktop-v2": "gw-client/seaworth/nsag-client-desktop-v2",
    "onion": "gw-client/seaworth/onion",
    "pki-service": "gw_win_client_plugins/pki-service",
    "scp_config": "svs/gx/scp_config",
    "secure-encrypt": "gw_win_client_plugins/secure-encrypt",
    "skf2evp": "cbb-ssl/skf2evp",
    "spa-client": "gw-windows/spa-client",
    "sslclient": "gw-windows/sslclient",
    "sso-logout-plugins": "gw_win_client_plugins/sso-logout-plugins",
    "tiny-skf-service": "gw_win_client_plugins/tiny-skf-service",
    "tray": "gw-client/tray",
    "unified-policy": "gw_win_client_plugins/unified-policy",
    "usb-notify": "gw-client/usb-notify",
}

# Only additional gateway repositories named in the module facts and
# confirmed at matching upstream paths. Never replace the 11 release mirrors.
GATEWAY = {
    "apisix": "gw-cloud/3rd/apisix",
    "gateway-portal": "gw-cloud/frontend/gateway-portal",
    "pasovat": "gw-client/seaworth/pasovat",
    "spa-firewall": "gw-cloud/spa/spa-firewall",
    "spa-fw-agent": "gw-cloud/spa/spa-fw-agent",
    "spa-install": "gw-cloud/spa/spa-install",
    "spa-kernel": "gw-cloud/spa/spa-kernel",
}
SOURCES = CLIENTS | GATEWAY


def git(repo, *args):
    env = {key: os.environ[key] for key in ("PATH", "SSH_AUTH_SOCK") if key in os.environ}
    env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL="/dev/null", GIT_NO_REPLACE_OBJECTS="1",
               GIT_NO_LAZY_FETCH="1", GIT_TERMINAL_PROMPT="0",
               GIT_ALLOW_PROTOCOL="ssh" if args[0] in ("fetch", "ls-remote") else "",
               GIT_SSH_COMMAND="ssh -o BatchMode=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=yes "
                               "-o UpdateHostKeys=no -o ForwardAgent=no")
    return subprocess.check_output(
        ["git", "-c", "core.hooksPath=/dev/null", "--git-dir=" + str(repo), *args],
        env=env, stderr=subprocess.PIPE, timeout=600, text=True).strip()


def verify(repo, sha):
    if (repo.is_symlink() or not repo.is_dir() or (repo / "config").is_symlink() or
            (repo / "objects").is_symlink() or
            any(os.path.lexists(repo / "objects" / "info" / key) for key in ("alternates", "http-alternates")) or
            git(repo, "rev-parse", "--verify", "refs/heads/snapshot^{commit}") != sha):
        raise ValueError("snapshot mismatch")
    # The pinned ref alone does not guarantee that all its trees and blobs
    # are locally available. Protocols stay disabled during this check.
    git(repo, "fsck", "--connectivity-only", "--no-dangling", "--no-reflogs", sha)


def install(root, name, sha, offline):
    dest = root / (name + "-" + sha + ".git")
    if offline or dest.exists() or dest.is_symlink():
        verify(dest, sha)
        return
    prefix = "tmp-" + date.today().strftime("%Y%m%d") + "-client-source-"
    with tempfile.TemporaryDirectory(dir=root, prefix=prefix) as tmp:
        repo = Path(tmp)
        git(repo, "init", "--quiet", "--bare", "--template=", "--initial-branch=snapshot")
        git(repo, "fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules",
            "--no-write-fetch-head", "--no-auto-maintenance", "git@git.koal.com:" + SOURCES[name] + ".git",
            sha + ":refs/heads/snapshot")
        verify(repo, sha)
        repo.rename(dest)


def git_failure(err):
    detail = (err.stderr or "").lower()
    if "not found" in detail or "permission to view" in detail or "could not be found" in detail:
        return "not_found_or_denied"
    if "not our ref" in detail or "unadvertised object" in detail or "couldn't find remote ref" in detail:
        return "pin_unavailable"
    return "connection_or_git_error"


def probe(work, name, sha):
    try:
        refs = git(work, "ls-remote", "--heads", "--tags", "git@git.koal.com:" + SOURCES[name] + ".git")
    except subprocess.CalledProcessError as err:
        return git_failure(err)
    except (OSError, subprocess.TimeoutExpired):
        return "connection_or_git_error"
    return "advertised" if any(line.startswith(sha + "\t") for line in refs.splitlines()) else "not_at_advertised_tip"


def read_pins(source, projects):
    if source.is_symlink() or not source.is_file() or source.stat().st_size > 16384:
        raise ValueError("invalid inventory path")
    pins = json.loads(source.read_text(encoding="utf-8"))
    if not isinstance(pins, dict) or not pins or any(
            k not in projects or not isinstance(v, str) or not re.fullmatch("[a-f0-9]{40}", v)
            for k, v in pins.items()):
        raise ValueError("invalid source inventory for this profile")
    return pins


def sync(root, inventory=None, only=None, probe_only=False, gateway=False):
    manifest = root / "manifest.json"
    if not root.is_absolute() or root.is_symlink() or manifest.is_symlink():
        raise ValueError("invalid mirror root")
    projects = GATEWAY if gateway else CLIENTS
    current = read_pins(manifest, projects) if manifest.exists() else {}
    pins = read_pins(inventory, projects) if inventory else current
    if not pins:
        raise ValueError("no active inventory")
    if only:
        if set(only) - pins.keys():
            raise ValueError("unknown repository")
        pins = {k: pins[k] for k in only}
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if probe_only:
        prefix = "tmp-" + date.today().strftime("%Y%m%d") + "-client-probe-"
        with tempfile.TemporaryDirectory(dir=root, prefix=prefix) as tmp:
            git(tmp, "init", "--quiet", "--bare", "--template=")
            for name, sha in pins.items():
                print(name, probe(tmp, name, sha), flush=True)
        return
    if inventory and only and manifest.exists():
        # Never drop a previously active snapshot when retrying just one batch.
        pins = current | pins
    failures = []
    with ThreadPoolExecutor(max_workers=2) as pool:
        jobs = {}
        for name, sha in pins.items():
            offline = inventory is None or (only is not None and name not in only)
            jobs[name] = pool.submit(install, root, name, sha, offline)
        for name, job in jobs.items():
            try:
                job.result()
            except subprocess.CalledProcessError as exc:
                failures.append(name + " (" + git_failure(exc) + ")")
            except (ValueError, OSError, subprocess.SubprocessError):
                failures.append(name)
    if failures:
        raise ValueError("unavailable snapshots: " + ", ".join(failures))
    if inventory and pins != current:
        prefix = "tmp-" + date.today().strftime("%Y%m%d") + "-client-manifest-"
        with tempfile.TemporaryDirectory(dir=root, prefix=prefix) as tmp:
            staged = Path(tmp) / "manifest.json"
            staged.write_text(json.dumps(pins, sort_keys=True, separators=(",", ":")) + "\n", encoding="utf-8")
            staged.replace(manifest)
    return len(pins)


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--pins", type=Path)
    parser.add_argument("--gateway", action="store_true", help="separate auxiliary gateway profile")
    parser.add_argument("--only", nargs="+", help="activate a batch while retaining other active pins")
    parser.add_argument("--probe", action="store_true", help="check exact upstream projects and advertised tips without fetching")
    options = parser.parse_args()
    try:
        count = sync(options.root, options.pins, options.only, options.probe, options.gateway)
        if count is not None:
            print("verified repositories", count)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
