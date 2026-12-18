import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import sqlite3
import tempfile
import unittest

script = Path(__file__).resolve().parents[3] / "cmd/aftersales-sync/fetch_client.py"
spec = importlib.util.spec_from_file_location("fetch_client", script)
fetch_client = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fetch_client)


class ClientSnapshotTest(unittest.TestCase):
    def test_project_before_transfer(self):
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-client-") as tmp, contextlib.chdir(tmp):
            root = Path("client-agent-kernel")
            facts = root / "00_产品事实"
            support = root / "10_现场支持"
            product = facts / "产品/SSLClient"
            product.mkdir(parents=True)
            support.mkdir()
            (facts / "_PRODUCT_REGISTRY.toml").write_text('[products.sslclient]\ndisplay_name="SSLClient"\n')
            (product / "_FACTS.toml").write_text('[product]\nid="sslclient"\nsummary="技术范围"\n')
            meta = "---\nkind: procedure\nauthority: bounded_procedure\nquality: bounded\nbusiness_products: [sslclient]\n---\n"
            (support / "Windows.md").write_text(meta + "# Windows\n检查服务状态。\n```\nfixture-private\n```\n"
                "用户账号：fixture-private\nhttps://example.invalid/fixture-private\n10.2.3.4\n私人@example.invalid\n"
                "fixture-private.git\nhttp:fixture-private\nauth=fixture-private\n")
            (product / "imported.md").write_text(meta.replace("bounded\n", "imported\n") + "fixture-private")
            (support / "link.md").symlink_to(product.resolve() / "imported.md")
            with contextlib.closing(sqlite3.connect("knowledge-documents.sqlite")) as db, db:
                db.execute("CREATE TABLE knowledge_docs(source,title,body,lifecycle)")
                for source in ("dingtalk", "redmine", "offline"):
                    db.execute("INSERT INTO knowledge_docs VALUES(?,?,?,?)",
                               (source,"SSLClient Windows", "fixture-private 证书","unknown"))
            with contextlib.closing(sqlite3.connect("product-knowledge.sqlite")) as db, db:
                db.execute("CREATE TABLE topics(product,topic,status,input_hash)")
                db.execute("CREATE TABLE cards(id,product,topic,body)")
                db.execute("INSERT INTO topics VALUES ('sslclient','one','ready','a')")
                for h in ("a", "outdated"):
                    card = dict(product="sslclient", title="证书状态",statement="动态观察" if h=="a" else "fixture-private",
                                inputHash=h, evidenceLevel="source_observed",sources=[dict(text="fixture-private")])
                    db.execute("INSERT INTO cards VALUES(?,?,?,?)",(h,"sslclient","one",json.dumps(card)))
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                fetch_client.project()
            raw = out.getvalue()
            for marker in ["fixture-private", "example.invalid", "10.2.3.4", "dingtalk"]:
                self.assertNotIn(marker,raw)
            self.assertIn("动态观察",raw)
            self.assertIn("检查服务状态",raw)
            path = Path(tmp) / "tmp-20261218-local" / "knowledge.sqlite"
            fetch_client.install(raw,path)
            self.assertEqual(os.stat(path).st_mode & 0o777,0o400)
            with contextlib.closing(sqlite3.connect(path.as_uri()+"?mode=ro&immutable=1",uri=True)) as db:
                kinds={row[0] for row in db.execute("select kind from entries")}
                self.assertEqual(kinds,{"catalog","support","card","history"})
            before=path.read_bytes()
            with self.assertRaises(ValueError):
                fetch_client.install("",path)
            self.assertEqual(path.read_bytes(),before)


if __name__ == "__main__":
    unittest.main()
