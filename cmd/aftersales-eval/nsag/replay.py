"""Select NSAG text cases offline. A live replay requires an explicit opt-in."""

import argparse
from datetime import date
import hashlib
from pathlib import Path
import subprocess
import tempfile

import registered_cases as registry


SUPPLEMENTAL = ("field-regression", "synthetic-regression")
SUITES = (*SUPPLEMENTAL, "baseline")
MAX_BASELINE_CASES = 10
REPO = Path(__file__).resolve().parents[3]


def main(argv=None):
    parser = argparse.ArgumentParser(description="选择 NSAG 纯文本回归用例，默认仅离线检查", allow_abbrev=False)
    parser.add_argument("--suite", choices=SUITES, action="append")
    parser.add_argument("--selector", action="append", help="精确题号，可重复，基线需指定 --suite baseline")
    parser.add_argument("--live-deepseek", type=Path, metavar="SERVICE_DIR",
                        help="使用本机售后频道绑定的 DeepSeek Flash，实际消耗模型额度")
    parser.add_argument("--published-links", type=Path, metavar="MANIFEST",
                        help="实答时使用指定的资料入口清单，在模拟投递记录中核对链接")
    parser.add_argument("--out", type=Path, help="实答结果 JSONL 新文件")
    args = parser.parse_args(argv)
    if not (args.suite or args.selector):
        parser.error("必须指定套件或题号")
    baseline = "baseline" in (args.suite or [])
    if baseline:
        if args.suite != ["baseline"] or not args.selector or len(args.selector) > MAX_BASELINE_CASES:
            parser.error(f"基线需单独选择，每次指定 1 至 {MAX_BASELINE_CASES} 个纯文本题号")
        if len(set(args.selector)) != len(args.selector):
            parser.error("基线题号不能重复")
    if bool(args.live_deepseek) != bool(args.out):
        parser.error("实答需同时指定 --live-deepseek 和 --out")
    if args.published_links and (not args.live_deepseek or not args.published_links.is_file()):
        parser.error("--published-links 仅限实答，需指定已有资料入口清单文件")
    try:
        rows = registry.select(args.suite or SUPPLEMENTAL, args.selector)
        payload, images = registry.inputs(rows)
        if images:
            parser.error("此入口只接受纯文本用例，带图题请使用 visual_cases.py")
        cases = [case for _, case in rows]
        print("已校验", registry.counts(cases), flush=True)
        if not args.live_deepseek:
            return
        if not args.live_deepseek.is_dir() or args.out.exists() or args.out.is_symlink():
            parser.error("请指定已有服务目录及未使用的输出路径")
        prefix = date.today().strftime("tmp-%Y%m%d-nsag-replay")
        with tempfile.TemporaryDirectory(prefix=prefix + "-") as tmp:
            source = Path(tmp) / (prefix + ".jsonl")
            registry.write_private(source, payload)
            timeout = 120 + 135 * sum(len(c["turns"]) for c in cases)
            cmd = [
                "go", "test", "-mod=readonly", "-tags", "sqlite_fts5", "-count=1",
                "-timeout", f"{timeout}s", "-run", "^TestLiveNSAGReplay$", "./internal/aftersales",
                "-args", "-nsag-live-deepseek", str(args.live_deepseek.resolve()),
                "-nsag-input", str(source), "-nsag-out", str(args.out.absolute()),
            ]
            if baseline:
                cmd.extend(["-nsag-baseline-sha256", hashlib.sha256(payload).hexdigest()])
            if args.published_links:
                cmd.extend(["-nsag-published-links", str(args.published_links.resolve())])
            subprocess.run(cmd, cwd=REPO, check=True)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
    except subprocess.CalledProcessError:
        parser.error("回放未完整结束，已写入的轮次保留在结果文件中")


if __name__ == "__main__":
    main()
