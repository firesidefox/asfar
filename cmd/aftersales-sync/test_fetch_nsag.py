from contextlib import ExitStack
import io
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

import fetch_nsag as sync


class FetchTransportTest(unittest.TestCase):
    timeout = b"ssh: connect to host git.koal.com port 22: Operation timed out\r\n"

    def setUp(self):
        mocks = ExitStack()
        self.addCleanup(mocks.close)
        self.output = mocks.enter_context(patch.object(sync.subprocess, "check_output"))
        self.log = mocks.enter_context(patch("sys.stderr", new_callable=io.StringIO))

    def failure(self, stderr):
        return subprocess.CalledProcessError(128, ["git", "private-test-path"], stderr=stderr)

    def test_connect_timeout_retries_identical_fetch_once(self):
        self.output.side_effect = [self.failure(self.timeout), b"ok\n"]
        self.assertEqual(sync.git(Path("knowledge.git"), "fetch", sync.KB), "ok")
        a, b = self.output.call_args_list
        self.assertEqual(a, b)
        self.assertEqual(a.kwargs["stderr"], subprocess.PIPE)
        self.assertRegex(self.log.getvalue(), r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d.*stage=fetch repo=knowledge attempt=1 reason=connect_timeout retry=1")

    def test_persistent_timeout_stops_without_leaking_command(self):
        self.output.side_effect = self.failure(self.timeout + b"private-test-path")
        with self.assertRaises(sync.FetchError) as e:
            sync.git(Path("sources/console.git"), "fetch", "--atomic", "private-test-path")
        self.assertEqual(self.output.call_count, 2)
        self.assertIn("repo=console attempt=2 reason=connect_timeout retry=0", self.log.getvalue())
        self.assertNotIn("private-test-path", self.log.getvalue() + str(e.exception))

    def test_other_failures_do_not_repeat_or_advance(self):
        for stderr, reason in (
            (b"Permission denied (publickey).", "permission"),
            (b"Host key verification failed.", "host_key"),
            (b"remote: Operation timed out", "git_error"),
            (b"fatal: ambiguous argument", "git_error"),
        ):
            with self.subTest(reason=reason):
                self.output.reset_mock()
                self.output.side_effect = self.failure(stderr)
                with self.assertRaises(sync.FetchError):
                    sync.git(Path("knowledge.git"), "fetch", sync.KB)
                self.output.assert_called_once()
                self.assertIn("reason=" + reason + " retry=0", self.log.getvalue())
        self.output.reset_mock()
        self.output.side_effect = self.failure(self.timeout)
        with self.assertRaises(subprocess.CalledProcessError):
            sync.git(Path("knowledge.git"), "show", "index")
        self.output.assert_called_once()

    def test_process_timeout_does_not_restart_a_transfer(self):
        self.output.side_effect = subprocess.TimeoutExpired("git", 1200)
        with self.assertRaises(sync.FetchError):
            sync.git(Path("knowledge.git"), "fetch", sync.KB)
        self.output.assert_called_once()
        self.assertIn("reason=process_timeout retry=0", self.log.getvalue())


def fixture():
    releases = {}
    for number in (1, 2, 3):
        version = f"7.0.21.{number}"
        releases[version] = {
            "product_ref": "refs/tags/" + version,
            "product_commit": str(number) * 40,
            "components": {
                "console": {
                    "status": "resolved",
                    "source_ref": f"refs/tags/NSAG-{number}",
                    "source_commit": str(number) * 40,
                }
            },
        }
    return {
        "deployment": {"source_remote": sync.HOST + sync.SOURCES["nsag"] + ".git"},
        "component_definitions": {
            "console": {"source_remote": sync.HOST + sync.SOURCES["console"] + ".git"}
        },
        "releases": releases,
    }


class FetchNSAGTest(unittest.TestCase):
    root = Path("test-mirror")

    def setUp(self):
        self.index = fixture()
        mocks = ExitStack()
        self.addCleanup(mocks.close)
        self.git = mocks.enter_context(patch.object(sync, "git"))
        self.prepare = mocks.enter_context(patch.object(sync, "prepare"))
        mocks.enter_context(patch("builtins.print"))
        mocks.enter_context(patch.object(sync.os, "umask"))
        mocks.enter_context(patch.dict(sync.os.environ))
        mocks.enter_context(patch.object(Path, "mkdir"))

    def test_default_fetch_only_updates_knowledge(self):
        with patch.object(sync, "sync_source") as source:
            sync.fetch(self.root, on_sources=lambda: self.fail("no source stage expected"))
            source.assert_not_called()
        self.prepare.assert_called_once_with(self.root / "knowledge.git")
        self.assertTrue(all(c.args[0] == self.root / "knowledge.git" for c in self.git.call_args_list))

    def test_fetch_only_selected_local_mirrors_once(self):
        self.git.side_effect = ["", "a" * 40, json.dumps(self.index)]
        transitions = []
        with patch.object(sync, "sync_source") as source:
            sha = sync.fetch(self.root, ["console", "console"],
                             on_sources=lambda: transitions.append(self.git.call_count))
            source.assert_called_once_with(self.root, self.index, "console")
        self.assertEqual(transitions, [2])
        self.assertEqual(sha, "a" * 40)

    def test_fetch_uses_only_selected_versions_before_validating_tags(self):
        # An out-of-scope release must not block in-scope publication.
        self.index["releases"]["7.0.21.3"]["components"]["console"]["source_ref"] = "bad"
        self.git.side_effect = ["", "a" * 40, json.dumps(self.index), "", ""]
        sync.fetch(self.root, ["console", "nsag"],
                   select_versions=lambda sha: {"console": ["7.0.21.2"], "nsag": []})
        repo = self.root / "sources" / "console.git"
        self.assertEqual([call.args[0] for call in self.prepare.call_args_list],
                         [self.root / "knowledge.git", repo])
        fetches = [call.args for call in self.git.call_args_list if call.args[0] == repo and call.args[1] == "fetch"]
        self.assertEqual(len(fetches), 1)
        self.assertEqual(fetches[0][-2:], (self.index["component_definitions"]["console"]["source_remote"],
                                           "refs/tags/NSAG-2:refs/tags/NSAG-2"))

    def test_invalid_selection_never_expands_to_unrestricted_fetch(self):
        with patch.object(sync, "sync_source") as source:
            for plan in (None, ["console"], {}, {"vpn": []}, {"console": None},
                         {"console": "7.0.21.1"}, {"console": ["7.0.99.1"]},
                         {"console": ["7.0.21.1", "7.0.21.1"]}, {"console": ["7.0.21.1"], "nsag": []}):
                with self.subTest(plan=plan):
                    self.git.side_effect = ["", "a" * 40, json.dumps(self.index)]
                    with self.assertRaises(ValueError):
                        sync.fetch(self.root, ["console"], select_versions=lambda sha: plan)
            source.assert_not_called()

    def test_in_scope_release_without_component_needs_no_remote(self):
        self.index["component_definitions"].pop("console")
        self.index["releases"]["7.0.21.1"]["components"].clear()
        self.git.side_effect = ["", "a" * 40, json.dumps(self.index)]
        sync.fetch(self.root, ["console"], select_versions=lambda sha: {"console": ["7.0.21.1"]})
        self.prepare.assert_called_once_with(self.root / "knowledge.git")

    def test_invalid_refs_and_commits_do_not_reach_git(self):
        component = self.index["releases"]["7.0.21.1"]["components"]["console"]
        for ref in ("HEAD", "refs/heads/main", "refs/tags/../main", "refs/tags/a..b",
                    "refs/tags/-force", "refs/tags/a:refs/tags/b", "refs/tags/a\n",
                    "refs/tags/a.lock", "refs/tags/a.", "refs/tags/a+b"):
            with self.subTest(ref=ref):
                component["source_ref"] = ref
                with self.assertRaises(ValueError):
                    sync.sync_source(self.root, self.index, "console")
        for sha in ("", "a" * 39, "a" * 41, "z" * 40):
            with self.subTest(sha=sha):
                self.index["releases"]["7.0.21.1"]["product_commit"] = sha
                with self.assertRaises(ValueError):
                    sync.sync_source(self.root, self.index, "nsag")
        self.prepare.assert_not_called()
        self.git.assert_not_called()

    def test_shared_tag_must_pin_one_commit(self):
        second = self.index["releases"]["7.0.21.2"]["components"]["console"]
        second["source_ref"] = "refs/tags/NSAG-1"
        with self.assertRaises(ValueError):
            sync.sync_source(self.root, self.index, "console")
        self.git.assert_not_called()
        second["source_commit"] = "1" * 40
        self.assertEqual(sync.pins(self.index, "console"), {
            "refs/tags/NSAG-1": "1" * 40, "refs/tags/NSAG-3": "3" * 40,
        })

    def test_absent_component_and_mismatched_deployment(self):
        release = self.index["releases"]["7.0.21.1"]
        release["components"].clear()
        self.assertNotIn("refs/tags/NSAG-1", sync.pins(self.index, "console"))
        release["product_ref"] = "refs/tags/7.0.21.7"
        with self.assertRaises(ValueError):
            sync.pins(self.index, "nsag")

    def test_rejects_substituted_host_or_repository(self):
        for module, metadata in (
            ("nsag", self.index["deployment"]),
            ("console", self.index["component_definitions"]["console"]),
        ):
            for url in ("git@example.invalid:other.git", sync.HOST + sync.SOURCES["vpn"] + ".git",
                        "file:///tmp/source.git", "--upload-pack=other"):
                with self.subTest(module=module, url=url):
                    metadata["source_remote"] = url
                    with self.assertRaises(ValueError):
                        sync.sync_source(self.root, self.index, module)
        self.prepare.assert_not_called()
        self.git.assert_not_called()

    def test_incremental_sync_fetches_only_missing_tags_without_force(self):
        self.git.return_value = "refs/tags/NSAG-2\nrefs/tags/unrelated"
        sync.sync_source(self.root, self.index, "console")
        repo = self.root / "sources" / "console.git"
        self.prepare.assert_called_once_with(repo)
        fetches = [call.args for call in self.git.call_args_list if call.args[1] == "fetch"]
        self.assertEqual(len(fetches), 1)
        args = fetches[0]
        self.assertEqual(args[0], repo)
        self.assertIn("--atomic", args)
        self.assertIn("--no-tags", args)
        self.assertNotIn("--force", args)
        self.assertEqual(args[-3:], (
            self.index["component_definitions"]["console"]["source_remote"],
            "refs/tags/NSAG-1:refs/tags/NSAG-1", "refs/tags/NSAG-3:refs/tags/NSAG-3",
        ))

    def test_no_fetch_for_present_or_unconfirmed_tags(self):
        for number, status in ((2, "unresolved"), (3, "absent_from_manifest")):
            self.index["releases"][f"7.0.21.{number}"]["components"]["console"] = {"status": status}
        self.git.return_value = "refs/tags/NSAG-1"
        sync.sync_source(self.root, self.index, "console")
        self.assertTrue(self.git.called)
        self.assertFalse(any(call.args[1] == "fetch" for call in self.git.call_args_list))


if __name__ == "__main__":
    unittest.main()
