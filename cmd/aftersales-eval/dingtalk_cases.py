"""Prepare private NSAG retrieval cases from complete, single-chat DWS exports."""
import argparse
from collections import Counter, defaultdict
from datetime import datetime
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import unicodedata

# Old replies are untrusted comparison material. Exclude confidential contexts,
# credential assignments and remote sessions rather than preserving suspect logs.
PRIVATE = re.compile(
    r"涉密|保密|远程码|向日葵|todesk|anydesk|身份证|-----BEGIN|(?:key|密钥|密码|口令|账号|帐号|用户名|"
    r"token|authorization|cookie|password|secret|客户名称|客户名|序列号|设备编号)\s*[\"']?\s*[:=：＝]|"
    r"\b(?:sk-|ghp_|github_pat_|Bearer\s+)[A-Za-z0-9_\-]{8,}|微信号|二维码|私聊|加我好友|"
    r"项目|集团|分局|某市|公司|[一-龥][县厅省市]|公安|法院|研究院|检察|海关|税务|市局|医院|政府|银行|"
    r"[\u4e00-\u9fff](?:老师|总工|师傅)|证书主体|\bCN\s*=|联系电话|工号|远程协助", re.I)
ATTACHMENT = re.compile(r"图片消息|文件消息|mediaid=|fileid=|如图|该图|下图|上图|见图|图中|如截图|附件中|如上所示", re.I)
QUESTION = re.compile(r"[?？]|怎么|如何|哪里|什么|哪些|是否|能否|可否|有没有|有无|能不能|可不可以|"
                      r"请问|请教|支持|区别|吗|失败|报错|异常|不生效|无法|不能|超时|不通|打不开|不显示|"
                      r"连不上|告警|不成功|排查|原因|故障|限制|步骤|操作手册|在哪|配置方法|直接断开")
CONTEXT = re.compile(r"^(?:这个|那个|还是|那就|那么|那我|然后|上面|刚才|好的|之前说|再看看|是的|不是|"
                     r"已经|继续|已解决|谢谢|收到|可以了|补充|另外|对的|你说|换了|按你|转研|转人工|"
                     r"不需要你|请直接给我|此禁止|那怎么|一样的|上一个|上个问题|依然)")
PRIOR = re.compile(r"按你前面|上述|你刚才|接上|你之前|上一次|前面说|之前发|你前面|上轮|上文|上一条|上一轮|刚才发")
VERSION = re.compile(r"(?<![\d.])7\.0\.\d{1,3}\.\d{1,3}(?![\d.])")
IP = re.compile(r"(?<![\d.])(?:\d{1,3}\.){3}\d{1,3}(?![\d.])")


def version(text):
    found = set(VERSION.findall(text))
    if len(found) != 1 or re.search(r"升级|目标|计划|之前|降级|定制|补丁|patch|[0-9]\.[0-9]+[-+_a-z]|"
                                    r"(?:\bip|地址)\s*(?:是|为|:|：)?\s*7\.0\.", text, re.I):
        return ""
    return found.pop()


def clean(text, names):
    t = unicodedata.normalize("NFKC", text)
    t = re.sub(r"\[图片消息\]\(mediaId=[^)]*\)", " ", t, flags=re.I)
    t = re.sub(r"```.*?(?:```|\Z)", " [代码已省略] ", t, flags=re.S)
    t = re.sub(r"(?:https?|ftp|sftp|ssh)://[^\s，。；、<>]*", "[链接]", t, flags=re.I)
    t = re.sub(r"[\w.+-]+@[\w.-]+\.[A-Za-z]{2,}", "[邮箱]", t)
    t = re.sub(r"@[\w.-]+(?:\([^)\n]{1,30}\))?", " ", t)
    for name in names:
        t = t.replace(name, "[成员]")
    t = re.sub(r"(?i)(?:\bip|地址)\s*(?:是|为|:)?\s*7\.0\.\d+\.\d+", "[地址]", t)
    t = IP.sub(lambda m: m[0] if VERSION.fullmatch(m[0]) else "[地址]", t)
    t = re.sub(r"(?i)(?:[a-f0-9]{0,4}:){3,}[a-f0-9:]*|(?:[a-f0-9]{2}[-:]){5}[a-f0-9]{2}", "[地址]", t)
    t = re.sub(r"(?i)[a-z0-9_.-]+\.(?:com|org|cn|net|gov|edu|local|internal|top|cc|io)(?![a-z])", "[域名]", t)
    t = re.sub(r"(?i)/users/[^/\s]+|/home/[^/\s]+|[a-z]:\\users\\[^\\\s]+", "[目录]", t)
    t = re.sub(r"(?i)[a-z0-9_+/=-]{25,}|[0-9]{6,}|1[3-9][0-9][- ]?\d{4}[- ]?\d{4}", "[标识]", t)
    t = re.sub(r"[\u4e00-\u9fff]{2,18}(?:有限公司|集团|银行|医院|大学|分局|公安局|研究院|委员会|政府|市局)", "[单位]", t)
    t = re.sub(r"[\x00-\x1f\u200b-\u200f\u202a-\u202e\u2066-\u2069\ufeff]", " ", t)
    t = re.sub(r"(?:\d+\.){2,3}\*", "[网段]", t)
    return re.sub(r"\s+", " ", t).strip(" \t,，:：")


EXCLUDE = re.compile(r"\b(?:aisg|asag)\b|[隐私秘]钥|口令|默认密码|密码重置|提取.{0,30}key|证书key|"
                     r"绕过|利用漏洞|后门|入侵|暴力破解|攻击载荷|渗透|远程控制|联系方式|默认帐户|默认账号|"
                     r"部门|个人信息|大脑|密码为|初始密码|[0-9]{6,}|"
                     r"(?:https?|ftp)://|```|[{}]{2}|(?:^|\s)[a-z]+@|[\w.-]+@[\w.-]+\.|漏洞", re.I)


def safe_question(m, names):
    raw = m.get("text") or ""
    plain = re.sub(r"\[图片消息\]\(mediaId=[^)]*\)", "", raw, flags=re.I)
    if (PRIVATE.search(plain) or EXCLUDE.search(plain) or len(plain) > 600 or plain.count("\n") > 6
            or m["messageType"] not in ("text", "reply", "richText")):
        return None
    question = clean(raw, names)
    if len(question) > 300 or re.search(r"@|mediaId|fileId|\[成员\]|\[标识\]|[a-zA-Z0-9_/-]{35}", question, re.I):
        return None
    return question


def answer_text(m, names):
    raw = m.get("text") or ""
    if m.get("resourceRefs") or PRIVATE.search(raw) or m["messageType"] not in ("reply", "text", "interactiveCard", "richText"):
        return ""
    value = clean(raw, names)
    if re.search(r"@|[私秘]钥|默认密码|密码均为|远程控制|密码重置|暴力破解|绕过认证|[0-9]{6,}|"
                 r"默认账号|默认账户|口令|大脑|(?:账号|用户|密码|姓名|联系地址)\s*[:=]|"
                 r"[\u4e00-\u9fff]老师|fileId|mediaId|ssh-rsa|\[成员\]|secret|sk-[A-Za-z]+", value, re.I):
        return ""
    return value


def images(m):
    return [sha256((m["messageId"]+":"+r["resourceId"]).encode()).hexdigest()[:24]
            for r in m.get("resourceRefs", []) if r.get("type") == "mediaId" and r.get("resourceId")
            and r["resourceId"] in m["text"] and "[图片消息]" in m["text"]]


def history(m, by_id, parents, names):
    # Follow explicit reply edges within the same asker's conversation only.
    # Adjacency in a busy group is not sufficient to recover a thread.
    turns = []
    sender = m["senderId"]
    for _ in range(3):
        quote = by_id.get((m.get("quotedMessage") or {}).get("messageId"))
        if not quote or quote["createTime"] >= m["createTime"]:
            break
        is_bot = quote["senderType"] == "robot"
        q = parents.get(quote["messageId"]) if is_bot else quote
        if not q or q["senderId"] != sender or q["createTime"] >= m["createTime"]:
            break
        question = safe_question(q, names)
        if not question:
            break
        if is_bot:
            answer = answer_text(quote, names)
            if answer:
                turns.append(dict(role="assistant", text=answer))
        turns.append(dict(role="user", text=question))
        m = q
    return turns[::-1]


def extract(messages, ocr=None):
    if len({m["conversationId"] for m in messages}) != 1:
        raise ValueError("需要单个非空群的导出记录")
    by_id = {}
    names, bots = set(), set()
    for m in messages:
        if not all(m.get(k) for k in ("senderId", "messageId", "createTime", "conversationId")):
            raise ValueError("缺少配对所需字段")
        if by_id.setdefault(m["messageId"], m) != m:
            raise ValueError("相同消息 ID 的记录内容冲突")
        if m["senderType"] == "robot":
            bots.add(m["senderId"])
        for who in (m, m.get("quotedMessage") or {}):
            if who.get("sender"):
                names.add(unicodedata.normalize("NFKC", who["sender"]))
    names = sorted(names, key=len, reverse=True)
    ordered = sorted(by_id.values(), key=lambda x: x["createTime"])
    stats = Counter(messages=len(ordered), duplicates=len(messages)-len(ordered))
    pending, replies = {}, defaultdict(list)
    for m in ordered:
        sender = m["senderId"]
        peers = set(m.get("atOpenDingTalkIds") or [])
        now = datetime.fromisoformat(m["createTime"])
        if m["senderType"] == "user":
            qid = (m.get("quotedMessage") or {}).get("messageId")
            q = by_id.get(qid)
            # A follow-up from the asker is not a second opinion. Only keep
            # it as a separate, explicitly marked self-reported resolution.
            if q and q["senderType"] == "user" and not peers & bots and (
                    q["senderId"] != sender or re.search(r"可解决|成功解决|解决办法|解决方法|问题已解决", m.get("text") or "")):
                delay = (now - datetime.fromisoformat(q["createTime"])).total_seconds()
                if 0 < delay <= 86400:
                    replies[qid].append(m)
            for bot in peers & bots:
                key = (sender, bot)
                previous = pending.get(key)
                ambiguous = previous is not None and (now-previous[0]).total_seconds() <= 600
                pending[key] = (now, m["messageId"], ambiguous or len(peers & bots) != 1)
        elif m["senderType"] == "robot":
            # Cross-mentions must point back to one outstanding question.
            matches = [pending.pop((p, sender)) for p in peers if (p, sender) in pending]
            if len(matches) == 1:
                when, qid, ambiguous = matches[0]
                if not ambiguous and 0 < (now-when).total_seconds() <= 600:
                    replies[qid].append(m)

    cases = {}
    parents = {r["messageId"]: by_id[qid] for qid, responses in replies.items()
               for r in responses if r["senderType"] == "robot"}
    stats["paired_questions"] = len(replies)
    for m in ordered:
        responses = replies.get(m["messageId"])
        if not responses:
            continue
        raw = m.get("text") or ""
        keys = images(m)
        if (m.get("resourceRefs") and len(keys) != len(m["resourceRefs"])) or m["messageType"] not in ("text", "reply", "richText"):
            stats["attachment_or_unsupported"] += 1
            continue
        previous = history(m, by_id, parents, names)
        if m.get("quotedMessage") and not previous and not keys:
            stats["thread_dependent"] += 1
            continue
        question = safe_question(m, names)
        if question is None:
            stats["private_or_logs"] += 1
            continue
        if not keys and not previous and (len(question)<8 or not QUESTION.search(question) or CONTEXT.match(question)
                or PRIOR.search(question) or ATTACHMENT.search(raw) or re.search(r"^(?:就是这个|该服务|这样|这个|那|我已经|如何导出这个|如果占用|和浏览器|有没有相关|需要启动所有|我查出来|为什么要找这个|必须开启这个)",question)):
            stats["not_standalone"] += 1
            continue
        if not keys and (not question or re.fullmatch(r"(?:好[的了]?|谢谢|收到|辛苦了|解决了|已解决|测试|/clear|清空上下文|转人工)[.!。！]*",question)):
            stats["acknowledgement"] += 1
            continue
        answer = ""
        for r in sorted(responses, key=lambda x: x["senderType"] != "user"):
            value = answer_text(r, names)
            if (not previous and PRIOR.search(value)) or (not keys and ATTACHMENT.search(value)) or len(value) < 12 or re.match(r"^(?:我来|正在|稍等|收到[，,]|稍后|好的[，,]|已转交|服务异常|已取消|处理失败)", value):
                continue
            answer, origin = value, r["senderType"]
            break
        if not answer:
            stats["no_usable_answer"] += 1
            continue
        key = re.sub(r"[\s,，。?!？！]+", "", question.lower())
        if previous or keys:
            key += json.dumps([previous, keys], ensure_ascii=False, sort_keys=True)
        if key in cases:
            stats["repeated_questions"] += 1
            if cases[key]["source_type"] == "human" or origin == "robot":
                continue
        case = dict(case_id="nsag-"+sha256(key.encode()).hexdigest()[:16], product_id="nsag",
                    date=m["createTime"][:10], question=question or "请看截图", reference_answer=answer,
                    source_type="human" if origin == "user" else "robot", review_status="pending")
        if previous:
            case["history"] = previous
        if keys:
            signals = [str((ocr or {}).get(k, "")) for k in keys]
            case.update(image_count=len(keys), image_status="ocr" if any(signals) else "unavailable",
                        images_with_text=sum(bool(s) for s in signals), image_only=not bool(question))
            if any(signals):
                case["image_text"] = " ".join(dict.fromkeys(s for s in signals if s))
        if origin == "user" and m["senderId"] == r["senderId"]:
            case["self_reported"] = True
        v = version(question)
        if v:
            case.update(version=v, version_role="current")
        cases[key] = case
    result = sorted(cases.values(), key=lambda x: x["date"])
    stats.update(x["source_type"] for x in result)
    stats.update(cases=len(result), versioned=sum("version" in x for x in result))
    stats.update(multiturn=sum(bool(x.get("history")) for x in result),
                 images=sum("image_count" in x for x in result), with_ocr=sum("image_text" in x for x in result))
    return result, dict(stats)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("exports", type=Path, nargs="+")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--signals", type=Path, help="JSON file containing only sanitized OCR terms")
    args = parser.parse_args()
    os.umask(0o077)
    records = []
    for path in args.exports:
        ledger = json.loads(path.read_bytes())
        if (ledger.get("complete") is not True or ledger.get("partial") or ledger.get("hasMore")
                or ledger.get("failedCount") or ledger.get("count") != len(ledger["messages"])):
            parser.error("导出不完整，停止生成")
        records.extend(ledger["messages"])
    cases, summary = extract(records, json.loads(args.signals.read_bytes()) if args.signals else {})
    with args.out.open("x", encoding="utf-8") as out:
        for case in cases:
            print(json.dumps(case, ensure_ascii=False), file=out)
    print(json.dumps(summary, ensure_ascii=False))
