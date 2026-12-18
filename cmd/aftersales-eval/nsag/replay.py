"""Select supplemental NSAG turns offline. A live replay requires an explicit opt-in."""

import argparse
from datetime import date
from pathlib import Path
import subprocess
import tempfile

import registered_cases as registry


SUITES = ("field-regression", "synthetic-regression")
REPO = Path(__file__).resolve().parents[3]


def main(argv=None):
    parser = argparse.ArgumentParser(description="选择 NSAG 补充回归用例，默认仅离线检查")
    parser.add_argument("--suite", choices=SUITES, action="append")
    parser.add_argument("--selector", action="append", help="补充用例精确题号，可重复")
    parser.add_argument("--live-deepseek", type=Path, metavar="SERVICE_DIR",
                        help="使用本机售后频道绑定的 DeepSeek Flash，实际消耗模型额度")
    parser.add_argument("--out", type=Path, help="实答结果 JSONL 新文件")
    args = parser.parse_args(argv)
    if not (args.suite or args.selector):
        parser.error("必须指定补充套件或题号")
    if bool(args.live_deepseek) != bool(args.out):
        parser.error("实答需同时指定 --live-deepseek 和 --out")
    try:
        rows = registry.select(args.suite or SUITES, args.selector)
        payload, images = registry.inputs(rows)
        if images:
            parser.error("此入口仅回放纯文本补充用例，不会跳过图片")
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
            subprocess.run([
                "go", "test", "-mod=readonly", "-tags", "sqlite_fts5", "-count=1",
                "-timeout", f"{timeout}s", "-run", "^TestLiveNSAGReplay$", "./internal/aftersales",
                "-args", "-nsag-live-deepseek", str(args.live_deepseek.resolve()),
                "-nsag-input", str(source), "-nsag-out", str(args.out.absolute()),
            ], cwd=REPO, check=True)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))
    except subprocess.CalledProcessError:
        parser.error("回放未完整结束，已写入的轮次保留在结果文件中")


if __name__ == "__main__":
    main()
