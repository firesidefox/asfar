# macOS 离线截图识别

在 WeKnora 根目录下用 `swiftc` 编译。工具通过本机 Vision 识别简体中文和英文，无需网络。以下示例只打印成功和失败的数量。请将 `SCREENSHOT_DIR` 设为合成截图目录。

```sh
mkdir -p ../.weknora-service/bin
swiftc -O cmd/aftersales-eval/ocr.swift -o ../.weknora-service/bin/aftersales-ocr
set -o pipefail
../.weknora-service/bin/aftersales-ocr "${SCREENSHOT_DIR:?}" |
  python3 -c 'import collections,json,sys; print(collections.Counter(json.loads(line)["status"] for line in sys.stdin.buffer))'
```

工具只读取目录第一层的普通文件，忽略符号链接、硬链接和子目录。扩展名限 `.png`、`.jpg`、`.jpeg`，不区分大小写。单图限 12 MiB，宽高各不超过 8192 像素，总计不超过 2400 万像素，仅支持与扩展名匹配的静态图片。

标准输出每图一行 JSON，如 `{"file":"sample.png","text":"测试截图","status":"ok"}`。超限、格式不符、解码失败、识别失败或无文字时输出 `status=failed` 和空文本。单图失败不影响其他图片。退出码 2 表示参数数量错误，1 表示目录或输出异常。若合成文字截图全部失败，请在允许调用系统 Vision 的 macOS 环境复测。

文件名和原始识别文本均可能含敏感信息。实际使用时直接通过管道交给本机脱敏程序，禁止将原始输出写入文件、日志或发送给模型。仅将脱敏后的必要信息用于[评测](README.md)。

评测所用文件名为 `tmp-YYYYMMDD-<匿名键>.png` 或对应的 JPG 文件，匿名键是消息 ID、英文冒号、mediaId 拼接后 UTF-8 字节的 SHA-256 前 24 位十六进制。以下命令将识别结果直接送入技术词筛选器，生成的 JSONL 不含 OCR 原文。

```sh
set -o pipefail
../.weknora-service/bin/aftersales-ocr "${SCREENSHOT_DIR:?}" |
  python3 -B cmd/aftersales-eval/ocr_terms.py --out "$DATA/terms.jsonl"
python3 -c 'import json,sys; print(json.dumps({k:v for line in sys.stdin for k,v in json.loads(line).items()}))' \
  < "$DATA/terms.jsonl" > "$DATA/signals.json"
```
