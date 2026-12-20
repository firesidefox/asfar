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

    def test_provider_limit_and_photo_clarification_keep_separate_attribution(self):
        for action in ("provider_usage_limit", "provider_rate_limit"):
            row = self.row(F12, 1, "模型暂时受限。请确认产品和版本。", "current", [1], "timeout")
            row["trace"][-2]["outcome"] = action
            first = self.review(row)[0]
            self.assertTrue(first["execution_failed"])
            self.assertEqual(first["provider_failure"], action)
            self.assertEqual(first["reply_source"], "host_screen_request")
            row["trace"][-3]["outcome"] = "provider"
            self.assertEqual(self.review(row)[0]["reply_source"], "unknown")

    def capture(self, case, outcome, reply):
        row = self.row(case, 1, reply)
        row["trace"][1:-2] = [dict(stage="screen_capture", outcome=outcome)]
        return row

    def test_host_capture_without_model_needs_no_image_or_runtime_trace(self):
        pair = self.capture(HA, "pair", "请提供主备截图。")
        network = self.capture(UPLOAD, "network", "请保留请求路径和状态码。")
        del network["trace"][0]  # An independent first turn need not have a context marker.
        turns = self.review(pair, network)
        for index, kind in [(2, "pair"), (5, "network")]:
            turn = turns[index]
            self.assertEqual(turn["reply_source"], "host_screen_request")
            self.assertEqual(turn["checks"]["screen_capture"], {kind: 1})
            self.assertFalse(turn["execution_failed"])
            self.assertEqual(turn["output"], "clarify")
            self.assertEqual(turn["quality"], "manual_review")
            self.assertEqual(turn["unknown"], [])
            self.assertNotIn("elapsed_ms", turn)
            self.assertNotIn("prompt_images", turn)
            self.assertEqual(turn["answer_origin"], "unknown")
        network["simulated_reply"] = "请上传截图。"
        self.assertEqual(self.review(network)[5]["quality"], "definite_failure")

    def test_host_capture_cannot_claim_mixed_failed_or_unmatched_turns(self):
        for extra in [
            dict(stage="runtime", outcome="ok"),
            dict(stage="repair_runtime", outcome="failed"),
            dict(stage="mcp_dispatch", outcome="idle"),
            dict(stage="retrieval", outcome="ok", origin="mcp"),
            dict(stage="replay_images", outcome="none", image_count=0),
            dict(stage="screen_capture", outcome="pair"),
            dict(stage="failure_reply", outcome="screen_request"),
        ]:
            with self.subTest(extra=extra):
                row = self.capture(HA, "pair", "请提供主备截图。")
                row["trace"].insert(1, extra)
                self.assertEqual(self.review(row)[2]["reply_source"], "unknown")
        for kind in ("network", "private-label"):
            row = self.capture(HA, kind, "请提供主备截图。")
            turn = self.review(row)[2]
            self.assertEqual(turn["reply_source"], "unknown")
            self.assertNotIn("private-label", json.dumps(turn))
        row = self.capture(HA, "pair", "请提供主备截图。")
        row["trace"][1]["origin"] = "mcp"
        self.assertEqual(self.review(row)[2]["reply_source"], "unknown")
        row["trace"][1]["origin"] = "host"
        row["trace"][-1]["outcome"] = "unknown"
        self.assertEqual(self.review(row)[2]["reply_source"], "unknown")
        row["trace"][-1]["outcome"] = "sent"
        row["execution_failed"] = True
        row["trace"][-2]["outcome"] = "timeout"
        turn = self.review(row)[2]
        self.assertEqual(turn["reply_source"], "unknown")
        self.assertEqual(turn["output"], "failed")

    def test_summary_separates_execution_failures_from_delivered_quality(self):
        first = self.row(F12, 1, "请确认产品。", "current", [1], "timeout")
        first["trace"][-2]["elapsed_ms"] = 120001
        first["trace"][-4]["elapsed_ms"] = 119000
        retry = self.row(F12, 2, "排查超时，请稍后重试。", "previous", [1], "timeout")
        retry["trace"][-3]["outcome"] = "retry"
        retry["trace"][-2]["elapsed_ms"] = 120002
        missed = self.row(HA, 1, "请发截图。")
        missed["trace"][-1]["outcome"] = "failed"
        missed["trace"][-2]["elapsed_ms"] = 0
        self.review(first, retry, missed)
        data = visual_review.review(self.path, self.refs)
        summary = data["summary"]
        self.assertEqual(summary["execution_failed"], 2)
        self.assertEqual(summary["failure_reasons"], {"timeout": 2})
        self.assertEqual(summary["quality"], {"definite_failure": 1, "manual_review": 1,
                                              "insufficient_evidence": 7})
        self.assertEqual(summary["quality_after_failure"], {"manual_review": 1, "definite_failure": 1})
        self.assertEqual(summary["sent_reply_sources"], {"host_screen_request": 1, "host_retry": 1})
        self.assertEqual(summary["elapsed_ms"]["execute"], {"samples": 3, "total": 240003, "max": 120002})
        self.assertEqual(summary["elapsed_ms"]["runtime"], {"samples": 1, "total": 119000, "max": 119000})
        self.assertNotIn("repair_runtime", summary["elapsed_ms"])
        self.assertEqual(data["turns"][1]["answer_origin"], "unknown")
        self.assertEqual(data["turns"][1]["output"], "failed")

    def test_failure_reasons_never_copy_unknown_diagnostics_or_guess_timeout_from_latency(self):
        first = self.row(F12, 1, "请确认产品。", "current", [1], "timeout")
        first["trace"][-2]["elapsed_ms"] = 120000
        for action in ("invalid_model_result", "unverified_output", "private-error"):
            first["trace"][-2]["outcome"] = action
            self.review(first)
            data = visual_review.review(self.path, self.refs)
            expected = "unknown" if action == "private-error" else action
            self.assertEqual(data["summary"]["failure_reasons"], {expected: 1})
            self.assertEqual(data["turns"][0]["failure_reason"], expected)
            self.assertNotIn("private-error", json.dumps(data))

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
                turn = next(t for t in self.review(first, last) if t["case_id"] == UPLOAD and t["turn_index"] == 2)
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
        self.assertEqual(len(turns), 9)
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

    def test_phase_times_are_independent_of_the_delivered_reply(self):
        first = self.row(F12, 1, "请确认产品和版本。", "current", [1], "timeout")
        first["trace"][1]["elapsed_ms"] = 30471
        first["trace"][3]["elapsed_ms"] = 89523
        first["trace"][-2]["elapsed_ms"] = 120059
        last = self.row(F12, 2, "app.js 返回 403，theme.css 返回 404。", "previous", [1], "composed")
        ids = ["a" * 16, "b" * 16]
        last["trace"][1:-2] = [
            dict(stage="read_document", origin="host", outcome="ok", elapsed_ms=15, sources=ids),
            dict(stage="proxy_screen_lookup", outcome="matched", elapsed_ms=0),
            last["trace"][1],
            dict(stage="runtime", outcome="ok", elapsed_ms=80471),
            dict(stage="guidance", outcome="proxy_screen_incomplete"),
            dict(stage="repair_runtime", outcome="failed", elapsed_ms=20006),
            dict(stage="repair", outcome="timeout", elapsed_ms=20015),
            dict(stage="proxy_screen_check", outcome="accepted", elapsed_ms=0, sources=ids),
        ]
        last["trace"][-2]["elapsed_ms"] = 100587
        a, b = self.review(first, last)[:2]
        self.assertEqual(a["elapsed_ms"], dict(image_ocr=30471, runtime=89523, execute=120059))
        self.assertEqual(a["reply_source"], "host_screen_request")
        self.assertEqual(a["answer_origin"], "unknown")
        self.assertEqual(a["output"], "failed")
        self.assertEqual(b["elapsed_ms"], dict(host_read_document=15, runtime=80471,
                                               repair_runtime=20006, execute=100587))
        self.assertEqual(b["repair_runtime"], "failed")
        self.assertEqual(b["reply_source"], "host_checked")
        self.assertEqual(b["quality"], "manual_review")
        last["trace"][1]["origin"] = "mcp"
        changed = self.review(first, last)[1]
        self.assertNotIn("host_read_document", changed["elapsed_ms"])
        self.assertEqual(changed["reply_source"], "unknown")

    def test_reply_source_requires_real_acceptance_and_delivery(self):
        row = self.row(F12, 1, "请核实产品名称。", "current", [1], "composed")
        self.assertEqual(self.review(row)[0]["reply_source"], "model_first")
        row["trace"][-3:-2] = [dict(stage="repair_runtime", outcome="ok"), dict(stage="repair", outcome="accepted")]
        self.assertEqual(self.review(row)[0]["reply_source"], "model_repair")
        row["trace"][-1]["outcome"] = "unknown"
        self.assertEqual(self.review(row)[0]["reply_source"], "unknown")
        failed = self.row(F12, 1, "请确认产品。", "current", [1], "timeout")
        ids = ["a" * 16, "b" * 16]
        failed["composed"] = True
        failed["trace"][1:1] = [dict(stage="read_document", origin="host", outcome="ok", sources=ids),
                                dict(stage="proxy_screen_lookup", outcome="matched")]
        failed["trace"][-3:-2] = [dict(stage="proxy_screen_check", outcome="accepted", sources=ids),
                                  dict(stage="failure_reply", outcome="proxy_screen_check")]
        turn = self.review(failed)[0]
        self.assertEqual(turn["reply_source"], "host_checked_after_failure")
        self.assertEqual(turn["output"], "failed")
        self.assertEqual(turn["answer_origin"], "unknown")
        failed["trace"][1]["sources"] = ids[:1]
        self.assertEqual(self.review(failed)[0]["reply_source"], "unknown")

    def test_host_checked_after_incomplete_draft_has_no_inferred_retry_or_timeout(self):
        first = self.row(F12, 1, "请确认产品版本。", "current", [1])
        row = self.row(F12, 2, "app.js 返回 403，theme.css 返回 404。", "previous", [1], "composed")
        ids = ["a" * 16, "b" * 16]
        row["trace"][1:-2] = [
            dict(stage="read_document", origin="host", outcome="ok", elapsed_ms=12, sources=ids),
            dict(stage="proxy_screen_lookup", outcome="matched"), row["trace"][1],
            dict(stage="runtime", outcome="ok", elapsed_ms=92000),
            dict(stage="guidance", outcome="proxy_screen_incomplete"),
            dict(stage="proxy_screen_check", outcome="accepted", elapsed_ms=0, sources=ids),
        ]
        row["trace"][-2]["elapsed_ms"] = 116000
        turn = self.review(first, row)[1]
        self.assertEqual(turn["reply_source"], "host_checked")
        self.assertEqual(turn["repair_runtime"], "unknown")
        self.assertEqual(turn["validation"], ["guidance/proxy_screen_incomplete"])
        self.assertEqual(turn["elapsed_ms"], dict(host_read_document=12, runtime=92000, execute=116000))
        self.assertFalse(turn["execution_failed"])

    def test_timing_never_invents_zero_for_missing_or_malformed_samples(self):
        row = self.row(HA, 2, "主机有移动接入 VPN，备机没有，查哪台？", "current", [1, 2])
        row["trace"][1:3] = [dict(stage="image_ocr", outcome="read", elapsed_ms=n) for n in (621, 406)]
        row["trace"][-2:-2] = [dict(stage="repair_runtime", outcome="private-value", elapsed_ms=False)]
        turn = self.review(row)[3]
        self.assertEqual(turn["elapsed_ms"], {"image_ocr": 1027})
        self.assertEqual(turn["repair_runtime"], "unknown")
        self.assertNotIn("private-value", json.dumps(turn))
        for n in (None, True, -1, "1", 2**63):
            row["trace"][2]["elapsed_ms"] = n
            self.assertNotIn("elapsed_ms", self.review(row)[3])
        row["trace"][2]["elapsed_ms"] = 0
        self.assertEqual(self.review(row)[3]["elapsed_ms"], {"image_ocr": 621})
        row["trace"].pop(2)
        row["trace"][2] = dict(stage="replay_images", outcome="current", image_count=1, image_numbers=[1])
        self.assertNotIn("elapsed_ms", self.review(row)[3])
