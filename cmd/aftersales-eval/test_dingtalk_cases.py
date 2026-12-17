import unittest

import dingtalk_cases as c


def msg(key, t, sender, text, to=None, quote=None):
    m = dict(conversationId="c", messageId=key, createTime="2026-12-17 10:"+t+":00",
             senderId=sender, sender="同事"+sender, senderType="robot" if sender=="bot" else "user",
             messageType="text", text=text, atOpenDingTalkIds=[to] if to else [])
    if quote:
        m["quotedMessage"] = {"messageId": quote}
    return m


class Cases(unittest.TestCase):
    def test_interleaved_multi_user_qa(self):
        a = msg("a", "00", "A", "@同事bot NSAG 7.0.29.2 的日志在哪里查看？", "bot")
        b = msg("b", "01", "B", "NSAG 的备份需要相同版本吗？", "bot")
        rows, stats = c.extract([b, a, msg("c", "02", "bot", "备份恢复前请先核对两边的完整版本号。", "B"),
                                 msg("d", "03", "bot", "可以从运行日志页面查看对应的内容。", "A")])
        self.assertEqual(len(rows), 2)
        self.assertEqual(rows[0]["version"], "7.0.29.2")
        self.assertIn("运行日志", rows[0]["reference_answer"])
        self.assertNotIn("version", rows[1])
        self.assertEqual(rows[1]["review_status"], "pending")
        self.assertNotIn("同事", str(rows))

    def test_explicit_human_reply_and_dedup(self):
        q = "NSAG 管理页面哪里可以导出访问日志？"
        rows, _ = c.extract([msg("q", "00", "A", q, "bot"),
                             msg("r", "01", "bot", "请先核对设备版本和需要查询的日志类型。", "A"),
                             msg("s", "03", "B", "可以在用户访问日志页面选择时间和筛选条件。", "A", "q"),
                             msg("t", "05", "C", q, "bot"),
                             msg("u", "06", "bot", "请先核对设备版本和需要查询的日志类型。", "C")])
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["source_type"], "human")

    def test_attachments_ambiguity_and_late_reply(self):
        q = "这个网关怎么查看接口运行状态？"
        a = dict(msg("a", "00", "A", "[图片消息](mediaId=abc) "+q, "bot"), resourceRefs=[dict(resourceId="abc", type="mediaId")], messageType="richText")
        rows, _ = c.extract([a, msg("r", "01", "bot", "进入运行页面查看相应的接口状态。", "A"),
                             msg("b", "02", "B", q, "bot"),
                             msg("c", "03", "B", "在哪里找网关系统告警？", "bot"),
                             msg("d", "04", "bot", "可以在系统监控页面查看详细的列表。", "B"),
                             msg("e", "05", "C", q, "bot"),
                             msg("f", "25", "bot", "这个回复间隔很长，无法自动确定归属。", "C")])
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["image_status"], "unavailable")
        self.assertNotIn("abc", str(rows))

    def test_reply_thread_is_not_adjacent_messages(self):
        rows, _ = c.extract([msg("q","00","A","7.0.29.2 备份如何恢复？","bot"),
                             msg("r","01","bot","请先检查两端版本和备份时间。","A"),
                             msg("s","02","C","另一个人的工单", "bot"),
                             msg("t","03","A","版本相同,还是失败","bot","r"),
                             msg("u","04","bot","请检查备份包是否完整并核对来源。","A")])
        self.assertEqual(len(rows),2)
        self.assertEqual([m["role"] for m in rows[1]["history"]],["user","assistant"])
        self.assertNotIn("另一个人",str(rows[1]))
        self.assertNotIn("备份包",str(rows[1]["history"]))

    def test_masking_and_scope(self):
        cleaned = c.clean("联系同事A，用户 13812345678，登录 https://demo.example:88/a 访问 10.2.3.40。", ["同事A"])
        for s in ["同事A", "13812345678", "demo.example", "10.2.3.40"]:
            self.assertNotIn(s, cleaned)
        self.assertFalse(c.version("7.0.29.2-patch005 网关运行异常"))
        self.assertFalse(c.version("7.0.28.9 升级到 7.0.29.2 后异常"))
        self.assertFalse(c.version("目标版本是 7.0.29.2"))
        self.assertFalse(c.version("现场 IP 为 7.0.29.2"))

    def test_self_resolution_is_not_a_verified_reference(self):
        rows, _ = c.extract([msg("q", "00", "A", "NSAG 网关访问资源失败怎么排查？"),
                             msg("a", "02", "A", "我这边核对后发现重新选择证书可解决。", quote="q")])
        self.assertTrue(rows[0]["self_reported"])
        self.assertEqual(rows[0]["review_status"], "pending")
