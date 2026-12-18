#!/usr/bin/env python3
"""Read a sanitized client knowledge projection from the approved VM.

Run from the workspace: python3 -B WeKnora/cmd/aftersales-sync/fetch_client.py USER@HOST
Only the stand-alone project() function runs remotely, via stdin. It never
writes files or sends unprojected database rows to the caller.
"""

from collections import Counter
import datetime
import inspect
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys
import tempfile


def project():
    import hashlib
    import json
    from pathlib import Path
    import re
    import sqlite3
    import time
    import tomllib

    import yaml

    kernel = Path("client-agent-kernel")
    facts = kernel / "00_产品事实"
    known = {"sslclient", "sslproxy", "scp", "tbsg", "oneconnect"}

    def regular(path):
        return (not path.is_symlink() and path.is_file()
                and all(not p.is_symlink() for p in path.parents))

    def db_stamp(name):
        path = Path(name)
        if not regular(path) or any(Path(name + suffix).exists() for suffix in ("-wal", "-journal")):
            raise ValueError("snapshot unavailable")
        st = path.stat()
        return st.st_ino, st.st_size, st.st_mtime_ns

    snapshots = {}

    def database(name):
        snapshots[name] = db_stamp(name)
        db = sqlite3.connect("file:" + name + "?mode=ro&immutable=1", uri=True)
        db.execute("PRAGMA query_only=ON")
        db.execute("PRAGMA temp_store=MEMORY")
        return db

    # Exclude field identifiers, raw source locations, payloads, network
    # addresses and credential assignments before writing a byte to stdout.
    unsafe = re.compile(
        r"(?i)@|://|https?[:：]|www\.|[\w.-]+\.(?:com|net|cn|org|local|internal|git)\b|"
        r"(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?|(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}|"
        r"(?<!\d)\d{9,}|[a-z0-9+/_=-]{30,}|"
        r"联系人|手机号码?|电话|姓名|客户(?!端)|公司|单位|银行|大学|部队|医院|公安|某某|"
        r"凭据|序列号|身份证|人员编号|项目名|登录名|dingtalk|gitlab|\.md\b|"
        r"(?:客户|人员|用户|公司|设备序列号|序列号|邮箱|电话)\s*[:：=]|"
        r"密码|密钥|秘钥|私钥|令牌|账号|帐号|用户名|口令|"
        r"password|passwd|secret|api[_-]?key|access[_-]?key|authorization|bearer|cookie|"
        r"private.?key|token|(?:pwd|user|user.?id|username|account|key|pin|auth|client.?id)\s*[\x60'\"]*[:=：]|"
        r"附件|redmine|钉钉|(?:^|\s)#\d{4,}|(?:/home/|/Users/|[a-z]:\\Users\\)[^ ]|"
        r"\.(?:cc|c|cpp|java|go|h|py|js|tsx?)(?:[:\x60\s#]|$)|"
        r"\bgit\b|\.agents/|<script|^\s*(?:sudo|curl|wget|rm -|chmod|powershell)\b"
    )

    def clean(text):
        if not isinstance(text, str):
            return ""
        text = re.sub(r"(?s)<!--.*?(?:-->|\Z)|-----BEGIN [^-]+-----.*?(?:-----END [^-]+-----|\Z)", "", text)
        lines, fence = [], ""
        for line in text.splitlines():
            line = line.strip()
            if line.startswith(("\x60\x60\x60", "~~~")):
                if not fence:
                    fence = line[:3]
                elif line.startswith(fence) and not line.lstrip(fence[0]):
                    fence = ""
                continue
            if fence or not line or len(line) > 1000:
                continue
            if re.match(r"^#{1,4}\s*(?:原始证据|来源资料|关联文档|源码索引|引用来源)", line):
                break
            line = re.sub(r"!\[[^]]*\]\([^)]*\)", "", line)
            line = re.sub(r"\[([^]]+)\]\([^)]*\)", r"\1", line)
            if line and not unsafe.search(line) and not any(ord(c) < 32 for c in line):
                lines.append(line)
        return "\n".join(lines)

    def allowed_fields(obj, fields):
        if not isinstance(obj, dict):
            return []
        lines = []
        for key, label in fields.items():
            value = obj.get(key)
            if isinstance(value, list):
                value = "、".join(v for v in value if isinstance(v, str))
            if isinstance(value, str) and value.strip():
                lines.append(label + "：" + value)
        return lines

    def emit(product, kind, title, text, origin):
        title = clean(title)
        body = clean(text)
        if not title or not body or len(title.encode()) > 512 or len(body.encode()) > 256 << 10:
            return
        key = hashlib.sha256("\0".join((product, kind, str(origin), body)).encode()).hexdigest()[:24]
        print(json.dumps([key, product, kind, title, body], ensure_ascii=False))

    def registry(path):
        if not regular(path):
            raise ValueError("registry unavailable")
        return tomllib.loads(path.read_text(encoding="utf-8"))

    registered = registry(facts / "_PRODUCT_REGISTRY.toml")["products"]
    products = sorted(known.intersection(registered))
    for product in products:
        name = registered[product]["display_name"]
        if name.lower() != product:
            raise ValueError("unexpected client")
        data = registry(facts / "产品" / name / "_FACTS.toml")
        if data["product"]["id"] != product:
            raise ValueError("product mismatch")
        fields = allowed_fields(data["product"], {"summary": "产品范围"})
        fields += allowed_fields(data.get("release_facts"), {
            "reviewed_at": "资料核对时间", "only_released_platforms": "资料限定的发布平台",
            "confirmed_release_platforms": "资料已确认的发布平台", "not_released_platforms": "未发布平台",
            "primary_server_products": "主要服务端产品", "scope": "适用范围",
        })
        fields += allowed_fields(data.get("knowledge_boundary"), {
            "unknown_platform": "平台未知时", "source_evidence": "实现证据边界",
        })
        emit(product, "catalog", name + " 产品范围与证据边界", "\n".join(fields), product)

    scope = {"platforms": "平台", "verified_versions": "核对版本", "scopeConditions": "前提",
             "majorVersions": "主版本", "maxVersionExclusive": "版本上界（不含）", "sourceVariant": "实现分支"}
    for folder in (facts, kernel / "10_现场支持"):
        for path in sorted(folder.rglob("*.md")):
            if not regular(path) or path.stat().st_size > 512 << 10:
                continue
            with path.open(encoding="utf-8") as f:
                if f.readline().strip() != "---":
                    continue
                header = []
                for line in f:
                    if line.strip() == "---":
                        break
                    header.append(line)
                meta = yaml.safe_load("".join(header))
                if (not isinstance(meta, dict) or meta.get("quality") != "bounded"
                        or meta.get("lifecycle", "active") != "active"
                        or meta.get("kind") == "navigation"):
                    continue
                kind = {"catalog_definition": "catalog", "support_method": "support",
                        "bounded_procedure": "support", "source_observed": "implementation"}.get(meta.get("authority"))
                if not kind:
                    continue
                owners = meta.get("business_products", meta.get("products", []))
                if not owners and folder != facts and kind == "support":
                    owners = products
                if not isinstance(owners, list):
                    continue
                title = meta.get("title") or path.stem
                lines = allowed_fields(meta, scope) + allowed_fields(meta.get("sourceScope"), scope)
                if meta.get("field_validation") == "not_performed":
                    lines.append("静态资料，未经现场验证。")
                lines.append(f.read())
            for product in sorted(set(owners).intersection(products)):
                emit(product, kind, title, "\n".join(lines), path)

    # Ready topics are required. Never include raw source code, quotes or
    # repository identifiers. Source observations are diagnostic leads only.
    cards = database("product-knowledge.sqlite")
    cursor = cards.execute("""
        SELECT c.product,c.id,json_extract(c.body,'$.title','$.statement','$.platforms',
            '$.conditions','$.limitations','$.sourceScope')
        FROM cards c JOIN topics t ON t.product=c.product AND t.topic=c.topic
        WHERE t.status='ready' AND t.input_hash=json_extract(c.body,'$.inputHash')
          AND c.product=json_extract(c.body,'$.product')
          AND json_extract(c.body,'$.evidenceLevel')='source_observed'
    """)
    for i, (product, row_id, payload) in enumerate(cursor):
        if i % 100 == 0:
            time.sleep(0.015)
        if product not in products:
            continue
        title, statement, platforms, conditions, limits, source_scope = json.loads(payload)
        if not clean(statement):
            continue
        lines = allowed_fields(source_scope, scope)
        lines += allowed_fields({"platforms": platforms, "conditions": conditions, "limitations": limits},
                                {"platforms": "平台", "conditions": "条件", "limitations": "限制"})
        emit(product, "card", title, "\n".join(lines + [statement]), row_id)
    cards.close()

    # The history projection has a closed vocabulary. Only aggregate counts
    # leave SQLite, never titles, identifiers, URL, raw incidents or chats.
    docs = database("knowledge-documents.sqlite")
    topics = ("安装", "升级", "登录", "退出", "日志", "连接", "证书", "签名", "握手", "策略",
              "驱动", "崩溃", "代理", "隧道", "网关", "报错", "超时", "断开", "卸载",
              "Windows", "Linux", "macOS", "USBKey", "StatusService", "PKIService")
    counters = ",".join("sum(instr(lower(body), lower(?))>0)" for _ in topics)
    for product in products:
        for source, *counts in docs.execute(
                "SELECT source," + counters + " FROM knowledge_docs "
                "WHERE source IN ('redmine','offline') AND lifecycle='unknown' "
                "AND instr(lower(title),?)>0 GROUP BY source", (*topics, product)):
            label = "历史工单" if source == "redmine" else "离线资料"
            terms = [f"{term}（{count}）" for term,count in zip(topics, counts) if count]
            if terms:
                emit(product, "history", label + "关键词分布", "仅供选词，不能证明个案或解决方案。\n" + "、".join(terms), source)
    docs.close()
    if any(db_stamp(name) != stamp for name, stamp in snapshots.items()):
        raise ValueError("snapshot changed during projection")


def install(raw, target):
    rows = []
    for line in raw.splitlines():
        row = json.loads(line)
        if (not isinstance(row, list) or len(row) != 5 or not all(isinstance(v, str) and v for v in row)
                or not re.fullmatch("[a-f0-9]{24}", row[0])
                or row[1] not in ("sslclient", "sslproxy", "scp", "tbsg", "oneconnect")
                or row[2] not in ("catalog", "support", "implementation", "card", "history")
                or len(row[3].encode()) > 512 or len(row[4].encode()) > 256 << 10):
            raise ValueError("invalid projection")
        rows.append(row)
    kinds = Counter(row[2] for row in rows)
    if not all(kinds[k] for k in ("catalog", "support", "card", "history")):
        raise ValueError("incomplete snapshot")
    target.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    if target.parent.is_symlink() or target.parent.stat().st_mode & 0o077 or target.is_symlink():
        raise ValueError("private output directory required")
    prefix = datetime.date.today().strftime("tmp-%Y%m%d-client-")
    fd, temp = tempfile.mkstemp(prefix=prefix, suffix=".sqlite", dir=target.parent)
    os.close(fd)
    try:
        db = sqlite3.connect(temp)
        try:
            with db:
                db.execute("CREATE TABLE entries(id TEXT PRIMARY KEY, product TEXT NOT NULL, "
                           "kind TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL)")
                db.executemany("INSERT INTO entries VALUES(?,?,?,?,?)", sorted(rows))
                db.execute("CREATE INDEX by_product ON entries(product)")
        finally:
            db.close()
        os.chmod(temp, 0o400)
        os.replace(temp, target)
    finally:
        Path(temp).unlink(missing_ok=True)
    return kinds


def main():
    if len(sys.argv) not in (2, 3):
        raise SystemExit("usage: python3 -B fetch_client.py USER@HOST [ABSOLUTE_OUTPUT_FILE]")
    os.umask(0o077)
    target = (Path(sys.argv[2]) if len(sys.argv) == 3 else
              Path(__file__).resolve().parents[3] / ".weknora-service/state/client/knowledge.sqlite")
    if not target.is_absolute() or ".." in target.parts or target.is_symlink():
        raise SystemExit("客户端快照需使用绝对文件路径")
    remote = inspect.getsource(project) + "\nproject()\n"
    result = subprocess.run([
        "ssh", "-p", "22", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
        "-o", "UpdateHostKeys=no", "-o", "ForwardAgent=no", "-T",
        "-o", "ClearAllForwardings=yes", "--", sys.argv[1],
        "cd code/client-knowledge && python3 -I -B -",
    ], input=remote, capture_output=True, text=True, timeout=180)
    if result.returncode:
        raise SystemExit("客户端只读投影失败，未替换本机快照")
    print(json.dumps(install(result.stdout, target), sort_keys=True))


if __name__ == "__main__":
    main()
