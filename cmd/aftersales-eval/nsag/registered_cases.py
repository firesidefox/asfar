"""Use PYTHONPATH=<NSAG backend/eval_tools> to read the base and field registries."""

import argparse
from pathlib import Path

import eval_cases


def registered_cases():
    """Load active suites without changing the frozen runner's registry."""
    cases = []
    seen = set()
    with eval_cases.read_scope():
        for root in (eval_cases.EVAL_DIR, Path(__file__).resolve().parent):
            for suite in eval_cases.read_yaml(root / "suites.yaml")["suites"]:
                if suite["tier"] == "aggregate" or suite["id"] == "archived-frozen":
                    continue
                for case in eval_cases.load_cases(root / suite["path"]):
                    if case["id"] in seen:
                        raise ValueError(f"重复题号 {case['id']}")
                    seen.add(case["id"])
                    cases.append(case)
    return cases


def main():
    parser = argparse.ArgumentParser(description="校验 NSAG 在用题和现场补充题")
    parser.add_argument("--selector", help="指定一道单轮文本题的题号，仅输出模型输入")
    args = parser.parse_args()
    cases = registered_cases()
    if args.selector is None:
        print(f"{len(cases)} 题，{sum(len(case['turns']) for case in cases)} 轮")
        return
    selected = eval_cases.filter_cases(cases, args.selector)
    if len(selected) != 1 or selected[0]["id"] != args.selector:
        parser.error("请指定唯一题号")
    turns = selected[0]["turns"]
    if len(turns) != 1 or turns[0].get("images"):
        parser.error("多轮或图片题请使用完整回放流程")
    print(turns[0]["user"])


if __name__ == "__main__":
    main()
