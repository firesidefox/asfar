"""Export only accepted NSAG issue numbers and typed patch references."""
import datetime
import hashlib
import inspect
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys


def project(path):
    """This is the only function sent over SSH. No writes or Redmine requests."""
    import json
    import os
    import re
    import sqlite3

    def valid_id(value):
        return type(value) is int and 1 <= value <= 999999999

    def state():
        if os.path.exists(path + "-wal") and os.stat(path + "-wal").st_size:
            raise ValueError("uncheckpointed snapshot")
        stat = os.stat(path)
        return stat.st_ino, stat.st_size, stat.st_mtime_ns

    before = state()
    db = sqlite3.connect("file:" + path + "?mode=ro&immutable=1", uri=True)
    db.execute("PRAGMA query_only=ON")
    rows = []
    for number, role, project_id in db.execute("""
        SELECT DISTINCT issue_id, role, project_id FROM memberships
        WHERE status='accepted' AND role IN ('support','research')
        ORDER BY issue_id, role, project_id"""):
        if not valid_id(number) or role not in ("support", "research"):
            raise ValueError("invalid membership")
        rows.append({"id": number, "role": role,
                     "project": project_id if valid_id(project_id) else 0})
    if not rows:
        raise ValueError("empty membership")
    count = len(rows)
    for number, version, kind in db.execute("""
        SELECT json_extract(c.value,'$.issue_id'), json_extract(r.value,'$.version'),
               json_extract(c.value,'$.kind')
        FROM version_active a JOIN version_catalogs v ON a.snapshot=v.snapshot,
             json_each(v.payload,'$.releases') r, json_each(r.value,'$.changes') c
        WHERE json_extract(c.value,'$.action')='include'
        ORDER BY 2, 1, 3"""):
        if (not valid_id(number) or kind not in ("fix", "change", "feature")
                or not re.fullmatch(r"[0-9]{1,3}(?:\.[0-9]{1,3}){3}-patch[0-9]{3}", version)):
            raise ValueError("invalid change")
        rows.append({"id": number, "version": version, "kind": kind})
    db.close()
    if len(rows) == count or before != state():
        raise ValueError("incomplete snapshot")
    return json.dumps(rows, separators=(",", ":"))


def fetch(directory, vm):
    os.umask(0o077)
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    if directory.is_symlink() or directory.stat().st_mode & 0o077:
        raise ValueError("private output directory required")
    source = "code/my/nsag-knowledge-base/.kb-infra/nsag-redmine/local/scope.sqlite3"
    program = inspect.getsource(project) + "\nprint(project(" + repr(source) + "))\n"
    output = subprocess.check_output(
        ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
         "-o", "UpdateHostKeys=no", "-o", "ForwardAgent=no", "-T", "-p", "22",
         "-o", "ClearAllForwardings=yes", "--", vm, "python3 -I -B -"],
        input=program.encode(), timeout=60,
    ).strip()
    rows = json.loads(output)
    digest = hashlib.sha256(output).hexdigest().encode()
    data = b'{"sha256":"' + digest + b'","rows":' + output + b'}\n'
    if len(data) > 2 << 20:
        raise ValueError("oversized snapshot")
    date = datetime.date.today().strftime("%Y%m%d")
    temp = directory / ("tmp-" + date + "-redmine-scope-" + secrets.token_hex(6))
    with temp.open("xb") as f:
        try:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
            os.replace(temp, directory / "nsag-redmine.json")
        finally:
            temp.unlink(missing_ok=True)
    print("accepted", len({r["id"] for r in rows if "role" in r}),
          "project_bound", len({r["id"] for r in rows if r.get("project")}),
          "patches", len({r["version"] for r in rows if "version" in r}),
          "changes", sum("kind" in r for r in rows))


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("usage: python3 -B fetch_scope.py USER@HOST PRIVATE_DIRECTORY")
    fetch(Path(sys.argv[2]), sys.argv[1])
