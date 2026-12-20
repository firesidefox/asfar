import contextlib
import hashlib
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import replay


class ReplayTest(unittest.TestCase):
    @patch("replay.subprocess.run")
    def test_minimax_only_runs_explicit_text_selections(self, run):
        with tempfile.TemporaryDirectory(prefix="tmp-20261219-nsag-minimax-") as tmp:
            live = ["--live-minimax", tmp]
            out = ["--out", str(Path(tmp) / "tmp-20261219-minimax.jsonl")]
            text = ["--selector", "SYN-20261218-HOST-LIVE-001"]
            for bad in (text, text + out + ["--live-deepseek", tmp], text + out + ["--live-ollama", tmp],
                        text + out + ["--ollama-port", "11435"], text + out + ["--direct-images"],
                        ["--suite", "baseline", "--selector", "VISION-20261209-03", *out]):
                with self.subTest(bad=bad), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    replay.main([*live, *bad])
            run.assert_not_called()
            replay.main([*live, *text, *out])
            run.assert_called_once()
            cmd = run.call_args.args[0]
            self.assertEqual(cmd[cmd.index("-nsag-live-minimax") + 1], str(Path(tmp).resolve()))
            self.assertNotIn("-nsag-live-deepseek", cmd)
            self.assertNotIn("-nsag-live-ollama", cmd)
            self.assertNotIn("-nsag-ollama-port", cmd)

    @patch("replay.subprocess.run")
    def test_local_ollama_requires_explicit_selection_and_excludes_remote(self, run):
        args = ["--selector", "SYN-20261218-HOST-LIVE-001"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261219-nsag-ollama-") as tmp:
            out = Path(tmp) / "tmp-20261219-ollama.jsonl"
            local = ["--live-ollama", tmp]
            remote = ["--live-deepseek", tmp]
            for invalid in (local + remote, ["--ollama-port", "11435"], remote + ["--ollama-port", "11435"],
                            *(local + ["--ollama-port", v] for v in ("0", "65536", "http://example.org"))):
                with self.subTest(invalid=invalid), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    replay.main([*args, *invalid, "--out", str(out)])
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main([*args, *local])
            run.assert_not_called()
            for options, port in (([], "11434"), (["--ollama-port", "11435"], "11435")):
                replay.main([*args, *local, *options, "--out", str(out)])
                cmd = run.call_args.args[0]
                self.assertNotIn("-nsag-live-deepseek", cmd)
                self.assertEqual(cmd[cmd.index("-nsag-live-ollama") + 1], str(Path(tmp).resolve()))
                self.assertEqual(cmd[cmd.index("-nsag-ollama-port") + 1], port)
                self.assertEqual(cmd[cmd.index("-nsag-out") + 1], str(out.absolute()))

    @patch("replay.subprocess.run")
    def test_link_manifest_is_explicit_and_separate_from_turns(self, run):
        args = ["--suite", "baseline", "--selector", "LINK-CASE-038"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-links-") as tmp:
            manifest = Path(tmp) / "tmp-20261218-published-links.json"
            live = [*args, "--live-deepseek", tmp, "--out", str(Path(tmp) / "tmp-20261218-results.jsonl")]
            flags = ["--published-links", str(manifest)]
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main([*live, *flags])
            manifest.write_text('[{"url":"https://docs.example.org/guide"}]')
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main([*args, *flags])
            run.assert_not_called()
            replay.main(live)
            self.assertNotIn("-nsag-published-links", run.call_args.args[0])

            def check(cmd, **kwargs):
                self.assertEqual(cmd[cmd.index("-nsag-published-links") + 1], str(manifest.resolve()))
                payload = Path(cmd[cmd.index("-nsag-input") + 1]).read_bytes()
                expected, _ = replay.registry.inputs(replay.registry.select(["baseline"], ["LINK-CASE-038"]))
                self.assertEqual(payload, expected)

            run.side_effect = check
            replay.main([*live, *flags])
            self.assertEqual(run.call_count, 2)

    @patch("replay.subprocess.run")
    def test_selected_baseline_keeps_whole_cases_and_original_fingerprints(self, run):
        ids = ["LINK-CASE-038", "SKILL-CASE-001", "NEW-MGMT-PROXY-CLARIFY-001",
               "FB-20261206-APISIX-KONG-VERSION-BOUNDARY-001"]
        expected, _ = replay.registry.inputs(replay.registry.select(["baseline"], ids))

        def check(cmd, **kwargs):
            data = Path(cmd[cmd.index("-nsag-input") + 1]).read_bytes()
            self.assertEqual(data, expected)
            self.assertEqual(cmd[cmd.index("-nsag-baseline-sha256") + 1], hashlib.sha256(data).hexdigest())
            rows = list(map(json.loads, data.splitlines()))
            self.assertEqual(len(rows), 6)
            self.assertEqual([r["turn_index"] for r in rows if r["case_id"] == "SKILL-CASE-001"], [1, 2, 3])
            for row in rows:
                self.assertEqual(set(row), {"suite", "case_id", "turn_index", "turn_id",
                                             "input_fingerprint", "user", "images"})
                self.assertFalse(row["images"])

        run.side_effect = check
        args = ["--suite", "baseline"]
        for case_id in ids:
            args.extend(["--selector", case_id])
        replay.main(args)
        run.assert_not_called()
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-baseline-") as tmp:
            replay.main([*args, "--live-deepseek", tmp, "--out", str(Path(tmp) / "tmp-20261218-reply.jsonl")])
        run.assert_called_once()

    @patch("replay.subprocess.run")
    def test_rejects_bulk_mixed_duplicate_or_visual_baseline(self, run):
        ids = [case["id"] for _, case in replay.registry.select(["baseline"], None)][:11]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-baseline-") as tmp:
            for selection in ([], ["--suite", "synthetic-regression", "--selector", "LINK-CASE-038"],
                              ["--selector", "VISION-20261209-03"],
                              ["--selector", "LINK-CASE-038", "--selector", "LINK-CASE-038"],
                              [v for name in ids for v in ("--selector", name)]):
                with self.subTest(selection=selection), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    replay.main(["--suite", "baseline", *selection, "--live-deepseek", tmp,
                                 "--out", str(Path(tmp) / "tmp-20261218-reply.jsonl")])
        run.assert_not_called()

    @patch("replay.subprocess.run")
    def test_default_is_offline_and_never_includes_baseline(self, run):
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            replay.main(["--suite", "field-regression", "--suite", "synthetic-regression"])
        self.assertIn("50 题，126 轮", stdout.getvalue())
        for args in ([], ["--suite", "baseline"], ["--selector", "unknown"],
                     ["--suite", "field-regression", "--out", "unused"],
                     ["--suite", "field-regression", "--live-deepseek", "unused"]):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main(args)
        run.assert_not_called()

    @patch("replay.subprocess.run")
    def test_live_runner_receives_only_selected_turns(self, run):
        def check(cmd, **kwargs):
            path = Path(cmd[cmd.index("-nsag-input") + 1])
            rows = [json.loads(line) for line in path.read_text().splitlines()]
            self.assertEqual([r["turn_index"] for r in rows], [1, 2, 3, 4])
            for row in rows:
                self.assertEqual(set(row), {"suite", "case_id", "turn_index", "turn_id",
                                             "input_fingerprint", "user", "images"})
            self.assertEqual(path.stat().st_mode & 0o077, 0)
            self.assertTrue(kwargs["check"])

        run.side_effect = check
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-replay-") as tmp:
            out = Path(tmp) / "tmp-20261218-response.jsonl"
            args = ["--selector", "SYN-20261218-HOST-LIVE-001", "--live-deepseek", tmp,
                    "--out", str(out)]
            replay.main(args)
            run.assert_called_once()
            out.touch()
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main(args)
            run.assert_called_once()
