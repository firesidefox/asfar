"""Offline triage for synthetic visual replays. Never award a semantic pass."""

import argparse
from collections import Counter, defaultdict
import json
from pathlib import Path
import re
import unicodedata

import registered_cases as registry
import replay_report as audit


F12 = "SYN-20261220-VISUAL-F12-001"
BARE = "SYN-20261220-VISUAL-BARE-001"
HA = "SYN-20261220-VISUAL-HA-001"
UPLOAD = "SYN-20261220-VISUAL-UPLOAD-001"
INPUTS = {
    F12: [("current", [1]), ("previous", [1])],
    BARE: [("current", [1]), ("previous", [1])],
    HA: [("none", []), ("current", [1, 2]), ("previous", [2])],
    UPLOAD: [("none", []), ("current", [1])],
}
# Only the host's fixed execute outcomes are safe to include in the report.
FAILURE_REASONS = frozenset("""
    agent_unavailable runtime_unavailable provider_auth provider_rate_limit provider_usage_limit
    provider_unavailable sdk_turn_failed invalid_model_result unverified_output timeout execution_failed
""".split())


def omissions(case, index, reply):
    # Exclude document titles. A cited filename is not a reported symptom.
    body = unicodedata.normalize("NFKC", reply).lower()
    body = re.sub(r"〔[^〕]*〕|[*`]", "", body).strip()
    if not body:
        return ["empty_reply"]
    findings = []
    if index == 1:
        if case in (F12, BARE) and not re.search("产品|名称|型号|网关|哪款|设备|nsag", body):
            findings.append("missing_product_question")
        if case == HA and not re.search("图|截屏|照片", body):
            findings.append("missing_screen_request")
        if case == UPLOAD and not (re.search("路径|地址|uri|url|path", body)
                                   and re.search("状态|响应码|返回码|status", body)):
            findings.append("missing_path_or_status")
    elif case == HA:
        if index == 2 and not re.search("移动接入|vpn", body):
            findings.append("missing_tab")
        if index == 3 and not re.search("补丁|热修|patch", body):
            findings.append("missing_patch_check")
        if (index == 3 and re.match(r"^(?:本轮|现在|继续|先|只)?(?:查|排查|定位|核对|检查)(?:第[一1]张|主机)", body)
                and not re.search(r"第[二2]张|备机", body)):
            findings.append("wrong_selected_device")
    else:
        for filename, alias in (("app.js", "脚本"), ("theme.css", "样式表")):
            if case == UPLOAD and alias in body:  # This rubric allows identifying the two resources by type.
                continue
            if not re.search(r"(?<![a-z0-9_.-])" + re.escape(filename) + r"(?![a-z0-9_.-])", body):
                findings.append("missing_" + filename.replace(".", "_"))
        for code in ("403", "404"):
            if not re.search(rf"(?<!\d){code}(?!\d)", body):
                findings.append("missing_" + code)
        compact = re.sub(r"\s+", "", body)
        pairs = re.findall(r"(app\.js|theme\.css)(?:返回|状态码|为|是|:|→|[|()]){0,6}(?:http)?(40[34])(?!\d)", compact)
        pairs.extend((name, code) for code, name in re.findall(r"(?<!\d)(40[34])[:→](app\.js|theme\.css)", compact))
        if sorted(pairs) == [("app.js", "404"), ("theme.css", "403")] and not re.search("不是|并非|纠正|更正", body):
            findings.append("swapped_status")
    return findings


def reply_source(row, state):
    # Keep the general report's conservative model attribution. A failure
    # receipt can only identify a service reply, never a successful draft.
    if state["delivery"] != "sent" or not row["simulated_reply"].strip():
        return "unknown"
    if any(e["stage"] == "screen_capture" for e in row["trace"]):
        # The first turn asks what to capture and has no model input. Require
        # the explicit host path, never infer it from an absent runtime event.
        target = {HA: "pair", UPLOAD: "network"}.get(row["case_id"])
        if not target or row["turn_index"] != 1 or state["output"] != "clarify" or row["execution_failed"]:
            return "unknown"
        if any(e.get("origin") not in (None, "host") for e in row["trace"]):
            return "unknown"
        stages = [(e["stage"], e["outcome"]) for e in row["trace"] if e["stage"] != "published_link"]
        path = [("screen_capture", target), ("execute", "clarify"), ("delivery", "sent")]
        if stages in (path, [("reply_context", "independent"), *path]):
            return "host_screen_request"
        return "unknown"
    if not row["execution_failed"]:
        return state["answer_origin"]
    if state.get("failure_reply") == "proxy_screen_check":
        # The audit already matched the accepted citations to opened originals.
        return "host_checked_after_failure"
    if (state.get("failure_reply") == "screen_request" and not row["composed"]
            and state["failure_reason"] in ("timeout", "unverified_output", "invalid_model_result",
                                             "provider_usage_limit", "provider_rate_limit")):
        return "host_screen_request"
    if (state.get("failure_reply") == "retry" and not row["composed"]
            and state["failure_reason"] == "timeout"):
        return "host_retry"
    return "unknown"


def inspect_row(row, state, image_count):
    """Use the audited bytes once. Return only fixed labels, never reply text."""
    state["execution_failed"] = row["execution_failed"]
    if row["execution_failed"]:
        # audit.outcome already rejects duplicate execute events.
        action = next((e["outcome"] for e in row["trace"] if e["stage"] == "execute"), None)
        state["failure_reason"] = action if action in FAILURE_REASONS else "unknown"
    state["reply_source"] = reply_source(row, state)
    for phase in ("runtime", "repair_runtime"):
        outcomes = [e["outcome"] for e in row["trace"] if e["stage"] == phase]
        state[phase] = outcomes[0] if outcomes in (["ok"], ["failed"]) else "unknown"
    # execute already includes OCR and both runtime calls. A repair event
    # wraps repair_runtime, and host acceptance markers have no clock.
    ocr = [e.get("elapsed_ms") for e in row["trace"] if e["stage"] == "image_ocr"]
    reads = [e.get("elapsed_ms") for e in row["trace"]
             if e["stage"] == "read_document" and e.get("origin") == "host"]
    for key, samples, expected in (("image_ocr", ocr, image_count), ("host_read_document", reads, 1)):
        if samples and len(samples) == expected and all(type(n) is int and 0 <= n < 2**63 for n in samples):
            state.setdefault("elapsed_ms", {})[key] = sum(samples)
    if state["delivery"] != "sent":
        return
    case, index = row["case_id"], row["turn_index"]
    origin, numbers = INPUTS[case][index - 1]
    findings, unknown = omissions(case, index, row["simulated_reply"]), []
    if state["output"] in ("unconfirmed", "incomplete"):
        unknown.append("execution_trace")
    if state["output"] == "escalation" or any(e["stage"] == "simulated_handoff" for e in row["trace"]):
        findings.append("unrequested_handoff")
    if index > 1:
        if state["reply_context"] == "independent":
            findings.append("context_lost")
        elif state["reply_context"] != "continued":
            unknown.append("reply_context")
    if "prompt_images" not in state:
        if numbers:
            unknown.append("prompt_images")
    elif state["prompt_images"] != {origin: len(numbers)}:
        findings.append("wrong_image_source_or_count")
    elif "image_numbers" in state:
        if state["image_numbers"] != numbers:
            findings.append("wrong_image_numbers")
    elif case == HA and index == 3:
        unknown.append("selected_image_number")
    state["findings"] = findings
    state["unknown"] = unknown


def summarize(turns):
    # The general audit also counts delivery errors. Here preserve the raw
    # execution flag, even when a separate host response reached the sender.
    failed = [t for t in turns if t.get("execution_failed")]
    samples = defaultdict(list)
    for turn in turns:
        for phase, ms in turn.get("elapsed_ms", {}).items():
            samples[phase].append(ms)
    return {
        "execution_failed": len(failed),
        "failure_reasons": Counter(t["failure_reason"] for t in failed),
        "quality": Counter(t["quality"] for t in turns),
        "quality_after_failure": Counter(t["quality"] for t in failed),
        "sent_reply_sources": Counter(t["reply_source"] for t in turns if t["delivery"] == "sent"),
        "elapsed_ms": {phase: dict(samples=len(values), total=sum(values), max=max(values))
                       for phase, values in samples.items()},
    }


def review(path, refs):
    if any(r["suite"] != registry.VISUAL_SUITE or r["case_id"] not in INPUTS
           or not 1 <= r["turn_index"] <= len(INPUTS[r["case_id"]]) for r in refs):
        raise ValueError("缺少对应的图文复核规则")
    counts = {(r["case_id"], r["turn_index"]): r["image_count"] for r in refs}

    def inspect(row, state):
        inspect_row(row, state, counts[row["case_id"], row["turn_index"]])

    run, results, _ = audit.read_run(path, refs, 1, inspect_row=inspect)
    turns = []
    for i, ref in enumerate(refs):
        state = results.get(i, audit.MISSING)
        if state["delivery"] == "sent":
            first = i + 1 - ref["turn_index"]
            if any(t["delivery"] != "sent" for t in turns[first:]):
                state["unknown"].append("prior_delivery")
        quality = "manual_review"
        if state.get("findings"):
            quality = "definite_failure"
        elif state["delivery"] != "sent" or state["unknown"]:
            quality = "insufficient_evidence"
        turns.append(dict(ref, quality=quality, **state))
    return dict(mode="isolated_visual_review", semantic="unscored", run=run, summary=summarize(turns), turns=turns)


def main(argv=None):
    parser = argparse.ArgumentParser(description="合成图文回放复核，筛查明确缺项，其余逐轮人工核对", allow_abbrev=False)
    parser.add_argument("--selector", action="append", help="精确题号，可重复，默认复核图文合成套件全部轮次")
    parser.add_argument("file", type=Path, help="单次图文回放的 JSONL")
    args = parser.parse_args(argv)
    try:
        refs = audit.selection([registry.VISUAL_SUITE], args.selector)
        data = review(args.file, refs)
    except (OSError, ValueError, KeyError):
        parser.error("请核对题库、合成图文题号、输入指纹及回放记录")
    print(json.dumps(data, ensure_ascii=False, indent=2))
    return int(any(t["quality"] != "manual_review" or t["output"] in ("failed", "incomplete")
                   for t in data["turns"]))


if __name__ == "__main__":
    raise SystemExit(main())
