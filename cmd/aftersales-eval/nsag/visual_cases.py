"""List NSAG visual cases offline. Model calls and direct images need explicit opt-ins."""

import argparse
from datetime import date
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile

import registered_cases as registry
from replay import REPO


def selection(ids, suite="baseline"):
    # Select whole cases so a text-only question or follow-up keeps its context.
    rows = [(name, case) for name, case in registry.select([suite], ids)
            if any(turn.get("images") for turn in case["turns"])]
    if not rows or set(ids or []) - {case["id"] for _, case in rows}:
        raise ValueError("所选题号必须全部为指定套件中的图文题")
    return rows


def inventory(rows):
    cases = [{"suite": suite, "case_id": case["id"],
              "images_per_turn": [len(t.get("images", [])) for t in case["turns"]]}
             for suite, case in rows]
    counts = [n for row in cases for n in row["images_per_turn"]]
    return {"cases": cases, "totals": {"cases": len(cases), "turns": len(counts), "images": sum(counts)}}


def replay_visual(rows, service, out, *, provider, direct_images=False, ollama_port=None):
    prefix = date.today().strftime("tmp-%Y%m%d-nsag-visual")
    with tempfile.TemporaryDirectory(prefix=prefix + "-") as tmp:
        source = Path(tmp) / (prefix + ".jsonl")
        registry.bundle(rows, source, verify=False)
        registry.bundle(rows, source, verify=True)
        # Bind the ordered list of image digests to the exact verified turns.
        digest = hashlib.sha256(source.read_bytes()).hexdigest()
        timeout = 120 + 135 * sum(len(case["turns"]) for _, case in rows)
        cmd = [
            "go", "test", "-mod=readonly", "-tags", "sqlite_fts5", "-count=1",
            "-timeout", f"{timeout}s", "-run", "^TestLiveNSAGReplay$", "./internal/aftersales",
            "-args", f"-nsag-live-{provider}", str(service.resolve()),
            "-nsag-input", str(source.absolute()), "-nsag-visual-sha256", digest,
            "-nsag-out", str(out.absolute()),
        ]
        if provider == "ollama":
            cmd.extend(["-nsag-ollama-port", str(ollama_port or 11434)])
        if direct_images:
            cmd.append("-nsag-direct-images")
        subprocess.run(cmd, cwd=REPO, check=True, stdout=sys.stderr)


def main(argv=None):
    parser = argparse.ArgumentParser(description="离线清点 NSAG 在用图文题，保留每道题的全部轮次", allow_abbrev=False)
    parser.add_argument("--suite", choices=("baseline", registry.VISUAL_SUITE), default="baseline",
                        help="默认选择冻结基线，合成图文回归单独统计")
    parser.add_argument("--selector", action="append", help="精确题号，可重复")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--export", type=Path, help="仅将指定题号导出至新私有目录，生成 inputs.jsonl 及图片目录")
    mode.add_argument("--live-deepseek", type=Path, metavar="SERVICE_DIR",
                      help="通过售后频道绑定的 DeepSeek Flash 隔离实答，消耗模型额度，默认使用本机 OCR")
    mode.add_argument("--live-minimax", type=Path, metavar="SERVICE_DIR",
                      help="通过售后频道绑定的 MiniMax-M3.1-Flash 隔离实答，消耗模型额度，默认使用本机 OCR")
    mode.add_argument("--live-ollama", type=Path, metavar="SERVICE_DIR",
                      help="通过本机 Ollama 的 qwen3:4b-instruct 隔离实答，图片仅使用本机 OCR")
    parser.add_argument("--ollama-port", type=int, help="仅配合 --live-ollama，固定连接 127.0.0.1，默认 11434")
    parser.add_argument("--direct-images", action="store_true",
                        help="实答时按原顺序将图片内容发给模型，跳过本机 OCR")
    parser.add_argument("--out", type=Path, help="实答结果 JSONL 新文件")
    args = parser.parse_args(argv)
    service = args.live_deepseek or args.live_minimax or args.live_ollama
    if args.ollama_port is not None and (not args.live_ollama or not 1 <= args.ollama_port <= 65535):
        parser.error("--ollama-port 仅用于 --live-ollama，范围为 1 至 65535")
    if args.direct_images and not (args.live_deepseek or args.live_minimax):
        parser.error("--direct-images 仅在 --live-deepseek 或 --live-minimax 实答时可用")
    if bool(service) != bool(args.out):
        parser.error("实答需指定 --live-deepseek、--live-minimax 或 --live-ollama，并同时指定 --out")
    if (args.export or service) and not args.selector:
        parser.error("导出或实答必须显式指定题号")
    try:
        rows = selection(args.selector, args.suite)
        target = args.export or args.out
        if target and target.resolve().is_relative_to(registry.eval_cases.EVAL_DIR):
            parser.error("请在上游题库之外选择输出位置")
        if args.export:
            args.export.mkdir(mode=0o700)
            registry.bundle(rows, args.export / "inputs.jsonl", verify=False)
        if service:
            if not service.is_dir() or args.out.exists() or args.out.is_symlink():
                parser.error("请指定已有服务目录及未使用的输出路径")
            provider = "ollama" if args.live_ollama else "minimax" if args.live_minimax else "deepseek"
            replay_visual(rows, service, args.out, provider=provider, direct_images=args.direct_images,
                          ollama_port=args.ollama_port)
    except ValueError:
        parser.error("请检查冻结题库、图片及指定的图文题号")
    except OSError:
        parser.error("请检查题库读取权限、运行环境与输出位置")
    except subprocess.CalledProcessError:
        parser.error("图文回放未完整结束，已写入的轮次保留在结果文件中")
    print(json.dumps(inventory(rows), ensure_ascii=False))


if __name__ == "__main__":
    main()
