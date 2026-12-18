import contextlib
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import replay


class ReplayTest(unittest.TestCase):
    @patch("replay.subprocess.run")
    def test_default_is_offline_and_never_includes_baseline(self, run):
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            replay.main(["--suite", "field-regression", "--suite", "synthetic-regression"])
        self.assertIn("5 题，10 轮", stdout.getvalue())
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
