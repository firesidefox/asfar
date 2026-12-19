# 钉钉售后专用进程

一个进程连接一个钉钉企业应用。仅 `-mode serve` 会启动真实 Stream，读取已入库的任务并通过原群 Session Webhook 发送消息。默认 `check` 只查询指定数据库，不连接钉钉或模型。

试点默认 `-configured-groups-only=true`，只服务该频道下已配置且启用的群。若要按 V1.7 同时支持未配置的综合群，在启动时显式传 `-configured-groups-only=false`。未配置群没有默认产品，可普通答复，不能提及研发。显式停用的群在两种模式下都拒绝服务。

## 产品知识与可选源码

SQLite 试点可用 [aftersales-sync](../aftersales-sync/README.md) 同步 NSAG 的 Git 文档与版本。源码属于产品的可选资源。未配置时仍可以发布版本、检索知识和转研。存在历史版本映射时可以关闭源码查询，保留已发布版本的记录。

### 在线拉取

1. 管理服务设置 `WEKNORA_SUPPORT_SOURCE_TENANT` 为试点租户的数字 ID，`WEKNORA_SUPPORT_SOURCE_ROOT` 为仅服务账号可写的绝对目录，`WEKNORA_SUPPORT_GIT_HOSTS` 为逗号分隔的 Git 主机名。主机未登记时无法拉取。机器人的 `-source-root` 指向同一目录，机器人只需读权限。
2. 在「产品中心 → 选择产品 → 工单与源码」添加源码仓库，填写仓库标识、适用版本和 Git 地址。可用 `git@git.example.org:group/project.git` 或无凭据的 HTTPS 地址。SSH 使用管理进程已有的只读身份和已核实的主机密钥。无需给模型或群成员分发凭据。
3. 引用留空将使用 `HEAD`。也可填写 `refs/heads/main` 或 `refs/tags/v1`。保存后点击「在线拉取」。服务将该引用和此仓库登记的版本引用一起拉取，校验完整提交号后切换。失败保留同一配置的上次成功快照。更换地址或引用后须重新拉取。
4. 管理员也可调用 `POST /api/v1/support/products/{id}/sources/pull`，请求体示例为 `{"revision":4,"ref":"gateway"}`。修订号不匹配时先刷新产品。这里的 `ref` 是产品中的仓库标识，Git 地址与分支均从已保存的配置读取。

### 查询范围

仅在用户明确要求定位源码时开放相关工具。已有现场版本用 `query_source` 按该版模块和已验证提交查找。没有版本时，只有适用全部版本且未排除任何版本的在线仓库可通过 `query_repository` 检索最近拉取的快照。结果标注其未关联发布版。模型只获得仓库标识和匹配位置，不接收 Git 地址或代码正文。查询不会主动联网，也不从分支推断现场版本。

NSAG 本地组件镜像沿用已绑定的固定标识。额外客户端和辅助模块快照需在 NSAG 中分别添加不带 Git 地址的本地资源 `nsag-client-sources`、`nsag-module-sources`，再设置对应的启动参数。独立清单用来盘点可用范围，未配置的仓库不影响普通问答。

## 群内答复

普通问答使用钉钉 Markdown 消息。简单问题直接给出结论。排障时先说明能从描述和截图确认的现象，再按需要列出核对方法、判断依据、复测和恢复步骤。可复制的值单独成块。正文末尾由服务合并本轮实际引用的资料标题。

服务只在同一产品、设备、版本角色和版本范围内合并已发布的摘录。模型负责组织现场分析，引用仅表示相应资料已命中，不能证明现场根因。Git 全文的答复校验失败时，服务会尝试按本轮选段校订，仍未通过时返回补充信息提示。无效引用、兼容性核验、源码定位和转研沿用各自的处理流程。普通答复不会新增人员提及。

### 可选资料入口

在 `check` 和 `serve` 中使用相同的 `-published-links /绝对路径/links.json`。省略时沿用原有答复格式。清单由管理员核准并保存在本机，采用 UTF-8 JSON 数组，每项包含以下字段。

- `product_id`、`source_ref`、`revision` 分别对应产品标识、已发布摘录的来源引用和来源修订值。
- `title` 与该摘录中 Markdown 链接的标题一致，标题外有一对书名号时清单中不写书名号。
- 可选的 `version` 限定当前设备的确切版本，如 `7.0.29.2`。配置后，版本未知、仅目标版本匹配或版本不符时均不附入口。
- 可选的 `section` 限定章节，如 `1.热备模式`。链接所在摘录和最终通过校验的答复都须用中文引号引用该章节，允许空格差异。省略这两个字段时沿用原匹配规则。
- `url` 为已核准的 HTTPS 固定地址，需使用域名和简单路径，不能带用户信息、端口或片段。查询参数只允许钉钉文档 `alidocs.dingtalk.com/i/nodes/文档编号` 的固定 `utm_scene=team_space`。

`check` 离线检查清单格式，不访问目标地址。更新清单后重启服务。普通答复引用的已审核文档与清单匹配且只对应一个地址时，在“来源”前单独显示可点击的标题。正文和提示中的网址仍会被过滤。消息超限时，服务会在发送前尝试省略入口。

### 可选的已审配图

默认只发文字。需要配图时，在 `check` 和 `serve` 使用同一个 `-published-images /绝对路径/images.json`。该清单只控制机器人发出的图片。接收现场截图和是否直传模型仍用各自的配置。

管理员逐张确认内容、适用范围及对外发送权限，将清单和原图放在同一个受控目录中。清单采用 UTF-8 JSON 数组，每项包含以下字段。

- `id` 是唯一的图片编号。用字母、数字或下划线开头，后续可包含点、冒号和连字符，最长 256 个字符。
- `product_id`、`source_ref`、`revision` 必须对应最终答复引用的已审资料。资料换版后需重新核准。
- `expires` 是带时区的 RFC 3339 到期时间。已过期条目停止提供，投递前再次检查。
- `file` 仅填写同目录下的 PNG 或 JPEG 文件名，`sha256` 填原文件的十六进制 SHA-256。清单和图片均不能使用符号链接。

清单最大 1 MiB，有效原图合计不超过 32 MiB。单图不超过 5 MiB、单边不超过 8192 像素、总像素不超过 1200 万。服务将原图重编码为 PNG，重编码后也须满足大小限制。更新或撤回清单后重启服务，旧快照中待发送的回答会重新校验。仅更换磁盘文件不会热更新已加载的清单。

一次最多附 4 张。模型只从本轮返回的配图编号中选择。服务核对最终引用和原群回调，按顺序上传并将配图与正文合成一条 Markdown 消息。上传失败会记录 `image_upload_failed`，不会单独发送正文。上传成功后若会话被清空、资料过期或消息超长，原群收不到这条消息，已上传的临时媒体可能仍保留在钉钉。上线前用核准样图检查实际客户端的显示顺序和效果。

## 准备

1. 新建独立试点可使用 [aftersales-init](../aftersales-init/README.md) 导入已审核的真实文档。使用现有库时，先备份数据库，用同版本 WeKnora 主服务完成迁移。P2 新增 SQLite 62、63 或 PostgreSQL 148、149。降级会丢失排班、事项、尝试与审批历史，须先停机并保留备份。确认本租户的自定义智能推理智能体、产品、版本与知识在管理端可用。
2. 创建专用钉钉企业内部应用，配置机器人使用 STREAM 接收消息。不要让普通 IM 或其他实例同时消费这个应用。
3. 在钉钉开放平台[创建并发布应用版本](https://open.dingtalk.com/document/dingstart/publish-dingtalk-application)，选择机器人能力，核对应用可见范围仅包含试点成员。机器人状态为 `ONLINE` 或 Stream 建连成功时，仍需单独核实版本已发布。若工具未显示可见范围，在开放平台确认后再发布。
4. [将机器人加入指定群](https://open.dingtalk.com/document/dingstart/add-robot-to-group)后回查群机器人列表，核对 robotCode。记录企业 ID、应用 Client ID、群 conversationId 及本企业研发的 staffId。单群运行时另用 `-chat` 限定收件与投递。若添加时提示 `robotCode不存在`，先核对企业、机器人编号、版本发布状态和当前账号可见范围。
5. 在 WeKnora 仓库根目录构建宿主并安装与回放命令共用的固定版本 SDK。运行环境需有 Node.js，并为 Codex 准备独占的持久化私有目录。

```sh
go build -o ./aftersales-bot ./cmd/aftersales-bot
npm --prefix cmd/aftersales ci --ignore-scripts --no-audit --no-fund
```

### 为售后智能体选择模型

进入「售后管理」，选择钉钉频道，点击频道信息旁的「售后模型」。可选择本空间已启用的自建对话模型，或进入模型管理添加。选择后保存，只修改对应智能体的 `model_id`，保留知识库等设置。同一个智能体关联的其他频道也会使用此选择。

| 模型来源 | 连接方式 |
| --- | --- |
| MiniMax | 选择 `MiniMax-M3.1-Flash` 并在模型管理中录入密钥。填写 `https://api.minimax.cn/v1`，Codex SDK 调用[官方 Responses 接口](https://platform.minimax.cn/docs/api-reference/responses-create)。本模型的推理强度设为 `low`，图片直传沿用智能体自己的设置。 |
| DeepSeek | 选择 DeepSeek Flash，默认模型为 `deepseek-flash`。填写官方 API 密钥，使用 `https://api.deepseek.com`。WeKnora 原生预设的 `/v1` 地址也会映射到官方 [Responses 接口](https://api-docs.deepseek.com/zh-cn/guides/responses_api/)。 |
| 阿里云百炼 Token Plan | 选择阿里云预设并填写专属密钥。默认模型为 `qwen3.8-flash`，接口地址为 `https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1`。售后服务通过 [Responses 协议](https://help.aliyun.com/zh/model-studio/codex)接入。 |
| 腾讯云 Token Plan | 「添加腾讯云 Token Plan（hy4）」会预填 `hy4` 和 `https://tokenhub.tencentmaas.com/plan/v3`。在模型管理中录入密钥。Codex SDK 使用专用的 `Tencent_Cloud_Token_Plan` 提供商和 Responses 协议。 |
| OpenAI 官方 | 远程模型，接口地址为 `https://api.openai.com/v1`，在模型管理中录入密钥。 |
| 本机 Ollama | 选择已安装的本地模型，售后服务连接 `http://127.0.0.1:11434/v1`。 |

模型服务会接收问题及本轮工具返回的必要资料。请核对资料范围和服务商条款。腾讯云的 [Codex 配置](https://cloud.tencent.com/document/product/1823/130071) 与 [个人版订阅须知](https://cloud.tencent.com/document/product/1823/130060) 分别说明接入方式和适用范围。个人版限制共享及自定义应用后端调用。

保存后下一轮生效，无需重启。模型、服务商或密钥改变时不续用旧线程，投递前会再次核对配置。建议在没有在途任务时切换。已绑定的模型失效时暂停该模型的调用，不会自动切换到环境中的其他模型。后台和机器人应使用同一份 `SYSTEM_AES_KEY`，启动前先配置好，避免模型凭据无法加密或解密。

### 服务环境

通过进程的密钥管理环境注入变量。不要把密钥放入命令行、聊天或仓库。下表中的三项模型变量仅在售后智能体未指定模型时使用。

| 变量 | 用途 |
| --- | --- |
| `WEKNORA_SUPPORT_KEY` | 随机 32 字节，编码成 64 个十六进制字符。用于加密持久化状态和核验频道绑定，需备份并保持稳定。 |
| `WEKNORA_DINGTALK_SECRET` | 对应应用的 Client Secret。除 `disable` 外均需提供。库中只保留校验值。 |
| `SYSTEM_AES_KEY` | 与主服务 IM 凭据加密设置一致。 |
| `WEKNORA_SUPPORT_POSTGRES_DSN` | 使用 `-postgres` 替换 `-db <路径>` 时提供。 |
| `WEKNORA_CODEX_MODEL` | `serve` 所用的对话模型名称。 |
| `WEKNORA_CODEX_API_KEY` | 只用于默认 OpenAI 服务。其他服务商的密钥请在模型管理中按服务地址配置。 |
| `WEKNORA_SUPPORT_OLLAMA_URL` | 使用本机 Ollama 时提供，必须与上面的 API Key 二选一。仅接受 `http://127.0.0.1:<端口>/v1`。 |

### 售后工单

空间管理员可在「售后管理 → 售后工单」查看新收件的提问人、来源群、问题、已归档的多轮对话和已下载的脱敏截图，以及转研和解决状态。归档使用后台与机器人共享的 `SYSTEM_AES_KEY` 加密。如未设置该变量，两端均需配置相同的 `WEKNORA_SUPPORT_KEY`。`/clear` 与 `/new` 清除机器人执行上下文，已登记的工单历史仍保留。升级前已清理的历史正文会显示为未归档。

### 使用本机模型

用独立的 `-home` 运行，不要复用个人 Codex 登录目录。选择能调用工具并按要求输出 JSON 的模型，先确认本机 Ollama 已安装该模型，且支持 `/v1/responses` 流式工具调用。示例配置如下。

```sh
unset WEKNORA_CODEX_API_KEY
export WEKNORA_SUPPORT_OLLAMA_URL=http://127.0.0.1:11434/v1
export WEKNORA_CODEX_MODEL=qwen3:4b-instruct
```

Codex SDK 通过 `config.model_instructions_file` 设置售后指令，关闭 `skills.bundled.enabled`，在隔离目录中运行本轮会话和调用 MCP。本机适配层只向 Ollama 提供当轮售后工具，业务层核对证据、登记事项及值班名单，再由宿主在原群投递。售后检索读取产品中心已发布的原生分块。给知识库绑定嵌入模型不会自动启用售后向量召回。

`check` 只验证频道配置。联调时先用产品中心的检索测试核对已审核条目，再到指定群验证准确引用、转研提及和进度。小模型可能漏调工具或生成错误引用，应检查投递记录和原群内容。

## 建立频道与离线检查

以下示例使用 Bash 或 Zsh，先替换标识和路径。`provision` 创建并启用专用频道记录，不会建立连接，也不会覆盖已绑定的机器人。

```sh
args=(-tenant 42 -agent '智能体ID' -bot 'ClientID' -corp 'CorpID' -db '/绝对路径/weknora.db')
./aftersales-bot "${args[@]}" -mode provision
```

把输出的 `channel_id` 填到下面。空间管理员打开「售后管理」`/platform/support`，选择该频道，在「服务群」填写试点群和默认产品，启用并保存配置。首次启动前可以先留空「可提及研发」。

```sh
args+=(-channel '上一步的channel_id')
./aftersales-bot "${args[@]}" -mode check -chat '试点群conversationId'
```

检查返回的 `enabled`、`binding_revision` 和 `connection_epoch`。离线检查不能验证线上凭据有效性、真实在群状态、提及效果及消息限制。

## 受控试点

仅在允许向群发送消息时执行下面的命令。先在部署环境中按该应用已核验的消息限制设置 `MAX_JSON_BYTES` 和 `MAX_MENTIONS`，分别表示最终编码后整个 JSON 的字节数和单条消息可提及的人数。两项均无默认值。

```sh
./aftersales-bot "${args[@]}" -mode serve -chat '试点群conversationId' -configured-groups-only=true \
  -home '/绝对路径/独占运行目录' \
  -sdk "$PWD/cmd/aftersales/node_modules/@openai/codex-sdk/dist/index.js" \
  -max-bytes "$MAX_JSON_BYTES" -max-mentions "$MAX_MENTIONS"
```

机器人连接后会同步钉钉授权范围内的联系人。可在「组织通讯录」检查同步状态、搜索员工或发起同步。同步成功后，在「值班表」按产品和日期直接选择一名或多名员工，日期按北京时间计算。在「服务群」逐一确认这些员工能在对应群收到提及，再将他们选入「可提及研发」并保存配置。排班不会自动更改群内可提及人员。

- 单群试点须在 `serve` 命令中保留 `-chat`。此时只允许指定群收件、处理队列和投递。其他已配置群的历史任务也不会被领取。省略该参数后才按频道的群配置范围工作。
- 只在试点群用脱敏文字 @ 机器人，例如“NSAG 登录异常，已核对本地配置，请研发协助”。验证当天多人值班时，原群中一条产品转研消息完整提及当日人员，每位研发都收到真实提醒。跨产品时逐产品核对。`sent` 仅表示接口明确接受，不能证明已读或实际收到提醒。
- 同一群内两人轮流提问，再单独 @ 机器人发送 `/clear` 或 `/new` 重开自己的会话，`/stop` 停止当前处理。普通消息按群和提问人限流，每分钟 10 次，控制指令独立处理。受理的消息在持久化后才确认。
- 检查无排班、群成员缺失、人数超限等场景。跳过不可提及或停用的人员，在已配置提及上限内通知可用值班人员，记录实际发送名单；无人可提及时阻断。Webhook 失效时不会改投其他群。明确拒绝记为 `failed`，回执不确定记为 `unknown`，发送前阻断记为 `blocked`。先人工核实原群，不自动重发。
- 默认不下载图片。只有群内已强制预先脱敏时才可启用 `-trusted-redacted-images`。每条消息按原图号处理前四张 PNG 或 JPEG，校验大小并重新编码为 PNG 去除元数据。画面中仍会保留可见的文字和图形。用户截图不进入已审配图清单。

## 截图输入

在「售后管理 → 售后模型」按智能体设置「直接发送图片给模型」。服务每轮读取一次配置，保存后下一轮生效。变更模式会隔离旧上下文，尚未投递的旧配置答复会被拦截。上面的频道参数控制是否允许读取图片，两种模式都需要它。

- 关闭（默认）时，配置 `-image-ocr /绝对路径/aftersales-ocr` 后在本机识别，只向模型传递经过脱敏的识别文字。没有识别程序或识别失败时，请提问人补充文字，不会自动改为直传。macOS 可用 `swiftc -O cmd/aftersales-eval/ocr.swift -o /绝对路径/aftersales-ocr` 编译随仓库提供的工具。
- 两种模式都可询问用户是否确认截图上的 NSAG 安装版本。需要版本才能继续时，服务只从单张或已明确选中的图取候选。OCR 模式检查识别文字，直传模式检查模型返回的原图号、产品标签及明确的安装版本字段。模型可能抄错，候选值不会直接传给检索或源码工具。普通展示值、升级目标和冲突字段不能用于该确认。
- 提问人在十分钟内紧接该问题回复「确认」，或回复正确的产品和完整版本，才会把版本关联到对应设备。选图时“第二张”按原图号定位，“第二台”须与给出的设备标签匹配。图片或提问变化后请重新核对。
- 开启时，选择支持图片输入的模型。模型收到按原顺序排列的 PNG，跳过本机 OCR。待澄清的同一问题可以复用有效期内选中的图片。截图信息只作为线索，涉及版本、产品范围或转研时需要核对提问人提供的信息。
- 排查时按同一条 `support_trace` 的 `turn` 摘要查找 `image_ocr` 或 `image_input`。后者的 `direct` 与 `image_count` 表示已准备给模型的图片数量。还要核对模型答复、依据校验和实际投递结果。
- `image_version` 仅记录 `pending`、`ignored`、`confirmed` 或 `corrected`，分别表示生成待确认问题、丢弃未核实的候选、接受用户确认或更正。确认仍需有效会话和送达记录。
- `execute/provider_unavailable` 表示模型服务不可用。SDK 会将多种 HTTP 500 响应转换为同一个繁忙提示，需在供应商控制台核对服务和额度。只有明确的套餐用量错误才会标为 `provider_usage_limit`。两者均记录为执行失败，转研仍以实际登记和投递记录为准。

## 产品范围和续问核对

启动日志中的 `guidance` 标识宿主的分流与续问规则，`bridge_sha256` 标识嵌入的模型桥接文件。规则或桥接文件改变后，旧答复不会自动成为当前问答依据。

- NSAG 为唯一产品或群默认产品时，明确询问 5 系或 6/W 系网关自身配置且没有对应产品可用，会直接提示相应支持渠道。诊断记录为 `product_scope` 和 `redirect`，不会向 NSAG 研发发出通知。单独的版本号、客户端和作为后端的其他网关不能触发这种分流。
- 同一提问人可接着回答设备、版本和诊断结果。主备探测的答复或只读补问送达后，十分钟内回传实际业务状态、后端收到请求或发出响应等明确结果，可以沿用原问题和已确认版本。不会复用被拦截的草稿。
- 主备探测同一后端时，区分直连目标和下一跳的邻居状态，分别核实后端收包、发包和网关入口收包。只排查 ping 时按 ICMP 信息关联同一探测。诊断中的 `probe_protocol` 表示把连接取证要求套在了 ping 上，`probe_neighbor` 表示直连场景错查下一跳。心跳排障单独核对两端接口和告警。
- 在多图澄清中直接回复“第二张”会按原图号选择。图片没有设备标签时可以沿用原问的共同产品名，其他设备的版本不会自动带入。补图时明确写“按刚才要求补充截图”或引用可核对的机器人回复。引用中的消息编号或发送人相互冲突时，机器人不会据此恢复旧会话或执行控制命令。
- 知识检索和原文阅读返回的段落用 `ev_` 开头的本轮编号引用。检索线索的 `document_id` 仅用于打开文档。诊断记录中的 `document_as_evidence` 表示误引文档，`evidence_format` 表示编号格式异常，`unknown_evidence` 表示本轮找不到对应依据。
- DeepSeek 的隔离修订使用 [Responses 结构化输出](https://api-docs.deepseek.com/api/create-response/)。修订只允许一条答复，引用编号来自本次所选段落。服务仍独立验证编号范围、顺序、正文与发布状态。初答、手册模式和转研沿用各自流程。
- 明确的双机连通性排障在引用校验失败时可退回固定的只读对照请求。日志同时保留拒绝原因和 `guidance / fallback`，不发送草稿，不能将此类回复统计为已核实的模型答复。

## 投递记录与转研处置

在「售后管理 → 投递记录」按群、产品和关联记录核查最近 200 个任务。模型登记事项时不会发信。终态必须逐项确认或取消，同产品确认的事项合为一条通知。操作时填写核查依据，避免附带客户原文、凭据或会话地址。

| 记录状态 | 管理员操作 |
| --- | --- |
| 登记后执行失败或决议不完整 | 系统会在原群反馈已登记、尚未通知研发及关联编号，不提及值班人。待该反馈投递结束，若本轮仍在队首且从未尝试投递研发通知，可按原编号重新执行并核验全部事项。 |
| 回执未知 | 在原群核实后选择「核实已受理」或「核实未受理」。等待专用进程登记结果，无法核实时保持未知。 |
| 明确失败、无人值班或超限 | 修正原因并确认未发出后才批准补发。默认保留原名单，需更正时勾选更正收件人并写明依据。仍按首次登记的日期核对，不转发到其他群。原回复地址过期后不能再使用。 |
| 已受理 | 与研发核对处置结果，问题确实解决后选择「标记解决」。提问人可在原会话中询问“NSAG 转研进度”。 |

补发复用原任务，只投递仍然有效的事项。已单独答复的普通段不会再发。审批后若收到旧请求的成功回执，系统会在再次外发前拦截并保留记录。

排查登记被拦截的原因时查看 `handoff_check`。例如 `decision_shape` 表示决议结构或关联不匹配，`verification_refs` 表示缺少核验引用列表，`verification_ref` 表示具体引用未核实，`unsupported_claim` 表示出现无依据的结论或通知承诺。系统状态反馈有独立记录，不能据此判定研发已获通知。

## 停机与轮换

正常停机使用 SIGTERM 或 Ctrl+C，保留数据库和运行目录。进程停止接收新任务，给在途工作 20 秒完成，再取消未结束的处理。重启时会处理已持久化任务，发送结果不确定的消息不会盲目重投。

- 临时停用可执行 `./aftersales-bot "${args[@]}" -mode disable`。确认宿主已退出，恢复时执行 `-mode enable` 再启动 `serve`。停用与重新启用都会更新绑定版本，旧任务不会借新绑定发出。停用事务阻塞未交渠道的任务和事项。已交渠道的任务保留在途回执，停用时已超过两分钟仍无回执则标为 `unknown`，应人工核实。
- 仅轮换同一应用的 Client Secret 时，停机后注入新值，执行 `./aftersales-bot "${args[@]}" -mode rotate`，随后 `check` 并重启。此操作只更新连接代次，保留原绑定和持久化密钥。企业和应用不可原地更换。

## 本地验证

```sh
go test -mod=readonly -race ./cmd/aftersales-bot ./internal/im/dingtalk -count=1
```

测试使用临时 SQLite、合成群消息、回环 MCP 以及模拟发信接口。安装上面的 SDK 依赖后，`TestPinnedSDKRegistersAndConfirmsEscalation` 还会通过真实 SDK 和 CLI 调用 `escalate`，用本地 Responses 回放确认登记的事项。缺少依赖时该项跳过。测试无需真实凭据，不连接真实模型或钉钉。

## 单次真实群联调

仅在明确允许发信的隔离群使用专用应用，先停掉同应用的其他 Stream 消费者。确保已安装上面的 SDK。下列测试默认跳过，显式开启后使用临时 SQLite 和本机 Responses 回放，**最多向指定原群发一条真实转研**。

通过私有环境注入 `WEKNORA_PILOT_CLIENT_ID`、`WEKNORA_DINGTALK_SECRET`、`WEKNORA_PILOT_CORP_ID` 和 `WEKNORA_PILOT_CHAT_ID`。`WEKNORA_PILOT_SENDER_ID` 是唯一触发者的 staffId。`WEKNORA_PILOT_AT_ID` 填已核实在群且同意接收的 staffId，以英文逗号分隔，去重后仅限 1 至 3 人。每次为 `WEKNORA_PILOT_CHALLENGE` 生成全新 16 字节随机值，编码成 32 个小写十六进制字符，只交给指定触发者。不要把密钥或挑战码写进测试命令或日志。

```sh
go test ./cmd/aftersales-bot -run '^TestIsolatedDingTalkPilot$' -count=1 -v -timeout=3m -args -isolated-dingtalk-pilot
```

等待“售后频道已连接”，在 90 秒联调窗口内由指定人员于指定群单独 @ 该机器人，发送纯文本 `NSAG 联调测试，无需处理 <挑战码>`，替换尖括号及其内容，不引用消息或附图。只接收首条精确匹配的指令，用固定合成问题替换挑战，再通过本机 SDK 登记 NSAG 事项。出站须匹配原会话、完整名单和含“联调测试，无需处理”的固定正文。若超时或回执不明确，先人工核对原群。即使钉钉已受理，仍需向每位参与人确认是否收到提醒。
