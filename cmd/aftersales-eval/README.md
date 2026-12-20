# 售后检索离线评测

从 WeKnora 根目录运行。使用已完成迁移、独立且静止的 SQLite 副本，副本旁不能有 WAL 或待恢复日志。输入与报告包含业务内容，请放在仓库外受控目录。

```sh
go run -mod=readonly ./cmd/aftersales-eval \
  -db "$DATA/snapshot.sqlite" -tenant 10001 -group D \
  -cases "$DATA/cases.jsonl" -out "$DATA/results-d.jsonl"
```

每行一个脱敏案例。按问题整理必要上下文，不保留原群、姓名、客户标识、地址、账号和凭据。保留历史答复供人工复核，不把答复补进问题。以下为合成示例。

```jsonl
{"case_id":"dt-001","product_id":"nsag","question":"如何导出诊断日志？","reference_answer":"在维护页导出。","review_status":"pending"}
{"case_id":"dt-002","product_id":"nsag","question":"在哪里查看授权？","reference_answer":"查看授权页。","version":"7.0.21.1","version_role":"current","expected_document_ids":["doc-123"],"expected_action":"answer","review_status":"reviewed"}
{"case_id":"dt-003","product_id":"nsag","history":[{"role":"user","text":"NSAG 现场 7.0.21.1 无法登录。"},{"role":"assistant","text":"请提供报错信息。"}],"question":"这个报错怎么处理？","image_status":"ocr","image_text":"证书已过期","review_status":"pending"}
```

必填 `case_id`（唯一字符串）、`product_id`（已启用的产品 ID）和 `question`（非空，最多 4096 字节）。只在本轮明确给出版本时填写 `version`。角色可用 `current`、`previous`、`target`，默认 `current`。程序使用售后服务的已发布知识和本地检索引擎，不调用外部模型或钉钉。A 组检索文档，B 组检索 Wiki，C 组合并两路，默认 D 组再加 FAQ。

## 多轮与截图对照

按时间顺序把同一问题的前文放进 `history`。本轮截图状态 `image_status` 可用 `none`（默认）、`unavailable`（缺图）或 `ocr`。仅 `ocr` 使用事先离线识别并脱敏的 `image_text`。命令不下载或识别图片。

- `baseline_evidence` 只用本轮文本和本轮明确的版本。
- `evidence` 依次使用本轮文本、当前截图文字、由近及远的历史用户提问，合计最多 4096 字节。历史 `assistant` 消息、`reference_answer` 和标注均不参与查询。缺图时仍使用可用文本，没有额外上下文时沿用基线。
- 本轮缺少现场版本时，仅从完整历史用户提问中继承同一产品唯一明确的现场版本。多设备、冲突未更正、仅有版本系列、目标版本或截图文字时不会推断现场版本。无法确认版本时仅检索通用资料。

这是上下文检索对照，无法验证生产模型的多轮理解、读图或回答质量。

## 结果

报告按行写入新文件，权限为 `0600`。每行仅列出可引用证据的标题、摘录和来源，按 `case_id` 回查原案例。程序只记录是否有参考答案，`expected_action` 供复核使用。输入状态为 `reviewed` 或 `approved` 的案例视为已复核，其余均计入 `pending_review`。

标准输出为 JSON 汇总。用 `snapshot_id` 和 `group` 记录本次检索配置。所有案例均计入 `total`，`with_evidence` 和 `empty` 分别统计有、无引用证据的案例。证据覆盖率 `evidence_coverage` 不代表回答准确率。

`with_context` 统计实际补入前文或截图文字的案例，`inherited_versions` 统计继承现场版本的案例。对照 `baseline_evidence_coverage` 查看整体覆盖率变化。相较基线，从无证据变为有证据的案例计入 `gained_evidence`，反向变化计入 `lost_evidence`。

仅为人工标注了非空 `expected_document_ids` 的案例计算 `metrics` 和 `baseline_metrics`。按证据顺序取第一个匹配任一指定文档 ID 的位置，`first_hit_rank` 和 `baseline_first_hit_rank` 从 1 开始，未命中记 0。Hit@1、Hit@3、Hit@5 和平均倒数排名 MRR 均以 `labeled` 为分母。

## 对照 demo 多产品用例

在 WeKnora 根目录运行 [TestDemoRouterReplay](../../internal/aftersales/demo_router_replay_test.go)。它直接读取相邻 demo 的六份 YAML 和两张合成图片，不执行 demo 脚本。基准为 router-agent 的 `b783716`，共 65 题、83 轮。报告文件必须为新文件，去掉 `WEKNORA_DEMO_ROUTER_REPORT` 可只看终端汇总。

```sh
umask 077
WEKNORA_DEMO_ROUTER_CASES="$PWD/../my-after-sales-ai-agent-demo/router-agent/evals/cases" \
WEKNORA_DEMO_ROUTER_REPORT="$PWD/tmp-$(date +%Y%m%d)-router-replay.jsonl" \
go test -tags sqlite_fts5 -count=1 -v ./internal/aftersales -run '^TestDemoRouter(Replay|ImageOwner)$'
```

使用隔离的产品、标记文档、排班和投递回执。同题沿用同一会话。模拟运行时仅按当轮产品观察或唯一群默认值选取工具目标，实际调用 MCP 和知识检索。原题的预期产品在回信后才参与比较。停用、未接入产品不得提供查询或通知。转研只用模拟收件人。

产品澄清题区分三种路径。`host_scope` 由服务直接追问产品，检查群候选范围和产品列表入口。`host` 包括服务处理的工单澄清。`simulated_runtime` 由替身追问，保留 `model_clarification` 未核验标记。换题后由服务追问产品时，同一会话额外回复一个不同产品。只有实际核对下一轮提示中的故障原文、观察、知识命中与历史隔离后，才记录 `checked_after_product_reply`。额外回复不增加原套件轮数。

`image_input` 分别比较原文件与模型输入文件的 SHA-256、解码后的每个像素、图片序号及所属消息。两张纯色样图只能验证传递，不能验证模型能否看懂业务截图。

`image-result` 使用预先登记的合成图。报告的 `image_reply` 核对图片张数（`image_count`）、轮次及来源消息和群（`same_request`）、图像尺寸与逐像素 RGBA（`pixels_match`）、重编码后的 PNG（`matches_reencoded_png`）及原文件字节（`same_bytes`）。只有请求和产品相符、唯一回图的像素与重编码结果都正确时，原文件字节或 SHA-256 的差异才单列为 `image_reply_encoding`，仍计入 demo 差异。图片数量、归属或画面不符均判为 `image_reply`。本项只核对模拟投递收到的内容，未验证现场绘图、钉钉上传或客户端渲染。可单独运行 `go test -tags sqlite_fts5 -count=1 ./internal/aftersales -run '^TestDemoRouterImageReply$'` 检查判分。

逐轮比较 `demo_routes`、`observed`、`probe_targets`、`get_product` 和 `knowledge_marker_hits`。对双产品独立问题，`delivered_markers` 记录最终回信中带来源且只出现一次的标记。原题的 `workerErrors` 指定某产品不可用时，为该产品只建 FAQ，另一产品使用文档。模拟查询向量超时，检查 FAQ 检索失败的 `failed_knowledge_tools` 和另一产品关键词检索成功后的实际回信。该注入覆盖 WeKnora 的知识工具错误，未模拟独立进程的 HTTP 响应。

模型故障注入检查服务的错误分类、回信、重复执行和转研副作用。请求超时时应明确结果尚未收到。转发题核对运行时看到的当轮原话，独立 Worker 实际接收的报文仍标为 `worker_wire_text`。

可另行运行 [demo Worker 对照程序](nsag/demo_worker_probe.mjs)。从 WeKnora 根目录执行以下命令。相邻 demo 需已安装 Node 依赖，默认使用 `../my-after-sales-ai-agent-demo/router-agent/evals/cases`。也可以通过 `WEKNORA_DEMO_ROUTER_CASES` 指定受信任的 demo 目录，该程序会执行其评测脚本和 CLI。

```sh
node cmd/aftersales-eval/nsag/demo_worker_probe.mjs
```

程序根据原题、前文和群默认值构造派发请求，使用 demo 自带的回环 Worker 接收 HTTP 报文。输出为每个场景一行 JSON，含请求摘要、状态、回执和核对结果。三个转发场景核对正文和上下文，六个错误场景核对失败分类、次数及有无回执。协议校验失败时退出码非零。

单独审阅 `raw_cli_reply_matches`。该字段将 CLI 直接返回的文本交给 demo 评分程序，保留超时是否说明结果未知、双产品中是否点名失败产品等差异。脚本没有运行路由模型，也没有向群发送消息。与 WeKnora 的 SDK 回环请求和多产品检索回放分别记录，不能据此把两种架构的传输格式或模型回答记为一致。

另可使用本机 Node 和 `cmd/aftersales` 已安装的 Codex SDK，在回环地址模拟模型服务返回 401、403、429、503 和超时。测试使用合成凭据，并检查单次请求、隔离投递、错误提示和转研记录。此项不验证 demo 独立 Worker 的 HTTP 协议，不改变上述报告的 `worker_error_mapping`。

```sh
WEKNORA_DEMO_PROVIDER_REPLAY=1 \
WEKNORA_DEMO_ROUTER_CASES="$PWD/../my-after-sales-ai-agent-demo/router-agent/evals/cases" \
go test -tags sqlite_fts5 -count=1 -v ./internal/aftersales -run '^TestDemoRouterProviderReplay$'
```

查看 `mismatches` 中的已知差异及 `unverified` 中本次无法判定的维度。两者可以同时存在。测试退出成功只说明回放完整运行，不能据此计算真实模型、群答复或排障通过率。本套件独立于 253 道 NSAG 在用题。

`TestDemoRouterImageOwner` 单独回放 `continue-image`，使用原题文字和同一张合成图，额外输入“同一台设备”。第二轮先隔离无说明图片，第三轮检查恢复的原题、版本和知识检索。此项单列在终端的 `supplement turn` 中，不改变 65 题报告。另可在没有 demo 文件时运行 `go test -tags sqlite_fts5 -count=1 ./internal/aftersales -run '^TestImageOwner'`，检查直传、OCR、重启、归档、回执、清空和限额场景。

## 整理历史群问答

用 `dingtalk_cases.py` 读取同一群的 DWS 结构化消息导出。每个时间片须完整，不能混合不同的群。所有输入和输出都应保存在私有目录中。

```sh
umask 077
python3 -B cmd/aftersales-eval/dingtalk_cases.py "$DATA"/chat-*.json --out "$DATA/cases.jsonl"
```

机器人答复要求同一提问人和机器人双向提及、时间相隔不超过 10 分钟。未答时连续提问可能造成错配，无法区分的记录不取。人工答复以原消息引用为准，提问人自述解决的单独标记。多轮前文按明确引用回溯同一提问人最近三轮，不能只凭消息相邻推断归属。启发式匹配和自动脱敏均可能出错。输出为待复核数据，不应直接发布到知识库。

截图可使用 [本机 OCR](OCR.md) 预处理，传入 `--signals "$DATA/signals.json"`。输入为从图片匿名键到筛选后技术词串的 JSON 对象。缺图、识别失败或未提取到可用技术词时保留案例，标为 `unavailable`，不据此判断图片理解能力。图片中识别出的版本仅作检索词。

## 复核检索结果

```sh
python3 -B cmd/aftersales-eval/report.py --cases "$DATA/cases.jsonl" \
  --results "$DATA/results-d.jsonl" --out "$DATA/report.html"
```

用浏览器打开本机 HTML，按月份、前文、图片、来源和证据筛选。勾选能支撑回答的文档后可导出标注 JSONL，下次将其作为 `-cases` 输入。页面不联网，不自动保存，关闭前需导出。旧机器人生成的回复与人工回复都需要核对，不视为正确答案。
