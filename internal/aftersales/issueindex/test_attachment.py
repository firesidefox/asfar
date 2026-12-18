import importlib.util
import json
from pathlib import Path
import unittest
from unittest.mock import MagicMock

spec = importlib.util.spec_from_file_location("attachment", Path(__file__).with_name("attachment.py"))
attachment = importlib.util.module_from_spec(spec)
spec.loader.exec_module(attachment)


class SelectedAttachmentTest(unittest.TestCase):
    def setUp(self):
        self.data = b"TLS handshake failed"
        self.url = attachment.ORIGIN + "/attachments/download/33/agent.log"
        self.file = {"id": 33, "filename": "agent.log", "content_type": "text/plain",
                     "filesize": len(self.data), "content_url": self.url}
        self.issue = {"id": 12, "project": {"id": 19}, "attachments": [
            {"id": 7, "filename": "other.log"}, self.file]}

    def run_client(self, body=None):
        self.client = MagicMock(base_url=attachment.ORIGIN)
        def response(data):
            r = MagicMock(status_code=200, headers={"Content-Type": "text/plain"})
            r.__enter__.return_value = r
            r.iter_content.return_value = [data]
            return r
        self.client.request.side_effect = [
            response(json.dumps({"issue": self.issue}).encode()),
            response(self.data if body is None else body),
        ]
        return attachment.select(self.client, 12, 19, "agent.log")

    def test_only_exact_file_no_redirect_or_auth_recovery(self):
        self.assertEqual(self.run_client(), ("read", self.data.decode()))
        requests = self.client.request.call_args_list
        self.assertEqual([call.args for call in requests],
                         [("GET", "/issues/12.json"), ("GET", self.url)])
        for call in requests:
            self.assertFalse(call.kwargs["allow_redirects"])
            self.assertFalse(call.kwargs["recover_auth"])
            self.assertTrue(call.kwargs["stream"])

    def test_reject_before_download(self):
        for change in ({"filesize": 65537}, {"content_type": "image/png"},
                       {"content_url": self.url.replace("dev.koal.com", "example.invalid")},
                       {"content_url": self.url.replace("/33/", "/34/")}, {"filename": "Agent.log"}):
            with self.subTest(change=change):
                self.issue["attachments"] = [self.file | change]
                self.assertEqual(self.run_client(), ("not_read", ""))
                self.assertEqual(self.client.request.call_count, 1)
        self.issue["attachments"] = [self.file, self.file]
        self.assertEqual(self.run_client(), ("not_read", ""))
        self.assertEqual(self.client.request.call_count, 1)
        self.issue["attachments"] = [self.file]
        self.issue["project"]["id"] = 20
        self.assertEqual(self.run_client(), ("forbidden", ""))
        self.assertEqual(self.client.request.call_count, 1)

    def test_truncated_binary_or_oversized_transfers(self):
        self.assertEqual(self.run_client(b"short"), ("unavailable", ""))
        self.assertEqual(self.run_client(b"\x00" * len(self.data)), ("unavailable", ""))
        with self.assertRaises(ValueError):
            self.run_client(self.data + b"!")


if __name__ == "__main__":
    unittest.main()
