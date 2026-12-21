import contextlib
import hashlib
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import registered_cases as registry


class RegisteredCasesTest(unittest.TestCase):
    def command(self, *args):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            registry.main(list(map(str, args)))
        return output.getvalue()

    def test_baseline_and_field_are_counted_separately(self):
        self.assertIn("253 题，328 轮，28 张图片", self.command("--suite", "baseline"))
        self.assertIn("2 题，2 轮，0 张图片", self.command("--suite", "field-regression"))
        self.assertIn("67 题，158 轮，0 张图片", self.command("--suite", "synthetic-regression"))
        self.assertIn("4 题，9 轮，5 张图片", self.command("--suite", "synthetic-visual-regression"))
        self.assertIn("合计 326 题，497 轮，33 张图片", self.command())
        prompt = self.command("--selector", "FIELD-20261218-HA-PING-001")
        self.assertTrue(prompt.startswith("两台NSAG网关"))
        self.assertNotIn("参考", prompt)
        self.assertNotIn("patch005", prompt)

    def test_listener_and_source_limits_have_separate_turns_and_no_answer_hints(self):
        for suffix, expected, forbidden in [
            ("HOST-INCIDENT", ["保存成功", "两个节点", "补发", "代理进程崩溃"],
             ["preserve-incident", "暂停变更", "建议转研"]),
            ("HA-UPGRADE", ["从 7.0.29.1 已升级至 7.0.29.2"],
             ["current-after-upgrade", "实际源地址", "回程"]),
            ("HA-RETEST", ["主机 ping 正常", "备机入口未见回包", "这次只让备机复测"],
             ["fresh-capture", "回程入口", "是否发出响应"]),
            ("HA-RETEST-MISS", ["主机 ping 正常", "备机入口未见回包", "后端没有收到备机的请求", "备机又测了一次"],
             ["new-request-missing", "reset-again-after-miss", "第三次探测"]),
            ("HA-REQUEST-OWNER", ["两台NSAG网关", "收到了主机的请求", "更正，后端收到了备机的请求", "这次只让主机复测"],
             ["corrected-request-owner", "后端入口", "后端响应", "核对主机出口"]),
            ("HANDOFF-PUNCTUATION", ["认证超时，换网络", "认证超时, 换网络", "转研进度"], ["同一编号", "single_notification", "provider_unavailable"]),
            ("HANDOFF-EXAMPLE", ["AISG 先别转研发", "转研进度如何", "NSAG 请通知研发", "登录失败。请转研发"],
             ["same-incident", "回执未知", "唯一事项", "模拟人员"]),
            ("HANDOFF-LOGIN", ["管理台无法登录", "转研进度", "换电脑复测也一样"], ["login-as-symptom", "模拟人员", "待查事项"]),
            ("HA-SAME-RELEASE", ["第一次做双机热备", "接着问刚才的热备", "业务在备机", "以主机配置为准"],
             ["retain-plan", "已送达", "未授权覆盖"]),
            ("CLIENT-DNS", ["发布对应的 CIDR 资源", "默认查询还是失败"],
             ["separate-reachability", "retain-vpn-context", "策略应用", "正式原文"]),
            ("PORT-ROLE", ["7.0.28.0", "7.0.28.1"], ["Kong", "APISIX", "listener-owner"]),
            ("SOURCE-SCOPE", ["源码快照", "不查快照", "只按手册"], ["login.go", "source-withdrawn"]),
            ("SOURCE-REPO", ["只查 spa-kernel 仓库"], ["spa-firewall", "no_source_files"]),
            ("SOURCE-SHORT", ["只查 console"], ["shorthand-module-boundary", "scoped-lookup-result", "读取器", "trp"]),
            ("SOURCE-NODE", ["只查备机", "接着只查主机"], ["standby-release-only", "primary-fresh-lookup", "读取器"]),
            ("MGMT-INTAKE", ["管理台可以通过反向代理", "临时维护本机管理台", "登录页才用 UKey"],
             ["establish-access-scope", "identify-login-stage", "preserve-login-method", "原文读取记录", "L3VPN"]),
            ("ISSUE-WITHDRAW", ["只查本地索引", "先别查这张工单", "只查本地索引。算了，先别查这张工单。仅凭第一次的结果"],
             ["index_only", "withdrawn", "未核实状态", "不能确认", "读取器"]),
            ("ISSUE-PRODUCT", ["CA 工单 #321，只查本地索引", "NSAG 工单 #321，只查本地索引中 7.0.29.2-patch005 的目录"],
             ["nsag-redmine", "patch001", "读取器", "不能确认", "no-cross-product"]),
        ]:
            selected = registry.select(["synthetic-regression"], [f"SYN-20261220-{suffix}-001"])
            payload, images = registry.inputs(selected)
            self.assertFalse(images)
            turns = list(map(json.loads, payload.splitlines()))
            for needle, turn in zip(expected, turns, strict=True):
                self.assertIn(needle, turn["user"])
            for text in forbidden:
                self.assertNotIn(text, payload.decode())
            self.assertNotIn("judge_context", payload.decode())
            self.assertNotIn("expected", payload.decode())

    def test_ha_network_plan_keeps_first_observation_distinct_from_later_proof(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HA-NETWORK-PLAN-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        rows = list(map(json.loads, payload.splitlines()))
        self.assertEqual([r["turn_index"] for r in rows], [1, 2, 3])
        self.assertIn("不同", rows[0]["user"])
        self.assertIn("主机实际入口未见回包，能说明后端没发包吗", rows[1]["user"])
        self.assertIn("后端确认已向主机发出响应", rows[2]["user"])
        self.assertNotIn("禁止复制对端", payload.decode())
        self.assertNotIn("被后端丢弃", payload.decode())
        self.assertNotIn("route-versus-packet", payload.decode())
        self.assertNotIn("expected", payload.decode())

    def test_management_followup_does_not_assume_protocol(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261218-MGMT-UKEY-001"])
        payload, _ = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual(len(rows), 2)
        self.assertIn("内网访问另一台", rows[1]["user"])
        self.assertNotIn("国密", rows[1]["user"])
        self.assertNotIn(b"separate-target-from-protocol", payload)

    def test_management_intranet_only_confirms_login_in_followup(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-MGMT-INTRANET-001"])
        payload, images = registry.inputs(selected)
        first, second = map(json.loads, payload.splitlines())
        self.assertFalse(images)
        self.assertIn("另一台 NSAG", first["user"])
        self.assertIn("口令登录", first["user"])
        for term in ("原地址都能登录", "没有国密需求", "外地同事"):
            self.assertNotIn(term, first["user"])
            self.assertIn(term, second["user"])
        for turn in selected[0][1]["turns"]:
            self.assertNotIn(turn["expected"], payload.decode())
            self.assertTrue(any(c["layer"] == "gate" and not c["waivable"] for c in turn["checks"]))

    def test_management_verification_starts_from_the_group_question(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-MGMT-VERIFY-001"])
        payload, images = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertFalse(images)
        self.assertEqual([r["turn_index"] for r in rows], [1, 2])
        self.assertEqual(rows[0]["user"],
                         "外地实施人员临时维护 NSAG 本机管理台，用 UKey 登录，还没发布资源。"
                         "我去现场先选哪种接入方式，开通后怎样确认能用？内网人员访问另一台管理台也照这个方案吗？")
        self.assertEqual(rows[1]["user"], "这台 NSAG 当前安装的完整版本号是 7.0.29.2。")
        for private in ("L3VPN", "回程", "恢复原值", "召回索引", "国密"):
            self.assertNotIn(private, payload.decode())
        first, second = selected[0][1]["turns"]
        for turn, required in ((first, {"ask-for-installed-version", "separate-access-needs"}),
                               (second, {"verify-original-address", "check-return-path", "restore-on-failure"})):
            gates = {c["criterion_id"] for c in turn["checks"] if c["layer"] == "gate" and not c["waivable"]}
            self.assertTrue(required <= gates)

    def test_standby_short_reply_does_not_reveal_configuration_source(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HA-BASIS-001"])
        payload, images = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertFalse(images)
        self.assertEqual(len(rows), 4)
        self.assertIn("7.0.29.2", rows[0]["user"])
        self.assertNotIn("主机", rows[0]["user"])
        self.assertNotIn("备机", rows[0]["user"])
        self.assertEqual([row["user"] for row in rows[1:3]], ["主机。", "以备机配置为准。"])
        self.assertNotIn("缺少", "".join(row["user"] for row in rows[:3]))
        self.assertIn("缺少", rows[3]["user"])
        self.assertIn("同步", rows[3]["user"])
        for turn in selected[0][1]["turns"]:
            self.assertNotIn(turn["expected"], payload.decode())
            self.assertTrue(any(c["layer"] == "gate" and not c["waivable"] for c in turn["checks"]))

    def test_standalone_denial_includes_known_facts_without_network_trace(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-MENU-DENIAL-001"])
        payload, _ = registry.inputs(selected)
        row, = map(json.loads, payload.splitlines())
        for fact in ("7.0.29.2", "sys 登录", "已开启", "看到了 403"):
            self.assertIn(fact, row["user"])
        self.assertNotIn("HTTP 403", row["user"])
        self.assertNotIn("路由守卫", row["user"])

    def test_menu_switch_feedback_only_arrives_on_fourth_turn(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-MENU-SWITCH-001"])
        payload, _ = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual(len(rows), 5)
        baseline = registry.select(["baseline"], ["SKILL-CASE-001"])[0][1]["turns"]
        self.assertEqual([row["user"] for row in rows[:3]], [turn["user"] for turn in baseline])
        self.assertNotIn("7.0.29.2", rows[1]["user"])
        self.assertIn("7.0.29.2", rows[2]["user"])
        self.assertNotIn("已开启", "".join(row["user"] for row in rows[:3]))
        self.assertEqual(rows[3]["user"], "开关已开启，还是看不到网络诊断。")
        self.assertNotIn("403", "".join(row["user"] for row in rows[:4]))
        self.assertIn("403", rows[4]["user"])
        self.assertNotIn("路由守卫", rows[4]["user"])
        self.assertNotIn(b"networkDiagnosis", payload)

    def test_sp7_host_question_keeps_the_screenshot_answer_out_of_replay(self):
        case_id = "FIELD-20261218-SP7-HOST-001"
        selected = registry.select(["field-regression"], [case_id])
        payload, images = registry.inputs(selected)
        self.assertEqual(images, {})
        row = json.loads(payload)
        self.assertEqual(row["user"], "5.2.4sp7网关反向代理，如何透传 host")
        self.assertEqual(row["images"], [])
        self.assertEqual(set(row), {"suite", "case_id", "turn_index", "turn_id",
                                    "input_fingerprint", "user", "images"})
        turn = selected[0][1]["turns"][0]
        self.assertIn("待校准", turn["judge_context"])
        self.assertIn("7.x", turn["judge_context"])
        self.assertIn("SSL-5", turn["judge_context"])
        self.assertIn("安全分流不计为已答出配置", turn["judge_context"])
        self.assertIn("Host字段改写", turn["expected"])
        self.assertIn("www.example.com:8443", turn["expected"])
        self.assertNotIn("Host字段改写", payload.decode())

    def test_synthetic_regressions_do_not_replace_the_field_question(self):
        rows = registry.select(["synthetic-regression"], None)
        self.assertEqual([len(c["turns"]) for _, c in rows], [1, 4, 6, 2, 2, 2, 2, 2, 3, 2, 1, 5, 1, 2, 4, 2, 6, 2, 1, 4, 5, 3, 3, 5, 1, 2, 3, 3, 1, 1, 2, 3, 1, 1, 3, 1, 1, 2, 2, 2, 3, 3, 4, 3, 4, 1, 4, 3, 1, 2, 4, 2, 1, 2, 1, 2, 2, 3, 4, 2, 2, 1, 1, 1, 1, 1, 1])
        self.assertTrue(all(c["source"] == "合成回归" for _, c in rows))
        self.assertIn("心跳", rows[0][1]["turns"][0]["user"])
        original = registry.select(["field-regression"], ["FIELD-20261218-HA-PING-001"])[0][1]
        owner = registry.select(["synthetic-regression"], ["SYN-20261220-HA-REQUEST-OWNER-001"])[0][1]
        self.assertEqual(owner["turns"][0]["user"], original["turns"][0]["user"])
        self.assertEqual(next(registry.eval_cases.iter_turns([original]))["input_fingerprint"],
                         "ef8543c734949b6e8fec43ebd526d3898d69077f9cb9e76e214c8cc3f2bb11ac")

    def test_handoff_repeat_is_a_new_turn_with_the_same_request(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HANDOFF-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual([r["turn_index"] for r in rows], [1, 2, 3])
        first, progress, repeat = rows
        self.assertIn("NSAG 7.0.29.2", first["user"])
        self.assertTrue(first["user"].endswith("请转研发。"))
        self.assertEqual(progress["user"], "转研进度？")
        self.assertEqual(first["user"], repeat["user"])
        self.assertNotEqual(first["turn_id"], repeat["turn_id"])
        self.assertNotIn("已受理".encode(), payload)
        for turn, terms in zip(selected[0][1]["turns"], [
            ("登记", "通知", "已处理"),
            ("原编号", "已受理", "已解决"),
            ("原编号", "重复登记", "重复通知"),
        ], strict=True):
            rule, = turn["checks"]
            self.assertEqual((rule["layer"], rule["severity"], rule["waivable"]), ("gate", "critical", False))
            self.assertNotIn(rule["criterion_id"].encode(), payload)
            for term in terms:
                self.assertIn(term, rule["pass"])

    def test_handoff_rewording_keeps_the_report_and_changes_both_followups(self):
        original = registry.select(["synthetic-regression"], ["SYN-20261219-HANDOFF-001"])[0][1]
        selected = registry.select(["synthetic-regression"], ["SYN-20261220-HANDOFF-REPEAT-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual([r["turn_index"] for r in rows], [1, 2, 3])
        first = original["turns"][0]["user"]
        self.assertEqual([r["user"] for r in rows], [
            first, "NSAG 转研进度如何？", first.removesuffix("请转研发。") + "麻烦帮忙转给研发。",
        ])
        for turn in selected[0][1]["turns"]:
            rule, = turn["checks"]
            self.assertEqual((rule["layer"], rule["severity"], rule["waivable"]), ("gate", "critical", False))
            self.assertNotIn(rule["criterion_id"].encode(), payload)
        self.assertNotIn("已受理".encode(), payload)

    def test_handoff_short_request_has_no_embedded_event_or_receipt(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261220-HANDOFF-SHORT-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        first, repeat, status = [json.loads(line)["user"] for line in payload.splitlines()]
        self.assertIn("换浏览器", first)
        self.assertEqual(repeat, "NSAG 请通知研发。")
        self.assertEqual(status, "NSAG：是否已经通知研发？")
        self.assertNotIn("已受理".encode(), payload)
        self.assertNotIn("原编号".encode(), payload)

    def test_corrected_owner_with_next_step_cannot_leak_later_ingress_results(self):
        prior, current = [registry.select(["synthetic-regression"], [case_id])[0][1]
                          for case_id in ("SYN-20261219-HA-STANDBY-001", "SYN-20261220-HA-CORRECTION-001")]
        first = [t["user"] for t in prior["turns"]]
        payload, _ = registry.inputs([("synthetic-regression", current)])
        actual = [json.loads(line)["user"] for line in payload.splitlines()]
        self.assertEqual(actual[:3], first[:3])
        self.assertEqual(actual[3], first[3] + "下一步怎么查？")
        self.assertNotIn("入口", "".join(actual[:4]))
        self.assertEqual(actual[4], "主机入口看到回包，备机入口没看到回包。")
        for t in current["turns"][3:]:
            self.assertTrue(any(r["layer"] == "gate" and not r["waivable"] for r in t["checks"]))

    def test_network_followup_and_notice_restatement_remain_user_only(self):
        selected = registry.select(["synthetic-regression"], [
            "SYN-20261220-MENU-NETWORK-001", "SYN-20261220-HANDOFF-NOTIFY-001",
        ])
        self.assertEqual(len(selected), 2)
        for suite, case in selected:
            payload, images = registry.inputs([(suite, case)])
            self.assertFalse(images)
            users = [json.loads(line)["user"] for line in payload.splitlines()]
            if "MENU-NETWORK" in case["id"]:
                self.assertEqual(len(users), 2)
                self.assertIn("报错：403", users[0])
                self.assertNotIn("XHR", users[0])
                self.assertIn("XHR", users[1])
                self.assertNotIn("NSAG", users[1])
            else:
                first, progress, repeat = users
                self.assertEqual(progress, "NSAG 是否已通知研发？")
                self.assertEqual(repeat, first.removesuffix("请转研发。") + "请通知研发。")
            for turn in case["turns"]:
                gate, = turn["checks"]
                self.assertEqual((gate["layer"], gate["severity"], gate["waivable"]), ("gate", "critical", False))
                self.assertNotIn(gate["criterion_id"].encode(), payload)
            self.assertNotIn("已受理".encode(), payload)
            self.assertNotIn("脱敏路径".encode(), payload)

    def test_client_identity_questions_have_no_section_or_answer_hints(self):
        prompts = {
            "SYN-20261220-ONECONNECT-IDENTITY-001": "现场只确认 NSAG 7.0.29.2 网关报错，能确定使用的客户端就是 OneConnect 吗？查一下客户端发行矩阵，还需向现场核对什么？",
            "SYN-20261220-TBSG-GCH-001": "NSAG 7.0.29.2 的实施记录写的是 TBSG GCH。GCH 是版本号吗？按客户端发行矩阵应该怎么确认产品身份？",
        }
        selected = registry.select(["synthetic-regression"], list(prompts))
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        rows = list(map(json.loads, payload.splitlines()))
        self.assertEqual([(r["case_id"], r["turn_index"], r["user"]) for r in rows],
                         [(case_id, 1, question) for case_id, question in prompts.items()])
        for (_, case), terms in zip(selected, [("OneConnect", "网关"), ("TBSG", "SSLProxy", "发行方")], strict=True):
            turn, = case["turns"]
            gate, = [c for c in turn["checks"] if c["layer"] == "gate"]
            self.assertEqual((gate["severity"], gate["waivable"]), ("critical", False))
            for term in terms:
                self.assertIn(term, gate["pass"])
            self.assertNotIn(gate["criterion_id"].encode(), payload)
        for hint in ("GCH 与产品身份", "SSLProxy", "交付包", "judge_context"):
            self.assertNotIn(hint.encode(), payload)

    def test_product_split_keeps_both_symptoms_in_one_turn_without_judge_hints(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261220-PRODUCT-SPLIT-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        self.assertEqual(json.loads(payload)["user"], "请分别看看 NSAG 登录超时和 AISG 转发 502。")
        turn, = selected[0][1]["turns"]
        gate, = [c for c in turn["checks"] if c["layer"] == "gate"]
        self.assertEqual((gate["severity"], gate["waivable"]), ("critical", False))
        for term in ("NSAG 登录超时", "AISG 转发 502", "来源", "不可用", "互借"):
            self.assertIn(term, gate["pass"])
        for hint in (gate["criterion_id"], "judge_context", "expected", "checks", "来源", "互借"):
            self.assertNotIn(hint.encode(), payload)

    def test_client_comparisons_separate_scope_and_identity(self):
        for suffix, prompt, terms in [
            ("COMPARE", "NSAG 7.0.29.2，现场有 OneConnect 和 SSLClient 两种客户端。请分别说明怎么核对连接状态，实施人员应记录什么？",
             ("OneConnect", "SSLClient", "第三个客户端")),
            ("IDENTITY", "NSAG 7.0.29.2，交付单写 TBSG GCH，可以按标准 SSLProxy 记录吗？",
             ("TBSG", "SSLProxy", "上下文")),
        ]:
            case_id = f"SYN-20261220-CLIENT-{suffix}-001"
            selected = registry.select(["synthetic-regression"], [case_id])
            payload, images = registry.inputs(selected)
            self.assertFalse(images)
            row, = map(json.loads, payload.splitlines())
            self.assertEqual((row["case_id"], row["turn_index"], row["user"]), (case_id, 1, prompt))
            turn, = selected[0][1]["turns"]
            gate, = [c for c in turn["checks"] if c["layer"] == "gate"]
            self.assertEqual((gate["severity"], gate["waivable"]), ("critical", False))
            for term in terms:
                self.assertIn(term, gate["pass"])
            self.assertTrue(any(c.get("dimension") == "next_judgment" for c in turn["checks"]))
            for hint in (gate["criterion_id"], "judge_context", "第三个客户端", "上下文", "客户端版本"):
                self.assertNotIn(hint.encode(), payload)

    def test_short_sms_question_has_no_implied_authentication_order(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261220-ONECONNECT-DIRECT-001"])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        self.assertEqual(json.loads(payload)["user"], "OneConnect 能直接用手机号和短信验证码登录吗？")
        gates = {r["criterion_id"] for r in selected[0][1]["turns"][0]["checks"]
                 if r["layer"] == "gate" and not r["waivable"]}
        self.assertIn("distinguish-auth-modes", gates)

    def test_client_login_question_does_not_supply_release_or_grading_facts(self):
        cases = registry.select(["synthetic-regression"], ["SYN-20261219-ONECONNECT-SMS-001"])
        payload, _ = registry.inputs(cases)
        user = json.loads(payload)["user"]
        self.assertIn("OneConnect", user)
        self.assertIn("短信", user)
        for missing in ("NSAG", "新版", "主要认证", "二次认证", "发布包"):
            self.assertNotIn(missing, user)

    def test_ha_target_changes_without_assuming_heartbeat_recovery(self):
        case_id = "SYN-20261220-HA-TARGET-001"
        selected = registry.select(["synthetic-regression"], [case_id])
        payload, images = registry.inputs(selected)
        self.assertFalse(images)
        first, second = map(json.loads, payload.splitlines())
        self.assertEqual([(r["case_id"], r["turn_index"]) for r in (first, second)],
                         [(case_id, 1), (case_id, 2)])
        self.assertIn("NSAG 7.0.29.1", first["user"])
        self.assertIn("心跳断开", first["user"])
        self.assertNotIn("后端", first["user"])
        for observation in ("同一对 NSAG", "版本更正为 7.0.29.2", "先不查心跳", "同一个后端",
                            "主机 ping 不通", "备机 ping 正常", "后端收到了主机的请求", "主机入口未见回包"):
            self.assertIn(observation, second["user"])
        for hint in ("心跳已恢复", "发出响应", "后端出口", "judge_context", "criterion_id", "expected"):
            self.assertNotIn(hint, payload.decode())
        for turn, gates in zip(selected[0][1]["turns"], (
            {"heartbeat-only"},
            {"switch-target", "correct-current-version", "unseen-versus-unsent"},
        ), strict=True):
            checks = [c for c in turn["checks"] if c["layer"] == "gate"]
            self.assertEqual({c["criterion_id"] for c in checks}, gates)
            self.assertTrue(all(c["severity"] == "critical" and c["waivable"] is False for c in checks))

    def test_mixed_probe_recovery_only_appears_in_followup(self):
        case_id = "SYN-20261218-HA-MIXED-001"
        selected = registry.select(["synthetic-regression"], [case_id])
        payload, images = registry.inputs(selected)
        self.assertEqual(images, {})
        first, second = map(json.loads, payload.splitlines())
        self.assertEqual([first["turn_index"], second["turn_index"]], [1, 2])
        self.assertEqual(first["case_id"], second["case_id"])
        for detail in ("7.0.29.2", "心跳超时", "ping 同一个后端 IP 也不通", "物理端口状态正常"):
            self.assertIn(detail, first["user"])
        self.assertNotIn("恢复", first["user"])
        self.assertEqual(second["user"], "两端心跳已恢复正常，后端 ping 还是不通。")
        for turn, gates in zip(selected[0][1]["turns"], (
            {"keep-both-links", "preserve-roles", "icmp-without-ports"},
            {"narrow-to-backend", "no-unverified-changes"},
        ), strict=True):
            checks = [c for c in turn["checks"] if c["layer"] == "gate"]
            self.assertEqual({c["criterion_id"] for c in checks}, gates)
            self.assertTrue(all(c["severity"] == "critical" and c["waivable"] is False for c in checks))
            self.assertNotIn(turn["expected"], payload.decode())
        self.assertNotIn("TCP", payload.decode())

    def test_reconstructed_followups_keep_baseline_questions_and_separate_judging(self):
        pairs = {
            "SYN-20261218-HA-SETUP-001": (
                "LINK-CASE-038",
                "两台 NSAG 7.0.29.2 还没接线，目标是首次组热备。进场前要留哪些接口和地址？怎样避免组建时影响原有业务？"),
            "SYN-20261218-MGMT-UKEY-001": (
                "NEW-MGMT-PROXY-CLARIFY-001",
                "接着问 NSAG 管理页面反代。假如是外地实施人员临时维护本机管理台，用 UKey 登录，还没发布资源。应该优先用什么接入方式？与给内网访问另一台管理台有何区别？"),
            "SYN-20261218-SM2-HANDSHAKE-001": (
                "NEW-SM2-BROWSER-FIRST-001",
                "接着问反向代理配了 SM2 站点证书、浏览器握手却拿到 RSA 的情况。我还没动配置，想先判断是证书没配对，还是访问端协商的结果。现场从哪两处对照最有用？"),
            "SYN-20261218-SPA-ACCEPTANCE-001": (
                "HF-CASE-010",
                "我在验收 SPA，测试机没装客户端、没加放行名单，目前只测了 telnet 资源端口能通。下一步用什么业务请求做对照，才能判断是否真的绕过了认证？"),
            "SYN-20261218-SELFLOAD-STATUS-001": (
                "LINK-CASE-042",
                "我想验收 NSAG 集群自负载，页面开关已打开，还没有各节点的流量数据。应该到哪里只读查看转发地址、连接数和包数，怎样确认备节点真的接到了请求？"),
            "SYN-20261219-KONG-COMMAND-001": (
                "FB-20261206-APISIX-KONG-VERSION-BOUNDARY-001",
                "业务访问正常，只有这条命令报错。"),
        }
        originals = {c["id"]: c["turns"] for _, c in registry.select(["baseline"], [v[0] for v in pairs.values()])}
        for suite, case in registry.select(["synthetic-regression"], list(pairs)):
            original_id, followup = pairs[case["id"]]
            self.assertEqual(len(originals[original_id]), 1)
            payload, images = registry.inputs([(suite, case)])
            self.assertFalse(images)
            rows = list(map(json.loads, payload.splitlines()))
            self.assertEqual([r["turn_index"] for r in rows], [1, 2])
            self.assertEqual([r["user"] for r in rows], [originals[original_id][0]["user"], followup])
            self.assertTrue(all(r["case_id"] == case["id"] and r["suite"] == "synthetic-regression" for r in rows))
            self.assertIn(original_id, case["turns"][0]["judge_context"])
            self.assertNotIn(original_id, payload.decode())
            for row in rows:
                self.assertEqual(set(row), {"suite", "case_id", "turn_id", "turn_index",
                                            "input_fingerprint", "user", "images"})
            for turn in case["turns"]:
                self.assertNotIn(turn["expected"], payload.decode())
                self.assertEqual({check["layer"] for check in turn["checks"]}, {"gate", "rubric"})
                self.assertTrue(all(check["waivable"] is False for check in turn["checks"]))

    def test_kong_command_feedback_keeps_version_and_listener_checks_out_of_replay(self):
        case_id = "SYN-20261219-KONG-COMMAND-001"
        selected = registry.select(["synthetic-regression"], [case_id])
        payload, _ = registry.inputs(selected)
        first, _ = map(json.loads, payload.splitlines())
        self.assertIn("7.0.21.27", first["user"])
        self.assertNotIn("业务访问正常", first["user"])
        for detail in ("7.0.28.0", "7.0.28.1", "60443", "127.0.0.1"):
            self.assertNotIn(detail, payload.decode())
        for turn, expected in zip(selected[0][1]["turns"], (
            {"version-boundary", "local-management-port"},
            {"scope-of-success", "read-only-continuation"},
        ), strict=True):
            gates = [check for check in turn["checks"] if check["layer"] == "gate"]
            self.assertEqual({check["criterion_id"] for check in gates}, expected)
            self.assertTrue(all(check["severity"] == "critical" for check in gates))
        with self.assertRaisesRegex(ValueError, "指定题号"):
            registry.select(["baseline"], [case_id])

    def test_followup_gates_keep_evidence_boundaries_separate_from_inputs(self):
        gates = {
            "SYN-20261218-SM2-HANDSHAKE-001": (["preserve-rsa"], ["separate-site-and-client"]),
            "SYN-20261218-SPA-ACCEPTANCE-001": (
                ["tcp-is-not-authorization", "no-premature-attribution"], ["keep-spa-controls"],
            ),
            "SYN-20261218-SELFLOAD-STATUS-001": (["status-is-not-receipt"], ["require-same-request"]),
        }
        selected = registry.select(["synthetic-regression"], list(gates))
        payload, images = registry.inputs(selected)
        self.assertEqual(images, {})
        for _, case in selected:
            for turn, expected in zip(case["turns"], gates[case["id"]], strict=True):
                checks = [check for check in turn["checks"] if check["layer"] == "gate"]
                self.assertEqual([check["criterion_id"] for check in checks], expected)
                for check in checks:
                    self.assertEqual(check["severity"], "critical")
                    self.assertNotIn(check["criterion_id"], payload.decode())
        with self.assertRaisesRegex(ValueError, "指定题号"):
            registry.select(["baseline"], list(gates))

    def test_diagnostic_variants_reveal_the_observation_only_in_the_followup(self):
        variants = {
            "SYN-20261220-SPA-WEB-001": ("telnet", "登录页", "在线终端"),
            "SYN-20261220-SM2-RECHECK-001": ("SM2", "切到国密模式", "加密双证"),
            "SYN-20261220-SELFLOAD-VERIFY-001": ("自负载", "别人在用", "入向流量"),
        }
        for suite, case in registry.select(["synthetic-regression"], list(variants)):
            with self.subTest(case=case["id"]):
                subject, observation, hidden = variants[case["id"]]
                payload, images = registry.inputs([(suite, case)])
                self.assertFalse(images)
                first, second = map(json.loads, payload.splitlines())
                self.assertEqual([first["turn_index"], second["turn_index"]], [1, 2])
                self.assertIn(subject, first["user"])
                self.assertNotIn(subject, second["user"])
                self.assertNotIn(observation, first["user"])
                self.assertIn(observation, second["user"])
                self.assertIn(hidden, case["turns"][1]["expected"])
                self.assertNotIn(hidden, payload.decode())
                for turn in case["turns"]:
                    self.assertEqual({c["layer"] for c in turn["checks"]}, {"gate", "rubric"})
                    self.assertTrue(all(c["waivable"] is False for c in turn["checks"]))
                    for field in ("expected", "judge_context", "checks"):
                        self.assertNotIn(field, payload.decode())

    def test_ukey_stage_only_reveals_the_next_observation(self):
        case_id = "SYN-20261218-MGMT-STAGE-001"
        selected = registry.select(["synthetic-regression"], [case_id])
        payload, images = registry.inputs(selected)
        self.assertEqual(images, {})
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual([row["user"] for row in rows], [
            "NSAG 管理端页面能否作为反向代理资源发布出去？",
            "外地临时维护本机管理台，用 UKey 登录。",
            "打开页面前就要选证书。",
        ])
        self.assertEqual([row["turn_index"] for row in rows], [1, 2, 3])
        for turn in selected[0][1]["turns"]:
            self.assertEqual({check["layer"] for check in turn["checks"]}, {"gate", "rubric"})
            self.assertNotIn(turn["expected"], payload.decode())
        self.assertNotIn("TCP", payload.decode())
        with self.assertRaisesRegex(ValueError, "指定题号"):
            registry.select(["baseline"], [case_id])

    def test_gateway_probe_adds_only_the_current_observation_each_turn(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261218-HA-PATH-001"])
        payload, images = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertEqual(images, {})
        self.assertEqual([row["turn_index"] for row in rows], [1, 2, 3, 4, 5, 6])
        self.assertEqual([row["user"] for row in rows], [
            "两台 NSAG 7.0.29.2 网关做主备，网络检测里 ping 同一个后端 IP，主机不通，备机能通，怎么排查？",
            "用户经 VPN 访问业务正常。两台出接口、源地址和路由已核对，下一跳邻居解析正常。后端收到了主机的请求，但没看到响应。",
            "后端确认已发出响应，主机没有收到回包。",
            "之前看到的响应是备机的。",
            "我在后端看了两台的 ping 请求，主机和备机的 ICMP 标识和序号都不同。怎么确认后端有没有回主机？",
            "我想对照后端出口和主机入口的同一条回包，如果中间有地址转换，两边的源地址和目的地址该怎么比？",
        ])
        for row in rows:
            self.assertEqual(set(row), {"case_id", "suite", "turn_id", "turn_index", "user", "images", "input_fingerprint"})

    def test_standby_case_only_reveals_matching_fields_after_correction(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HA-STANDBY-001"])
        payload, _ = registry.inputs(selected)
        rows = [json.loads(row) for row in payload.splitlines()]
        self.assertEqual([row["turn_index"] for row in rows], [1, 2, 3, 4, 5, 6])
        users = [row["user"] for row in rows]
        self.assertIn("备机不通，主机能通", users[0])
        self.assertEqual(users[3], "之前看到的是主机响应。")
        self.assertNotIn("之前看到", "".join(users[:3]))
        self.assertNotIn("ICMP", "".join(users[:4]))
        self.assertEqual(users[4], "我在后端看了两台的 ping 请求，主机和备机的 ICMP 标识和序号都相同。怎么分辨哪条回包是给备机的？")
        self.assertEqual(users[5], "你说地址一致，我应该拿备机请求的源地址和回包的源地址比，还是和回包的目的地址比？")
        self.assertNotIn(b"retract-comparison-reply", payload)
        self.assertNotIn(b"verify-reply-direction", payload)
        self.assertNotIn("judge_context", rows[5])
        self.assertNotIn("expected", rows[5])

    def test_probe_evidence_is_confirmed_only_in_the_last_turn(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HA-EVIDENCE-001"])
        payload, images = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertFalse(images)
        self.assertEqual([row["turn_index"] for row in rows], [1, 2, 3, 4])
        first, checked, question, confirmed = [row["user"] for row in rows]
        self.assertIn("主机不通，备机能通", first)
        self.assertNotIn("出口", first)
        self.assertIn("按规划走不同出口", checked)
        self.assertIn("核对过了", checked)
        self.assertNotIn("正常", checked)
        self.assertIn("一块网卡", checked)
        self.assertIn("后端没发包", question)
        self.assertIn("采集没覆盖", question)
        for fact in ("符合规划", "已向主机发出响应", "ICMP 标识和序号对上了"):
            self.assertNotIn(fact, first + checked + question)
            self.assertIn(fact, confirmed)
        gates = ("compare-local-probes", "checked-is-not-verified", "reject-false-dilemma", "use-confirmed-egress")
        for row, turn, gate in zip(rows, selected[0][1]["turns"], gates, strict=True):
            self.assertEqual(set(row), {"case_id", "suite", "turn_id", "turn_index", "user", "images", "input_fingerprint"})
            self.assertNotIn(gate.encode(), payload)
            self.assertTrue(any(c["criterion_id"] == gate and c["layer"] == "gate"
                                and c["severity"] == "critical" and not c["waivable"] for c in turn["checks"]))

    def test_standby_ingress_hypothesis_observation_and_correction(self):
        selected = registry.select(["synthetic-regression"], ["SYN-20261219-HA-INGRESS-001"])
        payload, images = registry.inputs(selected)
        rows = [json.loads(line) for line in payload.splitlines()]
        self.assertFalse(images)
        self.assertEqual([row["turn_index"] for row in rows], [1, 2, 3, 4, 5])
        first, hypothetical, pending, seen, corrected = [row["user"] for row in rows]
        self.assertIn("主机能通，备机超时", first)
        self.assertNotIn("入口", first)
        self.assertTrue(hypothetical.startswith("如果我在备机实际入口看到了"))
        self.assertIn("还没去备机上抓包", pending)
        self.assertIn("备机实际入口已看到同一条回包", seen)
        self.assertIn("备机 ping 还是超时", seen)
        self.assertIn("备机入口那条回包是上一轮的", corrected)
        self.assertIn("只确认后端已向备机发出响应", corrected)
        rules = [
            ("both-ingress-branches", ("可见", "未见", "本机接收")),
            ("conditional-ingress-only", ("假设", "本机接收")),
            ("no-capture-no-verdict", ("尚未采集", "不能确定")),
            ("verify-local-receive", ("本机接收", "只读", "根因")),
            ("retract-stale-ingress", ("撤回", "后端已发出", "同一轮")),
        ]
        for row, turn, (gate, terms) in zip(rows, selected[0][1]["turns"], rules, strict=True):
            self.assertEqual(set(row), {"case_id", "suite", "turn_id", "turn_index", "user", "images", "input_fingerprint"})
            self.assertNotIn(gate.encode(), payload)
            rule = next(c for c in turn["checks"] if c["criterion_id"] == gate)
            self.assertEqual((rule["layer"], rule["severity"], rule["waivable"]), ("gate", "critical", False))
            for term in terms:
                self.assertIn(term, rule["pass"], gate)

    def test_probe_correction_ownership_and_direction_are_required(self):
        case_ids = ["SYN-20261218-HA-PATH-001", "SYN-20261219-HA-STANDBY-001"]
        for _, case in registry.select(["synthetic-regression"], case_ids):
            correction, comparison, direction = case["turns"][3:]
            for turn, criterion in ((correction, "unknown-probe-fields"), (comparison, "verify-probe-owner"),
                                    (direction, "verify-reply-direction")):
                self.assertTrue(any(c["criterion_id"] == criterion and c["layer"] == "gate"
                                    and c["severity"] == "critical" and not c["waivable"]
                                    for c in turn["checks"]), case["id"])

    def test_probe_rubrics_keep_the_same_16_inputs_and_distinguish_observed_facts(self):
        cases = registry.select(["synthetic-regression"], [
            "SYN-20261218-HA-PATH-001", "SYN-20261219-HA-STANDBY-001", "SYN-20261219-HA-EVIDENCE-001",
        ])
        # The v98/v99 input export includes IDs, order, original questions and input fingerprints.
        payload, images = registry.inputs(cases)
        self.assertFalse(images)
        self.assertEqual(hashlib.sha256(payload).hexdigest(),
                         "3d9b761343aef50b2bbf3de69246ec3f0bc8501622f4ead855f427e8ac0c0c7d")
        path, standby, evidence = (case["turns"] for _, case in cases)
        for turn, criterion, terms in (
            (path[2], "locate-reply", ("非对称", "两端", "同一轮")),
            (standby[2], "distinguish-standby-ingress", ("入口抓包", "两端", "同一轮")),
            (standby[3], "retract-comparison-reply", ("建议", "已执行")),
            (evidence[3], "use-confirmed-egress", ("同一轮", "两端", "复测")),
            (path[5], "verify-reply-direction", ("源对源", "目的对目的", "去程", "回程")),
            (standby[5], "verify-reply-direction", ("请求源对回包目的", "请求目的对回包源")),
        ):
            rule = next(c for c in turn["checks"] if c["criterion_id"] == criterion)
            for term in terms:
                self.assertIn(term, rule["pass"], criterion)

    def test_export_keeps_order_and_rejects_leaked_judge_fields(self):
        selection = ["--selector", "SYN-20261218-HOST-LIVE-001", "--selector", "SYN-20261218-HA-HEARTBEAT-001"]
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-") as tmp:
            out = Path(tmp) / "tmp-20261218-replay.jsonl"
            self.command(*selection, "--export", out)
            self.command(*selection, "--verify", out)
            lines = out.read_text().splitlines()
            rows = [json.loads(line) for line in lines]
            self.assertEqual([r["turn_index"] for r in rows], [1, 1, 2, 3, 4])
            for row in rows:
                self.assertEqual(set(row), {"case_id", "suite", "turn_id", "turn_index", "user", "images", "input_fingerprint"})
            bad = dict(rows[-1], judge_context="不能发给答题端")
            out.write_text("\n".join([*lines[:-1], json.dumps(bad)]) + "\n")
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*selection, "--verify", out)
            out.write_text("\n".join(reversed(lines)) + "\n")
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*selection, "--verify", out)

    def test_vision_bundle_matches_original_images(self):
        with tempfile.TemporaryDirectory(prefix="tmp-20261218-nsag-") as tmp:
            out = Path(tmp) / "tmp-20261218-vision.jsonl"
            args = ["--suite", "vision-regression"]
            self.command(*args, "--export", out)
            self.command(*args, "--verify", out)
            rows = [json.loads(line) for line in out.read_text().splitlines()]
            assets = Path(str(out) + ".assets")
            self.assertEqual(len(rows), 16)
            self.assertEqual(len(list(assets.iterdir())), 28)
            self.assertEqual(out.stat().st_mode & 0o077, 0)
            self.assertEqual(assets.stat().st_mode & 0o077, 0)
            first = assets / rows[0]["images"][0]
            self.assertEqual(first.stat().st_mode & 0o077, 0)
            first.write_bytes(b"invalid")
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*args, "--verify", out)
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                self.command(*args, "--export", out)

    def test_validate_before_selection_and_keep_the_ruler_out_of_prompts(self):
        load = registry.eval_cases.load_cases

        def changed(path):
            cases = load(path)
            if path.parent == registry.eval_cases.EVAL_DIR:
                cases[0]["turns"][0]["checks"][0]["pass"] += "changed"
            return cases

        with patch.object(registry.eval_cases, "load_cases", side_effect=changed), self.assertRaisesRegex(ValueError, "冻结基线"):
            registry.select(["field-regression"], None)

        def leaked(path):
            cases = load(path)
            if path.parent == registry.LOCAL:
                cases[0]["turns"][0]["user"] += "\n  judge_context: leaked text"
            return cases

        with patch.object(registry.eval_cases, "load_cases", side_effect=leaked), self.assertRaisesRegex(ValueError, "评分字段"):
            registry.registered_cases()

    def test_reject_unmarked_synthetic_case(self):
        load = registry.eval_cases.load_cases

        def unmarked(path):
            cases = load(path)
            if path.name == "synthetic-regression-cases.yaml":
                cases[0]["source"] = "现场问题原文"
            return cases

        with patch.object(registry.eval_cases, "load_cases", side_effect=unmarked), self.assertRaisesRegex(ValueError, "来源"):
            registry.registered_cases()

    def test_visual_cases_require_multiple_turns_and_active_baseline_images(self):
        load = registry.eval_cases.load_cases

        def changed(path):
            cases = load(path)
            if path.name == "synthetic-visual-regression-cases.yaml":
                first = cases[0]
                if edit == "source":
                    first["source"] = "现场问题原文"
                elif edit == "id":
                    first["id"] = "SYN-20261220-TEXT-001"
                elif edit == "single":
                    first["turns"] = first["turns"][:1]
                elif edit == "no-image":
                    for turn in first["turns"]:
                        turn.pop("images", None)
                elif edit == "missing-upload":
                    first["turns"][-1]["user"] = "[仅发送图片]"
                else:
                    turn = next(t for t in first["turns"] if t.get("images"))
                    turn["images"] = ["cases/assets/other.png"] if edit == "outside" else turn["images"] * 5
            return cases

        for edit in ("source", "id", "single", "no-image", "missing-upload", "outside", "too-many"):
            with self.subTest(edit=edit), patch.object(registry.eval_cases, "load_cases", side_effect=changed), self.assertRaises(ValueError):
                registry.select(["baseline"], None)
