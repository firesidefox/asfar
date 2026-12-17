from unittest import TestCase
from ocr_terms import terms

class Signals(TestCase):
    def test_whitelist_only(self):
        self.assertEqual(terms("王某，123456789012，系统监控 运行日志 网关 7.0.29.2; 10.8.4.4, alice@example.com"),"系统监控 运行日志 7.0.29.2")
        self.assertEqual(terms("10.0.0.1 13812345678 password=Confidential"),"")
        self.assertEqual(terms("7.0.29.1 NSAG 7.0.29.2"),"NSAG")
