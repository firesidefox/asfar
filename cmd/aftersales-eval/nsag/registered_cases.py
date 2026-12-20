"""Offline NSAG case registry. Set PYTHONPATH to the frozen backend/eval_tools."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re

import eval_cases


LOCAL = Path(__file__).resolve().parent
VISUAL_SUITE = "synthetic-visual-regression"
# d590f6ba643f4706e9931c4095986fe763c6aa5d. Includes ordered input and judge
# fingerprints, not just counts. A baseline change needs an explicit review.
BASELINE = "56279e8b714d3f8e029536bd5c994d89f60dc475f44580cee98403fb9d60c9b2"
RULER = re.compile(r"(?im)^\s*(?:expected|judge_context|checks|execution_checks|skill_checks|criterion_id)\s*[:：]")


def validate_local_case(name, case, baseline_images):
    case_id, turns = case["id"], case["turns"]
    visual = name == VISUAL_SUITE
    synthetic = visual or name == "synthetic-regression"
    if synthetic != (case["source"] == "合成回归") or synthetic != case_id.startswith("SYN-"):
        raise ValueError(f"合成回归来源与套件不一致 {case_id}")
    if visual != bool(re.fullmatch(r"SYN-[0-9]{8}-VISUAL-[A-Z0-9-]+-[0-9]{3}", case_id)):
        raise ValueError(f"图文回归题号与套件不一致 {case_id}")
    images = [t["images"] for t in turns if t.get("images")]
    if visual != bool(images) or visual and len(turns) < 2:
        raise ValueError(f"图文回归需多轮且至少一轮含图，文字套件不能含图 {case_id}")
    if any(len(group) > 4 or not baseline_images.issuperset(group) for group in images):
        raise ValueError(f"每轮最多复用四张在用基线图片 {case_id}")
    # The upstream YAML validator requires non-empty text. Decode this
    # local fixture marker before fingerprinting, export or judging.
    if visual:
        for turn in turns:
            if turn["user"] == "[仅发送图片]":
                if not turn.get("images"):
                    raise ValueError(f"纯图片轮次缺少图片 {case_id}")
                turn["user"] = ""


def registered_suites():
    """Validate both registries before applying any selection."""
    suites, baseline, seen = {}, [], set()
    baseline_images = set()
    with eval_cases.read_scope():
        for root in (eval_cases.EVAL_DIR, LOCAL):
            for suite in eval_cases.read_yaml(root / "suites.yaml")["suites"]:
                if suite["tier"] == "aggregate" or suite["id"] == "archived-frozen":
                    continue
                name = suite["id"]
                path = (root / suite["path"]).resolve()
                if not name or name in suites or name == "baseline" or not path.is_relative_to(root):
                    raise ValueError(f"无效套件 {name}")
                suites[name] = eval_cases.load_cases(path)
                for case in suites[name]:
                    if case["id"] in seen:
                        raise ValueError(f"重复题号 {case['id']}")
                    if root == LOCAL:
                        validate_local_case(name, case, baseline_images)
                    seen.add(case["id"])
                    turns = case["turns"]
                    if len({t["id"] for t in turns}) != len(turns):
                        raise ValueError(f"重复轮次 {case['id']}")
                    if any(RULER.search(t["user"]) for t in turns):
                        raise ValueError(f"提问中疑似混入评分字段 {case['id']}")
                if root == eval_cases.EVAL_DIR:
                    baseline_images.update(image for c in suites[name] for t in c["turns"] for image in t.get("images", []))
                    baseline.extend([name, t["case_id"], t["turn_id"], t["turn_index"],
                                     t["input_fingerprint"], t["evaluation_fingerprint"]]
                                    for t in eval_cases.iter_turns(suites[name]))
    data = json.dumps(baseline, ensure_ascii=False, separators=(",", ":")).encode()
    if hashlib.sha256(data).hexdigest() != BASELINE:
        raise ValueError("冻结基线发生变化，请核对题库提交、图片、轮次与评分规则")
    return suites, {row[0] for row in baseline}


def registered_cases():
    """Keep the full normalized cases for the separate judge process."""
    suites, _ = registered_suites()
    return [case for cases in suites.values() for case in cases]


def select(names, ids):
    suites, baseline = registered_suites()
    selected = set(names or suites)
    if "baseline" in selected:
        selected.remove("baseline")
        selected.update(baseline)
    if selected - suites.keys():
        raise ValueError("未找到指定套件")
    wanted = set(ids or [])
    rows = [(name, case) for name, cases in suites.items() if name in selected
            for case in cases if not wanted or case["id"] in wanted]
    if not rows or wanted - {case["id"] for _, case in rows}:
        raise ValueError("指定题号不在所选套件中")
    return rows


def counts(cases):
    turns = [t for case in cases for t in case["turns"]]
    return f"{len(cases)} 题，{len(turns)} 轮，{sum(len(t.get('images', [])) for t in turns)} 张图片"


def inputs(rows):
    """Project the model inputs explicitly. iter_turns also contains judge-only keys."""
    payload, images = [], {}
    for suite, case in rows:
        for turn in eval_cases.iter_turns([case]):
            row = {key: turn[key] for key in ("case_id", "turn_id", "turn_index", "user", "input_fingerprint")}
            row.update(suite=suite, images=[])
            for path in eval_cases.resolve_turn_image_paths(turn.get("images")):
                if not path.is_relative_to(eval_cases.EVAL_DIR):
                    raise ValueError("图片超出题库目录")
                body = path.read_bytes()
                digest = hashlib.sha256(body).hexdigest()
                row["images"].append(digest)
                images[digest] = body
            payload.append(json.dumps(row, ensure_ascii=False) + "\n")
    return "".join(payload).encode(), images


def write_private(path, data):
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb") as out:
        out.write(data)


def bundle(rows, path, verify):
    payload, images = inputs(rows)
    assets = path.with_name(path.name + ".assets")
    if verify:
        if path.is_symlink() or path.read_bytes() != payload:
            raise ValueError("输入内容、字段或轮次与所选原题不符")
        if assets.is_symlink() or (assets.exists() and {p.name for p in assets.iterdir()} != set(images)):
            raise ValueError("图片清单与原题不符")
        for name, body in images.items():
            file = assets / name
            if file.is_symlink() or file.read_bytes() != body:
                raise ValueError("图片内容与原题不符")
        return
    if path.exists() or assets.exists():
        raise ValueError("导出路径已存在，请使用新文件名")
    if images:
        assets.mkdir(mode=0o700)
        for name, body in images.items():
            write_private(assets / name, body)
    write_private(path, payload)


def main(argv=None):
    parser = argparse.ArgumentParser(description="离线校验 NSAG 题库并清点所选套件")
    parser.add_argument("--suite", action="append", help="套件 ID 或 baseline，可重复")
    parser.add_argument("--selector", action="append", help="精确题号，可重复")
    actions = parser.add_mutually_exclusive_group()
    actions.add_argument("--export", type=Path, help="生成仅含答题输入的 JSONL 和图片目录")
    actions.add_argument("--verify", type=Path, help="逐字节校验上次导出的题目、顺序和图片")
    actions.add_argument("--list", action="store_true", help="列出所选题号及轮数")
    args = parser.parse_args(argv)
    try:
        rows = select(args.suite, args.selector)
        if args.export or args.verify:
            bundle(rows, args.export or args.verify, args.verify is not None)
            print("已校验" if args.verify else "已导出", counts([c for _, c in rows]))
            return
    except (ValueError, OSError) as exc:
        parser.error(str(exc))
    if args.list:
        for name, case in rows:
            print(name, case["id"], len(case["turns"]))
        return
    if not args.selector:
        for suite in dict.fromkeys(name for name, _ in rows):
            print(suite, counts([c for name, c in rows if name == suite]))
        print("合计", counts([c for _, c in rows]))
        return
    turns = rows[0][1]["turns"]
    if len(rows) != 1 or len(turns) != 1 or turns[0].get("images"):
        parser.error("多题、多轮或图片请用 --export")
    print(turns[0]["user"])


if __name__ == "__main__":
    main()
