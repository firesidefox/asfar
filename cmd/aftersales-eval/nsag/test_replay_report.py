import contextlib
from datetime import date
from hashlib import sha256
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
        tmp = tempfile.TemporaryDirectory(prefix=f"tmp-{date.today():%Y%m%d}-nsag-audit-")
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
        path = self.root / f"tmp-{date.today():%Y%m%d}-private-path-{suffix}.jsonl"
        path.write_text("".join(json.dumps(row) + "\n" for row in rows))
        return path

    def visual_row(self, ref, snapshot):
        return dict(self.row(0), **{k: ref[k] for k in audit.KEYS}, snapshot=snapshot)

    def test_full_baseline_counts_missing_visual_and_text_turns_per_run(self):
        refs = audit.selection(["baseline"], None)
        self.assertEqual((len({r["case_id"] for r in refs}), len(refs)), (253, 328))
        visual = [r for r in refs if r.get("image_count")]
        self.assertEqual((len(visual), sum(r["image_count"] for r in visual)), (16, 28))
        direct = self.write([self.visual_row(visual[1], "private-snapshot/images=direct")])
        empty = self.write([], "b")
        report = audit.report(refs, [direct, empty])
        self.assertEqual(report["runs"][0]["counts"]["vision-regression"]["missing"], 15)
        self.assertEqual(sum(s["missing"] for s in report["runs"][0]["counts"].values()), 327)
        self.assertEqual(sum(s["missing"] for s in report["runs"][1]["counts"].values()), 328)
        self.assertNotIn("image_mode", report["runs"][1])
        self.assertEqual(report["turns"][refs.index(visual[1])]["runs"][1], audit.MISSING)
        self.assertNotIn("private-", json.dumps(report))

    def test_visual_cli_audits_snapshot_mode_separately_from_ocr_observations(self):
        case = "VISION-20261210-10"
        ref, = audit.selection(["baseline"], [case])
        digest = "f" * 64
        paths = []
        for index, suffix in enumerate(("/images=ocr/ocr=" + digest, "/ocr=" + digest,
                                        "/images=direct", "")):
            row = self.visual_row(ref, "private-snapshot" + suffix + "/guidance-v110")
            if index < 2:
                row["trace"][:0] = [dict(stage="image_ocr", outcome=o) for o in ("read", "unreadable")]
            elif index == 2:
                row["trace"][:0] = [dict(stage="image_input", outcome="direct", image_count=2),
                                    dict(stage="image_version", outcome="pending"),
                                    dict(stage="image_version", outcome="private-value")]
            paths.append(str(self.write([row], str(index))))
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.assertEqual(audit.main(["--suite", "baseline", "--selector", case, *paths]), 0)
        report = json.loads(out.getvalue())
        self.assertEqual([r["image_mode"] for r in report["runs"]], ["ocr", "ocr", "direct", "unknown"])
        turn, = report["turns"]
        self.assertEqual(turn["image_count"], 2)
        self.assertEqual(turn["runs"][0]["checks"]["image_ocr"], {"read": 1, "unreadable": 1})
        self.assertEqual(turn["runs"][2]["checks"], {"image_input": {"direct": 1}, "image_version": {"pending": 1}})
        self.assertTrue(report["snapshot_changed"])
        self.assertNotIn("private-", out.getvalue())
        self.assertNotIn(digest, out.getvalue())

    def test_visual_fingerprint_and_conflicting_modes_are_rejected(self):
        ids = ["VISION-20261210-10"]
        refs = audit.selection(["baseline"], ids)
        _, case = audit.registry.select(["baseline"], ids)[0]
        turn = case["turns"][0]
        swapped = dict(turn, images=turn["images"][::-1])
        wrong = audit.registry.eval_cases.turn_input_fingerprint(case, swapped)
        direct = self.visual_row(refs[0], "private-snapshot/images=direct")
        for row in [dict(direct, input_fingerprint=wrong),
                    dict(direct, snapshot="private-snapshot/images=ocr", trace=[dict(stage="image_input", outcome="direct"), *direct["trace"]]),
                    dict(direct, snapshot="private-snapshot/images=ocr/images=direct"),
                    dict(direct, snapshot="private-snapshot/images=direct/ocr=" + "f" * 64),
                    dict(direct, trace=[dict(stage="image_ocr", outcome="read"), *direct["trace"]])]:
            with self.assertRaises(ValueError) as caught:
                audit.report(refs, [self.write([row])])
            self.assertNotIn("private-", str(caught.exception))

    def test_visual_followup_binds_prompt_and_mode_even_without_new_upload(self):
        refs = [dict(self.refs[0], image_count=1), dict(self.refs[1], image_count=0)]
        for mode, opposite in (("direct", dict(stage="image_ocr", outcome="read")),
                               ("ocr", dict(stage="image_input", outcome="direct", image_count=1))):
            row = self.visual_row(refs[1], "private-snapshot/images=" + mode)
            row["trace"].insert(0, opposite)
            with self.assertRaises(ValueError):
                audit.report(refs, [self.write([row])])
            row["trace"].pop(0)
            if mode == "direct":
                row["trace"].insert(0, dict(stage="image_input", outcome="direct", image_count=1))
            row["trace"].insert(0, dict(stage="replay_images", outcome="previous", image_count=1))
            result = audit.report(refs, [self.write([row])])
            self.assertEqual(result["runs"][0]["image_mode"], mode)
            self.assertEqual(result["turns"][1]["runs"][0]["prompt_images"], {"previous": 1})
            self.assertEqual(result["turns"][0]["runs"][0], audit.MISSING)
            for changed in (dict(outcome="current"), dict(image_count=2), dict(image_count=True),
                            dict(outcome="private"), dict(outcome="none")):
                bad = dict(row, trace=[dict(row["trace"][0], **changed), *row["trace"][1:]])
                with self.assertRaises(ValueError):
                    audit.report(refs, [self.write([bad])])

    def test_visual_prompt_never_counts_another_case_or_a_repair(self):
        first = dict(self.refs[0], image_count=2)
        second = dict(self.refs[0], case_id="new", image_count=1)
        refs = [first, second]
        row = self.visual_row(second, "private-snapshot/images=ocr")
        event = dict(stage="replay_images", outcome="current", image_count=1)
        for extra in [[dict(event, outcome="previous")], [event, event], [dict(event, image_count=2)]]:
            with self.assertRaises(ValueError):
                audit.report(refs, [self.write([dict(row, trace=[*extra, *row["trace"]])])])
        for extra, expected in [([], None), ([event], {"current": 1}),
                                ([dict(stage="replay_images", outcome="none")], {"none": 0})]:
            run = dict(row, trace=[*extra, *row["trace"]])
            detail = audit.report(refs, [self.write([run])])["turns"][1]["runs"][0]
            self.assertEqual(detail.get("prompt_images"), expected)

    def test_unreadable_image_is_not_available_for_this_or_a_following_turn(self):
        refs = [dict(self.refs[0], image_count=1), dict(self.refs[1], image_count=0)]
        first, later = [self.visual_row(ref, "private-snapshot/images=ocr") for ref in refs]
        unreadable = dict(stage="image_ocr", outcome="unreadable")
        first["trace"].insert(0, unreadable)
        later["trace"].insert(0, dict(stage="replay_images", outcome="previous", image_count=1))
        for event in [dict(stage="replay_images", outcome="current", image_count=1),
                      dict(stage="replay_images", outcome="none"), unreadable]:
            with self.assertRaises(ValueError):
                audit.report(refs, [self.write([dict(first, trace=[event, *first["trace"]]), later])])
        first["trace"][0] = dict(stage="image_ocr", outcome="read")
        report = audit.report(refs, [self.write([first, later])])
        self.assertEqual(report["turns"][1]["runs"][0]["prompt_images"], {"previous": 1})

    def test_clarification_retains_only_known_reasons(self):
        row = self.row(0, "recorded")
        row["trace"][:0] = [dict(stage="clarification", outcome=reason)
                           for reason in ("probe_progress", "unrelated_page", "source_claim", "menu_inference",
                                          "missing_image", "incident_detail", "internal-details")]
        self.assertEqual(audit.outcome(row)["validation"], ["clarification/probe_progress", "clarification/unrelated_page",
                                                              "clarification/source_claim", "clarification/menu_inference",
                                                              "clarification/missing_image", "clarification/incident_detail"])

    def test_rejected_handoff_reports_only_known_failure_categories(self):
        row = self.row(0, "unverified_output")
        row["execution_failed"] = True
        row["trace"][:0] = [dict(stage="handoff_check", outcome=reason)
                           for reason in ("private-details", "unsupported_claim", "verification_refs")]
        self.assertEqual(audit.outcome(row)["validation"],
                         ["handoff_check/unsupported_claim", "handoff_check/verification_refs"])

    def test_registration_proposal_does_not_count_as_a_notification(self):
        row = self.row(0, "unverified_output")
        row["execution_failed"] = True
        row["trace"][:0] = [dict(stage="handoff_proposal", origin="mcp", outcome="offered"),
                           dict(stage="simulated_handoff", outcome="blocked")]
        result = audit.outcome(row)
        self.assertEqual(result["checks"]["handoff_proposal"], {"offered": 1})
        self.assertEqual(result["checks"]["simulated_handoff"], {"blocked": 1})
        self.assertNotIn("direct_handoff", result)

    def test_simulated_notification_requires_decision_and_receipt(self):
        row = self.row(0, "escalation")
        row["trace"][:0] = [dict(stage="simulated_handoff", outcome=s) for s in ("registered", "notified")]
        self.assertEqual(audit.outcome(row)["checks"]["simulated_handoff"], {"registered": 1, "notified": 1})
        for changes in ({"execution_failed": True}, {"trace": row["trace"][1:]},
                        {"trace": row["trace"][:-1]}, {"trace": row["trace"][:2] + self.row(0, "recorded")["trace"]}):
            with self.assertRaises(ValueError):
                audit.outcome({**row, **changes})
        for state in ("cancelled", "existing_cancelled", "existing_open", "existing_resolved", "blocked"):
            row = self.row(0, "recorded")
            row["trace"].insert(0, dict(stage="simulated_handoff", outcome=state))
            self.assertEqual(audit.outcome(row)["checks"]["simulated_handoff"], {state: 1})

    def test_single_notification_proof_follows_only_one_contiguous_event(self):
        refs = [dict(self.refs[0], turn_index=i, turn_id=f"turn-{i}") for i in range(1, 4)]
        event = "abcd1234-1234-1234-1234-123456abcdef"
        other = "eeee1234-1234-1234-1234-123456abcdef"

        def row(i, number=event, notify=False):
            entry = dict(self.row(0, "escalation" if notify else "recorded"), **refs[i])
            entry["simulated_reply"] = "关联记录　" + number if notify else f"已受理〔{number}〕"
            key = sha256(("nsag-handoff:" + number).encode()).hexdigest()[:16]
            trace = [dict(stage="simulated_handoff", outcome="notified" if notify else "existing_open",
                          sources=[key])]
            if notify:
                trace.insert(0, dict(stage="simulated_handoff", outcome="registered"))
            entry["trace"][:0] = trace
            return entry

        first, second, third = row(0, notify=True), row(1), row(2)
        clean = self.write([first, second, third])
        report = audit.report(refs, [clean])
        self.assertEqual([t["runs"][0]["handoff_chain"] for t in report["turns"]],
                         ["single_notification", "same_event", "same_event"])
        public = json.dumps(report)
        self.assertNotIn(event, public)
        self.assertNotIn(first["trace"][1]["sources"][0], public)
        legacy = row(1)
        del legacy["trace"][0]["sources"]
        conflict = row(0, notify=True)
        conflict["trace"].insert(1, dict(stage="simulated_handoff", outcome="blocked"))
        for rows in ([first, second, row(2, other)], [first, second, row(2, notify=True)],
                     [first, second, dict(third, simulated_reply=f"已受理〔{other}〕")],
                     [first, second, dict(third, simulated_reply="未核对 " + event)],
                     [first, legacy, third], [first, third], [second, third], [conflict, second, third],
                     [first, dict(second, trace=second["trace"][:-1]), third]):
            with self.subTest(count=len(rows)):
                report = audit.report(refs, [clean, self.write(rows, "bad")])
                self.assertEqual(report["turns"][2]["runs"][1]["handoff_chain"], "unconfirmed")
                self.assertTrue(report["turns"][2]["status_changed"])
        adjacent = [first, dict(second, case_id="another"), dict(third, case_id="another")]
        split = [{k: row[k] for k in audit.KEYS} for row in adjacent]
        report = audit.report(split, [self.write(adjacent)])
        self.assertEqual(report["turns"][2]["runs"][0]["handoff_chain"], "unconfirmed")

    def test_direct_handoff_retains_provider_failure_without_counting_it_as_model_work(self):
        for cause in ("provider_usage_limit", "provider_unavailable"):
            row = self.row(0, "escalation")
            runtime = dict(stage="runtime", outcome="failed")
            host = dict(stage="direct_handoff", origin="host", outcome=cause)
            row["trace"][:0] = [dict(stage="simulated_handoff", outcome=s)
                                for s in ("registered", "notified")]
            result = audit.outcome(dict(row, trace=[runtime, host, *row["trace"]]))
            self.assertEqual(result["provider_failure"], cause)
            self.assertEqual(result["output"], "escalation")
            self.assertEqual(result["direct_handoff"], "host")
            rejected = dict(row, trace=[runtime, *row["trace"][:2], host, *row["trace"][2:]])
            self.assertNotIn("direct_handoff", audit.outcome(rejected))
            for pre in ([host], [host, runtime], [runtime, host, host], [runtime, dict(host, origin="mcp")],
                        [dict(runtime, outcome="ok"), host], [runtime, dict(host, outcome="private")]):
                result = audit.outcome(dict(row, trace=[*pre, *row["trace"]]))
                self.assertNotIn("direct_handoff", result)
                self.assertNotIn("private", json.dumps(result))

    def test_same_turn_withdrawal_does_not_inherit_the_first_index_lookup(self):
        refs = audit.selection(["synthetic-regression"], ["SYN-20261220-ISSUE-WITHDRAW-001"])
        self.assertEqual([ref["turn_index"] for ref in refs], [1, 2, 3])
        rows = [dict(self.row(0), **{k: ref[k] for k in audit.KEYS}) for ref in refs]
        rows[0]["trace"][:0] = [dict(stage="issue_index", outcome="matched"),
                                dict(stage="issue_status", outcome="index_only")]
        rows[2]["trace"].insert(0, dict(stage="issue_status", outcome="withdrawn"))
        report = audit.report(refs, [self.write(rows[:2]), self.write(rows, "complete")])
        first, second, third = report["turns"]
        self.assertEqual(first["runs"][1]["checks"]["issue_index"], {"matched": 1})
        self.assertNotIn("checks", second["runs"][1])
        self.assertEqual(third["runs"][0], audit.MISSING)
        self.assertEqual(third["runs"][1]["checks"], {"issue_status": {"withdrawn": 1}})
        self.assertEqual(report["semantic"], "unscored")

    def test_source_and_ticket_operations_are_not_delivery_or_verification(self):
        row = self.row(0, "recorded")
        row["trace"][:0] = [
            dict(stage="source_tool", outcome="release"),
            dict(stage="source_tool", outcome="client"),
            dict(stage="source", outcome="no_match"),
            dict(stage="source", outcome="no_source_files"),
            dict(stage="source", outcome="unavailable"),
            dict(stage="source", outcome="matched", sources=["a"*16]),
            dict(stage="source_reply", outcome="locations"),
            dict(stage="issue_lookup", outcome="no_match"),
            dict(stage="issue_lookup", outcome="private-project"),
            dict(stage="issue_index", outcome="matched"),
            dict(stage="issue_index", outcome="no_match"),
            dict(stage="issue_index", outcome="unavailable"),
            dict(stage="issue_index", outcome="unknown-project"),
            dict(stage="issue_status", outcome="index_only"),
            dict(stage="issue_status", outcome="withdrawn"),
            dict(stage="issue_status", outcome="forbidden"),
            dict(stage="issue_status", outcome="forbidden"),
            dict(stage="issue_body", outcome="unverified"),
            dict(stage="issue_attachment", outcome="not_read"),
            dict(stage="issue_reply", outcome="notice"),
        ]
        res = audit.outcome(row)
        self.assertEqual(res["checks"], {
            "source_tool": {"release": 1, "client": 1},
            "source": {"matched": 1, "no_match": 1, "no_source_files": 1, "unavailable": 1},
            "source_reply": {"locations": 1},
            "issue_lookup": {"no_match": 1},
            "issue_index": {"matched": 1, "no_match": 1, "unavailable": 1},
            "issue_status": {"index_only": 1, "withdrawn": 1, "forbidden": 2},
            "issue_body": {"unverified": 1}, "issue_attachment": {"not_read": 1},
            "issue_reply": {"notice": 1},
        })
        self.assertEqual(res["output"], "recorded")
        self.assertNotIn("accepted_by", res)
        row["trace"][-1]["outcome"] = "unknown"
        self.assertEqual(audit.outcome(row)["delivery"], "unknown")
        self.assertNotIn("checks", audit.outcome(self.row(0)))

    def test_source_and_ticket_counts_do_not_leak_private_data(self):
        row = self.row(0, "recorded")
        row["trace"][:0] = [dict(stage=k, outcome="internal-details") for k in
                             ("issue_status", "issue_body", "issue_attachment", "source", "source_tool", "issue_reply")]
        self.assertNotIn("checks", audit.outcome(row))
        row["trace"].insert(0, dict(stage="source", outcome="missing_snapshot"))
        row["trace"].insert(0, dict(stage="issue_status", outcome="unavailable"))
        row["trace"].insert(0, dict(stage="issue_attachment", outcome="read"))
        result = audit.outcome(row)
        self.assertEqual(result["checks"], {
            "source": {"missing_snapshot": 1}, "issue_status": {"unavailable": 1},
            "issue_attachment": {"read": 1},
        })
        self.assertNotIn("internal-details", str(result))

    def test_client_login_after_rejected_draft(self):
        row = self.row(0)
        row["trace"][:1] = [dict(stage="repair", outcome="login_scope"),
                            dict(stage="client_login", outcome="accepted", sources=["1234567890abcdef"])]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "client_login")
        self.assertIn("repair/login_scope", result["validation"])

    def test_client_identity_requires_an_opened_matrix_page(self):
        row = self.row(0)
        page = "b"*16
        row["trace"][:1] = [dict(stage="client_match", outcome="later_page", origin="host", sources=[page]),
                            dict(stage="client_read", outcome="ok", origin="host", sources=[page]),
                            dict(stage="client_identity", outcome="accepted", sources=[page])]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "client_identity")
        self.assertEqual(result["citations"]["host_client_later_page"],
                         {"shown": 1, "opened": 1, "accepted": 1})
        self.assertEqual(result["citations"]["in_mcp_read"], 0)

    def test_client_login_rejection_does_not_disclose_messages(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [dict(stage="client_login_scope", outcome=reason)
                            for reason in ("not_opened", "private text", "ambiguous", "product_scope")]
        self.assertEqual(audit.outcome(row).get("validation"),
                         ["client_login_scope/not_opened", "client_login_scope/ambiguous", "client_login_scope/product_scope"])

    def test_client_answer_scope_is_not_a_login_or_tool_failure(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [dict(stage="guidance", outcome="client_scope")]
        self.assertIn("guidance/client_scope", audit.outcome(row)["validation"])

    def test_client_comparison_reports_validation_without_model_text(self):
        row = self.row(0, "fallback")
        reasons = ["incomplete", "client_scope", "evidence", "procedure", "identifier", "length"]
        row["trace"][:0] = [dict(stage="client_comparison", outcome=reason)
                            for reason in [*reasons, "private text"]]
        self.assertEqual(audit.outcome(row)["validation"],
                         ["client_comparison/" + reason for reason in reasons])

    def test_client_checklist_is_not_model_guidance(self):
        row = self.row(0)
        pages = ["a"*16, "b"*16]
        row["trace"][:1] = [dict(stage="client_read", outcome="ok", origin="host", sources=[p]) for p in pages]
        row["trace"][2:2] = [dict(stage="client_comparison", outcome="incomplete"),
                             dict(stage="client_checklist", outcome="accepted", sources=pages)]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "client_checklist")
        self.assertEqual(result["citations"]["in_client_read"], 2)
        self.assertEqual(result["validation"], ["client_comparison/incomplete"])

    def test_site_confirmation_is_distinct_from_generated_guidance(self):
        event = dict(stage="deployment_review", outcome="site_confirmation")
        row = self.row(0, "recorded")
        row["trace"].insert(0, event)
        self.assertEqual(audit.outcome(row)["output"], "recorded")
        row["trace"].insert(0, dict(stage="reply_context", outcome="continued"))
        result = audit.outcome(row)
        self.assertEqual(result["output"], "site_confirmation")
        self.assertNotIn("accepted_by", result)
        self.assertNotIn("citations", result)
        for status in ("fallback", "timeout", "composed"):
            other = self.row(0, status)
            other["trace"][:0] = row["trace"][:2]
            self.assertNotEqual(audit.outcome(other)["output"], "site_confirmation")

    def test_deployment_scope_reasons_do_not_copy_arbitrary_data(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [dict(stage="deployment_scope", outcome=reason)
                            for reason in ("missing_interface", "private-value", "other_tool")]
        self.assertEqual(audit.outcome(row)["validation"],
                         ["deployment_scope/missing_interface", "deployment_scope/other_tool"])

    def test_answer_origin_separates_accepted_first_and_rebuilt_guidance(self):
        for stage in ("structure_repair", "citation_repair"):
            row = self.row(0)
            row["trace"][:0] = [dict(stage="runtime", outcome="ok")]
            first = audit.outcome(row)
            self.assertEqual(first["answer_origin"], "model_first")
            row["trace"][0]["outcome"] = "failed" if stage == "structure_repair" else "ok"
            row["trace"][1:1] = [dict(stage="repair_runtime", outcome="ok"),
                                 dict(stage=stage, outcome="valid_structure")]
            rebuilt = audit.outcome(row)
            self.assertEqual(rebuilt["accepted_by"], "guidance")
            self.assertEqual(rebuilt["answer_origin"], "model_repair")
        row = self.row(0, "repaired")
        row["trace"][:0] = [dict(stage="runtime", outcome="ok"),
                            dict(stage="guidance", outcome="restricted_markup"),
                            dict(stage="repair_runtime", outcome="ok")]
        self.assertEqual(audit.outcome(row)["answer_origin"], "model_repair")

    def test_answer_origin_distinguishes_direct_check_from_host_recovery(self):
        row = self.row(0)
        accepted, execute, delivery = row["trace"]
        accepted.update(stage="probe_check", sources=["a" * 16])
        marker = dict(stage="answer_path", outcome="host_direct")
        first = dict(stage="runtime", outcome="ok")
        retry = dict(stage="repair_runtime", outcome="failed")
        row["trace"] = [accepted, marker, execute, delivery]
        self.assertEqual(audit.outcome(row)["answer_origin"], "host_direct")
        row["trace"] = [first, dict(stage="guidance", outcome="unverified_claim"), retry,
                        dict(stage="repair", outcome="timeout"), accepted, execute, delivery]
        self.assertEqual(audit.outcome(row)["answer_origin"], "host_checked")
        fallback = self.row(0, "fallback")
        fallback["trace"][:0] = [first, dict(stage="guidance", outcome="restricted_markup")]
        self.assertEqual(audit.outcome(fallback)["answer_origin"], "host_fallback")
        for events in ([accepted], [marker, accepted], [first, accepted, marker], [retry, accepted, marker],
                       [dict(stage="guidance", outcome="private_or_invalid"), accepted, marker],
                       [dict(stage="repair_passages", outcome="selected", sources=["a" * 16]), accepted, marker],
                       [accepted, marker, marker], [dict(stage="mcp_dispatch", outcome="called"), accepted, marker],
                       [dict(stage="read_document", outcome="ok", origin="mcp"), accepted, marker]):
            row["trace"] = [*events, execute, delivery]
            self.assertEqual(audit.outcome(row)["answer_origin"], "unknown", events)

    def test_direct_plans_require_accepted_sources_from_earlier_host_reads(self):
        a, b, extra = "a"*16, "b"*16, "e"*16
        row = self.row(0)
        _, execute, delivery = row["trace"]
        read = dict(stage="read_document", outcome="ok", origin="host", sources=[extra, a])
        marker = dict(stage="answer_path", outcome="host_direct")
        for stage in ("deployment_check", "access_intake"):
            accepted = dict(stage=stage, outcome="accepted", sources=[b, a])
            supplement = dict(read, sources=[b])
            if stage == "access_intake":
                supplement.update(stage="management_authentication", outcome="matched")

            def origin(*events):
                row["trace"] = [*events, execute, delivery]
                return audit.outcome(row)["answer_origin"]

            self.assertEqual(origin(read, supplement, accepted, marker), "host_direct")
            self.assertEqual(origin(read, dict(accepted, sources=[a]), marker), "host_direct")
            self.assertEqual(origin(dict(stage="runtime", outcome="ok"), read, supplement, accepted),
                             "host_checked")
            auth = dict(read, stage="management_authentication", outcome="matched", sources=[a, b])
            self.assertEqual(origin(auth, accepted, marker), "unknown")
            if stage == "deployment_check":
                self.assertEqual(origin(read, auth, accepted, marker), "unknown")
            for events in (
                [accepted, marker], [read, accepted, marker], [read, accepted, supplement, marker],
                [read, dict(supplement, origin="mcp"), accepted, marker],
                [dict(read, stage="retrieval"), supplement, accepted, marker],
                [dict(read, outcome="unavailable"), supplement, accepted, marker],
                [dict(read, origin="unknown"), supplement, accepted, marker],
                [read, dict(accepted, sources=[]), marker],
                [read, dict(stage=stage, outcome="accepted"), marker],
                [read, dict(accepted, sources=[a, a]), marker],
            ):
                with self.subTest(stage=stage, events=events):
                    self.assertEqual(origin(*events), "unknown")

    def test_answer_origin_requires_consistent_events_and_receipt(self):
        row = self.row(0)
        approved, execute, delivery = row["trace"]
        runtime = dict(stage="runtime", outcome="ok")
        for events in (
                [approved], [approved, runtime], [runtime, runtime, approved],
                [dict(runtime, outcome="failed"), approved],
                [runtime, dict(stage="failure_reply", outcome="retry"), approved],
                [runtime, dict(stage="repair_runtime", outcome="failed"), approved],
                [runtime, dict(stage="guidance", outcome="unverified_claim"), approved],
                [runtime, dict(stage="verification", outcome="unknown_evidence"), approved],
                [runtime, dict(stage="repair_runtime", outcome="ok"), approved],
                [runtime, dict(stage="citation_repair", outcome="valid_structure"), approved],
                [runtime, dict(stage="answer_path", outcome="host_direct"), approved],
                [runtime, dict(stage="answer_path", outcome="private-value"), approved]):
            row["trace"] = [*events, execute, delivery]
            self.assertEqual(audit.outcome(row)["answer_origin"], "unknown", events)
        for state in ("unknown", "failed"):
            row["trace"] = [runtime, approved, execute, dict(delivery, outcome=state)]
            self.assertEqual(audit.outcome(row)["answer_origin"], "unknown")
        row["trace"] = [runtime, approved, execute, delivery]
        self.assertEqual(audit.outcome(dict(row, execution_failed=True))["answer_origin"], "unknown")
        for failure in ("repair_result", "repair_citations"):
            row["trace"] = [runtime, dict(stage="repair_runtime", outcome="ok"),
                            dict(stage=failure, outcome="invalid_result"), dict(stage="repair", outcome="accepted"),
                            execute, delivery]
            self.assertEqual(audit.outcome(row)["answer_origin"], "unknown")

    def test_report_aggregates_answer_origins_without_regrading_or_changing_composition_counts(self):
        first = self.row(0)
        first["trace"].insert(0, dict(stage="runtime", outcome="ok"))
        rebuilt = self.row(0)
        rebuilt["trace"][:0] = [dict(stage="runtime", outcome="ok"),
                                dict(stage="repair_runtime", outcome="ok"),
                                dict(stage="citation_repair", outcome="valid_structure")]
        direct = self.row(1)
        direct["trace"][0]["stage"] = "probe_check"
        direct["trace"].insert(1, dict(stage="answer_path", outcome="host_direct"))
        checked = self.row(1)
        checked["trace"][0]["stage"] = "probe_check"
        checked["trace"].insert(0, dict(stage="runtime", outcome="ok"))
        one = self.write([first, direct, self.row(2, "fallback")])
        two = self.write([rebuilt, checked, self.row(2, "timeout"), self.row(3)], "b")
        report = audit.report(self.refs, [one, two])
        self.assertEqual(report["semantic"], "unscored")
        self.assertEqual(report["runs"][0]["answer_origins"]["synthetic-regression"],
                         {"model_first": 1, "host_direct": 1, "host_fallback": 1, "unknown": 1})
        self.assertEqual(report["runs"][1]["answer_origins"]["synthetic-regression"],
                         {"model_repair": 1, "host_checked": 1, "unknown": 2})
        self.assertEqual(report["runs"][1]["counts"]["synthetic-regression"]["composed"], 3)
        self.assertEqual(report["turns"][3]["runs"][0]["answer_origin"], "unknown")
        for turn in report["turns"][:2]:
            self.assertTrue(turn["status_changed"])
            self.assertEqual(turn["composition_changes"], [])
        self.assertNotIn("private-", json.dumps(report))

    def test_rebuilt_citations_are_not_original_draft_or_proof_of_acceptance(self):
        for stage in ("structure_repair", "citation_repair"):
            for status in ("composed", "fallback"):
                row = self.row(0, status)
                row["trace"][0]["sources"] = ["a"*16]
                row["trace"][:0] = [dict(stage="repair_passages", outcome="selected", sources=["a"*16]),
                                    dict(stage=stage, outcome="valid_structure")]
                result = audit.outcome(row)
                self.assertEqual(result["output"], status)
                self.assertNotIn("draft", result["citations"])
                self.assertEqual(result["citations"]["rebuilt"], 1)
                self.assertEqual("accepted" in result["citations"], status == "composed")

    def test_link_is_a_simulated_delivery_attribute(self):
        row = self.row(0)
        event = dict(stage="published_link", outcome="attached", sources=["a"*16])
        row["trace"].insert(-1, event)
        self.assertEqual("attached", audit.outcome(row)["published_link"])
        self.assertNotIn("a"*16, json.dumps(audit.outcome(row)))
        row["trace"][-2] = dict(stage="published_link", outcome="absent")
        self.assertEqual("absent", audit.outcome(row)["published_link"])
        for invalid in (dict(event, sources=[]), dict(event, sources=["private URL"]),
                        dict(event, outcome="absent"), dict(event, outcome="unexpected")):
            row["trace"][-2] = invalid
            with self.assertRaises(ValueError):
                audit.outcome(row)
        reused = self.row(0, "reused")
        reused["trace"].insert(-1, event)
        self.assertEqual("unconfirmed", audit.outcome(reused)["output"])
        for kind in ("fallback", "timeout"):
            row = self.row(0, kind)
            row["trace"].insert(-1, event)
            with self.assertRaises(ValueError):
                audit.outcome(row)
        row = self.row(0)
        row["trace"].insert(0, event)
        with self.assertRaises(ValueError):
            audit.outcome(row)

    def test_command_inference_keeps_both_rejection_stages(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="markup_check", outcome="version_comparison"),
            dict(stage="markup_check", outcome="private-draft"),
            dict(stage="privacy_check", outcome="placeholder"),
            dict(stage="privacy_check", outcome="private-value"),
            dict(stage="claim_check", outcome="usage_phrase"),
            dict(stage="guidance", outcome="command_inference"),
            dict(stage="repair", outcome="command_inference"),
            dict(stage="repair", outcome="private-command"),
        ]
        self.assertEqual(audit.outcome(row).get("validation"),
                         ["markup_check/version_comparison", "privacy_check/placeholder", "claim_check/usage_phrase",
                          "guidance/command_inference", "repair/command_inference"])

    def test_repair_does_not_hide_scope_or_stage_rejections(self):
        for stage, reason in (("guidance", "command_scope"), ("repair", "deployment_stage"),
                              ("client_login", "login_scope")):
            row = self.row(0, "fallback")
            row["trace"][:0] = [dict(stage=stage, outcome=reason), dict(stage=stage, outcome="raw-answer")]
            self.assertEqual(audit.outcome(row).get("validation"), [f"{stage}/{reason}"])

    def test_rejected_draft_and_invalid_model_results_keep_only_fixed_reasons(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="model_result", outcome="answer_schema"),
            dict(stage="citation_repair", outcome="valid_structure"),
            dict(stage="citation_repair", outcome="private-handle"),
            dict(stage="model_result", outcome="unexpected_shape"),
            dict(stage="guidance", outcome="absent_client"),
            dict(stage="guidance", outcome="menu_change"),
            dict(stage="repair", outcome="reachability_inference"),
            dict(stage="repair_result", outcome="trailing_data"),
            dict(stage="repair_result", outcome="unexpected_shape"),
            dict(stage="verification", outcome="unknown_evidence"),
            dict(stage="repair_result", outcome="private-response"),
        ]
        self.assertEqual(audit.outcome(row)["validation"], [
            "model_result/answer_schema", "citation_repair/valid_structure", "guidance/absent_client", "guidance/menu_change", "repair/reachability_inference",
            "repair_result/trailing_data", "repair_result/unexpected_shape", "verification/unknown_evidence",
        ])

    def test_probe_rejections_survive_repair_audit(self):
        for reason in ("probe_capture", "probe_basis", "probe_origin"):
            row = self.row(0, "fallback")
            row["trace"][:0] = [dict(stage=stage, outcome=reason) for stage in ("guidance", "repair")]
            self.assertEqual(audit.outcome(row)["validation"], ["guidance/" + reason, "repair/" + reason])

    def test_model_item_diagnostics_are_bounded_and_backwards_compatible(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="model_result", outcome="answer_item"),
            dict(stage="model_result", outcome="guidance_missing_evidence"),
            dict(stage="model_result", outcome="guidance_missing_evidence:private-id"),
            dict(stage="repair_result", outcome="guidance_empty_text"),
            dict(stage="repair_result", outcome="clarify_mixed_fields"),
        ]
        self.assertEqual(audit.outcome(row)["validation"], [
            "model_result/answer_item", "model_result/guidance_missing_evidence",
            "repair_result/guidance_empty_text", "repair_result/clarify_mixed_fields",
        ])

    def test_support_diagnostics_keep_known_categories_only(self):
        row = self.row(0, "fallback")
        categories = ["support", "support_title", "support_role", "support_question", "support_negative",
                      "compatibility", "compatibility_question", "compatibility_negative"]
        row["trace"][:0] = [dict(stage="claim_check", outcome=v) for v in categories + ["support_private"]]
        self.assertEqual(audit.outcome(row)["validation"], ["claim_check/" + v for v in categories])

    def test_management_diagnostics_keep_categories_only(self):
        row = self.row(0, "fallback")
        categories = ["already_given", "premature_promise", "tcp_mandate", "public_exposure",
                      "authentication_inference", "scope_missing", "certificate_change", "intranet_inference",
                      "unconfirmed_port", "unpublished_resource", "unrequested_proxy", "unrequested_change", "route_target"]
        row["trace"][:0] = [dict(stage="management_check", outcome=v) for v in categories + ["draft-private"]]
        self.assertEqual(audit.outcome(row)["validation"], ["management_check/" + v for v in categories])
        row = self.row(0, "fallback")
        row["trace"][:0] = [dict(stage="access_planning", outcome=v) for v in
                           ("selected", "different_subject", "unknown", "no_eligible_direction")]
        self.assertEqual(audit.outcome(row)["validation"],
                         ["access_planning/different_subject", "access_planning/no_eligible_direction"])

    def test_access_verification_counts_only_accepted_originals_after_rejected_repair(self):
        route, other, check = "1"*16, "2"*16, "3"*16
        draft = [route, other, check]
        row = self.row(0)
        row["trace"][:1] = [
            dict(stage="management_procedure", outcome="matched", sources=[route, check]),
            dict(stage="retrieval", outcome="ok", sources=[route]),
            dict(stage="read_document", outcome="ok", sources=[route, other]),
            dict(stage="guidance", outcome="private_or_invalid", sources=draft),
            dict(stage="repair_passages", outcome="selected", sources=draft),
            dict(stage="repair", outcome="unverified_claim", sources=draft),
            dict(stage="access_verification", outcome="accepted", sources=[route, check]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["output"], "composed")
        self.assertEqual(result["accepted_by"], "access_verification")
        self.assertEqual(result["validation"], ["guidance/private_or_invalid", "repair/unverified_claim"])
        self.assertEqual(result["citations"], {
            "draft": 3, "selected": 3, "in_selection": 2, "accepted": 2, "dropped": 1, "in_read": 2, "in_search": 1,
            "management_procedure": {"shown": 2, "draft": 2, "accepted": 2},
        })
        self.assertNotIn(check, json.dumps(result))
        row["trace"][5]["outcome"] = "accepted"
        self.assertEqual(audit.outcome(row)["output"], "unconfirmed")

    def test_access_intake_and_authentication_require_separate_evidence(self):
        route, cert = "1"*16, "2"*16
        row = self.row(0)
        row["trace"][:1] = [
            dict(stage="management_direction", outcome="matched", sources=[route]),
            dict(stage="management_authentication", outcome="matched", sources=[cert]),
            dict(stage="access_intake", outcome="accepted", sources=[route]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["output"], "composed")
        self.assertEqual(result["accepted_by"], "access_intake")
        self.assertEqual(result["citations"]["management_authentication"]["accepted"], 0)
        row["trace"][2] = dict(stage="guidance", outcome="accepted", sources=[route, cert])
        self.assertEqual(audit.outcome(row)["citations"]["in_read"], 2)
        row["trace"][1]["outcome"] = "no_exact_row"
        result = audit.outcome(row)
        self.assertEqual(result["citations"]["in_read"], 1)
        self.assertEqual(result["validation"], ["management_authentication/no_exact_row"])

    def test_access_repair_selection_records_only_observed_overlap_on_failure(self):
        route, cert = "1"*16, "2"*16
        row = self.row(0, "timeout")
        row["trace"][:0] = [
            dict(stage="management_direction", outcome="matched", sources=[route]),
            dict(stage="management_authentication", outcome="matched", sources=[cert]),
        ]
        self.assertNotIn("selected", audit.outcome(row)["citations"]["management_direction"])
        row["trace"].insert(2, dict(stage="repair_passages", outcome="selected", sources=[route]))
        state = audit.outcome(row)
        self.assertEqual(state["output"], "failed")
        self.assertEqual(state["citations"]["management_direction"], {"shown": 1, "selected": 1, "draft": 0})
        self.assertEqual(state["citations"]["management_authentication"], {"shown": 1, "selected": 0, "draft": 0})

    def test_listener_row_is_an_original_not_automatically_a_citation(self):
        row = self.row(0)
        row["trace"][:1] = [
            dict(stage="management_listener", outcome="matched", sources=["1"*16]),
            dict(stage="guidance", outcome="accepted", sources=["2"*16]),
        ]
        result = audit.outcome(row)["citations"]
        self.assertEqual(result["management_listener"], {"shown": 1, "draft": 0, "accepted": 0})
        row["trace"][1]["sources"].append("1"*16)
        result = audit.outcome(row)["citations"]
        self.assertEqual(result["in_read"], 1)
        self.assertEqual(result["management_listener"]["accepted"], 1)

    def test_general_management_read_is_not_a_versioned_procedure(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [dict(stage="management_direction", outcome="matched", sources=["1"*16])]
        result = audit.outcome(row)
        self.assertEqual(result["fallback_evidence"], "after_read")
        self.assertEqual(result["citations"]["management_direction"]["shown"], 1)
        self.assertNotIn("management_procedure", result["citations"])

    def test_management_procedure_is_read_only_when_matched_and_not_proof_of_acceptance(self):
        route, check = "a"*16, "b"*16
        event = dict(stage="management_procedure", outcome="matched", sources=[route, check])
        row = self.row(0)
        row["trace"][0]["sources"] = [check]
        row["trace"].insert(0, event)
        self.assertEqual(audit.outcome(row)["citations"]["in_read"], 1)
        fallback = self.row(0, "fallback")
        fallback["trace"][:0] = [
            event, dict(stage="retrieval", outcome="ok", sources=[route]),
            dict(stage="access_verification", outcome="unverified_claim", sources=[route, check]),
            dict(stage="access_verification", outcome="private-draft"),
        ]
        result = audit.outcome(fallback)
        self.assertEqual(result["fallback_evidence"], "after_read")
        self.assertNotIn("accepted", result["citations"]["management_procedure"])
        self.assertEqual(result["validation"], ["access_verification/unverified_claim"])
        event["sources"] = ["private-id"]
        with self.assertRaises(ValueError):
            audit.outcome(row)
        event["sources"] = [route, check]
        for status in ("unavailable", "ambiguous", "no_link", "incomplete", "private-value"):
            event["outcome"] = status
            self.assertEqual(audit.outcome(row)["citations"]["in_read"], 0)
            result = audit.outcome(fallback)
            self.assertEqual(result["fallback_evidence"], "after_search")
            self.assertNotIn("private-", json.dumps(result))

    def test_other_read_and_worker_diagnostics_use_named_events_only(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="deployment_rows", outcome="matched", sources=["a"*16]),
            dict(stage="guidance", outcome="repair_failed"),
            dict(stage="verification", outcome="private-error"),
            dict(stage="verification", outcome="invalid_decision"),
            dict(stage="verification", outcome="snapshot_not_current"),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["fallback_evidence"], "after_read")
        self.assertEqual(result["validation"], ["guidance/repair_failed", "verification/invalid_decision",
                                                 "verification/snapshot_not_current"])

    def test_skill_attempts_keep_failure_codes_and_observed_order_only(self):
        row = self.row(0)
        search = dict(stage="retrieval", outcome="ok")
        read = dict(stage="skill_read", outcome="ok", sources=["76ad5f1e123fb358"])
        row["trace"][:0] = [dict(stage="skill_read", outcome=v, path="private-path") for v in
                           ("invalid_start", "invalid_path", "unavailable", "invalid_path", "private-failure")]
        attempts = audit.outcome(row)["references"]
        self.assertEqual(attempts["skill_failures"], {"invalid_start": 1, "invalid_path": 2, "unavailable": 1})
        self.assertNotIn("first_skill", attempts)
        self.assertEqual(attempts["skills_read"], [])
        self.assertNotIn("private", json.dumps(attempts))
        for events, expected in (([read, search, read], "before_search"), ([search, read], "after_search")):
            result = audit.outcome(dict(row, trace=events + row["trace"]))
            self.assertEqual(result["references"]["first_skill"], expected)
            self.assertNotIn("first_mcp_skill", result["references"])
            self.assertNotIn("skill_activity", result)
            self.assertEqual(result["references"]["skills_read"], ["nsag-client-support"])
            self.assertNotIn("citations", result)

    def test_runtime_and_correction_timings_are_separate_from_total(self):
        row = self.row(0, "repaired")
        self.assertNotIn("elapsed_ms", audit.outcome(row))
        row["trace"][-2]["elapsed_ms"] = 500
        row["trace"][:0] = [
            dict(stage="runtime", outcome="ok", elapsed_ms=330),
            dict(stage="repair_runtime", outcome="ok", elapsed_ms=120),
        ]
        self.assertEqual(audit.outcome(row)["elapsed_ms"], {"runtime": 330, "repair_runtime": 120, "execute": 500})
        row["trace"].insert(0, dict(stage="runtime", outcome="ok", elapsed_ms=330))
        for value in (None, "private", False, -1):
            row["trace"][2]["elapsed_ms"] = value
            self.assertEqual(audit.outcome(row)["elapsed_ms"], {"execute": 500})
        row["trace"][2].update(outcome="failed", elapsed_ms=0)
        self.assertEqual(audit.outcome(row)["elapsed_ms"], {"repair_runtime": 0, "execute": 500})

    def test_mcp_dispatch_distinguishes_attempts_from_knowledge_evidence(self):
        idle = dict(stage="mcp_dispatch", outcome="idle")
        called = dict(stage="mcp_dispatch", outcome="called")
        host = dict(stage="read_document", outcome="ok", origin="host", sources=["a"*16])
        hit = dict(stage="retrieval", outcome="ok", origin="mcp", sources=["a"*16])
        for expected, events in (
            ("not_called", [host, idle]),
            ("called_no_evidence", [host, called]),
            ("called_no_evidence", [dict(stage="retrieval", outcome="leads_only", origin="mcp"), called]),
            ("called_no_evidence", [dict(stage="client_read", outcome="reference_only", origin="mcp"), called]),
            ("called_no_evidence", [dict(stage="skill_read", outcome="ok", origin="mcp", sources=["a"*16]), called]),
            ("evidence", [host, hit, called]),
            ("evidence", [dict(hit, outcome="partial"), called]),
            ("evidence", [dict(host, origin="mcp"), called]),
            ("evidence", [dict(hit, stage="client_read"), called]),
            ("unknown", [host]),
            ("unknown", [hit]),
            ("unknown", [hit, idle]),
            ("unknown", [called, hit]),
            ("unknown", [called, idle]),
            ("unknown", [dict(hit, origin="private"), called]),
            ("unknown", [dict(idle, outcome="private")]),
        ):
            with self.subTest(events=events):
                row = self.row(0, "unverified_output")
                row["trace"][:0] = events
                result = audit.outcome(row)
                self.assertEqual(result["mcp_knowledge"], expected)
                self.assertNotIn("private", json.dumps(result))

    def test_prefetch_is_not_an_mcp_search_or_original_read(self):
        row = self.row(0)
        original, other = "a"*16, "b"*16
        row["trace"][0]["sources"] = [original]
        row["trace"][:0] = [
            dict(stage="retrieval", outcome="ok", origin="host", sources=[original]),
            dict(stage="read_document", outcome="ok", origin="host", sources=[original]),
            dict(stage="skill_catalog", outcome="available"),
            dict(stage="skill_read", outcome="ok", origin="mcp", sources=["76ad5f1e123fb358"]),
            dict(stage="retrieval", outcome="ok", origin="mcp", sources=[original, other]),
            dict(stage="read_document", outcome="ok", origin="mcp", sources=[other]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["references"]["first_skill"], "after_search")
        self.assertEqual(result["references"]["first_mcp_skill"], "before_search")
        self.assertEqual(result["knowledge_activity"], {
            "host": ["retrieval", "read_document"], "mcp": ["skill_read", "retrieval", "read_document"]})
        self.assertEqual(result["citations"], {
            "draft": 1, "accepted": 1, "in_search": 1, "in_read": 1,
            "in_host_search": 1, "in_host_read": 1, "in_mcp_search": 1, "in_mcp_read": 0})
        del row["trace"][3:6]
        row["trace"].insert(2, dict(stage="diagnostic_lookup", outcome="matched"))
        result = audit.outcome(row)
        self.assertEqual(result["knowledge_activity"]["mcp"], [])
        self.assertNotIn("first_mcp_skill", result["references"])
        self.assertEqual(result["skill_activity"], {
            "catalog_available": True, "host_reads": 1, "diagnostic_preload": True,
            "mcp_attempts": 0, "mcp_ok": 0, "mcp_partial": 0})
        # A later automatic read cannot substantiate an earlier lookup.
        row["trace"][1], row["trace"][2] = row["trace"][2], row["trace"][1]
        self.assertNotIn("diagnostic_preload", audit.outcome(row)["skill_activity"])

    def test_skill_activity_reports_attempts_without_inferring_success_or_order(self):
        row = self.row(0)
        row["trace"][:0] = [
            dict(stage="skill_catalog", outcome="available"),
            dict(stage="retrieval", outcome="ok", origin="mcp"),
            dict(stage="skill_read", outcome="invalid_path", origin="mcp", path="private-path"),
            dict(stage="read_document", outcome="ok", origin="host"),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["skill_activity"], {
            "catalog_available": True, "host_reads": 1, "mcp_attempts": 1, "mcp_ok": 0, "mcp_partial": 0})
        self.assertNotIn("first_mcp_skill", result["references"])
        self.assertNotIn("private-", json.dumps(result))
        row["trace"][2]["origin"] = "host"
        row["trace"][2].update(outcome="ok", sources=["a"*16])
        result = audit.outcome(row)
        self.assertEqual(result["references"]["first_skill"], "after_search")
        self.assertNotIn("first_mcp_skill", result["references"])
        self.assertEqual(result["skill_activity"]["mcp_attempts"], 0)
        row["trace"][2].pop("origin")
        self.assertNotIn("skill_activity", audit.outcome(row))

    def test_mcp_skill_read_without_mcp_search_keeps_order_unknown(self):
        row = self.row(0)
        row["trace"][:0] = [
            dict(stage="retrieval", outcome="ok", origin="host"),
            dict(stage="skill_read", outcome="partial", origin="mcp", sources=["a"*16]),
            dict(stage="skill_read", outcome="ok", origin="mcp", sources=["a"*16]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["references"]["first_skill"], "after_search")
        self.assertNotIn("first_mcp_skill", result["references"])
        self.assertEqual(result["skill_activity"], {
            "catalog_available": False, "host_reads": 0, "mcp_attempts": 2, "mcp_ok": 1, "mcp_partial": 1})
        self.assertNotIn("a"*16, json.dumps(result))

    def test_old_mixed_and_unknown_origin_are_not_attributed_to_the_host(self):
        row = self.row(0)
        row["trace"][0]["sources"] = ["a"*16]
        read = dict(stage="read_document", outcome="ok", sources=["a"*16])
        row["trace"].insert(0, read)
        self.assertEqual(audit.outcome(row)["knowledge_activity"], "unknown")
        row["trace"].insert(0, dict(stage="retrieval", outcome="ok", origin="mcp"))
        for origin in (None, "private-origin", ["invalid"]):
            read["origin"] = origin
            result = audit.outcome(row)
            self.assertEqual(result["knowledge_activity"], "unknown")
            self.assertEqual(result["citations"], {"draft": 1, "accepted": 1, "in_read": 1, "in_search": 0})
            self.assertNotIn("private-", json.dumps(result))

    def test_client_and_skill_order_excludes_failed_and_reference_only_reads(self):
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="skill_read", outcome="invalid_path", origin="mcp"),
            dict(stage="client_search", outcome="guidance_found", origin="mcp"),
            dict(stage="client_read", outcome="reference_only", origin="mcp"),
            dict(stage="skill_read", outcome="partial", origin="mcp", sources=["76ad5f1e123fb358"]),
            dict(stage="read_document", outcome="unavailable", origin="mcp"),
            dict(stage="client_read", outcome="ok", origin="mcp", sources=["a"*16]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["references"]["first_mcp_skill"], "after_search")
        self.assertEqual(result["skill_activity"], {
            "catalog_available": False, "host_reads": 0, "mcp_attempts": 2, "mcp_ok": 0, "mcp_partial": 1})
        self.assertEqual(result["knowledge_activity"],
                         {"host": [], "mcp": ["client_search", "skill_read", "client_read"]})

    def test_reference_read_failures_and_path_reasons_are_separate(self):
        row = self.row(0)
        for stage, values in (
            ("reference_read", ["invalid_path", "invalid_path", "unavailable", "invalid_start", "empty"]),
            ("reference_path", ["missing", "preview", "fragment", "unavailable", "invalid_format", "line_too_long"]),
        ):
            row["trace"][:0] = [dict(stage=stage, outcome=v, path="private-path") for v in [*values, "private-path"]]
        report = audit.outcome(row)
        self.assertNotIn("private-path", json.dumps(report))
        refs = report["references"]
        self.assertEqual(refs["reference_failures"], {"invalid_start": 1, "invalid_path": 2, "unavailable": 1, "empty": 1})
        self.assertEqual(refs["reference_path_failures"], dict.fromkeys(
            ("missing", "preview", "fragment", "unavailable", "invalid_format", "line_too_long"), 1))
        self.assertNotIn("skill_failures", refs)
        self.assertEqual(refs["pages_read"], 0)

    def test_reference_search_distinguishes_multi_term_hits_and_failed_attempts(self):
        row = self.row(0, "fallback")
        outcomes = ["ok", "terms", "terms", "empty", "empty", "invalid_path", "invalid_query",
                    "unavailable", "invalid_start", "private-error"]
        row["trace"][:0] = [
            dict(stage="reference_search", outcome=v, origin="mcp", query="private-query", path="private-path")
            for v in outcomes
        ] + [dict(stage="mcp_dispatch", outcome="called")]
        report = audit.report(self.refs, [self.write([row])])
        result = report["turns"][0]["runs"][0]
        refs = result["references"]
        self.assertEqual(refs["searches"], 3)
        self.assertEqual(refs["multi_term_searches"], 2)
        self.assertEqual(refs["reference_search_failures"],
                         {"empty": 2, "invalid_path": 1, "invalid_query": 1, "unavailable": 1})
        self.assertNotIn("reference_failures", refs)
        self.assertEqual(refs["pages_read"], 0)
        self.assertEqual(result["mcp_knowledge"], "called_no_evidence")
        self.assertNotIn("citations", result)
        self.assertNotIn("private-", json.dumps(report))

    def test_reference_reads_are_observations_not_citations(self):
        row, catalog, legacy = [self.row(i, "fallback") for i in range(3)]
        catalog["trace"].insert(0, dict(stage="skill_catalog", outcome="available"))
        known, other = "76ad5f1e123fb358", "b"*16
        row["trace"][:0] = [
            dict(stage="skill_read", outcome="partial", sources=[known]),
            dict(stage="skill_read", outcome="ok", sources=[known]),
            dict(stage="skill_read", outcome="ok", sources=[other], skill="private-skill"),
            dict(stage="skill_read", outcome="partial", sources=[other]),
            dict(stage="skill_read", outcome="empty"),
            dict(stage="reference_search", outcome="ok"),
            dict(stage="reference_search", outcome="unavailable"),
            dict(stage="reference_read", outcome="ok"),
            dict(stage="reference_read", outcome="partial"),
            dict(stage="reference_read", outcome="empty"),
        ]
        report = audit.report(self.refs, [self.write([row, catalog, legacy])])
        read, listed, old = [turn["runs"][0] for turn in report["turns"][:3]]
        self.assertEqual(read["references"], {"skills_read": ["nsag-client-support"], "unknown_skills": 1,
                                              "skill_failures": {"empty": 1}, "reference_failures": {"empty": 1},
                                              "reference_search_failures": {"unavailable": 1},
                                              "pages_read": 2, "searches": 1})
        self.assertEqual(read["fallback_evidence"], "unconfirmed")
        self.assertNotIn("citations", read)
        self.assertEqual(listed["references"], {"skills_read": [], "unknown_skills": 0, "pages_read": 0, "searches": 0})
        self.assertEqual(listed["skill_activity"], {"catalog_available": True})
        self.assertNotIn("skill_activity", old)
        self.assertNotIn("references", old)
        for secret in (known, other, "private-"):
            self.assertNotIn(secret, json.dumps(report))
        for invalid in ([], [known, other], [known.upper()], ["private-path"], known):
            row["trace"][0]["sources"] = invalid
            with self.assertRaises(ValueError):
                audit.outcome(row)

    def test_only_client_guidance_pages_supply_evidence(self):
        page, hint = "b"*16, "c"*16
        row = self.row(0, "fallback")
        row["trace"][:0] = [
            dict(stage="client_search", outcome="guidance_found", leads=2),
            dict(stage="client_read", outcome="reference_only", leads=1, sources=[hint]),
            dict(stage="client_read", outcome="unavailable"),
        ]
        self.assertEqual(audit.outcome(row)["fallback_evidence"], "unconfirmed")
        row["trace"].insert(3, dict(stage="client_read", outcome="ok", evidence=1, sources=[page]))
        self.assertEqual(audit.outcome(row)["fallback_evidence"], "after_read")
        accepted = self.row(0)
        accepted["trace"][0]["sources"] = [page, hint]
        accepted["trace"][:0] = row["trace"][:4]
        state = audit.outcome(accepted)
        self.assertEqual(state["client"], {"searches": 1, "reference_pages": 1, "guidance_pages": 1})
        self.assertEqual(state["citations"], {"draft": 2, "accepted": 2, "in_search": 0,
                                              "in_read": 1, "in_client_read": 1})

    def test_client_later_page_requires_a_matching_read_after_search(self):
        page, other = "a"*16, "b"*16
        row = self.row(0)
        row["trace"][0]["sources"] = [page]
        read = dict(stage="client_read", outcome="ok", origin="mcp", sources=[page])
        row["trace"][:0] = [read, dict(stage="client_match", outcome="later_page", origin="mcp",
                                     sources=[page, other]),
                             dict(read, outcome="reference_only"), dict(read, sources=[other])]
        self.assertEqual(audit.outcome(row)["citations"]["client_later_page"],
                         {"shown": 2, "opened": 1, "accepted": 0})
        row["trace"][4:4] = [read, read]
        self.assertEqual(audit.outcome(row)["citations"]["client_later_page"],
                         {"shown": 2, "opened": 2, "accepted": 1})

    def test_host_preload_and_tool_reads_have_independent_attribution(self):
        page, other = "a"*16, "b"*16
        row = self.row(0)
        row["trace"][0]["sources"] = [page]
        hit = dict(stage="client_match", outcome="later_page", origin="host", sources=[page, other])
        read = dict(stage="client_read", outcome="ok", origin="host", sources=[other])
        row["trace"][:0] = [hit, read, dict(hit, origin="mcp", sources=[page]),
                            dict(read, origin="mcp", sources=[page])]
        citations = audit.outcome(row)["citations"]
        self.assertEqual(citations["host_client_later_page"], {"shown": 2, "opened": 1, "accepted": 0})
        self.assertEqual(citations["client_later_page"], {"shown": 1, "opened": 1, "accepted": 1})

    def test_repair_selection_is_distinct_from_the_draft_and_final_citations(self):
        first, second = "1"*16, "2"*16
        selected = dict(stage="repair_passages", outcome="selected", sources=[first, second])
        row = self.row(0, "repaired")
        row["trace"][0]["sources"] = [second]
        row["trace"][:0] = [dict(stage="guidance", outcome="menu_route", sources=[first]), selected]
        result = audit.outcome(row)
        self.assertEqual(result["validation"], ["guidance/menu_route"])
        self.assertEqual(result["citations"], {"draft": 1, "selected": 2, "accepted": 1,
                                              "in_search": 0, "in_read": 0, "in_selection": 1, "dropped": 1})
        failed = self.row(0, "timeout")
        failed["trace"].insert(0, selected)
        self.assertEqual(audit.outcome(failed)["citations"], {"selected": 2})
        for invalid in (["private-id"], [f"{i:016x}" for i in range(7)]):
            selected["sources"] = invalid
            with self.assertRaises(ValueError):
                audit.outcome(row)

    def test_repair_citations_only_report_known_reasons(self):
        reasons = ("missing", "duplicate", "out_of_order", "outside_selection")
        rows = [self.row(i, "fallback") for i in range(len(reasons))]
        for row, reason in zip(rows, reasons):
            row["trace"][:0] = [
                dict(stage="repair_citations", outcome=reason, evidence_ids=["ev_99"], detail="private-error"),
                dict(stage="repair_citations", outcome="outside_selection/ev_99"),
                dict(stage="repair", outcome="invalid_citations"),
            ]
        report = audit.report(self.refs, [self.write(rows)])
        for turn, reason in zip(report["turns"], reasons):
            self.assertEqual(turn["runs"][0]["validation"],
                             [f"repair_citations/{reason}", "repair/invalid_citations"])
        self.assertNotIn("ev_99", json.dumps(report))
        self.assertNotIn("private-", json.dumps(report))

    def test_repair_id_form_only_reports_known_shapes(self):
        for form in ("zero", "padded", "out_of_range", "long_handle", "other"):
            row = self.row(0, "fallback")
            row["trace"][:0] = [
                dict(stage="repair_citations", outcome="outside_selection"),
                dict(stage="repair_id_form", outcome=form, evidence_ids=["ev_99"]),
                dict(stage="repair_id_form", outcome="other/ev_99"),
                dict(stage="repair", outcome="invalid_citations"),
            ]
            result = audit.outcome(row)
            self.assertEqual(result["validation"], ["repair_citations/outside_selection",
                                                    f"repair_id_form/{form}", "repair/invalid_citations"])
            self.assertNotIn("ev_99", json.dumps(result))

    def test_deployment_rows_distinguish_available_selected_and_kept(self):
        a, b, other = "1" * 16, "2" * 16, "a" * 16
        row = self.row(0, "repaired")
        row["trace"][0]["sources"] = [other]
        row["trace"][:0] = [
            dict(stage="deployment_rows", outcome="matched", sources=[a, b]),
            dict(stage="deployment_rows", outcome="matched", sources=[a]),
            dict(stage="guidance", outcome="build_inference", sources=[a, other]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["validation"], ["guidance/build_inference"])
        self.assertEqual(result["citations"]["deployment"], {"shown": 2, "draft": 1, "accepted": 0})
        self.assertNotIn(a, json.dumps(result))
        row["trace"] = row["trace"][2:]
        self.assertNotIn("deployment", audit.outcome(row)["citations"])

    def test_probe_check_counts_only_the_independent_original(self):
        row = self.row(0)
        basis, other = "1" * 16, "2" * 16
        row["trace"][:1] = [
            dict(stage="read_document", outcome="ok", sources=[basis]),
            dict(stage="guidance", outcome="probe_inference", sources=[basis, other]),
            dict(stage="repair", outcome="probe_change", sources=[basis, other]),
            dict(stage="probe_source", outcome="opened_overlap"),
            dict(stage="probe_check", outcome="accepted", sources=[basis]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "probe_check")
        self.assertEqual(result["checks"]["probe_source"]["opened_overlap"], 1)
        self.assertEqual(result["validation"], ["guidance/probe_inference", "repair/probe_change"])
        self.assertEqual(result["citations"]["in_read"], 1)
        self.assertEqual(result["citations"]["dropped"], 1)

    def test_diagnostic_check_uses_two_originals_and_records_an_incomplete_draft(self):
        a, b = "a" * 16, "b" * 16
        row = self.row(0)
        row["trace"][:1] = [
            dict(stage="read_document", origin="host", outcome="ok", sources=[a, b]),
            dict(stage="guidance", outcome="diagnostic_incomplete", sources=[a]),
            dict(stage="diagnostic_check", outcome="accepted", sources=[a, b]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "diagnostic_check")
        self.assertEqual(result["validation"], ["guidance/diagnostic_incomplete"])
        self.assertEqual(result["citations"]["in_read"], 2)
        self.assertEqual(result["citations"]["draft"], 1)

    def test_deployment_check_counts_independent_sources_after_rejected_repair(self):
        a, b, other = "1" * 16, "2" * 16, "a" * 16
        row = self.row(0)
        row["trace"][:1] = [
            dict(stage="read_document", outcome="ok", sources=[a, b, other]),
            dict(stage="deployment_rows", outcome="matched", sources=[a, b]),
            dict(stage="guidance", outcome="unverified_claim", sources=[a, other]),
            dict(stage="repair", outcome="mode_mismatch", sources=[other]),
            dict(stage="deployment_check", outcome="accepted", sources=[a, b]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "deployment_check")
        self.assertEqual(result["validation"], ["guidance/unverified_claim", "repair/mode_mismatch"])
        self.assertEqual(result["citations"], {
            "draft": 2, "accepted": 2, "in_read": 2, "in_search": 0, "dropped": 1,
            "deployment": {"shown": 2, "draft": 1, "accepted": 2},
        })
        self.assertNotIn(b, json.dumps(result))
        row["trace"][3]["outcome"] = "accepted"
        self.assertEqual(audit.outcome(row)["output"], "unconfirmed")

    def test_deployment_read_counts_highlight_beyond_truncated_page(self):
        row = self.row(0)
        page = [f"{i:016x}" for i in range(12)]
        later, interface = "c" * 16, "d" * 16
        row["trace"].insert(1, dict(stage="deployment_lookup", outcome="matched"))
        row["trace"][:1] = [
            dict(stage="read_document", outcome="ok", sources=page, evidence=19),
            dict(stage="deployment_rows", outcome="matched", sources=[page[-1], later]),
            dict(stage="read_document", outcome="ok", sources=[interface]),
            dict(stage="interface_lookup", outcome="matched"),
            dict(stage="guidance", outcome="incomplete_plan", sources=[page[-1]]),
            dict(stage="deployment_check", outcome="accepted", sources=[page[-1], later, interface]),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["citations"]["in_read"], 3)
        self.assertEqual(result["interface_lookup"], "matched")
        self.assertEqual(result["deployment_lookup"], "matched")
        self.assertEqual(result["validation"], ["guidance/incomplete_plan"])
        row["trace"][1]["outcome"] = "unknown"
        row["trace"][3]["outcome"] = "private-content"
        result = audit.outcome(row)
        self.assertEqual(result["citations"]["in_read"], 2)
        self.assertNotIn("interface_lookup", result)
        self.assertNotIn("private-content", json.dumps(result))

    def test_verified_excerpt_does_not_count_as_model_repair(self):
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
        row["trace"][2]["stage"] = "menu_check"
        result = audit.outcome(row)
        self.assertEqual(result["accepted_by"], "menu_check")
        self.assertEqual(result["citations"]["dropped"], 0)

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

    def test_only_confirmed_changes_in_composition_are_compared_between_adjacent_runs(self):
        unknown = self.row(3, "fallback")
        unknown["trace"][-1]["outcome"] = "unknown"
        failed = self.row(3)
        failed["trace"][-1]["outcome"] = "failed"
        one = self.write([self.row(0), self.row(1, "timeout"), unknown])
        two = self.write([self.row(0, "fallback"), self.row(1), self.row(2), self.row(3)], "b")
        three = self.write([self.row(0, "repaired"), self.row(1, "timeout"), self.row(2, "reused"), failed], "c")
        report = audit.report(self.refs, [one, two, three])
        self.assertEqual(report["semantic"], "unscored")
        self.assertEqual([t["composition_changes"] for t in report["turns"]], [
            [dict(before_run=1, after_run=2, before="composed", after="fallback"),
             dict(before_run=2, after_run=3, before="fallback", after="composed")],
            [dict(before_run=1, after_run=2, before="failed", after="composed"),
             dict(before_run=2, after_run=3, before="composed", after="failed")],
            [],
            [dict(before_run=2, after_run=3, before="composed", after="delivery_failed")],
        ])
        self.assertNotIn("private-", json.dumps(report))

    def test_composition_comparison_does_not_bridge_gaps_or_score_clarifications(self):
        first = self.write([self.row(i) for i in range(4)])
        middle = self.write([self.row(1, "clarify"), self.row(2, "reused"), self.row(3, "repaired")], "b")
        last = self.write([self.row(i, "fallback") for i in range(3)] + [self.row(3)], "c")
        report = audit.report(self.refs, [first, middle, last])
        for turn in report["turns"]:
            self.assertTrue(turn["status_changed"])
            self.assertEqual(turn["composition_changes"], [])

    def test_context_comparison_preserves_composition_and_independent_status_metrics(self):
        def run(suffix, context, kind):
            follow = self.row(1, kind)
            follow["trace"].insert(0, dict(stage="reply_context", outcome=context))
            return self.write([self.row(0), follow], suffix)

        files = [run("a", "independent", "fallback"), run("b", "continued", "composed"),
                 run("c", "continued", "composed"), run("d", "corrected", "composed")]
        first, second = audit.report(self.refs[:2], files)["turns"]
        self.assertNotIn("reply_context", first["runs"][0])
        self.assertNotIn("context_comparisons", first)
        self.assertEqual(second["composition_changes"],
                         [dict(before_run=1, after_run=2, before="fallback", after="composed")])
        self.assertEqual(second["context_comparisons"], [
            dict(before_run=1, after_run=2, before="independent", after="continued", comparison="different"),
            dict(before_run=2, after_run=3, before="continued", after="continued", comparison="same"),
            dict(before_run=3, after_run=4, before="continued", after="corrected", comparison="different"),
        ])
        second = audit.report(self.refs[:2], files[2:])["turns"][1]
        self.assertFalse(second["status_changed"])
        self.assertEqual(second["composition_changes"], [])
        self.assertEqual(second["context_comparisons"][0]["comparison"], "different")

    def test_context_does_not_bridge_missing_runs_or_guess_from_legacy_records(self):
        old, explicit = self.row(1, "fallback"), self.row(1)
        explicit["trace"].insert(0, dict(stage="reply_context", outcome="continued"))
        files = [self.write([old]), self.write([explicit], "b"), self.write([], "c"),
                 self.write([explicit], "d"), self.write([old], "e"), self.write([old], "f")]
        second = audit.report(self.refs[:2], files)["turns"][1]
        self.assertEqual(second["runs"][0]["reply_context"], "unknown")
        self.assertEqual(second["runs"][2], audit.MISSING)
        self.assertEqual(second["context_comparisons"], [
            dict(before_run=1, after_run=2, before="unknown", after="continued", comparison="unknown"),
            dict(before_run=4, after_run=5, before="continued", after="unknown", comparison="unknown"),
            dict(before_run=5, after_run=6, before="unknown", after="unknown", comparison="unknown"),
        ])

    def test_verified_quote_is_not_proof_of_continuation(self):
        quoted = dict(stage="quote_context", outcome="verified")
        fresh = dict(stage="reply_context", outcome="independent")
        resumed = dict(stage="reply_context", outcome="continued")
        invalid = dict(stage="reply_context", outcome="private-reason")
        files = []
        for i, events in enumerate(([quoted], [quoted], [quoted, fresh], [quoted, resumed],
                                    [invalid], [quoted, invalid], [fresh, resumed], [resumed, resumed])):
            row = self.row(1)
            row["trace"][:0] = events
            files.append(self.write([row], str(i)))
        second = audit.report(self.refs[:2], files)["turns"][1]
        self.assertEqual([run["reply_context"] for run in second["runs"]],
                         ["quoted", "quoted", "independent", "continued", "unknown", "unknown", "unknown", "unknown"])
        self.assertEqual([c["comparison"] for c in second["context_comparisons"]],
                         ["unknown", "unknown", "different", "unknown", "unknown", "unknown", "unknown"])
        self.assertNotIn("private-", json.dumps(second))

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

    def test_failed_turn_with_a_fixed_question_is_still_failed(self):
        for reason in ("active_node", "menu_version", "access", "packet", "screen_request", "retry", "handoff", "provider"):
            row = self.row(0, "timeout")
            row["trace"].insert(0, dict(stage="failure_reply", outcome=reason))
            result = audit.outcome(row)
            self.assertEqual(result["output"], "failed")
            self.assertEqual(result["failure_reply"], reason)
            row["trace"][0]["outcome"] = "private-text"
            self.assertNotIn("failure_reply", audit.outcome(row))
        self.assertNotIn("failure_reply", audit.outcome(self.row(0, "timeout")))
        for action in ("provider_unavailable", "provider_usage_limit", "provider_rate_limit", "provider_auth"):
            result = audit.outcome(self.row(0, action))
            self.assertEqual(result["output"], "failed")
            self.assertEqual(result["provider_failure"], action)

    def test_provider_denial_cannot_explain_host_planning_or_handoff(self):
        for action in ("provider_rate_limit", "provider_auth"):
            row = self.row(0, action)
            row.update(composed=True, execution_failed=True)
            row["trace"][:0] = [
                dict(stage="runtime", outcome="failed"),
                dict(stage="direct_handoff", origin="host", outcome=action),
                dict(stage="deployment_check", outcome="accepted"),
                dict(stage="failure_reply", outcome="deployment_check"),
            ]
            result = audit.outcome(row)
            self.assertEqual(result["provider_failure"], action)
            self.assertNotIn("failure_reply", result)
            self.assertNotIn("direct_handoff", result)

    def test_ticket_receipt_after_model_failure_requires_a_lookup_and_delivery(self):
        row = self.row(0, "provider_usage_limit")
        row.update(composed=False, execution_failed=True)
        lookup = dict(stage="issue_status", outcome="read")
        notice = dict(stage="issue_reply", outcome="notice")
        reply = dict(stage="failure_reply", outcome="issue_reply")
        tail = row["trace"]
        row["trace"] = [lookup, notice, reply, *tail]
        result = audit.outcome(row)
        self.assertEqual(result["output"], "failed")
        self.assertEqual(result["failure_reply"], "issue_reply")
        self.assertNotIn("accepted_by", result)
        failed_lookup = dict(stage="issue_lookup", outcome="unavailable")
        self.assertEqual(audit.outcome(dict(row, trace=[failed_lookup, notice, reply, *tail]))["failure_reply"], "issue_reply")
        for prefix in ([lookup, reply], [notice, reply], [notice, lookup, reply],
                       [dict(lookup, outcome="withdrawn"), notice, reply], [lookup, notice, reply, reply]):
            self.assertNotIn("failure_reply", audit.outcome(dict(row, trace=[*prefix, *tail])))
        self.assertNotIn("failure_reply", audit.outcome(dict(row, trace=[*row["trace"][:-1], dict(tail[-1], outcome="failed")])))

    def test_probe_comparison_does_not_turn_an_outage_into_model_success(self):
        row = self.row(0, "provider_usage_limit")
        row.update(composed=True, execution_failed=True)
        row["trace"][:0] = [
            dict(stage="probe_check", outcome="accepted"),
            dict(stage="failure_reply", outcome="probe_check"),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["output"], "failed")
        self.assertEqual(result["provider_failure"], "provider_usage_limit")
        self.assertEqual(result["failure_reply"], "probe_check")
        self.assertNotIn("accepted_by", result)

    def test_checked_plan_during_provider_failure_is_not_a_success(self):
        for action in ("provider_usage_limit", "provider_unavailable"):
            for check in ("deployment_check", "access_intake"):
                with self.subTest(action=action, check=check):
                    row = self.row(0, action)
                    row.update(composed=True, execution_failed=True)
                    row["trace"][:0] = [
                        dict(stage=check, outcome="accepted", sources=["a" * 16]),
                        dict(stage="failure_reply", outcome=check),
                    ]
                    result = audit.outcome(row)
                    self.assertEqual(result["output"], "failed")
                    self.assertEqual(result["provider_failure"], action)
                    self.assertEqual(result.get("failure_reply"), check)
                    self.assertNotIn("accepted_by", result)
                    self.assertNotIn("accepted", result.get("citations", {}))

    def test_provider_diagnostic_reply_requires_the_two_originals_and_a_receipt(self):
        a, b = "a" * 16, "b" * 16
        read = dict(stage="read_document", origin="host", outcome="ok", sources=[a, b])
        check = dict(stage="diagnostic_check", outcome="accepted", sources=[a, b])
        reply = dict(stage="failure_reply", outcome="diagnostic_check")
        for action in ("provider_usage_limit", "provider_unavailable"):
            row = self.row(0, action)
            row.update(composed=True, execution_failed=True)
            execute, delivery = row["trace"][-2:]
            row["trace"] = [read, check, reply, execute, delivery]
            result = audit.outcome(row)
            self.assertEqual(result["output"], "failed")
            self.assertEqual(result.get("failure_reply"), "diagnostic_check")
            self.assertNotIn("accepted_by", result)
            for trace in (
                [check, reply, execute, delivery],
                [check, read, reply, execute, delivery],
                [dict(read, origin="mcp"), check, reply, execute, delivery],
                [dict(read, sources=[a]), check, reply, execute, delivery],
                [dict(read, sources=[a, a]), dict(check, sources=[a, a]), reply, execute, delivery],
                [read, check, reply, execute, dict(delivery, outcome="unknown")],
            ):
                self.assertNotIn("failure_reply", audit.outcome(dict(row, trace=trace)))

    def test_checked_failure_reply_requires_one_matching_check_and_delivery(self):
        row = self.row(0, "provider_unavailable")
        row.update(composed=True, execution_failed=True)
        accepted = dict(stage="deployment_check", outcome="accepted")
        reply = dict(stage="failure_reply", outcome="deployment_check")
        row["trace"][:0] = [accepted, reply]
        for changes in (dict(composed=False), dict(execution_failed=False), dict(simulated_reply=" ")):
            self.assertNotIn("failure_reply", audit.outcome(dict(row, **changes)))
        execute, delivery = row["trace"][-2:]
        for trace in (
            [reply, execute, delivery],
            [accepted, dict(reply, outcome="access_intake"), execute, delivery],
            [accepted, dict(accepted, stage="access_intake"), reply, execute, delivery],
            [accepted, accepted, reply, execute, delivery],
            [accepted, reply, reply, execute, delivery],
            [reply, accepted, execute, delivery],
            [accepted, reply, dict(execute, outcome="timeout"), delivery],
            [accepted, reply, execute, dict(delivery, outcome="unknown")],
            [accepted, reply, execute],
            [accepted, dict(stage="guidance", outcome="fallback"), reply, execute, delivery],
        ):
            result = audit.outcome(dict(row, trace=trace))
            self.assertEqual(result["output"], "failed")
            self.assertNotIn("accepted_by", result)
            self.assertNotIn("failure_reply", result, trace)

    def test_verified_deployment_reply_can_retain_its_link_after_provider_failure(self):
        row = self.row(0, "provider_usage_limit")
        row.update(composed=True, execution_failed=True)
        execute, delivery = row["trace"]
        link = dict(stage="published_link", outcome="attached", sources=["a" * 16])
        accepted = dict(stage="deployment_check", outcome="accepted")
        reply = dict(stage="failure_reply", outcome="deployment_check")
        row["trace"] = [accepted, reply, execute, link, delivery]
        result = audit.outcome(row)
        self.assertEqual(result["published_link"], "attached")
        self.assertEqual(result["output"], "failed")
        self.assertEqual(result["failure_reply"], "deployment_check")
        self.assertNotIn("accepted_by", result)
        self.assertNotIn("a" * 16, json.dumps(result))
        row["trace"][-2] = dict(stage="published_link", outcome="absent")
        self.assertEqual(audit.outcome(row)["published_link"], "absent")
        for trace in ([reply, execute, link, delivery],
                      [accepted, reply, execute, link, dict(delivery, outcome="failed")],
                      [accepted, reply, execute, link, dict(delivery, outcome="unknown")],
                      [accepted, reply, execute, dict(link, sources=[]), delivery],
                      [dict(accepted, stage="access_intake"), dict(reply, outcome="access_intake"), execute, link, delivery]):
            with self.assertRaises(ValueError):
                audit.outcome(dict(row, trace=trace))

    def test_diagnostic_check_after_repair_timeout_is_still_failed(self):
        row = self.row(0, "invalid_model_result")
        row.update(composed=True, execution_failed=True)
        row["trace"][:0] = [
            dict(stage="structure_repair", outcome="timeout"),
            dict(stage="diagnostic_check", outcome="accepted"),
            dict(stage="failure_reply", outcome="diagnostic_check"),
        ]
        result = audit.outcome(row)
        self.assertEqual(result["output"], "failed")
        self.assertEqual(result["failure_reply"], "diagnostic_check")
        self.assertNotIn("accepted_by", result)

    def test_proxy_screen_response_requires_opened_pair_and_never_credits_the_model(self):
        a, b = "a" * 16, "b" * 16
        read = dict(stage="read_document", outcome="ok", origin="host", sources=[a, b])
        lookup = dict(stage="proxy_screen_lookup", outcome="matched")
        rejected = dict(stage="guidance", outcome="proxy_screen_incomplete")
        check = dict(stage="proxy_screen_check", outcome="accepted", sources=[a, b])
        reply = dict(stage="failure_reply", outcome="proxy_screen_check")
        row = self.row(0)
        row["trace"][:1] = [read, lookup, dict(stage="runtime", outcome="ok"), rejected, check]
        result = audit.outcome(row)
        self.assertEqual(result["answer_origin"], "host_checked")
        self.assertEqual(result["accepted_by"], "proxy_screen_check")
        self.assertEqual(result["validation"], ["guidance/proxy_screen_incomplete"])
        self.assertEqual(result["citations"]["in_host_read"], 2)
        altered = audit.outcome(dict(row, trace=[dict(read, sources=[a]), *row["trace"][1:]]))
        self.assertNotIn("accepted_by", altered)
        row = self.row(0, "timeout")
        row["composed"] = True
        tail = row["trace"]
        for ids in ([a, b], [a, b, "c" * 16]):
            trace = [dict(read, sources=ids), lookup, dict(check, sources=ids), reply, *tail]
            failed = audit.outcome(dict(row, trace=trace))
            self.assertEqual(failed.get("failure_reply"), "proxy_screen_check")
            self.assertEqual(failed["output"], "failed")
            self.assertNotIn("accepted_by", failed)
        for prefix in ([read, check, reply], [read, lookup, reply, check], [read, lookup, check, reply, reply],
                       [dict(read, origin="mcp"), lookup, check, reply],
                       [read, lookup, dict(check, sources=[a, a]), reply]):
            self.assertNotIn("failure_reply", audit.outcome(dict(row, trace=[*prefix, *tail])))

    def test_preloaded_original_does_not_imply_final_citation(self):
        for lookup in ("probe_network_lookup", "probe_capture_lookup", "diagnostic_lookup", "proxy_screen_lookup",
                       "pair_screen_lookup"):
            row = self.row(0, "fallback")
            row["trace"].insert(0, dict(stage=lookup, outcome="matched"))
            result = audit.outcome(row)
            self.assertEqual(result[lookup], "matched")
            self.assertEqual(result["output"], "fallback")
            self.assertNotIn("accepted_by", result)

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
