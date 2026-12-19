from datetime import date
import fcntl
import hashlib
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import fetch_client
import refresh_snapshots as refresh


class RefreshTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory(prefix=date.today().strftime("tmp-%Y%m%d-refresh-"))
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.target = self.root / "snapshots"
        self.vm = "fixture@vm.invalid"
        self.client = self.root / "client-sources"
        self.gateway = self.root / "gateway-sources"
        for directory, name in [(self.client, "SSLProxy"), (self.gateway, "apisix")]:
            directory.mkdir()
            (directory / "manifest.json").write_text(json.dumps({name: "f" * 40}))
        self.generation = 1
        self.verify = self.enterContext(patch.object(refresh.mirrors, "verify"))
        self.fetch = self.enterContext(patch.object(refresh, "fetch", side_effect=self.fixture))
        self.enterContext(patch("subprocess.run", side_effect=AssertionError("no network")))

    def fixture(self, source, vm, stage):
        self.assertEqual(vm, self.vm)
        if source == "client":
            rows = [json.dumps([str(i) * 24, "sslclient", kind, kind, str(self.generation)])
                    for i, kind in enumerate(("catalog", "support", "card", "history"))]
            fetch_client.install("\n".join(rows), stage / "knowledge.sqlite")
        else:
            rows = [{"id": self.generation, "role": "support", "project": 2},
                    {"id": self.generation, "version": "7.0.29.2-patch005", "kind": "fix"}]
            raw = json.dumps(rows, separators=(",", ":"))
            digest = hashlib.sha256(raw.encode()).hexdigest()
            path = stage / "nsag-redmine.json"
            path.write_text('{"sha256":"' + digest + '","rows":' + raw + '}\n')
            path.chmod(0o600)

    def run_refresh(self):
        return refresh.run(self.target, self.vm, self.client, self.gateway)

    def ack(self, version):
        return refresh.run(self.target, client_sources=self.client, gateway_sources=self.gateway,
                           ack_loaded=version)

    def test_refresh_and_ack_only_configured_sources(self):
        for client in (None, self.client):
            for gateway in (None, self.gateway):
                with self.subTest(client=client, gateway=gateway):
                    root = self.root / f"snapshots-{int(bool(client))}-{int(bool(gateway))}"
                    self.verify.reset_mock()
                    state = refresh.run(root, self.vm, client, gateway)
                    expected = {"client", "scope"}
                    gaps = set()
                    if client:
                        expected.add("client_sources")
                        gaps.update(refresh.mirrors.CLIENTS.keys() - {"SSLProxy"})
                    if gateway:
                        expected.add("gateway_sources")
                        gaps.update(refresh.mirrors.GATEWAY.keys() - {"apisix"})
                    self.assertEqual(set(state["versions"]), expected)
                    self.assertEqual(state["version"], refresh.digest(state["versions"]))
                    self.assertEqual(set(state["source_gaps"]), gaps)
                    self.assertEqual(self.verify.call_count, len(expected) - 2)
                    self.assertTrue(state["needs_reload"])
                    loaded = refresh.run(root, client_sources=client, gateway_sources=gateway,
                                         ack_loaded=state["version"])
                    self.assertFalse(loaded["needs_reload"])
                    self.assertFalse(refresh.run(root, self.vm, client, gateway)["needs_reload"])

    def test_refresh_can_add_but_not_silently_remove_mounted_sources(self):
        pair = refresh.run(self.target, self.vm)
        refresh.run(self.target, ack_loaded=pair["version"])
        one = refresh.run(self.target, self.vm, self.client)
        self.assertTrue(one["needs_reload"])
        with self.assertRaises(ValueError):
            refresh.run(self.target, self.vm, gateway_sources=self.gateway)
        both = self.run_refresh()
        self.assertNotEqual(both["version"], one["version"])
        self.fetch.reset_mock()
        for client, gateway in [(None, None), (None, self.gateway), (self.client, None)]:
            with self.assertRaises(ValueError):
                refresh.run(self.target, self.vm, client, gateway)
            self.assertEqual(refresh.run(self.target), both)
        self.fetch.assert_not_called()

    def test_refresh_rejects_invalid_previous_versions_before_export(self):
        first = self.run_refresh()
        self.fetch.reset_mock()
        for updates in ({"unrelated": "a" * 64}, {"client_sources": "bad"}, {"scope": None}, {}):
            with self.subTest(updates=updates):
                versions = {**first["versions"], **updates}
                version = refresh.digest(versions) if updates else "e" * 64
                state = refresh.save(self.target, {**first, "versions": versions, "version": version})
                with self.assertRaises(ValueError):
                    self.run_refresh()
                self.assertEqual(refresh.run(self.target), state)
        self.fetch.assert_not_called()

    def test_explicit_missing_source_is_not_treated_as_unconfigured(self):
        first = refresh.run(self.target, self.vm)
        for key in ("client_sources", "gateway_sources"):
            with self.subTest(key=key):
                state = refresh.run(self.target, self.vm, **{key: self.root / "missing"})
                self.assertEqual(state["error_source"], key)
                self.assertEqual(state["version"], first["version"])
                with self.assertRaises(ValueError):
                    refresh.run(self.target, self.vm, **{key: Path("relative")})

    def test_publish_and_acknowledge_only_exact_loaded_revision(self):
        first = self.run_refresh()
        self.assertTrue(first["needs_reload"])
        self.assertFalse(first["error_source"])
        self.assertTrue(first["source_gaps"])
        active = self.target / "current"
        initial = active.lstat().st_ino
        self.assertTrue((active / "knowledge.sqlite").is_file())
        self.assertTrue((active / "nsag-redmine.json").is_file())
        self.assertEqual(self.run_refresh()["version"], first["version"])
        self.assertEqual(active.lstat().st_ino, initial)
        self.assertTrue(refresh.run(self.target)["needs_reload"])
        loaded = self.ack(first["version"])
        self.assertFalse(loaded["needs_reload"])
        self.assertFalse(self.run_refresh()["needs_reload"])
        self.generation = 2
        new = self.run_refresh()
        self.assertNotEqual(new["version"], first["version"])
        self.assertTrue(new["needs_reload"])
        with self.assertRaises(ValueError):
            self.ack(first["version"])
        self.assertTrue(refresh.run(self.target)["needs_reload"])

    def test_ack_rechecks_each_manifest_before_recording_a_reload(self):
        first = self.run_refresh()
        self.fetch.reset_mock()
        for directory, name in [(self.client, "SSLProxy"), (self.gateway, "apisix")]:
            manifest = directory / "manifest.json"
            original = manifest.read_bytes()
            for change in ("changed", "missing", "invalid"):
                with self.subTest(source=name, change=change):
                    if change == "missing":
                        manifest.unlink()
                    else:
                        sha = "e" * 40 if change == "changed" else "short"
                        manifest.write_text(json.dumps({name: sha}))
                    with self.assertRaises(ValueError):
                        self.ack(first["version"])
                    self.assertEqual(refresh.run(self.target), first)
                manifest.write_bytes(original)
        self.assertFalse(self.ack(first["version"])["needs_reload"])
        self.fetch.assert_not_called()

    def test_ack_rejects_omitted_or_unsafe_mounted_sources(self):
        first = self.run_refresh()
        for client, gateway in [(None, None), (None, self.gateway), (self.client, None),
                                (self.client, Path("relative")), (self.gateway, self.client)]:
            with self.subTest(client=client, gateway=gateway):
                with self.assertRaises(ValueError):
                    refresh.run(self.target, client_sources=client, gateway_sources=gateway,
                                ack_loaded=first["version"])
                self.assertEqual(refresh.run(self.target), first)

    def test_ack_rechecks_pinned_repositories_even_if_the_manifest_is_unchanged(self):
        first = self.run_refresh()
        for missing in (self.client, self.gateway):
            with self.subTest(missing=missing):
                def unavailable(repo, sha):
                    if repo.parent == missing:
                        raise ValueError("missing pinned repository")

                self.verify.side_effect = unavailable
                with self.assertRaises(ValueError):
                    self.ack(first["version"])
                self.assertEqual(refresh.run(self.target), first)

    def test_ack_requires_exactly_the_sources_in_the_published_version(self):
        first = self.run_refresh()
        for client, gateway in [(None, None), (None, self.gateway), (self.client, None)]:
            with self.subTest(client=client, gateway=gateway):
                versions = first["versions"].copy()
                if client is None:
                    del versions["client_sources"]
                if gateway is None:
                    del versions["gateway_sources"]
                version = refresh.digest(versions)
                refresh.save(self.target, {**first, "versions": versions, "version": version})
                with self.assertRaises(ValueError):
                    self.ack(version)
                loaded = refresh.run(self.target, client_sources=client, gateway_sources=gateway,
                                     ack_loaded=version)
                self.assertFalse(loaded["needs_reload"])

    def test_ack_rejects_bad_digest_even_with_matching_aggregate(self):
        first = self.run_refresh()
        for source in ("client_sources", "gateway_sources"):
            for bad in (None, "", "0" * 64):
                with self.subTest(source=source, bad=bad):
                    versions = {**first["versions"], source: bad}
                    version = refresh.digest(versions)
                    state = refresh.save(self.target, {**first, "versions": versions, "version": version})
                    with self.assertRaises(ValueError):
                        self.ack(version)
                    self.assertEqual(refresh.run(self.target), state)

    def test_retain_the_previous_pair_on_either_export_failure(self):
        initial = self.run_refresh()
        active = self.target / "current"
        previous = active.resolve()
        self.generation = 2
        for failed in ("client", "scope"):
            with self.subTest(failed=failed):
                def fail(source, vm, stage):
                    if source == failed:
                        raise OSError("do not reveal fixture detail")
                    self.fixture(source, vm, stage)

                self.fetch.side_effect = fail
                state = self.run_refresh()
                self.assertEqual(state["error_source"], failed)
                self.assertEqual(state["last_success_at"], initial["last_success_at"])
                self.assertEqual(state["version"], initial["version"])
                self.assertEqual(active.resolve(), previous)
                self.assertFalse(list(self.target.glob("tmp-*")))
                record = (self.target / "status.json").read_text()
                for value in [self.vm, "fixture detail", str(self.root)]:
                    self.assertNotIn(value, record)

    def test_half_written_scope_and_damaged_mirrors_are_not_published(self):
        previous = self.run_refresh()["version"]
        self.generation = 2

        def corrupt(source, vm, stage):
            self.fixture(source, vm, stage)
            if source == "scope":
                (stage / "nsag-redmine.json").write_text('{"rows":[]}')

        self.fetch.side_effect = corrupt
        state = self.run_refresh()
        self.assertEqual(state["version"], previous)
        self.assertEqual(state["error_source"], "scope")
        self.fetch.side_effect = self.fixture
        self.verify.side_effect = ValueError("fixture mirror offline")
        state = self.run_refresh()
        self.assertEqual(state["version"], previous)
        self.assertEqual(state["error_source"], "client_sources")
        self.assertIn("SSLProxy", state["source_gaps"])

    def test_only_local_inventory_changes_require_reload_without_replacing_data(self):
        first = self.run_refresh()
        self.ack(first["version"])
        active = (self.target / "current").lstat().st_ino
        (self.gateway / "manifest.json").write_text(json.dumps({"apisix": "e" * 40}))
        updated = self.run_refresh()
        self.assertTrue(updated["needs_reload"])
        self.assertNotEqual(first["versions"]["gateway_sources"], updated["versions"]["gateway_sources"])
        self.assertEqual(first["versions"]["client"], updated["versions"]["client"])
        self.assertEqual(active, (self.target / "current").lstat().st_ino)

    def test_concurrent_or_unsafe_runs_stop_before_export(self):
        self.target.mkdir(mode=0o700)
        fd = os.open(self.target, os.O_RDONLY | os.O_DIRECTORY)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaises(BlockingIOError):
                self.run_refresh()
        finally:
            os.close(fd)
        with self.assertRaises(ValueError):
            refresh.run(Path("relative"), self.vm, self.client, self.gateway)
        with self.assertRaises(ValueError):
            refresh.run(self.target, self.vm, Path("relative"), self.gateway)
        with self.assertRaises(ValueError):
            refresh.run(self.target, "-oSomething", self.client, self.gateway)
        self.fetch.assert_not_called()

    def test_status_write_failure_restores_previous_generation(self):
        previous = self.run_refresh()
        active = self.target / "current"
        old = active.resolve()
        self.generation = 2
        save = refresh.save

        def fail_once(directory, state):
            if state.get("error_source") == "":
                raise OSError("fixture disk failure")
            return save(directory, state)

        with patch.object(refresh, "save", side_effect=fail_once):
            state = self.run_refresh()
        self.assertEqual(state["error_source"], "storage")
        self.assertEqual(state["version"], previous["version"])
        self.assertEqual(active.resolve(), old)
        self.assertFalse(list(self.target.glob("tmp-*")))

    def test_missing_current_is_not_a_loaded_generation(self):
        state = self.run_refresh()
        (self.target / "current").unlink()
        with self.assertRaises(ValueError):
            self.ack(state["version"])
