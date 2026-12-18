import hashlib
import importlib.util
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import patch

script = Path(__file__).resolve().parents[3] / "cmd/aftersales-sync/fetch_scope.py"
spec = importlib.util.spec_from_file_location("fetch_scope", script)
scope = importlib.util.module_from_spec(spec)
spec.loader.exec_module(scope)


class ScopeTest(unittest.TestCase):
    def test_only_accepted_members_and_active_release_metadata(self):
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-redmine-scope-") as tmp:
            path = Path(tmp) / "scope.sqlite3"
            db = sqlite3.connect(path)
            db.executescript("""
                CREATE TABLE memberships(issue_id,role,status,project_id,evidence);
                INSERT INTO memberships VALUES(12,'support','accepted',3,'private'),
                    (14,'support','pending',3,'private'),(15,'research','accepted',4,'private');
                CREATE TABLE version_active(snapshot);
                INSERT INTO version_active VALUES(3);
                CREATE TABLE version_catalogs(snapshot,payload);
                INSERT INTO version_catalogs VALUES(2,'{"releases":[{"version":"private"}]}');
            """)
            payload = {"releases": [{"version": "7.0.29.2-patch001", "changes": [
                {"issue_id": 17, "kind": "fix", "action": "include", "title": "private"},
                {"issue_id": 18, "kind": "fix", "action": "exclude"},
            ]}]}
            db.execute("INSERT INTO version_catalogs VALUES(3,?)", (json.dumps(payload),))
            db.commit()
            db.close()
            raw = scope.project(str(path)).encode()
            self.assertEqual(json.loads(raw), [
                {"id": 12, "role": "support", "project": 3},
                {"id": 15, "role": "research", "project": 4},
                {"id": 17, "version": "7.0.29.2-patch001", "kind": "fix"},
            ])
            with patch.object(scope.subprocess, "check_output", return_value=raw):
                scope.fetch(Path(tmp), "user@example.test")
            target = Path(tmp) / "nsag-redmine.json"
            self.assertEqual(target.stat().st_mode & 0o777, 0o600)
            self.assertEqual(json.loads(target.read_bytes())["sha256"], hashlib.sha256(raw).hexdigest())
            Path(str(path) + "-wal").write_bytes(b"pending")
            with self.assertRaises(ValueError):
                scope.project(str(path))


if __name__ == "__main__":
    unittest.main()
