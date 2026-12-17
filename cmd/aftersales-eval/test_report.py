import json
import stat
import tempfile
import unittest
from html.parser import HTMLParser
from pathlib import Path

import report


class ReportHTML(HTMLParser):
    def __init__(self, html):
        super().__init__()
        self.tags = []
        self.data = []
        self.in_data = False
        self.feed(html)

    def handle_starttag(self, tag, attrs):
        self.tags.append(tag)
        self.in_data = tag == 'script' and dict(attrs).get('id') == 'payload'

    def handle_data(self, text):
        if self.in_data:
            self.data.append(text)

    def handle_endtag(self, tag):
        self.in_data = False


class ReportTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="tmp-20261217-report-")
        self.addCleanup(temp.cleanup)
        self.cases, self.results, self.out = [
            Path(temp.name, "tmp-20261217-" + name)
            for name in ("cases.jsonl", "results.jsonl", "report.html")
        ]
        self.a = dict(case_id="a", product_id="test", question="如何查询测试版本？",
                      reference_answer="测试用旧答", source_type="robot", date="2026-02-01",
                      review_status="pending", extra={"large_id": 9876543210123456789})
        self.b = dict(self.a, case_id="b", source_type="human", date="2026-03-02",
                      review_status="reviewed", expected_document_ids=["prior"])
        self.hit = dict(case_id="a", status="ok", needs_review=True,
                        evidence=[dict(title="测试", excerpt="模拟证据", document_id="test-1", source_ref="test-ref")])
        self.empty = dict(case_id="b", status="empty", needs_review=False, evidence=[])

    def render(self, cases, results):
        for file, rows in ((self.cases, cases), (self.results, results)):
            file.write_text("\n".join(json.dumps(item, ensure_ascii=False) for item in rows), encoding="utf-8")
        report.generate(self.cases, self.results, self.out)
        return self.out.read_text(encoding="utf-8")

    def test_pairs_by_id_keeps_unknown_fields_and_prior_labels(self):
        page = self.render([self.a, self.b], [self.empty, self.hit])
        records = json.loads("".join(ReportHTML(page).data))
        self.assertEqual(len(records), 2)
        for row, case in zip(records, [self.a, self.b]):
            self.assertEqual({**json.loads(row["base"]), **row["labels"]}, case)
        self.assertEqual(records[0]["evidence"], self.hit["evidence"])
        self.assertEqual(records[1]["evidence"], [])
        self.assertIn("覆盖率", page)
        self.assertIn("未经人工核对", page)
        self.assertEqual(stat.S_IMODE(self.out.stat().st_mode), 0o600)
        with self.assertRaises(FileExistsError):
            report.generate(self.cases, self.results, self.out)
        self.assertEqual(self.out.read_text(encoding="utf-8"), page)

    def test_unsafe_markup_is_plain_data(self):
        attack = '</script><img src=x onerror="alert(1)"><script>\u2028&'
        self.a["question"] = self.a["reference_answer"] = attack
        self.a.update(history=[{"role": "user", "text": attack}], image_status="ocr", image_text=attack)
        self.hit["evidence"][0]["title"] = attack
        self.hit["baseline_evidence"] = [{"title": attack}]
        page = self.render([self.a], [self.hit])
        parsed = ReportHTML(page)
        row = json.loads("".join(parsed.data))[0]
        self.assertEqual(json.loads(row["base"])["question"], attack)
        self.assertEqual(row["evidence"][0]["title"], attack)
        self.assertEqual(row["baseline_evidence"][0]["title"], attack)
        self.assertNotIn("img", parsed.tags)
        self.assertEqual(parsed.tags.count("script"), 2)
        self.assertIn("default-src 'none'", page)
        for unsafe in (".innerHTML", "fetch(", "localStorage", "XMLHttpRequest", "<script src"):
            self.assertNotIn(unsafe, page)

    def test_conversation_ocr_and_baseline_stay_separate_from_the_current_evidence(self):
        self.a.update(history=[{"role": "user", "text": "如何导出？"},
                               {"role": "assistant", "text": "要导出什么内容？"}],
                      image_status="ocr", image_text="诊断报告")
        self.b.update(history=[], image_status="unavailable", self_reported=True)
        self.hit["baseline_evidence"] = []
        self.empty["baseline_evidence"] = [dict(document_id="baseline", title="其他文档", excerpt="对照片段")]
        page = self.render([self.a, self.b], [self.empty, self.hit])
        first, second = json.loads("".join(ReportHTML(page).data))
        self.assertEqual({**json.loads(first["base"]), **first["labels"]}, self.a)
        self.assertEqual({**json.loads(second["base"]), **second["labels"]}, self.b)
        self.assertEqual(first["baseline_evidence"], [])
        self.assertEqual(first["evidence"], self.hit["evidence"])
        self.assertEqual(second["baseline_evidence"], self.empty["baseline_evidence"])
        self.assertEqual(second["evidence"], [])
        for hint in ("多轮前文", "截图缺失", "脱敏 OCR", "提问人自述", "单句对照", "不评估模型回答或图片理解"):
            self.assertIn(hint, page)

    def test_mismatches_and_invalid_records_do_not_leak_rows_or_write_output(self):
        for cases, results in [
            ([], []), ([self.a, self.a], [self.hit]), ([self.a], [self.hit, self.hit]),
            ([self.a], [self.empty]), ([self.a], [self.hit, self.empty]),
            ([self.a], [dict(self.hit, evidence="invalid")]),
            ([self.a], [dict(self.hit, baseline_evidence=["invalid"])]),
            ([dict(self.a, history=[{"role": "system", "text": "bad"}])], [self.hit]),
            ([dict(self.a, image_status="unknown")], [self.hit]),
            ([dict(self.a, expected_document_ids="invalid")], [self.hit]),
        ]:
            with self.assertRaises(ValueError) as exc:
                self.render(cases, results)
            self.assertNotIn(self.a["question"], str(exc.exception))
            self.assertFalse(self.out.exists())
        self.cases.write_text('{"question":"测试用旧答",', encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "第 1 行") as exc:
            report.generate(self.cases, self.results, self.out)
        self.assertNotIn("测试用旧答", str(exc.exception))


if __name__ == "__main__":
    unittest.main()
