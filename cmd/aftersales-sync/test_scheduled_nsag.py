from contextlib import ExitStack
from datetime import date
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import scheduled_nsag as job


class ScheduledNSAGTest(unittest.TestCase):
    def setUp(self):
        stack = ExitStack()
        self.addCleanup(stack.close)
        self.home = Path(stack.enter_context(tempfile.TemporaryDirectory(
            prefix=date.today().strftime("tmp-%Y%m%d-git-sync-"))))
        self.status = self.home / "state/git-sync/status.json"
        self.status.parent.parent.mkdir()
        self.output = stack.enter_context(patch.object(job.subprocess, "check_output"))
        self.real_fetch = job.fetch_nsag.fetch
        self.fetch = stack.enter_context(patch.object(job.fetch_nsag, "fetch"))
        self.err = stack.enter_context(patch("sys.stderr", new_callable=io.StringIO))
        self.now = stack.enter_context(patch.object(job, "timestamp", return_value="2026-12-19T08:00:00+08:00"))
        stack.enter_context(patch("sys.stdout", new_callable=io.StringIO))
        self.kb = "8ec720a1-85de-405c-b377-407228181caa"
        self.report = {"commit": "a" * 40, "kb_id": self.kb, "publication_changed": False,
                       "published_git_documents": 1, "git_references": 0}
        self.fetch.return_value = self.report["commit"]
        self.output.side_effect = self.command

    def command(self, cmd, **kwargs):
        if "-list-source-modules" in cmd:
            self.assertEqual(self.read()["stage"], "list_source_modules")
            return b'["console"]'
        if "-list-source-versions" in cmd:
            self.assertEqual(self.read()["stage"], "fetch_sources")
            self.assertEqual(cmd[cmd.index("-expected-commit") + 1], self.fetch.return_value)
            self.assertEqual(cmd[cmd.index("-root") + 1], str(self.home / "git"))
            return b'{"console":["7.0.21.1"]}'
        self.assertIn("-publish-full", cmd)
        self.assertIn("-expected-commit", cmd)
        self.assertEqual(cmd[cmd.index("-expected-commit") + 1], self.fetch.return_value)
        self.assertEqual(self.read()["stage"], "publish_full")
        return json.dumps(self.report).encode()

    def sync(self, channel="test"):
        return job.run(self.home, "1", channel, self.kb)

    def read(self):
        return json.loads(self.status.read_text())

    def test_schedule_limits_sources_to_fetched_commit_and_skips_unbound(self):
        self.fetch.side_effect = self.real_fetch
        index = json.dumps({"releases": {"7.0.21.1": {}, "7.0.21.2": {}}})
        with (patch.dict(os.environ), patch.object(os, "umask"),
              patch.object(job.fetch_nsag, "prepare"), patch.object(job.fetch_nsag, "git") as git,
              patch.object(job.fetch_nsag, "sync_source") as source):
            git.side_effect = ["", self.report["commit"], index]
            self.assertTrue(self.sync())
            source.assert_called_once_with(self.home / "git", {"releases": {"7.0.21.1": {}}}, "console")

            source.reset_mock()
            git.side_effect = ["", self.report["commit"], index]
            self.output.side_effect = [b'["console"]', b'{}']
            self.assertFalse(self.sync())
            state = self.read()
            self.assertEqual((state["state"], state["stage"], state["reason"]),
                             ("failed", "fetch_sources", "invalid"))
            self.assertEqual(state["last_success_commit"], self.report["commit"])

            git.side_effect = ["", self.report["commit"]]
            self.output.side_effect = [b'[]', json.dumps(self.report).encode()]
            self.assertTrue(self.sync())
            source.assert_not_called()

    def test_online_source_attempt_is_independent_of_knowledge_failure(self):
        self.fetch.side_effect = job.fetch_nsag.FetchError("connect_timeout")
        def command(cmd, **kwargs):
            if "-pull-configured-sources" in cmd:
                self.assertEqual(cmd[cmd.index("-source-hosts")+1], "git.test")
                return b'[{"product_id":"nsag","ref":"nsag","status":"ready"}]'
            return self.command(cmd, **kwargs)
        self.output.side_effect = command
        self.assertFalse(job.run(self.home, "1", "test", self.kb, "git.test"))
        self.assertEqual(self.read()["reason"], "connect_timeout")
        online = json.loads((self.status.parent / "online-sources.json").read_text())
        self.assertEqual(online["state"], "ready")
        self.assertEqual(online["repositories"][0]["ref"], "nsag")

    def test_no_change_then_new_commit(self):
        for changed, sha in [(False, "a" * 40), (True, "b" * 40)]:
            self.fetch.return_value = self.report["commit"] = sha
            self.report["publication_changed"] = changed
            self.assertTrue(self.sync())
            state = self.read()
            self.assertEqual(state["state"], "ready")
            self.assertEqual(state["product_id"], "nsag")
            self.assertEqual(state["last_success_commit"], sha)
            self.assertLessEqual(state["attempted_at"], state["last_success_at"])
            self.assertNotIn("reason", state)
            self.assertNotIn("stage", state)
        self.assertEqual(self.status.stat().st_mode & 0o077, 0)
        self.assertEqual(self.status.parent.stat().st_mode & 0o077, 0)
        self.assertFalse((self.home / "state/snapshots").exists())

    def test_preserve_success_after_failures_at_each_stage(self):
        self.assertTrue(self.sync())
        good = self.read()
        self.now.return_value = "2026-12-19T09:00:00+08:00"

        def sources(root, modules, on_sources, select_versions):
            self.assertEqual(self.read()["stage"], "fetch_knowledge")
            on_sources()
            self.assertEqual(self.read()["stage"], "fetch_sources")
            raise job.fetch_nsag.FetchError("permission")

        def failed(stage, reason):
            self.assertFalse(self.sync())
            state = self.read()
            self.assertEqual((state["state"], state["stage"], state["reason"]), ("failed", stage, reason))
            self.assertEqual(state["attempted_at"], self.now.return_value)
            for key in ("last_success_commit", "last_success_at"):
                self.assertEqual(state[key], good[key])

        self.fetch.side_effect = job.fetch_nsag.FetchError("connect_timeout")
        failed("fetch_knowledge", "connect_timeout")
        self.fetch.side_effect = sources
        failed("fetch_sources", "permission")
        self.fetch.side_effect = None
        self.fetch.return_value = "b" * 40
        self.output.side_effect = [b'[]', subprocess.CalledProcessError(1, "private detail")]
        failed("publish_full", "failed")
        cmd = self.output.call_args.args[0]
        self.assertEqual(cmd[cmd.index("-expected-commit") + 1], "b" * 40)
        self.output.side_effect = subprocess.TimeoutExpired("private detail", 30)
        failed("list_source_modules", "process_timeout")
        self.assertNotIn("private", self.status.read_text() + self.err.getvalue())

    def test_no_success_from_partial_or_unrelated_report(self):
        for fields in ({"kb_id": "wrong"}, {"commit": "b" * 40}, {"published_git_documents": 0},
                       {"publication_changed": None}, {"git_references": -1}):
            with self.subTest(fields=fields), patch.dict(self.report, fields):
                self.assertFalse(self.sync())
                self.assertEqual(self.read()["reason"], "invalid")
                self.assertNotIn("last_success_at", self.read())

    def test_invalid_history_cannot_restore_a_success_on_failure(self):
        self.assertTrue(self.sync())
        good = self.read()
        self.now.return_value = "2026-12-19T10:00:00+08:00"
        self.fetch.side_effect = job.fetch_nsag.FetchError("connect_timeout")
        for updates in ({"attempted_at": "2026-12-19T09:00:00+08:00"},
                        {"attempted_at": "2026-12-19T07:00:00"}, {"attempted_at": None},
                        {"stage": "publish_full"}, {"reason": "failed"},
                        {"state": "started"}, {"state": "started", "stage": "fetch_sources", "reason": "failed"},
                        {"state": "failed", "stage": "publish_full", "reason": "unexpected"},
                        {"state": "failed", "stage": "fetch_knowledge", "reason": "permission",
                         "attempted_at": "2026-12-19T07:00:00+08:00"}):
            with self.subTest(updates=updates):
                self.status.write_text(json.dumps({**good, **updates}))
                self.assertFalse(self.sync())
                self.assertEqual(self.read()["reason"], "connect_timeout")
                self.assertNotIn("last_success_commit", self.read())
                self.assertNotIn("last_success_at", self.read())

    def test_no_success_inherited_from_previous_binding(self):
        self.assertTrue(self.sync())
        self.output.side_effect = subprocess.TimeoutExpired("list", 30)
        self.assertFalse(self.sync("other"))
        self.assertNotIn("last_success_at", self.read())
        self.assertNotIn("last_success_commit", self.read())

    def test_first_failure_does_not_claim_a_preexisting_local_publication(self):
        self.fetch.side_effect = job.fetch_nsag.FetchError("private detail")
        self.assertFalse(self.sync())
        self.assertEqual(self.read()["reason"], "failed")
        self.assertNotIn("last_success_commit", self.read())
        self.assertNotIn("private", self.status.read_text() + self.err.getvalue())
        self.output.assert_called_once()

    def test_reject_status_link_without_reading_or_overwriting_target(self):
        self.status.parent.mkdir(mode=0o700)
        target = self.home / "independent.json"
        target.write_text("{}")
        self.status.symlink_to(target)
        with self.assertRaises(ValueError):
            self.sync()
        self.fetch.assert_not_called()
        self.assertEqual(target.read_text(), "{}")

    def test_bad_previous_record_does_not_block_a_new_attempt(self):
        self.assertTrue(self.sync())
        old = self.read()
        del old["last_success_commit"]
        for raw in ("{", "[]", json.dumps(old), json.dumps({**old, "last_success_commit": "bad"}),
                    json.dumps({**old, "last_success_commit": "a" * 40, "last_success_at": "invalid"})):
            with self.subTest(raw=raw):
                self.status.write_text(raw)
                self.fetch.side_effect = job.fetch_nsag.FetchError("connect_timeout")
                self.assertFalse(self.sync())
                self.assertEqual(self.read()["reason"], "connect_timeout")
                self.assertNotIn("last_success_at", self.read())
                self.fetch.side_effect = None
                self.assertTrue(self.sync())
                self.assertEqual(self.read()["state"], "ready")
