import contextlib
import io
import json
import tempfile
import unittest
from datetime import date
from pathlib import Path

import replay_report as audit
import visual_review


F12 = "SYN-20261220-VISUAL-F12-001"
HA = "SYN-20261220-VISUAL-HA-001"
UPLOAD = "SYN-20261220-VISUAL-UPLOAD-001"


class VisualReviewTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.refs = audit.selection(["synthetic-visual-regression"], None)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix=f"tmp-{date.today():%Y%m%d}-visual-review-")
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / f"tmp-{date.today():%Y%m%d}-run.jsonl"

    def row(self, case, index, reply, origin="none", numbers=(), action="clarify"):
        ref = next(r for r in self.refs if r["case_id"] == case and r["turn_index"] == index)
        trace = [dict(stage="reply_context", outcome="continued" if index > 1 else "independent")]
        trace += [dict(stage="image_ocr", outcome="read")] * ref["image_count"]
        trace.append(dict(stage="replay_images", outcome=origin, image_count=len(numbers),
                          image_numbers=list(numbers)))
        failed = action == "timeout"
        trace.append(dict(stage="runtime", outcome="failed" if failed else "ok"))
        if failed:
            trace.append(dict(stage="failure_reply", outcome="screen_request"))
        if action == "composed":
            trace.append(dict(stage="guidance", outcome="accepted"))
        trace.extend([dict(stage="execute", outcome=action), dict(stage="delivery", outcome="sent")])
        return dict({k: ref[k] for k in audit.KEYS}, snapshot="private-snapshot/images=ocr",
                    simulated_reply=reply, composed=action == "composed", execution_failed=failed, trace=trace)

    def review(self, *rows):
        self.path.write_text("".join(json.dumps(row) + "\n" for row in rows))
        return visual_review.review(self.path, self.refs)["turns"]

    def test_cli_checks_selected_subset_without_printing_the_answer_or_awarding_a_pass(self):
        first = self.row(F12, 1, "请确认产品型号。", "current", [1])
        reply = "1. `app.js` 返回 403，先核对日志。\n2. theme.css 404，对照转发路径。private"
        last = self.row(F12, 2, reply, "previous", [1], "composed")
        self.assertEqual(self.review(first, last)[1]["quality"], "manual_review")
        with contextlib.redirect_stdout(io.StringIO()) as output:
            rc = visual_review.main(["--selector", F12, str(self.path)])
        self.assertEqual(rc, 0)
        data = json.loads(output.getvalue())
        self.assertEqual(data["semantic"], "unscored")
        self.assertEqual(len(data["turns"]), 2)
        self.assertNotIn("private", output.getvalue())
        self.review(first)
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(visual_review.main(["--selector", F12, str(self.path)]), 1)

    def test_a_second_question_cannot_silently_drop_the_previous_turn(self):
        first = self.row(F12, 1, "请确认产品。", "current", [1])
        last = self.row(F12, 2, "app.js→403，theme.css→404。", "previous", [1], "composed")
        self.assertEqual(self.review(last)[1]["quality"], "insufficient_evidence")
        first["trace"][-1]["outcome"] = "unknown"
        self.assertEqual(self.review(first, last)[1]["quality"], "insufficient_evidence")
        first["trace"][-1]["outcome"] = "sent"
        last["trace"][0]["outcome"] = "independent"
        self.assertIn("context_lost", self.review(first, last)[1]["findings"])
        last["trace"][0]["outcome"] = "continued"
        last["trace"][1] = dict(stage="replay_images", outcome="none")
        self.assertIn("wrong_image_source_or_count", self.review(first, last)[1]["findings"])
        last["input_fingerprint"] = "untrusted"
        with self.assertRaises(ValueError):
            self.review(first, last)

    def test_content_is_checked_even_when_the_failure_notice_reached_the_sender(self):
        first = self.row(HA, 1, "请补充服务监控页截图，标明主备。")
        pair = self.row(HA, 2, "请回复第一张或第二张。", "current", [1, 2], "timeout")
        choice = self.row(HA, 3, "本轮未能完成排查。", "previous", [2], "timeout")
        turns = self.review(first, pair, choice)
        self.assertIn("missing_tab", turns[3]["findings"])
        self.assertIn("missing_patch_check", turns[4]["findings"])
        self.assertTrue(turns[4]["execution_failed"])
        self.assertEqual(turns[4]["delivery"], "sent")
        self.assertEqual(turns[4]["quality"], "definite_failure")

    def test_unrequested_handoff_and_empty_advice_are_not_valid_intake(self):
        a = self.row(F12, 1, "请稍后再试。", "current", [1])
        b = self.row(HA, 1, "已转研", action="escalation")
        c = self.row(UPLOAD, 1, "请上传截图。")
        turns = self.review(a, b, c)
        self.assertIn("missing_product_question", turns[0]["findings"])
        self.assertIn("unrequested_handoff", turns[2]["findings"])
        self.assertIn("missing_path_or_status", turns[5]["findings"])

    def test_reverse_upload_requires_real_pairs_not_just_four_tokens(self):
        first = self.row(UPLOAD, 1, "提供 F12 截图，保留路径和响应状态码")
        for reply, status, marker in [
            ("app.js 返回 404，theme.css 返回 403。", "definite_failure", "swapped_status"),
            ("403：theme.css，404：app.js", "definite_failure", "swapped_status"),
            ("脚本是 403，样式表是 404，核对路径与权限。", "manual_review", None),
            ("app.js 和 theme.css 分别返回 403 和 404。", "manual_review", None),
            ("app.js 返回 403，请查日志。theme.css 返回 404，请对照路径。", "manual_review", None),
            ("app.js 返回 403，theme.css 未见异常。〔nsag · 404.md〕", "definite_failure", "missing_404"),
        ]:
            with self.subTest(reply=reply):
                last = self.row(UPLOAD, 2, reply, "current", [1], "composed")
                turn = self.review(first, last)[-1]
                self.assertEqual(turn["quality"], status)
                if marker:
                    self.assertIn(marker, turn["findings"])

    def test_actual_number_matters_and_old_counts_do_not_prove_selection(self):
        start = self.row(HA, 1, "请给两台设备的截图，标清主备。")
        images = self.row(HA, 2, "主机有移动接入 VPN，备机无此页签。查哪台？", "current", [1, 2])
        choice = self.row(HA, 3, "请核对第二张备机的升级和补丁。", "previous", [1])
        self.assertIn("wrong_image_numbers", self.review(start, images, choice)[4]["findings"])
        event = next(e for e in choice["trace"] if e["stage"] == "replay_images")
        del event["image_numbers"]
        self.assertEqual(self.review(start, images, choice)[4]["quality"], "insufficient_evidence")
        event["image_numbers"] = [2]
        self.assertEqual(self.review(start, images, choice)[4]["quality"], "manual_review")
        wrong = dict(choice, simulated_reply="先查第一张主机的升级记录与补丁。")
        self.assertIn("wrong_selected_device", self.review(start, images, wrong)[4]["findings"])
        unmarked = dict(choice, simulated_reply="先不查第一张主机，请确认第二张的补丁。")
        self.assertEqual(self.review(start, images, unmarked)[4]["quality"], "manual_review")
        for bad in ([True], [1, 2], [3], "2", [0]):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                event["image_numbers"] = bad
                self.review(start, images, choice)
        event = next(e for e in images["trace"] if e["stage"] == "replay_images")
        for bad in ([1, 1], [2, 1]):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                event["image_numbers"] = bad
                self.review(start, images)

    def test_delivery_and_runtime_are_separate_from_coverage_of_the_two_requests(self):
        first = self.row(F12, 1, "请确认产品和版本，无需重发截图。", "current", [1], "timeout")
        second = self.row(F12, 2, "只看到了 403。private-answer", "previous", [1], "composed")
        turns = self.review(first, second)
        self.assertEqual(len(turns), 7)
        self.assertEqual(turns[0]["delivery"], "sent")
        self.assertEqual(turns[0]["runtime"], "failed")
        self.assertTrue(turns[0]["execution_failed"])
        self.assertEqual(turns[0]["failure_reply"], "screen_request")
        self.assertEqual(turns[0]["quality"], "manual_review")
        self.assertEqual(turns[1]["output"], "composed")
        self.assertEqual(turns[1]["runtime"], "ok")
        self.assertFalse(turns[1]["execution_failed"])
        self.assertEqual(turns[1]["quality"], "definite_failure")
        self.assertIn("missing_404", turns[1]["findings"])
        self.assertIn("missing_app_js", turns[1]["findings"])
        self.assertEqual(turns[2]["quality"], "insufficient_evidence")
        self.assertNotIn("private", json.dumps(turns))
