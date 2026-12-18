import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import fetch_client_sources as sources


class ClientSourcesTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory(prefix="tmp-20261218-client-source-test-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.pins = self.root / "pins.json"
        self.sha = "a" * 40
        self.pins.write_text(json.dumps({"SSLProxy": self.sha}))

    def test_uses_only_fixed_project_and_commit_then_reuses_immutable_snapshot(self):
        with patch.object(sources, "git", return_value=self.sha) as git:
            sources.sync(self.root, self.pins)
            calls = [x.args for x in git.call_args_list if x.args[1] == "fetch"]
            self.assertEqual(len(calls), 1)
            self.assertIn("git@git.koal.com:gw-windows/SSLProxy.git", calls[0])
            self.assertIn(self.sha + ":refs/heads/snapshot", calls[0])
            self.assertIn("--depth=1", calls[0])
            git.reset_mock()
            sources.sync(self.root, self.pins)
            self.assertFalse(any(x.args[1] == "fetch" for x in git.call_args_list))
            self.assertTrue(any(x.args[1] == "fsck" and "--connectivity-only" in x.args for x in git.call_args_list))
        self.assertEqual((self.root / "manifest.json").read_text().strip(), '{"SSLProxy":"' + self.sha + '"}')

    def test_rejects_bad_pins_before_fetch(self):
        with patch.object(sources, "git") as git:
            for data in [{}, {"../../git": self.sha}, {"SSLProxy": "main"}, {"SSLProxy": "-" * 40},
                         {"SSLProxy": self.sha, "fake": self.sha}]:
                self.pins.write_text(json.dumps(data))
                with self.assertRaises(ValueError):
                    sources.sync(self.root, self.pins)
            git.assert_not_called()

    def test_offline_check_rejects_symlinks_and_wrong_snapshot(self):
        manifest = self.root / "manifest.json"
        manifest.write_text(self.pins.read_text())
        mirror = self.root / ("SSLProxy-" + self.sha + ".git")
        mirror.symlink_to(self.root)
        with patch.object(sources, "git") as git:
            with self.assertRaises(ValueError):
                sources.sync(self.root)
            git.assert_not_called()
            mirror.unlink()
            mirror.mkdir()
            git.return_value = "b" * 40
            with self.assertRaises(ValueError):
                sources.sync(self.root, self.pins)
        self.assertEqual(manifest.read_text(), self.pins.read_text())
        self.assertFalse(any(x.args[1] == "fetch" for x in git.call_args_list))

    def test_incremental_batch_preserves_existing_and_checks_project_visibility(self):
        with patch.object(sources, "git", return_value=self.sha):
            sources.sync(self.root, self.pins)
            self.pins.write_text(json.dumps({"SSLProxy": "b" * 40, "sslclient": self.sha}))
            sources.sync(self.root, self.pins, only=["sslclient"])
            current = json.loads((self.root / "manifest.json").read_text())
            self.assertEqual(current, {"SSLProxy": self.sha, "sslclient": self.sha})
        denied = subprocess.CalledProcessError(128, ["git"], stderr="not found or you don't have permission")
        with patch.object(sources, "git", side_effect=denied):
            self.assertEqual("not_found_or_denied", sources.probe(self.root, "SSLProxy", self.sha))
        with patch.object(sources, "git", return_value="b" * 40 + "\trefs/heads/main"):
            self.assertEqual("not_at_advertised_tip", sources.probe(self.root, "SSLProxy", self.sha))

    def test_auxiliary_gateway_mirrors_are_separate_from_clients(self):
        with patch.object(sources, "git", return_value=self.sha) as git:
            with self.assertRaises(ValueError):
                sources.sync(self.root, self.pins, gateway=True)
            self.pins.write_text(json.dumps({"pasovat": self.sha}))
            with self.assertRaises(ValueError):
                sources.sync(self.root, self.pins)
            sources.sync(self.root, self.pins, gateway=True)
            calls = [x.args for x in git.call_args_list if x.args[1] == "fetch"]
            self.assertEqual(len(calls), 1)
            self.assertIn("git@git.koal.com:gw-client/seaworth/pasovat.git", calls[0])
            self.pins.write_text(json.dumps({"SSLProxy": self.sha}))
            with self.assertRaises(ValueError):
                sources.sync(self.root, self.pins)

    def test_batch_never_fetches_an_unselected_missing_mirror(self):
        manifest = self.root / "manifest.json"
        manifest.write_text(self.pins.read_text())
        self.pins.write_text(json.dumps({"sslclient": self.sha}))
        with patch.object(sources, "git", return_value=self.sha) as git:
            with self.assertRaises(ValueError):
                sources.sync(self.root, self.pins, only=["sslclient"])
            fetches = [x.args for x in git.call_args_list if x.args[1] == "fetch"]
            self.assertEqual(len(fetches), 1)
            self.assertIn("git@git.koal.com:gw-windows/sslclient.git", fetches[0])
            self.assertEqual(json.loads(manifest.read_text()), {"SSLProxy": self.sha})
