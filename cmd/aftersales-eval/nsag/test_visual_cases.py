import contextlib
import hashlib
import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import registered_cases as registry
import replay
import visual_cases


class VisualCasesTest(unittest.TestCase):
    def command(self, *args):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            visual_cases.main(list(map(str, args)))
        return json.loads(output.getvalue())

    def test_inventory_counts_the_whole_baseline_without_exposing_inputs(self):
        report = self.command()
        self.assertEqual(set(report), {"cases", "totals"})
        self.assertEqual(report["totals"], {"cases": 16, "turns": 16, "images": 28})
        self.assertEqual(len(report["cases"]), 16)
        for row in report["cases"]:
            self.assertEqual(set(row), {"suite", "case_id", "images_per_turn"})
        self.assertEqual(sorted(sum(c["images_per_turn"]) for c in report["cases"]),
                         [1] * 6 + [2] * 8 + [3] * 2)

    def test_multi_turn_export_reuses_ordered_frozen_images_and_excludes_judging(self):
        suite = "synthetic-visual-regression"
        f12, ha = "SYN-20261220-VISUAL-F12-001", "SYN-20261220-VISUAL-HA-001"
        upload = "SYN-20261220-VISUAL-UPLOAD-001"
        bare = "SYN-20261220-VISUAL-BARE-001"
        report = self.command("--suite", suite)
        self.assertEqual(report["totals"], {"cases": 4, "turns": 9, "images": 5})
        self.assertEqual({c["case_id"]: c["images_per_turn"] for c in report["cases"]},
                         {f12: [1, 0], ha: [0, 2, 0], upload: [0, 1], bare: [1, 0]})
        baseline = registry.select(["baseline"], ["VISION-20261210-10", "VISION-20261210-08"])
        raw, originals = registry.inputs(baseline)
        digests = {r["case_id"]: r["images"] for r in map(json.loads, raw.splitlines())}
        with tempfile.TemporaryDirectory(prefix="tmp-20261220-nsag-visual-") as tmp:
            out = Path(tmp) / "tmp-20261220-visual-bundle"
            self.command("--suite", suite, "--selector", ha, "--selector", f12, "--selector", upload,
                         "--selector", bare, "--export", out)
            path = out / "inputs.jsonl"
            rows = registry.select([suite], None)
            registry.bundle(rows, path, verify=True)
            payload = path.read_text()
            turns = list(map(json.loads, payload.splitlines()))
            first = next(t for t in turns if t["case_id"] == bare)
            self.assertEqual(first["user"], "")
            self.assertNotIn("[仅发送图片]", payload)
            for case_id, images in [(f12, [digests["VISION-20261210-10"][:1], []]),
                                    (bare, [digests["VISION-20261210-10"][:1], []]),
                                    (upload, [[], digests["VISION-20261210-10"][:1]]),
                                    (ha, [[], digests["VISION-20261210-08"], []])]:
                case = [r for r in turns if r["case_id"] == case_id]
                self.assertEqual([t["images"] for t in case], images)
                self.assertEqual([t["turn_index"] for t in case], list(range(1, len(images) + 1)))
            for _, case in rows:
                for turn in case["turns"]:
                    self.assertNotIn(turn["expected"], payload)
            for item in (out / "inputs.jsonl.assets").iterdir():
                self.assertEqual(item.read_bytes(), originals[item.name])
            self.assertNotIn("VISION-", payload)
            self.assertNotIn("judge_context", payload)

    @patch("visual_cases.subprocess.run")
    def test_multi_turn_visual_requires_explicit_suite_and_whole_case(self, run):
        suite = ["--suite", "synthetic-visual-regression"]
        ha = ["--selector", "SYN-20261220-VISUAL-HA-001"]
        baseline = ["--selector", "VISION-20261210-08"]
        for args in (ha, [*suite, *baseline], [*suite, *ha, *baseline], [*suite, "--selector", "SYN-20261220-VISUAL"]):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*args)
        for args in (ha, [*suite, *ha]):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                replay.main(args)
        with tempfile.TemporaryDirectory(prefix="tmp-20261220-visual-") as tmp:
            live = ["--live-minimax", tmp, "--out", Path(tmp) / "tmp-20261220-visual.jsonl"]
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*suite, *live)
            run.assert_not_called()
            self.assertEqual(self.command(*suite, *ha, *live)["totals"], {"cases": 1, "turns": 3, "images": 2})
            run.assert_called_once()
            self.assertIn("-nsag-visual-sha256", run.call_args.args[0])
            self.assertNotIn("-nsag-direct-images", run.call_args.args[0])

    def test_export_requires_explicit_visual_ids_and_a_new_destination(self):
        text_id = next(c["id"] for _, c in registry.select(["baseline"], None)
                       if not any(t.get("images") for t in c["turns"]))
        chosen = ["--selector", "VISION-20261209-01"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-visual-") as tmp:
            path = Path(tmp) / "tmp-20261218-visual-bundle"
            for selection in [[], ["--selector", "unknown"], [*chosen, "--selector", text_id],
                              ["--selector", "FIELD-20261218-HA-PING-001"]]:
                with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    self.command(*selection, "--export", path)
                self.assertFalse(path.exists())
            link = Path(tmp) / "tmp-20261218-visual-link"
            link.symlink_to(path)
            for target in [tmp, link]:
                with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    self.command(*chosen, "--export", target)
            self.assertFalse(path.exists())

    def test_private_export_matches_original_order_and_image_bytes(self):
        ids = ["VISION-20261211-13", "VISION-20261209-02"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-visual-") as tmp:
            path = Path(tmp) / "tmp-20261218-visual-bundle"
            report = self.command("--selector", ids[0], "--selector", ids[1], "--export", path)
            self.assertEqual(report["totals"], {"cases": 2, "turns": 2, "images": 5})
            payload = path / "inputs.jsonl"
            assets = path / "inputs.jsonl.assets"
            rows = [json.loads(line) for line in payload.read_text().splitlines()]
            self.assertEqual([r["case_id"] for r in rows], ids[::-1])
            selected = registry.select(["baseline"], ids)
            registry.bundle(selected, payload, verify=True)
            for row, (_, case) in zip(rows, selected, strict=True):
                self.assertEqual(set(row), {"case_id", "suite", "turn_id", "turn_index",
                                             "input_fingerprint", "user", "images"})
                turn = case["turns"][0]
                self.assertEqual(row["user"], turn["user"])
                images = registry.eval_cases.resolve_turn_image_paths(turn["images"])
                for digest, source in zip(row["images"], images, strict=True):
                    self.assertEqual(digest, hashlib.sha256(source.read_bytes()).hexdigest())
                    self.assertEqual((assets / digest).read_bytes(), source.read_bytes())
            for item in [path, payload, assets, *assets.iterdir()]:
                self.assertEqual(item.stat().st_mode & 0o077, 0)

    def test_selection_keeps_text_before_and_after_the_image(self):
        visual = {"id": "sample", "turns": [
            {"user": "先问背景"}, {"user": "补图", "images": ["left", "right"]}, {"user": "追问"}]}
        cases = [("other-suite", visual), ("other-suite", {"id": "text", "turns": [{"user": "无图"}]})]
        with patch.object(registry, "select", return_value=cases) as select:
            rows = visual_cases.selection(None)
            select.assert_called_once_with(["baseline"], None)
        self.assertEqual(rows, [("other-suite", visual)])
        self.assertEqual(visual_cases.inventory(rows)["cases"][0]["images_per_turn"], [0, 2, 0])

    @patch("visual_cases.subprocess.run")
    def test_live_requires_fresh_output_and_visual_selection(self, run):
        chosen = ["--selector", "VISION-20261209-01"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-visual-") as tmp:
            out = Path(tmp) / "tmp-20261218-visual-output.jsonl"
            live = ["--live-deepseek", tmp]
            target = ["--out", out]
            self.command(*chosen)
            for args in [[*live, *target], [*chosen, *live], [*chosen, *target],
                         [*chosen, "--direct-images"], [*chosen, *live, *target, "--direct"],
                         [*chosen, *live, *target, "--export", out],
                         ["--selector", "FIELD-20261218-HA-PING-001", *live, *target]]:
                with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    self.command(*args)
            out.touch()
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*chosen, *live, *target)
            run.assert_not_called()

    @patch("visual_cases.subprocess.run")
    def test_local_ollama_preserves_verified_images_and_explicit_mode(self, run):
        case = "SYN-20261220-VISUAL-HA-001"
        selected = ["--suite", registry.VISUAL_SUITE, "--selector", case]
        with tempfile.TemporaryDirectory(prefix="tmp-20261220-visual-ollama-") as tmp:
            local = ["--live-ollama", tmp]
            target = ["--out", Path(tmp) / "tmp-20261220-visual-ollama.jsonl"]
            for args in (local, [*local, *target], [*selected, *local],
                         [*local, *target, "--direct-images"],
                         [*selected, *local, *target, "--direct-images", "--ollama-port", "0"],
                         [*selected, *local, *target, "--live-deepseek", tmp],
                         [*selected, *local, *target, "--live-minimax", tmp],
                         [*selected, "--ollama-port", "11435"],
                         [*selected, "--live-minimax", tmp, *target, "--ollama-port", "11435"],
                         *([*selected, *local, *target, "--ollama-port", port]
                           for port in ("0", "65536", "11435@outside"))):
                with self.subTest(args=args), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    self.command(*args)
            run.assert_not_called()

            def check(cmd, **kwargs):
                self.assertEqual([s for s in cmd if s.startswith("-nsag-live-")], ["-nsag-live-ollama"])
                self.assertEqual(cmd[cmd.index("-nsag-live-ollama") + 1], str(Path(tmp).resolve()))
                self.assertEqual("-nsag-direct-images" in cmd, "--direct-images" in options)
                source = Path(cmd[cmd.index("-nsag-input") + 1])
                registry.bundle(visual_cases.selection([case], registry.VISUAL_SUITE), source, verify=True)
                self.assertEqual(cmd[cmd.index("-nsag-visual-sha256") + 1],
                                 hashlib.sha256(source.read_bytes()).hexdigest())

            run.side_effect = check
            for options, port in (([], "11434"), (["--ollama-port", "11435"], "11435"),
                                  (["--direct-images", "--ollama-port", "11436"], "11436")):
                result = self.command(*selected, *local, *target, *options)
                self.assertEqual(result["totals"], {"cases": 1, "turns": 3, "images": 2})
                cmd = run.call_args.args[0]
                self.assertEqual(cmd[cmd.index("-nsag-ollama-port") + 1], port)
            self.assertEqual(run.call_count, 3)

    @patch("visual_cases.subprocess.run")
    def test_minimax_requires_explicit_visual_selection_and_image_mode(self, run):
        chosen = ["--selector", "VISION-20261210-08"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261219-visual-minimax-") as tmp:
            out = Path(tmp) / "tmp-20261219-visual-minimax.jsonl"
            live = ["--live-minimax", tmp, "--out", out]
            for args in (live, [*live, "--direct-images"], [*chosen, "--live-minimax", tmp],
                         [*chosen, *live, "--live-deepseek", tmp], [*chosen, *live, "--export", out],
                         [*chosen, *live, "--direct"], [*chosen, *live, "--live-ollama", tmp],
                         ["--selector", "FIELD-20261218-HA-PING-001", *live, "--direct-images"]):
                with self.subTest(args=args), contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    self.command(*args)
            self.command(*chosen)
            run.assert_not_called()

            def check(cmd, **kwargs):
                self.assertEqual([s for s in cmd if s.startswith("-nsag-live-")], ["-nsag-live-minimax"])
                self.assertEqual(cmd[cmd.index("-nsag-live-minimax") + 1], str(Path(tmp).resolve()))
                source = Path(cmd[cmd.index("-nsag-input") + 1])
                registry.bundle(visual_cases.selection(chosen[1:]), source, verify=True)
                self.assertEqual(cmd[cmd.index("-nsag-visual-sha256") + 1],
                                 hashlib.sha256(source.read_bytes()).hexdigest())
                self.assertEqual(cmd[cmd.index("-nsag-out") + 1], str(out.absolute()))
                self.assertTrue(kwargs["check"])

            run.side_effect = check
            self.assertEqual(self.command(*chosen, *live)["totals"], {"cases": 1, "turns": 1, "images": 2})
            self.assertNotIn("-nsag-direct-images", run.call_args.args[0])
            self.command(*chosen, *live, "--direct-images")
            self.assertIn("-nsag-direct-images", run.call_args.args[0])
            out.touch()
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*chosen, *live, "--direct-images")
            self.assertEqual(run.call_count, 2)

    @patch("visual_cases.subprocess.run")
    def test_live_checks_the_private_ordered_bundle_and_cleans_up_on_failure(self, run):
        sources = []
        chosen = "VISION-20261211-13"

        def check(cmd, **kwargs):
            source = Path(cmd[cmd.index("-nsag-input") + 1])
            sources.append(source)
            self.assertEqual(source.parent.stat().st_mode & 0o077, 0)
            self.assertEqual(cmd[cmd.index("-nsag-visual-sha256") + 1],
                             hashlib.sha256(source.read_bytes()).hexdigest())
            self.assertEqual(cmd[cmd.index("-nsag-live-deepseek") + 1], str(Path(tmp).resolve()))
            self.assertEqual(cmd[cmd.index("-nsag-out") + 1], str(out.absolute()))
            self.assertEqual("-nsag-direct-images" in cmd, len(sources) == 2)
            self.assertNotIn(chosen, cmd)
            self.assertTrue(kwargs["check"])
            registry.bundle(visual_cases.selection([chosen]), source, verify=True)
            if len(sources) > 1:
                raise subprocess.CalledProcessError(1, cmd)

        run.side_effect = check
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-visual-") as tmp:
            out = Path(tmp) / "tmp-20261218-visual-output.jsonl"
            args = ["--selector", chosen, "--live-deepseek", tmp, "--out", out]
            self.assertEqual(self.command(*args)["totals"]["images"], 3)
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*args, "--direct-images")
        self.assertEqual(len(sources), 2)
        self.assertFalse(any(p.parent.exists() for p in sources))
