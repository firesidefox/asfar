"""Stream exactly one issue-bound KWS text attachment without writing a file."""
import json
import os
from pathlib import Path
import re
import sys
from urllib.parse import quote

ORIGIN = "https://dev.koal.com"
TEXT = {"text/plain", "text/x-log", "application/octet-stream"}


def bounded(response, limit):
    if response.status_code != 200 or response.headers.get("Content-Encoding", "identity") != "identity":
        raise ValueError("unsupported response")
    data = bytearray()
    for chunk in response.iter_content(chunk_size=4096):
        if len(data) + len(chunk) > limit:
            raise ValueError("response exceeds limit")
        data.extend(chunk)
    return bytes(data)


def select(client, number, project, name):
    if (client.base_url.rstrip("/") != ORIGIN or number <= 0 or project <= 0
            or ".." in name or not re.fullmatch(r"(?i)[a-z0-9一-鿿][a-z0-9一-鿿_.-]{0,75}\.(log|txt)", name)):
        return "not_read", ""
    options = dict(stream=True, timeout=5, recover_auth=False, allow_redirects=False,
                   headers={"Accept-Encoding": "identity"})
    with client.request("GET", f"/issues/{number}.json", params={"include": "attachments"}, **options) as r:
        issue = json.loads(bounded(r, 1 << 20))["issue"]
    if (issue.get("is_private") or type(issue["id"]) is not int or issue["id"] != number
            or type(issue["project"]["id"]) is not int or issue["project"]["id"] != project):
        return "forbidden", ""
    matches = [a for a in issue.get("attachments", []) if a.get("filename") == name]
    if len(matches) != 1:
        return "not_read", ""
    item = matches[0]
    aid, size = item.get("id"), item.get("filesize")
    if (type(aid) is not int or aid <= 0 or type(size) is not int or not 0 < size <= 65536
            or item.get("content_type") not in TEXT):
        return "not_read", ""
    base = f"{ORIGIN}/attachments/download/{aid}"
    url = item.get("content_url")
    if url not in (base, base + "/" + quote(name, safe="")):
        return "not_read", ""
    with client.request("GET", url, **options) as r:
        if r.headers.get("Content-Type", "").split(";")[0].lower() not in TEXT:
            return "not_read", ""
        data = bounded(r, size)
    if len(data) != size or b"\x00" in data:
        return "unavailable", ""
    return "read", data.decode("utf-8-sig")


def main():
    # No caller-supplied imports, project checkout, alternate agent, or URL.
    root = Path.home() / ".agents/skills/kws/scripts"
    for directory in (root, root / "modules", root / "modules/redmine", root / "kws_common"):
        if directory.resolve() != directory or directory.stat().st_mode & 0o022:
            return "not_read", ""
    sys.path[:0] = [str(root), str(root / "modules")]
    from kws_common import apply_config
    from redmine.cli import get_client
    apply_config()
    return select(get_client("dev"), int(sys.argv[1]), int(sys.argv[2]), os.environ["WEKNORA_LOG_NAME"])


if __name__ == "__main__":
    try:
        state, text = main()
    except Exception as exc:
        state = "forbidden" if getattr(exc, "status_code", None) in (401, 403) else "unavailable"
        text = ""
    print(json.dumps({"state": state, "text": text}))
