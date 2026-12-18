import contextlib
import io
import json
from pathlib import Path
import tempfile
import unittest

import replay_report as audit


class ReplayReportTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.refs = audit.selection(["synthetic-regression"], ["SYN-20261218-HOST-LIVE-001"])

    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-audit-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def row(self, index, kind="composed"):
        trace = []
        if kind in ("composed", "repaired"):
            trace.append(dict(stage="repair" if kind == "repaired" else "guidance", outcome="accepted"))
        if kind == "fallback":
            trace.append(dict(stage="guidance", outcome="fallback"))
        composed = kind in ("composed", "repaired", "reused")
        execute = "composed" if composed else "recorded" if kind == "fallback" else kind
        trace.extend([dict(stage="execute", outcome=execute), dict(stage="delivery", outcome="sent")])
        return dict(self.refs[index], snapshot="private-snapshot", simulated_reply="private-reply accepted fallback",
                    composed=composed, execution_failed=kind == "timeout", trace=trace)

    def write(self, rows, suffix="a"):
        path = self.root / f"tmp-20261218-private-path-{suffix}.jsonl"
        path.write_text("".join(json.dumps(row) + "\n" for row in rows))
        return path

    def test_version_check_does_not_count_as_model_repair(self):
        row = self.row(0)
        digest = "7" * 16
        row["trace"] = [
            dict(stage="retrieval", outcome="ok", sources=[digest]),
            dict(stage="guidance", outcome="menu_order", sources=[digest]),
            dict(stage="version_check", outcome="accepted", sources=[digest]),
            dict(stage="execute", outcome="composed"),
            dict(stage="delivery", outcome="sent"),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "version_check")
        self.assertEqual(result["citations"]["in_search"], 1)

    def test_failed_checks_distinguish_read_search_and_unconfirmed_without_leaking_details(self):
        rows = [self.row(i, "fallback") for i in range(3)] + [self.row(3, "repaired")]
        rows[0]["trace"][:0] = [
            dict(stage="retrieval", outcome="ok", evidence=4),
            dict(stage="read_document", outcome="ok", evidence=19),
            dict(stage="read_document", outcome="ok", sources=["c"*16]),
            dict(stage="claim_check", outcome="support"),
            dict(stage="guidance", outcome="unverified_claim"),
            dict(stage="operation_check", outcome="service_state"),
            dict(stage="repair", outcome="unsafe_operation"),
        ]
        rows[1]["trace"][:0] = [
            dict(stage="retrieval", outcome="partial", sources=["a"*16]),
            dict(stage="read_document", outcome="unavailable"),
            dict(stage="guidance", outcome="private-draft"),
            dict(stage="operation_check", outcome="private-command"),
        ]
        rows[2]["trace"][:0] = [
            dict(stage="retrieval", outcome="leads_only", leads=1),
            dict(stage="read_document", outcome="ok", evidence=0),
        ]
        rows[3]["trace"][:0] = [
            dict(stage="read_document", outcome="ok", evidence=1),
            dict(stage="guidance", outcome="missing_argument"),
        ]
        report = audit.report(self.refs, [self.write(rows)])
        counts = report["runs"][0]["counts"]["synthetic-regression"]
        self.assertEqual(counts["fallback"], 3)
        for key in ["fallback_after_read", "fallback_after_search", "fallback_unconfirmed"]:
            self.assertEqual(counts[key], 1)
        states = [t["runs"][0] for t in report["turns"]]
        self.assertEqual(states[0]["validation"], ["claim_check/support", "guidance/unverified_claim",
                                                 "operation_check/service_state", "repair/unsafe_operation"])
        self.assertNotIn("validation", states[1])
        self.assertEqual(states[3]["validation"], ["guidance/missing_argument"])
        self.assertEqual(states[3]["accepted_by"], "repair")
        self.assertNotIn("private-", json.dumps(report))
        self.assertNotIn("c"*16, json.dumps(report))

    def test_only_current_accepted_guidance_is_composed_even_if_all_replies_were_sent(self):
        path = self.write([self.row(i, k) for i, k in enumerate(["composed", "fallback", "reused", "timeout"])])
        report = audit.report(self.refs, [path])
        counts = report["runs"][0]["counts"]["synthetic-regression"]
        self.assertEqual((counts["sent"], counts["composed"], counts["fallback"], counts["failed"]), (4, 1, 1, 1))
        self.assertEqual(report["turns"][2]["runs"][0]["output"], "unconfirmed")
        self.assertEqual(report["semantic"], "unscored")
        self.assertNotIn("private-", json.dumps(report))

    def test_missing_turns_are_not_shifted_and_changed_snapshots_are_flagged(self):
        one = self.write([self.row(0), self.row(2, "clarify")])
        two = self.write([dict(self.row(0, "fallback"), snapshot="other", simulated_reply="other"),
                          dict(self.row(2, "clarify"), snapshot="other")], "b")
        report = audit.report(self.refs, [one, two])
        self.assertTrue(report["snapshot_changed"])
        self.assertEqual(report["runs"][0]["counts"]["synthetic-regression"]["missing"], 2)
        self.assertEqual(report["turns"][0]["reply_variants"], 2)
        self.assertTrue(report["turns"][0]["status_changed"])
        self.assertEqual(report["turns"][1]["runs"][0]["output"], "missing")
        self.assertFalse(report["turns"][2]["status_changed"])
        self.assertEqual(report["turns"][2]["runs"][0]["output"], "clarify")
        self.assertEqual(report["turns"][3]["reply_variants"], 0)

    def test_scope_redirect_is_not_a_composed_answer_or_evidence_fallback(self):
        row = self.row(0, "recorded")
        row["trace"].insert(0, dict(stage="product_scope", outcome="redirect"))
        report = audit.report(self.refs, [self.write([row, self.row(1, "recorded")])])
        counts = report["runs"][0]["counts"]["synthetic-regression"]
        self.assertEqual((counts["sent"], counts["redirect"], counts["recorded"]), (2, 1, 1))
        self.assertEqual((counts["composed"], counts["fallback"]), (0, 0))
        self.assertEqual(report["semantic"], "unscored")

    def test_repair_and_delivery_are_independent(self):
        repaired = self.row(0, "repaired")
        repaired["trace"][-1]["outcome"] = "failed"
        path = self.write([repaired, dict(self.row(1), trace=[])])
        report = audit.report(self.refs, [path])
        counts = report["runs"][0]["counts"]["synthetic-regression"]
        self.assertEqual((counts["sent"], counts["composed"], counts["failed"]), (0, 1, 1))
        self.assertEqual(report["turns"][0]["runs"][0]["accepted_by"], "repair")
        self.assertEqual(report["turns"][1]["runs"][0]["output"], "incomplete")

    def test_correlates_checked_citations_with_retrieval_without_exposing_ids(self):
        a, b, c = "a" * 16, "b" * 16, "c" * 16
        row = self.row(0, "repaired")
        row["trace"][0]["sources"] = [b]
        row["trace"][:0] = [
            dict(stage="retrieval", outcome="ok", sources=[a, b]),
            dict(stage="read_document", outcome="ok", sources=[b, c]),
            dict(stage="read_document", outcome="ok", sources=[c]),
            dict(stage="guidance", outcome="restricted_markup", sources=[a, b]),
        ]
        report = audit.report(self.refs, [self.write([row, self.row(1)])])
        first, old = [turn["runs"][0] for turn in report["turns"][:2]]
        self.assertEqual(first["citations"], {"draft": 2, "accepted": 1,
                                              "in_search": 1, "in_read": 1, "dropped": 1})
        self.assertNotIn("citations", old)
        self.assertNotIn(a, json.dumps(report))
        self.assertNotIn(b, json.dumps(report))
        row["trace"][3].update(sources=["private-invalid"])
        with self.assertRaises(ValueError) as caught:
            audit.report(self.refs, [self.write([row])])
        self.assertNotIn("private-invalid", str(caught.exception))

    def test_no_accepted_citations_for_fallback_or_failed_execution(self):
        for kind in ("fallback", "timeout", "reused"):
            row = self.row(0, kind)
            row["trace"].insert(0, dict(stage="guidance", outcome="menu_order", sources=["d" * 16]))
            self.assertEqual(audit.outcome(row)["citations"], {"draft": 1})

    def test_rejects_duplicate_foreign_misordered_or_changed_input_without_disclosing_data(self):
        row = self.row(0)
        invalid = [[row, row], [self.row(1), row], [dict(row, checks=["private-rubric"])],
                   [dict(row, turn_index=True)], [dict(row, composed=1)], [row, dict(self.row(1), snapshot="bad")]]
        invalid.extend([[dict(row, **{key: "private-invalid"})] for key in self.refs[0]])
        for rows in invalid:
            with self.assertRaises(ValueError) as caught:
                audit.report(self.refs, [self.write(rows)])
            self.assertNotIn("private-", str(caught.exception))

    def test_cli_rejects_ambiguous_json_without_printing_it(self):
        path = self.write([])
        path.write_text('{"case_id":"private-answer","case_id":"private-rubric"}\n')
        err = io.StringIO()
        with contextlib.redirect_stderr(err), self.assertRaises(SystemExit) as caught:
            audit.main(["--selector", "SYN-20261218-HOST-LIVE-001", str(path)])
        self.assertEqual(caught.exception.code, 2)
        self.assertNotIn("private-", err.getvalue())

    def test_cli_never_grades_or_discloses_raw_diagnostics_and_signals_incomplete_runs(self):
        rows = [self.row(i, "fallback") for i in range(4)]
        rows[0]["trace"].insert(0, dict(stage="private-internal", outcome="private-diagnosis"))
        for expected, data in [(0, rows), (1, rows[:1]), (1, [])]:
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = audit.main(["--selector", "SYN-20261218-HOST-LIVE-001", str(self.write(data))])
            self.assertEqual(code, expected)
            self.assertNotIn("private-", out.getvalue())
            self.assertEqual(json.loads(out.getvalue())["semantic"], "unscored")

    def test_mixed_turns_or_acceptance_after_delivery_cannot_confirm_composition(self):
        mixed = self.row(0)
        mixed["trace"][0]["turn"] = "another-turn"
        late = self.row(0)
        late["trace"].append(late["trace"].pop(0))
        for row in [mixed, late]:
            with self.assertRaises(ValueError):
                audit.report(self.refs, [self.write([row])])
