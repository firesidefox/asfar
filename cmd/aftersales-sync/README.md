# NSAG Git 增量同步

用于已有 WeKnora SQLite 售后实例。产品中心需要已启用的 NSAG 产品和一个已绑定为答复用途的文档库。首次执行前用 SQLite 在线备份接口备份数据库。Git 镜像目录应位于应用数据目录，限制为服务账户可读，不放在工作区的 Git 仓库或 Web 根目录。

## 首次接入

在仓库根目录执行。预先设置 DATA（绝对数据目录）、DB（现有数据库）、TENANT（租户编号）、TEMPLATE（原 NSAG 文档库 ID）。使用有只读权限且已核验 Git 服务器主机密钥的 SSH 账户。脚本不接收令牌。

```sh
umask 077
mkdir -p "$DATA/bin" "$DATA/git"
go build -tags sqlite_fts5 -o "$DATA/bin/aftersales-sync" ./cmd/aftersales-sync
python3 cmd/aftersales-sync/fetch_nsag.py "$DATA/git"
# 仅首次生成，保留这个 ID
test ! -e "$DATA/git-kb" && python3 -c 'import uuid; print(uuid.uuid4())' > "$DATA/git-kb"
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -root "$DATA/git" \
  -kb "$(cat "$DATA/git-kb")" -create-from "$TEMPLATE"
```

首次只复用模板库的创建人、存储、分块和模型设置。新建独立的关键词文档库，保持原库和已有发布记录。Git 仓库中的脚本、技能文件和提示词不作为指令执行。同步范围是产品事实与现场支持两个目录下通过过滤的普通 Markdown 文件，单文件不超过 800000 字节。研发目录、原始素材、附件和可执行文件不导入。

默认需要在产品中心进入 NSAG 的知识库审核，选择适用版本和允许引用的原文段落。摘录必须完整落在同一分块内，不超过 4096 字节。只有审核通过的内容进入售后检索。源文档发生变更后，原有批准自动失效。通用 WeKnora 文档库仍包含未审核资料，请限制访问和分享范围。

## 可选的源码仓库

默认只拉取 NSAG 知识库，照常导入版本和发布依据。未配置源码时不创建仓库关联，也不要求准备源码镜像。已有的本地仓库和历史模块快照会保留。

在「产品中心 → NSAG → 工单与源码」添加或编辑源码仓库。适用版本由产品中心维护，同步不会扩大范围。若要持续覆盖未来的 7.0 版本，请选择 `7.0.x` 系列。关闭源码查询会停止导入该仓库的新快照，并保留历史映射。

- 使用本地镜像时，Git 地址留空。先用以下命令查看参与定时拉取的仓库标识，再为每个标识传一次 `--module`。脚本只接受固定清单中的仓库。
- 填写 Git 地址后，使用产品中心的「在线拉取」更新该仓库。版本清单只登记适用版本的标签和预期提交。需要在线拉取并验证新提交后，才能按版本查询。定时脚本不会再拉取同名本地仓库。启用下述在线源码调度后，已配置地址的仓库独立刷新。

```sh
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -list-source-modules
# 仅当输出为 ["console","nsag"] 时使用此示例
python3 -B cmd/aftersales-sync/fetch_nsag.py "$DATA/git" --module console --module nsag
```

## Git 文档配图

机器人可同时配置 `-git-image-repo`（知识库 bare 镜像绝对路径）和 `-git-image-approvals`（审核清单绝对路径）。清单为 JSON 对象，键为 Git 仓库内的相对图片路径，值为该 Git blob 的完整 SHA-256。只关联当前已审核原文中的本地 Markdown 或 HTML 图片链接，支持 PNG、JPEG。未经审核、内容变化、链接删除或原文撤回时，对应图片不会进入回复。`aftersales-bot -mode check` 返回链接、通过审核和不可用数量以及当前原文绑定结果。更新审核清单后重启机器人；已有审核哈希的配图随发布提交自动更新对应原文。输入截图是否发送给模型仍由智能体模型的图文配置决定。

## 试点服务的定时全文发布

已启用 NSAG 全文发布的试点服务通过 macOS 用户 LaunchAgent 每小时运行一次 `service.py sync`，调用仓库中的 `scheduled_nsag.py`。定时任务共用服务的数据目录，使用其中的 `bin/aftersales-sync`、`state/weknora.sqlite` 和 `git/`。仍使用摘录审核时沿用下方流程。

升级时先更新 `bin/aftersales-sync`，再启用配套调度脚本。脚本把本次拉取的完整提交号作为 `-expected-commit` 传给发布程序。程序在读取、进入事务和结束事务前核对本地 `main`，即使没有增量也会核对。检查发现分支移动时本次发布失败，待下次重新拉取。手动发布可以同样指定已核实的 40 位提交号。

可在调用 `scheduled_nsag.py` 时增加 `--online-source-hosts git.example.com`（按实际允许的主机填写）。调度在知识发布尝试后单独读取所有启用产品的在线 Git 配置，调用与产品中心相同的拉取及版本固定提交校验。每个配置的仓库分别记录 `ready` 或 `failed`，无在线配置的产品记录 `not_configured`，结果写入私有 `state/git-sync/online-sources.json`。知识同步失败时仍会尝试更新已配置源码；失败不替换原已验证快照。无在线配置无需创建镜像。

定时任务先按产品配置列出启用的本地源码仓库，拉取知识后，再用该次知识提交的版本索引和产品中心的适用范围筛选各仓库需要的版本。仅拉取范围内已解析且本地缺少的标签。空列表跳过该仓库，未知仓库、无效版本或配置清单不一致会终止本轮。在线仓库使用产品中心的拉取入口。

下面的只读命令可核对本地仓库各自适用的网关版本，输出为按仓库标识分组的 JSON。它不会联系远端或修改发布状态。

```sh
commit=$(git --git-dir="$DATA/git/knowledge.git" rev-parse refs/heads/main)
"$DATA/bin/aftersales-sync" -db "$DATA/state/weknora.sqlite" -tenant "$TENANT" \
  -root "$DATA/git" -expected-commit "$commit" -list-source-versions
```

手动执行 `fetch_nsag.py --module` 仅指定仓库，仍会检查该仓库在索引中的全部版本。需要遵守产品中心的版本范围时使用上述定时发布流程。

定时任务在私有目录 `$DATA/state/git-sync` 原子更新 `status.json`。每次依次记录枚举本地模块、拉取知识、按需更新源码、全文发布。仅当拉取成功、发布程序正常退出、报告中的知识库和提交与本次操作一致，且包含全文发布和参考资料统计时，才更新最后成功时间和提交号。零变更也算成功。任一步失败保留同一租户、频道、产品和知识库上次成功的信息。手动发布本地镜像、审核文档和刷新独立资料卷不会更新这份记录。

管理服务通过以下环境变量读取记录，试点启动器已从现有配置注入。售后发布状态接口的 `data.git_sync` 只返回 NSAG 状态、时间、提交前 12 位和预定义阶段及错误类别。首次调度前为 `unknown`，不会用旧日志补写。若显示 `started`，仅说明已经开始且尚未记录结束。检查尝试时间和定时任务日志后再判断进程是否仍在运行。

```sh
export WEKNORA_SUPPORT_GIT_SYNC_ROOT="$DATA/state/git-sync"
export WEKNORA_SUPPORT_GIT_SYNC_TENANT="$TENANT"
export WEKNORA_SUPPORT_GIT_SYNC_CHANNEL="$CHANNEL_ID"
export WEKNORA_SUPPORT_GIT_SYNC_KB="$(cat "$DATA/config/git-kb")"
```

## 后续同步

采用摘录审核的部署可使用定时器串行运行下列两步。定时运行不再传入 `-create-from`。旧任务需升级同步程序并按当前绑定传递 `--module`，否则只会更新知识库镜像。

拉取失败时，`fetch_nsag.py` 在标准错误记录本地时间和时区、`stage=fetch`、仓库标识、尝试次数、失败类别与是否重试。仅在固定主机的 SSH 建连超时时使用相同命令再试一次。主机密钥校验失败、权限不足、进程超时和其他 Git 错误均不重复拉取。任一仓库最终拉取失败时停止本轮导入，继续使用上次成功的发布快照。

```sh
python3 -B - "$DATA" "$DB" "$TENANT" <<'PY'
import json, subprocess, sys
from pathlib import Path
data, db, tenant = sys.argv[1:]
sync = [data + "/bin/aftersales-sync", "-db", db, "-tenant", tenant]
modules = json.loads(subprocess.check_output([*sync, "-list-source-modules"]))
args = [arg for name in modules for arg in ("--module", name)]
subprocess.run([sys.executable, "-B", "cmd/aftersales-sync/fetch_nsag.py", data + "/git", *args], check=True)
kb = (Path(data) / "git-kb").read_text().strip()
subprocess.run([*sync, "-root", data + "/git", "-kb", kb], check=True)
PY
```

- 从固定的 GitLab 地址更新知识库 main，按同一提交内的 release-component-index.json 给指定的本地仓库补齐缺失标签。以清单和本地提交为准，不跟随远端移动已有标签。源码镜像仅包含所需版本的浅历史。
- 仅对启用且适用的本地仓库校验标签、提交和文件树。未确认发布的新增版本保留为草稿。组件缺项、未解析或索引未收录的标签不补猜。保留人工内容及既有历史版本，清单缩减不会自动删除已登记的版本。
- 逐路径比对 blob、导入格式和本机文档指纹。内容或导入格式变化时重新分块并更新全文索引，删除撤除源文档与旧索引，重命名按删旧增新处理。未改动的文件保留上次写入的提交。不要直接在知识库编辑受 Git 管理的文档。
- 首次切换到 `local-port-v1` 时，已导入的 `00_产品事实/系统管理/系统内部网络.md` 会单独重建一次。即使 Git 提交相同，首次同步也可能出现 `updated=1`。文档 ID、Git blob 和原有版本限制保留。若本机内容已被人工修改，仍会报冲突。
- 仅该手册“端口映射表”固定六列中的首列会提取端口。完整的 HTTP(S) 回环监听地址转换为“本机端口”和原数字。带路径、凭据、查询参数或片段的地址不提取，整篇继续脱敏后入库。验收时在同一适用版本下核对检索结果和 `read_document` 原文，再同步一次确认无重复更新。
- 导入事务包含产品修订、知识库、分块、来源记录和全文索引。检测到人工冲突、空目录或源码校验失败，会停止本轮导入，保留上次成功的数据。修复源仓库、清单或人工冲突后重跑。不要为解决冲突强制改写标签。
- 写入前会在取得 SQLite 写锁后重新核对本地 `main`。如果提示“知识库 main 已更新”，用当前镜像重新运行同步即可。若跟踪记录与文档的 Git 来源不一致，或带有完整 Git 来源的文档丢了跟踪记录，同步将报冲突。先核对导入记录与备份，避免用旧任务覆盖新版资料或重新发布已撤回的内容。
- 输出 JSON 中的 added、updated、removed、unchanged 为本轮文档计数。releases.repositories 统计已校验的本地仓库，releases.mappings 统计适用的本地和远程映射。missing 和 unresolved 只统计已启用且适用的组件。重复运行相同快照时，前三项为 0，revision 不变。

## 可选的 Git 全文发布

如果上述两个目录里的全部导入文档都允许用于售后答复，可以在首次接入或后续同步命令中显式加上 `-publish-full`。定时任务要持续自动发布，需每次传入该参数。

```sh
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -root "$DATA/git" \
  -kb "$(cat "$DATA/git-kb")" -publish-full
```

- 只发布当前 NSAG 专用 Git 文档库中由本次快照追踪并通过校验的文档。**原有 Git 摘录会扩展为全文，未审核的 Git 文档也会发布**。已有审批记录保留原适用范围，其余文档继承绑定范围。检索时仍执行脱敏。手工添加的资料、FAQ、Wiki 和其他库的审批不变。
- 同步和发布共用一次事务。文档更新后重算指纹，删除时撤回，内容和审批均未变化时不改写审批记录。发布失败会回滚本轮同步。移除开关仅关闭后续自动发布，已发布的内容需在产品中心调整或撤回。
- 启用时 JSON 额外返回 `published_git_documents`（当前发布的 Git 文档总数）和 `publication_changed`（本轮是否更新审批记录）。`revision` 仍表示产品修订号。
- `-refresh-links -publish-full` 仅用于同一快照的链接回补。如果版本、正式文档或查证资料发生变化，回补会回滚。去掉 `-refresh-links` 后重新同步。仅更新查证资料时，`publication_changed` 可以为假。

### 回退 Git 知识并恢复自动发布

本机 SQLite 的 `support_git_publications` 从首次成功的全文同步开始记录。常规同步即使正文没有变化，也能建立第一条记录，之后相同输入不会重复写入。管理端在“机器人与知识来源”分开显示本机 Git 全文发布、最近定时同步和机器人加载记录。只有最后一项能说明机器人读到的发布版本。

回退仅适用于同一租户、NSAG 知识库和绑定曾成功全文发布的 Git 提交。目标的版本清单必须与当前 main 一致，产品档案和源码映射必须已经同步。客户端知识卷、独立工单索引、源码和其他库保持原样。Git 浅镜像更新前会将旧 main 保存在本机 `refs/weknora/knowledge/<SHA>` 下。这个引用只保留对象，不能充当发布记录。旧数据库备份、单篇文档的提交号、机器人加载时间也不能代替成功发布记录。

沿用上文的 DATA、DB 和 TENANT。下例使用试点的 `config/git-kb`，首次接入示例使用 `git-kb`。先在数据库副本验证。正式切换前备份当前库。用以下只读查询找到本库的完整提交号。

```sh
KB="$(cat "$DATA/config/git-kb")"
python3 -B - "$DB" "$TENANT" "$KB" <<'PY'
from pathlib import Path
import sqlite3, sys
db = sqlite3.connect(Path(sys.argv[1]).resolve().as_uri() + "?mode=ro", uri=True)
for row in db.execute("""SELECT id,revision,commit_sha,pinned,datetime(recorded_ms/1000,'unixepoch')
    FROM support_git_publications WHERE tenant_id=? AND kb_id=? ORDER BY id DESC LIMIT 20""", sys.argv[2:]):
    print(*row)
PY
```

选择目标后，将完整提交号赋给 TARGET。在 Bash 或 zsh 中预览。检查源文件差异、正式文档的增减、更新数量、查证资料和版本清单。Git 差异仅在本机核对。

```sh
REPO="$DATA/git/knowledge.git"
MAIN=$(git --git-dir="$REPO" rev-parse --verify refs/heads/main)
git --no-replace-objects --git-dir="$REPO" diff --no-ext-diff --no-textconv --stat "$MAIN" "${TARGET:?请指定历史提交}"
ARGS=(-db "$DB" -tenant "$TENANT" -root "$DATA/git" -kb "$KB" -publish-full)
"$DATA/bin/aftersales-sync" "${ARGS[@]}" -expected-commit "$MAIN" -restore-commit "$TARGET"
```

预览会在写事务中执行导入、重算审核、重建检索并检查加载，最后撤销该事务。返回的 `preview=true`、`publication_revision` 和 `pinned` 表示预期结果。核对后单独设置 PLAN 为本次预览给出的完整 64 位摘要。计划摘要用于核对同一批变更，操作者须有本机数据库写权限。

```sh
"$DATA/bin/aftersales-sync" "${ARGS[@]}" -expected-commit "$MAIN" -restore-commit "$TARGET" -approve-plan "${PLAN:?请核对回退预览}"
```

返回 `preview=false`、`pinned=true` 后，新的全文审核修订已经生效。该库的普通导入、自动发布、链接回补和指定文件重处理都会被拒绝。定时任务仍可抓取 main，发布阶段会报告暂停。管理页可查看回退状态。保留 Git 分支、人工审批和其他资料。若当前 Git 文档仅有摘录、已撤回、范围与目标不符，或移除文档会丢失单独的范围限制，须先核对差异，不能直接套用历史审批。

恢复前再次确认本地 main 是否为准备发布的版本。重新预览，检查暂停期间的变更。只有核对完成后才将新的摘要赋给 RESUME_PLAN 并执行最后一行。

```sh
MAIN=$(git --git-dir="$REPO" rev-parse --verify refs/heads/main)
"$DATA/bin/aftersales-sync" "${ARGS[@]}" -expected-commit "$MAIN" -resume-main
"$DATA/bin/aftersales-sync" "${ARGS[@]}" -expected-commit "$MAIN" -resume-main -approve-plan "${RESUME_PLAN:?请核对恢复预览}"
```

返回 `preview=false`、`pinned=false` 后，核对当前知识发布和下一次机器人成功加载。切换失败会同时撤销本轮文档、索引、查证资料、审核、产品变更和发布记录。主分支、审批或产品配置在预览后变化时须重新核对。暂停期间不要换用不识别该保护的旧版同步程序。

### 重新处理未变更的 Git 文件

更新导入规则后，可在已有全文发布库的一次同步中追加 `-refresh-blob <完整的 40 位 Git blob ID>`，多个文件可重复指定。先核对当前库的全文发布范围和目标文件，备份数据库，在副本上验证。此参数需要 `-publish-full`，仍执行该命令原有的同步及全文发布流程，会扩展摘录和未发布文件。它只指定额外重读的对象，不会把查证参考变成可引用的知识。

同步先校验旧指纹，再按当前 Git 快照重读。只有重新处理后正文发生变化才重建索引和发布指纹。相同输入重跑应显示 `updated=0` 和 `publication_changed=false`。完成后从定时任务中省略该参数。

### 产品查证参考

开启 `-publish-full` 后，同一事务按 Git 路径和 blob 同步独立参考集。返回的 `git_references` 是参考文件数。参考集包括根目录的 AGENTS.md、README.md、NSAG 各技能说明与 Markdown 参考、模块登记与事实表、两类业务目录的原始素材 Markdown、授权厂商目录与漏洞核验快照。版本清单仍用于导入版本和组件。脚本、研发工作目录、二进制附件及外部数据库不在参考集中。

启用产品和版本范围内有唯一可用 Git 知识库时，智能体用 `product_guide` 和 `product_skills` 了解规则和技能目录。目录中的每项包含由发布路径确定的 `name` 和 `path`。当技能文件头的名称一致、用途字段长度合规且解码后通过脱敏检查时，附带 `description`。专项问题可先按用途阅读相关技能，普通资料查询可直接查正式文档。按需调用 `search_product_references` 和 `read_product_reference` 检索、阅读脱敏后的静态文本。所有结果标记 `reference_only`，只作查证线索，不产生可用于群答复的引用编号。正式文档仍按原审批和版本策略检索。撤回或更新参考资料后，缓存随发布输入变更失效。

## 机器人

启用售后答复后，`search_product_knowledge` 对已全文发布且当前版本适用的 Git 文档返回 `readable`、`document_id` 和命中段号 `match_start`。同一文档只返回排名最高的片段，超出摘要预算的文档列为可读线索。使用 `read_document` 从第一页或指定的 `start` 开始阅读，按 `next_start` 继续。使用 `related_documents` 中的编号和可选章节位置读取同库关联文档。引用使用实际段落的 `evidence_id`，文档编号、链接和线索本身不能作为依据。文档授权只在本轮相同产品、对象和版本范围内有效。

源码查询可选。为 `aftersales-bot -mode serve` 增加 `-source-root "$DATA/git/sources"` 后，机器人按产品中心配置读取快照。指定现场版本时须核对模块及其登记提交，未指定版本时可定位通用仓库快照。参见[在线拉取与查询范围](../aftersales-bot/README.md#在线拉取)。仅查到关键词不足以确认功能、兼容性或故障根因。

## 独立的 NSAG 资料

以下导入按需运行。虚拟机只用于读取客户端资料与工单范围。先核对 SSH 已有的主机指纹、路径和读取身份。客户端导入需要源端 Python 3.11 和 PyYAML，生成于工作区的 `.weknora-service/state/client/knowledge.sqlite`。工单投影仅含编号、项目号、分类和补丁映射。不要将服务私有目录、镜像或登录信息提交到 Git。

```sh
umask 077
DATA="$(cd ../.weknora-service && pwd)"
python3 -B cmd/aftersales-sync/fetch_client.py "${NSAG_VM:?请设置只读 SSH 目标 user@host}"
python3 -B cmd/aftersales-sync/fetch_scope.py "$NSAG_VM" "$DATA/issueindex"
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -root "$DATA/git" \
  -kb "$(cat "$DATA/config/git-kb")" -publish-full -bind-issue-index
```

`-bind-issue-index` 仅在需要首次绑定 nsag-redmine 时使用，已有绑定范围不会扩大。后续由产品中心维护，常规每小时 Git 同步无需这个参数。单独的知识卷和源码快照不跟随主库更新。

客户端、辅助网关仓库按私有 JSON 清单映射仓库名到 40 位提交号。获取时使用 `--pins` 指定清单，必要时使用 `--only` 选择一批仓库。脚本只接受登记项目并校验提交，整批验证成功才切换清单。未提供 `--pins` 时只检查已安装的镜像。

```sh
python3 -B cmd/aftersales-sync/fetch_client_sources.py "$DATA/git/client-sources"
python3 -B cmd/aftersales-sync/fetch_client_sources.py "$DATA/git/gateway-sources" --gateway
```

机器人 `check` 和 `serve` 使用相同的资料路径，按需传入以下参数。原子替换本地快照后，先用 `check` 检查，再重启对应的机器人进程使其重新绑定资料指纹。

| 参数 | 用途 |
| --- | --- |
| `-nsag-client-kb "$DATA/state/client/knowledge.sqlite"` | 客户端产品范围和现场方法须先查再读。实现卡和历史统计仅作线索 |
| `-nsag-client-sources "$DATA/git/client-sources"` | 可独立于客户端知识库挂载。产品已启用并绑定适用的 `nsag-client-sources`、具备对应的 Git 发布范围且用户明确要求查源码时，才可定位客户端快照。不能用快照推断现场发行版本 |
| `-nsag-module-sources "$DATA/git/gateway-sources"` | 配合产品资源 `nsag-module-sources` 查询 APISIX、PPS、VPN、SPA 补充仓库，不能替代发布版本 |
| `-nsag-issue-index "$DATA/issueindex/nsag-redmine.json"` | 按工单号或完整补丁名查范围，结果不能证明正文和附件 |
| `-nsag-kws <KWS 可执行文件绝对路径>` | 可选。使用本机身份，限原问题明确指定且在范围内的项目和工单，逐单核实实时状态。失败后保留离线索引 |
| `-nsag-kws-evidence` | 默认关闭。要求显式设置 KWS 与单群 `-chat`。使用有相应读取权限的服务身份，按本条消息明确要求核对单个工单的正文或具名小型文本附件。无权、未读、未核实和已取证分开记录 |

查询前要确认工单归属。产品冲突时先澄清。单独发单号或工单链接后再补充产品，只能关联本地索引。消息明确指定完整补丁号时，按对应补丁目录核对，同一张单在其他补丁下的记录不能代替本次结果。目录命中无法证明现场已经安装。

## 独立资料成组刷新

已有源码镜像后，可以用以下方式代替分别替换两个资料文件。主库 Git 增量任务保持独立。仅在需要刷新时从可读上游投影客户端和工单索引，源码只核对本地清单及提交，不从线上机器人拷贝工作区或登录信息。

```sh
umask 077
DATA="$(cd ../.weknora-service && pwd)"
ROOT="$DATA/state/snapshots"
python3 -B cmd/aftersales-sync/refresh_snapshots.py --root "$ROOT" \
  --vm "${NSAG_VM:?指定只读 SSH 目标}" \
  --client-sources "$DATA/git/client-sources" --gateway-sources "$DATA/git/gateway-sources"
python3 -B cmd/aftersales-sync/refresh_snapshots.py --root "$ROOT" --status
CURRENT="$(cd "$ROOT/current" && pwd -P)"
```

一次解析 `current`，将 `$CURRENT/knowledge.sqlite` 与 `$CURRENT/nsag-redmine.json` 分别交给同一机器人进程。刷新失败保留上个可用版本，查看 `error_source`。若 `needs_reload` 为假且启动配置未变，无需打断服务。若为真，在无处理中消息时使用上述路径执行预检并重载。

机器人成功连接 Stream 后才记录 `support_snapshot epoch=… binding_revision=… version=…`。在本次启动追加的日志中核对频道的连接序号和绑定修订号。将该行的完整 64 位 `version` 赋给 `LOADED_VERSION`。它来自进程实际打开的两份投影和已配置的源码清单。不要用预检、管理页上的缩写、磁盘目录名或 `status.json` 的目标版本代填。

```sh
python3 -B cmd/aftersales-sync/refresh_snapshots.py --root "$ROOT" \
  --ack-loaded "${LOADED_VERSION:?填入本次连接的完整版本}" \
  --client-sources "$DATA/git/client-sources" --gateway-sources "$DATA/git/gateway-sources"
```

确认命令仅在本地复核投影、清单和对应的 Git 对象。历史快照如未挂载某一类源码，应省略对应参数。漏传已挂载的目录、清单发生变化或镜像缺失时，命令保留原有加载记录。先核对实际版本和镜像，再决定是否重载。

管理服务设置 `WEKNORA_SUPPORT_SNAPSHOT_ROOT`、`WEKNORA_SUPPORT_SNAPSHOT_TENANT` 和 `WEKNORA_SUPPORT_SNAPSHOT_CHANNEL` 后，匹配频道的管理员可在「售后中心 → 发布与来源」查看快照刷新与重载记录。未绑定时不读私有状态。确认记录不代表实时在线。

## 售后多路检索和知识缺口

SQLite 售后试点可复用已绑定文档库的本地 Ollama embedding 与摘要模型，正式原文先独立发布。首次启用时使用已有文档库 ID，并确认已配置的模型可用。

```sh
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -kb "$KB" \
  -index-vectors -enable-workflow-indexes
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -kb "$KB" \
  -build-wiki -wiki-limit 8
```

`-index-vectors` 按已审核分块修订和 embedding 模型修订增量索引。`-vector-limit` 可限制单次新索引数量。没有新分块时不会重新生成向量。`-build-wiki` 用摘要模型从同一适用范围的已发布原文生成专题与导航，保留原文修订；正式答复仍读取原文。定时脚本可加 `--workflow-indexes`，在 Git 同步完成后分批更新语义索引与 Wiki，单独记录派生索引状态。不要在批量 Wiki 发布期间同时进行要求固定发布快照的群测。

按需源码查证只读取已确认发布版的固定提交。具体错误或修复经验需要历史工单时，先按错误词查询，再读取匹配范围内的工单。KWS 返回需登录或访问失败时保留实际状态，历史案例不直接证明当前现场根因。

维护人员可按以下方式取得待办。记录包括原问题、产品/版本、查证状态、缺口原因、当前发布版本、出现次数和预期验收依据。需补知识的事项沿原有 Git 审核流程更新，检索或源访问问题先修复对应能力。

```sh
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" -list-gaps
# 已独立核实、原文已发布且原问题通过回归后
"$DATA/bin/aftersales-sync" -db "$DB" -tenant "$TENANT" \
  -resolve-gap "$GAP_ID" -resolution-path "$GIT_DOCUMENT_PATH" -evaluation-ref "$PASSING_CASE_ID"
```

关闭时校验对应产品和版本的正式 Git 原文可读，并保存通过的评测编号。维护人员负责确认评测确已通过。此命令不会自行新增或修改正式知识；同一问题再次出现时重新进入待办。

## 查证失败定位

按机器人日志中 `support_trace` 的 `turn` 关联同轮事件。只记录阶段、结果、计数、耗时及段落摘要标识。不要把原始问题、凭据或全文放进日志。按以下顺序排查。

1. 查看发布状态和范围。正式文档总数与未指定版本可检索数分别统计。`no_eligible_sources` 表示当前产品、版本、用途和路由下没有候选，不能据此判定整个库没有资料。
2. 比较 `empty`、`leads_only`、`off_target` 及 `partial`，再检查有没有读取原文或客户端页面。检索摘录已有依据时可以直接回答。
3. 核对 `guidance`、`repair`、`execute`。提示对象不符或无依据时最多按原证据修订一次。`sdk_turn_failed` 表示 SDK 未完成，`invalid_model_result` 表示返回结构无效。
4. 核对 `delivery` 与转研登记记录。发送成功不代表研发已处理。回执未知时先查状态，避免重复通知。

## 验证

```sh
python3 -B -m unittest discover -s cmd/aftersales-sync
python3 -B internal/aftersales/clientkb/test_fetch_client.py
python3 -B internal/aftersales/issueindex/test_fetch_scope.py
go test -tags sqlite_fts5 -race ./cmd/aftersales-sync ./cmd/aftersales-bot ./internal/aftersales/...
```
