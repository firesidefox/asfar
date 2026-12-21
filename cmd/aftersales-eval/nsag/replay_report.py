"""Offline execution audit of text and visual replays. No answer text, grading rules or scores."""

import argparse
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path
import re

import registered_cases as registry
from replay import SUITES, SUPPLEMENTAL


KEYS = ("suite", "case_id", "turn_id", "turn_index", "input_fingerprint")
FIELDS = {*KEYS, "snapshot", "simulated_reply", "composed", "execution_failed", "trace"}
MISSING = {"delivery": "missing", "output": "missing", "answer_origin": "unknown"}
REPLY_CONTEXTS = {"continued", "independent", "corrected"}
# Never copy an unrecognized event or free-form model error into the report.
PROBE_REJECTIONS = {"target_mismatch", "probe_change", "probe_neighbor", "probe_protocol", "probe_inference", "probe_capture", "probe_basis", "probe_origin"}
REJECTIONS = frozenset("""
    format private_or_invalid restricted_markup reserved unverified_claim unsupported_value
    management_access mode_mismatch build_inference passage_not_used missing_argument unsupported_block incomplete_plan
    command_inference command_scope listener_inference port_inference menu_order menu_route menu_inference menu_change unsafe_operation
    proxy_screen_incomplete
    response_body_inference handshake_inference login_scope client_scope absent_client reachability_inference deployment_stage diagnostic_incomplete
""".split()) | PROBE_REJECTIONS
MODEL_RESULTS = frozenset("""
    envelope answer_json answer_schema trailing_data thread_id missing_lists empty_answer answer_item
    answer_item_kind guidance_mixed_fields guidance_empty_text guidance_missing_evidence guidance_blank_evidence
    clarify_mixed_fields clarify_empty_field clarify_empty_question clarify_invalid_option clarify_invalid_image_version clarify_invalid_monitor
    fact_mixed_fields fact_missing_ref fact_invalid_outcome fact_invalid_result
    image_ref escalation invalid_network_panel screen_shape unknown
""".split())
REPAIR_ERRORS = {"invalid_result", "invalid_citations", "runtime_error", "timeout", "canceled"}
VALIDATION = {
    "handoff_check": {"missing_registration", "execution_failed", "decision_shape", "verification_refs",
                      "detail_text", "unsupported_claim", "verification_ref"},
    "deployment_scope": frozenset("""
        question other_tool mixed_evidence site original_scope topology console heartbeat interface
        section document missing_interface missing_rows uncited guidance_check
    """.split()),
    "model_result": MODEL_RESULTS,
    "repair_result": MODEL_RESULTS | {"unexpected_shape"},
    "verification": PROBE_REJECTIONS | set("""
        escalation_unavailable image_limit unknown_fact fact_mismatch manual_release manual_restricted manual_citation
        document_as_evidence fact_as_evidence unknown_evidence evidence_format empty_evidence unsupported_item
        duplicate_clarification clarification_options clarification_restricted clarification_citation
        unsupported_notice unapproved_image snapshot_not_current invalid_decision invalid_network_panel
    """.split()),
    "clarification": {"already_given", "instruction", "probe_progress", "unrelated_page", "source_claim",
                      "menu_inference", "incident_detail", "missing_image"},
    "guidance": REJECTIONS | {"repair_failed"},
    "repair": REJECTIONS | REPAIR_ERRORS,
    "access_verification": REJECTIONS,
    "client_login": REJECTIONS,
    "client_identity": REJECTIONS,
    "client_comparison": {"incomplete", "client_scope", "evidence", "procedure", "identifier", "length"},
    "client_login_scope": {"unknown_selection", "not_opened", "ambiguous", "selection_size", "mixed_context",
                           "product_scope", "publication_scope", "nonadjacent", "login_terms"},
    "management_procedure": {"unavailable", "ambiguous", "no_link", "incomplete"},
    "management_direction": {"unavailable"},
    "management_authentication": {"unavailable", "no_exact_row"},
    "access_planning": {"different_subject", "no_eligible_direction"},
    "structure_repair": REPAIR_ERRORS | {"no_eligible_passages", "skipped", "valid_structure"},
    "citation_repair": REPAIR_ERRORS | {"no_eligible_passages", "skipped", "valid_structure"},
    "repair_citations": {"missing", "duplicate", "out_of_order", "outside_selection"},
    "repair_id_form": {"zero", "padded", "out_of_range", "long_handle", "other"},
    "markup_check": {"version_comparison", "square_bracket", "angle_bracket"},
    "privacy_check": {"placeholder", "address", "url", "redaction", "citation", "receipt"},
    "claim_check": {"ha_term", "intended_use", "availability", "availability_question", "usage_phrase", "support", "question",
                    "support_title", "support_role", "support_question", "support_negative",
                    "compatibility", "compatibility_question", "compatibility_negative", "login", "version", "release"},
    "operation_check": {"service_state", "destructive", "force", "bypass", "command"},
    "management_check": {"already_given", "premature_promise", "tcp_mandate", "public_exposure",
                         "authentication_inference", "scope_missing", "certificate_change", "intranet_inference",
                         "unconfirmed_port", "unpublished_resource", "unrequested_proxy", "unrequested_change", "route_target"},
}


def selection(suites, ids):
    if not (suites or ids):
        raise ValueError("必须指定套件或题号")
    payload, _ = registry.inputs(registry.select(suites or (*SUPPLEMENTAL, registry.VISUAL_SUITE), ids))
    refs = []
    for row in map(json.loads, payload.splitlines()):
        # The frozen input fingerprint already binds the ordered image paths
        # and contents. Only their count belongs in the public report.
        ref = {k: row[k] for k in KEYS}
        if row["images"] or row["suite"] == registry.VISUAL_SUITE:
            ref["image_count"] = len(row["images"])
        refs.append(ref)
    return refs


def image_mode(snapshot):
    # Older OCR runs only recorded the helper digest. Absence of OCR events
    # does not prove a direct upload, nor does a mode prove model receipt.
    parts = snapshot.split("/")
    modes = [p for p in parts if p.startswith("images=")]
    helpers = [p for p in parts if p.startswith("ocr=")]
    if len(helpers) > 1 or (helpers and not re.fullmatch(r"ocr=[0-9a-f]{64}", helpers[0])):
        raise ValueError("无效 OCR 摘要")
    if modes == ["images=direct"] and not helpers:
        return "direct"
    if modes == ["images=ocr"] or (not modes and helpers):
        return "ocr"
    if modes:
        raise ValueError("图像模式冲突或无效")
    return "unknown"


def unique(pairs):
    row = dict(pairs)
    if len(row) != len(pairs):
        raise ValueError("重复字段")
    return row


ACCEPTANCE_STAGES = ("guidance", "repair", "version_check", "menu_check", "deployment_check", "probe_check", "diagnostic_check",
                     "access_verification", "access_intake", "client_login", "client_identity", "client_checklist",
                     "proxy_screen_check")
ORIGINAL_READS = {"read_document": "ok", "client_read": "ok", "deployment_rows": "matched",
                  "management_procedure": "matched", "management_direction": "matched", "management_authentication": "matched",
                  "management_listener": "matched"}
SKILLS = {
    sha256(f".agents/skills/{name}/SKILL.md".encode()).hexdigest()[:16]: name for name in (
        "nsag-client-support", "nsag-diagnostic-next-action", "nsag-management-surface-verification",
        "nsag-redmine", "nsag-upgrade-route", "nsag-version-capability-verification",
        "nsag-vulnerability-impact-assessment",
    )
}


def source_digests(event, limit=12):
    values = event.get("sources")
    if not isinstance(values, list) or len(values) > limit or any(
            not isinstance(v, str) or not re.fullmatch(r"[0-9a-f]{16}", v) for v in values):
        raise ValueError("无效来源摘要")
    return values


def reference_counts(events, activity=None):
    # Report observed reads only. A skill's path digest is never a passage ID.
    skills = set()
    failures = {stage: Counter() for stage in ("skill_read", "reference_read", "reference_path", "reference_search")}
    first_skill = first_search = None
    pages = searches = multi_term_searches = 0
    monitored = False
    for index, event in enumerate(events):
        stage, outcome = event["stage"], event["outcome"]
        if first_search is None and stage in ("retrieval", "client_search"):
            first_search = index
        if (stage, outcome) == ("skill_catalog", "available"):
            monitored = True
        elif stage == "reference_path":
            if outcome in ("missing", "preview", "fragment", "invalid_format", "unavailable", "line_too_long"):
                monitored = True
                failures[stage][outcome] += 1
        elif stage in ("skill_read", "reference_read", "reference_search"):
            monitored = True
            if stage == "reference_search":
                searches += outcome in ("ok", "terms")
                multi_term_searches += outcome == "terms"
                if outcome in ("invalid_path", "invalid_query", "empty", "unavailable"):
                    failures[stage][outcome] += 1
            elif outcome in ("invalid_start", "invalid_path", "empty", "unavailable"):
                failures[stage][outcome] += 1
            elif outcome in ("ok", "partial"):
                if stage == "skill_read":
                    digest, = source_digests(event, 1)
                    skills.add(digest)
                    if first_skill is None:
                        first_skill = index
                else:
                    pages += 1
    if monitored:
        summary = dict(skills_read=sorted(SKILLS[d] for d in skills if d in SKILLS),
                       unknown_skills=len(skills - SKILLS.keys()), pages_read=pages, searches=searches)
        if multi_term_searches:
            summary["multi_term_searches"] = multi_term_searches
        for stage, counts in failures.items():
            if counts:
                summary[stage.removesuffix("_read") + "_failures"] = dict(counts)
        # Events record completion order, not initiation or model intent.
        if first_skill is not None and first_search is not None:
            summary["first_skill"] = "before_search" if first_skill < first_search else "after_search"
        # A preloaded page can precede every model call. Compare only
        # successful MCP skill reads with MCP searches when origins are known.
        if activity and "skill_read" in activity["mcp"]:
            mcp = activity["mcp"]
            search = next((i for i, stage in enumerate(mcp) if stage in ("retrieval", "client_search")), None)
            if search is not None:
                summary["first_mcp_skill"] = "before_search" if mcp.index("skill_read") < search else "after_search"
        return summary


def knowledge_activity(events):
    # Per-origin completion order, never inferred from the catalog or timing.
    # Like first_skill, count search attempts but only successful skill reads.
    # An unavailable page or a client lead is not an opened original.
    order = {"host": [], "mcp": []}
    observed = False
    for event in events:
        stage, status = event["stage"], event["outcome"]
        if stage not in ("retrieval", "client_search", "skill_read") and stage not in ORIGINAL_READS:
            continue
        origin = event.get("origin")
        if origin not in ("host", "mcp"):
            return None  # Historical or mixed traces cannot establish attribution.
        observed = True
        if (stage in ("retrieval", "client_search") or
                (stage == "skill_read" and status in ("ok", "partial")) or ORIGINAL_READS.get(stage) == status):
            order[origin].append(stage)
    return order if observed else None


def mcp_knowledge(events):
    # The endpoint closes once. A catalog entry or host preload alone
    # cannot establish that no tool was called on an older run.
    markers = [i for i, e in enumerate(events) if e["stage"] == "mcp_dispatch"]
    if len(markers) != 1:
        return "unknown"
    end = markers[0]
    dispatch = events[end]["outcome"]
    if dispatch not in ("called", "idle"):
        return "unknown"
    result = "not_called" if dispatch == "idle" else "called_no_evidence"
    for i, e in enumerate(events):
        stage, status, origin = e["stage"], e["outcome"], e.get("origin")
        if origin == "mcp" and (dispatch == "idle" or i > end):
            return "unknown"
        if stage not in ("retrieval", "read_document", "client_read"):
            continue
        if origin not in ("mcp", "host"):
            return "unknown"
        hit = status == "ok" or (stage == "retrieval" and status == "partial")
        if origin == "mcp" and hit and "sources" in e and source_digests(e):
            result = "evidence"
    return result


def skill_activity(events, activity, diagnostic_lookup):
    # Count calls, including unsuccessful attempts. A partial page followed
    # by the last page is two calls, but remains one entry in skills_read.
    catalog = any(e["stage"] == "skill_catalog" and e["outcome"] == "available" for e in events)
    reads = [e for e in events if e["stage"] == "skill_read"]
    if not activity:
        return {"catalog_available": True} if catalog and not reads else None
    if not catalog and not reads:
        return None
    calls = [e["outcome"] for e in reads if e["origin"] == "mcp"]
    summary = dict(catalog_available=catalog, host_reads=sum(s in ORIGINAL_READS for s in activity["host"]),
                   mcp_attempts=len(calls), mcp_ok=calls.count("ok"), mcp_partial=calls.count("partial"))
    # Host reads inside a later tool call cannot prove a preload.
    if diagnostic_lookup == "matched":
        for event in events:
            if event["stage"] == "diagnostic_lookup":
                break
            if (event["stage"], event["outcome"], event.get("origin")) == ("read_document", "ok", "host"):
                summary["diagnostic_preload"] = True
                break
    return summary


def citation_counts(events, accepted_by, activity):
    # A digest can occur in both a search excerpt and the original page.
    # Count only observed matches. Older traces lack the selection entirely.
    groups = {stage: set() for stage in ("retrieval", *ORIGINAL_READS, *ACCEPTANCE_STAGES)}
    by_origin = {(origin, kind): set() for origin in activity or () for kind in ("search", "read")}
    selected = set()
    later_pages = {origin: set() for origin in ("mcp", "host")}
    opened_later = {origin: set() for origin in later_pages}
    for event in events:
        stage = event["stage"]
        origin = event.get("origin")
        if stage == "client_match" and event["outcome"] == "later_page" and origin in later_pages:
            later_pages[origin].update(source_digests(event, 8))
            continue
        if stage == "repair_passages" and event["outcome"] == "selected":
            selected.update(source_digests(event, 6))
            continue
        if stage not in groups or "sources" not in event:
            continue
        if stage in ORIGINAL_READS and event["outcome"] != ORIGINAL_READS[stage]:
            continue
        if stage == "retrieval" and event["outcome"] not in ("ok", "partial"):
            continue
        sources = source_digests(event)
        if stage == "client_read" and origin in later_pages:
            opened_later[origin].update(later_pages[origin].intersection(sources))
        groups[stage].update(sources)
        if by_origin and (stage == "retrieval" or stage in ORIGINAL_READS):
            kind = "search" if stage == "retrieval" else "read"
            by_origin[event["origin"], kind].update(sources)
    # A reconstructed candidate is checked by guidance too. Its citations
    # belong to the new candidate, not the discarded model response.
    rebuilt = any(e["stage"] in ("structure_repair", "citation_repair") and
                  e["outcome"] == "valid_structure" for e in events)
    candidate = "rebuilt" if rebuilt else "draft"
    draft = groups["guidance"]
    counts = {candidate: len(draft)} if draft else {}
    final = groups.get(accepted_by)
    for origin, key in (("mcp", "client_later_page"), ("host", "host_client_later_page")):
        if later_pages[origin]:
            opened = opened_later[origin]
            counts[key] = dict(shown=len(later_pages[origin]), opened=len(opened),
                               accepted=len(opened.intersection(final or ())))
    if selected:
        counts["selected"] = len(selected)
        if final:
            counts["in_selection"] = len(selected & final)
    for stage, key in (("deployment_rows", "deployment"), ("management_procedure", "management_procedure"),
                       ("management_direction", "management_direction"), ("management_authentication", "management_authentication"),
                       ("management_listener", "management_listener")):
        shown = groups[stage]
        if shown:
            counts[key] = {"shown": len(shown), candidate: len(shown & draft)}
            if selected and stage in ("management_direction", "management_authentication"):
                counts[key]["selected"] = len(shown & selected)
            if final:
                counts[key]["accepted"] = len(shown & final)
    if final:
        # A scoped procedure or highlighted row may also appear in a page.
        originals = set().union(*(groups[stage] for stage in ORIGINAL_READS))
        client = groups["client_read"]
        counts.update(accepted=len(final), in_search=len(final & groups["retrieval"]),
                      in_read=len(final & originals))
        # The same passage may be present in both origins. Counts overlap.
        for (origin, kind), shown in by_origin.items():
            counts[f"in_{origin}_{kind}"] = len(final & shown)
        if client:
            counts["in_client_read"] = len(final & client)
        if accepted_by != "guidance" and draft:
            counts["dropped"] = len(draft - final)
    return counts


def fallback_evidence(events):
    # Navigation leads, an unavailable read or the absence of a digest
    # do not prove that a passage was read or that knowledge is missing.
    stage = "unconfirmed"
    for event in events:
        if event["stage"] == "guidance" and event["outcome"] == "fallback":
            break
        size = event.get("evidence", 0)
        if not event.get("sources") and not (type(size) is int and size > 0):
            continue
        if ORIGINAL_READS.get(event["stage"]) == event["outcome"]:
            return "after_read"
        if event["stage"] == "retrieval" and event["outcome"] in ("ok", "partial"):
            stage = "after_search"
    return stage


READ_STATES = {"not_read", "read", "unverified", "forbidden", "unavailable"}
CHECKS = {
    "image_ocr": {"read", "unreadable"},
    "image_input": {"direct"},
    "image_version": {"pending", "confirmed", "corrected", "ignored"},
    "screen_capture": {"pair", "network"},
    "probe_source": {"opened_overlap"},
    "client_login_source": {"opened_overlap"},
    "handoff_proposal": {"offered"},
    "simulated_handoff": {"registered", "notified", "existing_open", "existing_resolved", "existing_cancelled",
                          "blocked", "cancelled", "unconfirmed"},
    "source_tool": {"none", "release", "repository", "client", "module"},
    "source": {"matched", "no_match", "missing_snapshot", "no_source_files", "unavailable"},
    "source_reply": {"locations", "status"},
    "issue_lookup": {"no_match", "unavailable"},
    "issue_index": {"matched", "no_match", "unavailable"},
    "issue_status": {"index_only", "read", "forbidden", "unavailable", "withdrawn"},
    "issue_body": READ_STATES,
    "issue_attachment": READ_STATES,
    "issue_reply": {"notice"},
}


def answer_origin(events, stages, result):
    # The same guidance validator checks both first drafts and rebuilt results.
    # Require the runtime outcomes in order. Legacy traces may omit these.
    accepted = result.get("accepted_by")
    if result["delivery"] != "sent" or any(k == "failure_reply" for k, _ in stages):
        return "unknown"
    if result["output"] == "fallback":
        return "host_fallback"
    if not accepted:
        return "unknown"
    chain = [(k, v) for k, v in stages if k in (
        "runtime", "repair_runtime", "structure_repair", "citation_repair", "repair", "answer_path",
        "repair_result", "repair_citations",
    ) or (k, v) == (accepted, "accepted")]
    rejected = any(k in ("model_result", "verification", "repair_passages") or
                   k == "guidance" and v != "accepted" for k, v in stages)
    if accepted not in ("guidance", "repair"):
        # Missing runtime telemetry alone never establishes a direct check.
        if (not rejected and chain == [(accepted, "accepted"), ("answer_path", "host_direct")]
                and not any(e["stage"] == "mcp_dispatch" or e.get("origin") == "mcp" for e in events)):
            if accepted in ("deployment_check", "access_intake") and not checked_plan_originals(events, accepted):
                return "unknown"
            return "host_direct"
        if ([v for k, v in chain if k == "runtime"] == ["ok"]
                and not any(k == "answer_path" for k, _ in chain)
                and chain[-1] == (accepted, "accepted")):
            return "host_checked"
        return "unknown"
    if not rejected and chain == [("runtime", "ok"), ("guidance", "accepted")]:
        return "model_first"
    if chain == [("runtime", "ok"), ("repair_runtime", "ok"), ("repair", "accepted")]:
        return "model_repair"
    if (len(chain) == 4 and chain[0] in (("runtime", "ok"), ("runtime", "failed"))
            and chain[1] == ("repair_runtime", "ok")
            and chain[2] in (("structure_repair", "valid_structure"), ("citation_repair", "valid_structure"))
            and chain[3] == ("guidance", "accepted")):
        return "model_repair"
    return "unknown"


def checked_plan_originals(events, accepted):
    # Deployment can span multiple pages. A management comparison can also
    # use a separately opened authentication row, never that row alone.
    pages, auth = set(), set()
    for event in events:
        pair = event["stage"], event["outcome"]
        if pair == (accepted, "accepted"):
            cited = source_digests(event) if "sources" in event else []
            selected = set(cited)
            return len(cited) == len(selected) and bool(selected & pages) and selected <= pages | auth
        if event.get("origin") != "host" or "sources" not in event:
            continue
        if pair == ("read_document", "ok"):
            pages.update(source_digests(event))
        elif accepted == "access_intake" and pair == ("management_authentication", "matched"):
            auth.update(source_digests(event))
    return False


def checked_diagnostic_originals(events, check="diagnostic_check"):
    """Match the selected originals against the host's read in this turn."""
    reads = []
    proxy = check == "proxy_screen_check"
    matched = False
    for event in events:
        if (event["stage"], event["outcome"], event.get("origin")) == ("read_document", "ok", "host"):
            reads.append(source_digests(event) if "sources" in event else [])
        if proxy and event["stage"] == "proxy_screen_lookup":
            if matched or not reads or event["outcome"] != "matched":
                return False
            matched = True
        if (event["stage"], event["outcome"]) == (check, "accepted"):
            pair = source_digests(event) if "sources" in event else []
            if proxy:
                return matched and len(pair) in (2, 3) and len(pair) == len(set(pair)) and reads == [pair]
            return len(pair) == len(set(pair)) == 2 and reads == [pair]
    return False


def outcome(row):
    events = row["trace"]
    if not isinstance(events, list) or any(not isinstance(e, dict) or
            not isinstance(e.get("stage"), str) or not isinstance(e.get("outcome"), str) for e in events):
        raise ValueError("无效诊断记录")
    if len({e.get("turn") for e in events}) > 1:
        raise ValueError("混入其他轮次")
    stages = [(e["stage"], e["outcome"]) for e in events]
    # An optional manifest annotates only the simulated message that
    # reached the sender, never a link in a draft or a search result.
    links = [e for e in events if e["stage"] == "published_link"]
    if links:
        if (len(links) != 1 or len(events) < 3 or events[-2] is not links[0]
                or stages[-3][0] != "execute" or stages[-1] != ("delivery", "sent")):
            raise ValueError("资料入口标记与模拟投递不匹配")
        _, link = stages.pop(-2)
        sources = links[0].get("sources", [])
        if link == "attached":
            if (not row["composed"]
                    or not isinstance(sources, list) or len(sources) != 1
                    or not isinstance(sources[0], str) or not re.fullmatch(r"[0-9a-f]{16}", sources[0])):
                raise ValueError("资料入口缺少成文记录或摘要")
        elif link != "absent" or sources != []:
            raise ValueError("无效资料入口状态")
    execute = [v for k, v in stages if k == "execute"]
    delivery = [v for k, v in stages if k == "delivery"]
    if (len(execute) > 1 or len(delivery) > 1 or (delivery and stages[-1][0] != "delivery")
            or (execute and stages[-1 - len(delivery)][0] != "execute")):
        raise ValueError("重复或乱序的执行记录或回执")
    receipt = delivery[0] if delivery else "missing"
    if receipt not in ("sent", "unknown", "missing"):
        receipt = "failed"
    result = {"delivery": receipt}
    # Overlapping clocks. An omitted stage is not a zero-length call.
    elapsed = {}
    for phase in ("runtime", "repair_runtime", "execute"):
        values = [e.get("elapsed_ms") for e in events if e["stage"] == phase]
        if len(values) == 1 and type(values[0]) is int and 0 <= values[0] < 2**63:
            elapsed[phase] = values[0]
    if elapsed:
        result["elapsed_ms"] = elapsed
    if row["turn_index"] > 1:
        # A verified quote identifies a reply, not whether it was used.
        context = [v for k, v in stages if k == "reply_context"]
        result["reply_context"] = "unknown"
        if len(context) == 1 and context[0] in REPLY_CONTEXTS:
            result["reply_context"] = context[0]
        elif not context and [v for k, v in stages if k == "quote_context"] == ["verified"]:
            result["reply_context"] = "quoted"
    for stage in ("deployment_lookup", "interface_lookup", "probe_network_lookup", "probe_capture_lookup",
                  "diagnostic_lookup", "proxy_screen_lookup", "pair_screen_lookup"):
        lookups = [v for k, v in stages if k == stage]
        if len(lookups) == 1 and lookups[0] in ("matched", "unavailable", "ambiguous", "no_exact_row"):
            result[stage] = lookups[0]
    if links:
        result["published_link"] = link
    accepted = [k for k, v in stages if k in ACCEPTANCE_STAGES and v == "accepted"]
    if accepted == ["proxy_screen_check"] and not checked_diagnostic_originals(events, "proxy_screen_check"):
        accepted = []
    fallback = ("guidance", "fallback") in stages
    action = execute[0] if execute else ""
    if row["execution_failed"] or (action and action not in ("composed", "recorded", "clarify", "escalation")):
        result["output"] = "failed"
        replies = [v for k, v in stages if k == "failure_reply"]
        if len(replies) == 1 and replies[0] in ("active_node", "menu_version", "access", "packet", "screen_request", "probe_check", "retry", "handoff", "provider"):
            result["failure_reply"] = replies[0]
        elif (replies == ["diagnostic_check"] and action == "invalid_model_result" and row["composed"]
              and ("structure_repair", "timeout") in stages and accepted == ["diagnostic_check"]):
            result["failure_reply"] = "diagnostic_check"
        if action in ("provider_auth", "provider_rate_limit", "provider_unavailable", "provider_usage_limit"):
            result["provider_failure"] = action
        if action in ("provider_unavailable", "provider_usage_limit"):
            if (replies == ["issue_reply"] and row["execution_failed"] and not row["composed"]
                    and receipt == "sent" and row["simulated_reply"].strip() and not fallback and not accepted
                    and stages.count(("issue_reply", "notice")) == 1):
                marker = stages.index(("issue_reply", "notice"))
                looked_up = any(k in ("issue_index", "issue_lookup", "issue_status")
                                and v in CHECKS[k] and v != "withdrawn" for k, v in stages[:marker])
                if (looked_up and ("issue_status", "withdrawn") not in stages
                        and marker < stages.index(("failure_reply", "issue_reply"))):
                    result["failure_reply"] = "issue_reply"
        # Attribute an independently checked reply, never a model success.
        if (row["execution_failed"] and row["composed"] and receipt == "sent" and row["simulated_reply"].strip()
                and not fallback and len(replies) == 1 and replies == accepted
                and stages.index((replies[0], "accepted")) < stages.index(("failure_reply", replies[0]))):
            check = replies[0]
            if (check == "proxy_screen_check" and action in ("invalid_model_result", "unverified_output", "timeout")
                    or action in ("provider_unavailable", "provider_usage_limit")
                    and (check in ("deployment_check", "access_intake", "proxy_screen_check")
                         or check == "diagnostic_check" and checked_diagnostic_originals(events))):
                result["failure_reply"] = check
    elif not action or not row["simulated_reply"].strip() or row["composed"] != (action == "composed"):
        result["output"] = "incomplete"
    elif action == "recorded" and ("product_scope", "redirect") in stages and not fallback and not accepted:
        result["output"] = "redirect"
    elif (action == "recorded" and not fallback and not accepted
          and ("deployment_review", "site_confirmation") in stages
          and (("reply_context", "continued") in stages or ("quote_context", "verified") in stages)):
        result["output"] = "site_confirmation"
    elif row["composed"]:
        # Repeating a prior answer can carry its Composed flag without a new acceptance.
        result["output"] = "unconfirmed"
        if len(accepted) == 1 and not fallback:
            result.update(output="composed", accepted_by=accepted[0])
    else:
        result["output"] = "fallback" if fallback else action
    # Only the deployment checklist can retain a manual link on failure.
    if (result.get("published_link") == "attached" and (row["execution_failed"] or action != "composed")
            and result.get("failure_reply") != "deployment_check"):
        raise ValueError("资料入口缺少成文记录或摘要")
    handoff = [v for k, v in stages if k == "simulated_handoff"]
    if "notified" in handoff and (handoff.count("notified") != 1 or handoff[-1] != "notified"
            or "registered" not in handoff or result["output"] != "escalation" or receipt != "sent"):
        raise ValueError("模拟转研通知与登记、执行结果或回执不一致")
    # A host decision can succeed after the provider failed. Never infer
    # this from the reply or attribute the successful delivery to the model.
    direct = [e for e in events if e["stage"] == "direct_handoff"]
    if (len(direct) == 1 and direct[0].get("origin") == "host"
            and direct[0]["outcome"] in ("provider_usage_limit", "provider_unavailable")
            and [v for k, v in stages if k == "runtime"] == ["failed"]
            and stages.index(("runtime", "failed")) < events.index(direct[0])):
        result["provider_failure"] = direct[0]["outcome"]
        if (result["output"] == "escalation" and handoff == ["registered", "notified"]
                and events.index(direct[0]) < stages.index(("simulated_handoff", "registered"))):
            result["direct_handoff"] = "host"
    if result["output"] == "fallback":
        result["fallback_evidence"] = fallback_evidence(events)
    checks = [f"{k}/{v}" for k, v in stages if v in VALIDATION.get(k, ())]
    if checks:
        result["validation"] = checks
    activity = knowledge_activity(events)
    result["knowledge_activity"] = activity or "unknown"
    result["mcp_knowledge"] = mcp_knowledge(events)
    references = reference_counts(events, activity)
    if references:
        result["references"] = references
        skills = skill_activity(events, activity, result.get("diagnostic_lookup"))
        if skills:
            result["skill_activity"] = skills
    # Tool discovery, read attempts and a rendered notice are distinct.
    # Count retries, not unique tickets. Missing historical data is unknown.
    checks = {}
    for stage, status in stages:
        if stage in CHECKS and status in CHECKS[stage]:
            checks.setdefault(stage, Counter())[status] += 1
    if checks:
        result["checks"] = checks
    if any(k in ("client_search", "client_read") for k, _ in stages):
        result["client"] = dict(
            searches=sum(k == "client_search" and v in ("guidance_found", "leads_only") for k, v in stages),
            reference_pages=stages.count(("client_read", "reference_only")),
            guidance_pages=stages.count(("client_read", "ok")),
        )
    citations = citation_counts(events, result.get("accepted_by"), activity)
    if citations:
        result["citations"] = citations
    result["answer_origin"] = answer_origin(events, stages, result)
    return result


def handoff_chain(row, result, prior):
    """Check the private receipt digest against the displayed event. Never publish either."""
    events = [e for e in row["trace"] if e["stage"] == "simulated_handoff"]
    if not events:
        return None
    result["handoff_chain"] = "unconfirmed"
    first = row["turn_index"] == 1
    expected = ["registered", "notified"] if first else ["existing_open"]
    if (result["delivery"] != "sent" or result["output"] != ("escalation" if first else "recorded")
            or [e["outcome"] for e in events] != expected):
        return None
    numbers = re.findall(r"\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b", row["simulated_reply"])
    if len(numbers) != 1:
        return None
    label = "关联记录　" + numbers[0] if first else f"〔{numbers[0]}〕"
    if label not in row["simulated_reply"]:
        return None
    digest = sha256(("nsag-handoff:" + numbers[0]).encode()).hexdigest()[:16]
    if events[-1].get("sources") != [digest] or (not first and digest != prior):
        return None
    result["handoff_chain"] = "single_notification" if first else "same_event"
    return digest


def visual_input(row, refs, index, result, available):
    mode = image_mode(row["snapshot"])
    events = row["trace"]
    direct = [e for e in events if e["stage"] == "image_input" and e["outcome"] == "direct"]
    decoded = [e["outcome"] for e in events if e["stage"] == "image_ocr"]
    ref = refs[index]
    if ((mode == "direct" and decoded) or (mode == "ocr" and direct)
            or len(decoded) > ref["image_count"]):
        raise ValueError
    if decoded:
        available[index] = decoded.count("read")
    inputs = [e for e in events if e["stage"] == "replay_images"]
    if not inputs:  # Older snapshots and turns handled without a runtime call.
        return mode
    event, = inputs
    origin, count = event["outcome"], event.get("image_count", 0)
    if type(count) is not int or not 0 <= count <= 4:
        raise ValueError
    # Missing earlier turns remain unknown. Never use another case's images
    # or count a known OCR failure as readable on a later turn.
    first = index + 1 - ref["turn_index"]
    limits = {"current": available[index], "previous": max(available[first:index], default=0)}
    if origin == "none":
        if count:
            raise ValueError
    elif origin not in limits or not 1 <= count <= limits[origin]:
        raise ValueError
    if "image_numbers" in event:
        # A failed decode can leave only image 2. Bound the ordinal against
        # the uploaded set, separately from the count of usable images.
        numbers = event["image_numbers"]
        candidates = refs[first:index] if origin == "previous" else [ref]
        last = max((r["image_count"] for r in candidates), default=0)
        if (not isinstance(numbers, list) or len(numbers) != count
                or any(type(n) is not int or not 1 <= n <= last for n in numbers)
                or numbers != sorted(set(numbers))):
            raise ValueError
        result["image_numbers"] = numbers
    if mode == "direct":
        sizes = [e.get("image_count") for e in direct]
        if any(type(n) is not int for n in sizes) or sizes != ([count] if count else []):
            raise ValueError
    result["prompt_images"] = {origin: count}
    return mode


def read_run(path, refs, number, *, inspect_row=None):
    try:
        raw = path.read_bytes()
    except OSError:
        raise ValueError(f"第 {number} 份文件不可读") from None
    positions = {tuple(ref[k] for k in KEYS): i for i, ref in enumerate(refs)}
    available = [ref.get("image_count", 0) for ref in refs]
    results, replies, snapshot, previous = {}, {}, None, -1
    mode = prior = None
    for n, line in enumerate(raw.splitlines(), 1):
        try:
            row = json.loads(line, object_pairs_hook=unique)
            if (not isinstance(row, dict) or row.keys() != FIELDS or type(row["turn_index"]) is not int
                    or type(row["composed"]) is not bool or type(row["execution_failed"]) is not bool
                    or not isinstance(row["snapshot"], str) or not row["snapshot"].strip()
                    or not isinstance(row["simulated_reply"], str)):
                raise ValueError
            i = positions[tuple(row[k] for k in KEYS)]
            if i <= previous or snapshot not in (None, row["snapshot"]):
                raise ValueError
            if (i != previous + 1 or previous < 0 or row["turn_index"] != refs[previous]["turn_index"] + 1
                    or any(row[k] != refs[previous][k] for k in ("suite", "case_id"))):
                prior = None
            previous, snapshot = i, row["snapshot"]
            results[i] = outcome(row)
            prior = handoff_chain(row, results[i], prior)
            if "image_count" in refs[i]:
                mode = visual_input(row, refs, i, results[i], available)
            if inspect_row is not None:
                inspect_row(row, results[i])
            if row["simulated_reply"].strip():
                replies[i] = sha256(row["simulated_reply"].encode()).digest()
        except (KeyError, TypeError, ValueError, RecursionError):
            raise ValueError(f"第 {number} 份文件第 {n} 行不匹配，请核对题号、轮次、指纹、快照和记录格式") from None
    counts, origins = {}, {}
    for i, ref in enumerate(refs):
        c = counts.setdefault(ref["suite"], Counter(total=0, sent=0, composed=0, fallback=0, failed=0, missing=0))
        status = results.get(i, MISSING)
        origins.setdefault(ref["suite"], Counter())[status["answer_origin"]] += 1
        c["total"] += 1
        c["sent"] += status["delivery"] == "sent"
        c[status["output"]] += 1
        if "fallback_evidence" in status:
            c["fallback_" + status["fallback_evidence"]] += 1
        if status["delivery"] == "failed" and status["output"] != "failed":
            c["failed"] += 1
    evidence = dict(run=number, file_sha256=sha256(raw).hexdigest(),
                    snapshot_sha256=sha256(snapshot.encode()).hexdigest() if snapshot else None,
                    counts=counts, answer_origins=origins)
    if mode:
        evidence["image_mode"] = mode
    return evidence, results, replies


def composition_changes(states):
    # A missing round or unknown receipt breaks the comparison. Do not
    # infer a regression from a clarification, redirect or reused answer.
    changes = []
    previous = None
    for n, state in enumerate(states, 1):
        current = None
        if state["output"] in ("composed", "fallback", "failed"):
            if state["delivery"] == "sent":
                current = state["output"]
            elif state["delivery"] == "failed":
                current = "delivery_failed"
        if previous and current and previous != current and "composed" in (previous, current):
            changes.append(dict(before_run=n - 1, after_run=n, before=previous, after=current))
        previous = current
    return changes


def context_comparisons(states):
    # Compare the observed decision independently of delivery and composition.
    # Identical modes do not establish identical prior answers or facts.
    comparisons = []
    for n, (a, b) in enumerate(zip(states, states[1:]), 1):
        if "reply_context" not in a or "reply_context" not in b:
            continue
        before, after = a["reply_context"], b["reply_context"]
        comparison = "unknown"
        if before in REPLY_CONTEXTS and after in REPLY_CONTEXTS:
            comparison = "same" if before == after else "different"
        comparisons.append(dict(before_run=n, after_run=n + 1, before=before, after=after, comparison=comparison))
    return comparisons


def report(refs, files):
    records = [read_run(path, refs, n) for n, path in enumerate(files, 1)]
    runs = [run for run, _, _ in records]
    snapshots = {r["snapshot_sha256"] for r in runs if r["snapshot_sha256"]}
    turns = []
    for i, ref in enumerate(refs):
        states = [result.get(i, MISSING) for _, result, _ in records]
        variants = {replies[i] for _, _, replies in records if i in replies}
        statuses = {(s["delivery"], s["output"], s["answer_origin"], s.get("accepted_by"), s.get("handoff_chain"),
                     s.get("direct_handoff"), s.get("provider_failure")) for s in states}
        turns.append(dict(ref, runs=states, status_changed=len(statuses) > 1,
                          composition_changes=composition_changes(states), reply_variants=len(variants)))
        if ref["turn_index"] > 1:
            turns[-1]["context_comparisons"] = context_comparisons(states)
    return dict(mode="isolated_replay", semantic="unscored", runs=runs, turns=turns,
                snapshot_changed=len(snapshots) > 1)


def main(argv=None):
    parser = argparse.ArgumentParser(description="离线核对回放的模拟投递与成文证据，不判分")
    parser.add_argument("--suite", choices=(*SUITES, registry.VISUAL_SUITE), action="append")
    parser.add_argument("--selector", action="append", help="精确题号，可重复，基线需指定 --suite baseline")
    parser.add_argument("files", type=Path, nargs="+", help="按执行顺序提供一份或多份回放 JSONL")
    args = parser.parse_args(argv)
    try:
        refs = selection(args.suite, args.selector)
    except (OSError, ValueError, KeyError):
        parser.error("请核对原题库、补充套件和题号选择")
    try:
        result = report(refs, args.files)
    except ValueError as exc:
        parser.error(str(exc))
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return int(any(s["delivery"] != "sent" or s["output"] in ("incomplete", "failed", "missing")
                   for turn in result["turns"] for s in turn["runs"]))


if __name__ == "__main__":
    raise SystemExit(main())
