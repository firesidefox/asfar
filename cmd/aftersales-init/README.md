# 初始化售后试点知识库

在 WeKnora 仓库根目录运行。目标目录须已存在，数据库路径必须是新文件。初始化会迁移 SQLite、创建租户和一个售后智能体，为每个产品建立独立的原生文档知识库，并把分块和关键词索引写入本地。无需在线模型或钉钉凭据。

**传入的资料会立即按指定范围发布。** 只传入已经审核且可以向试点群披露的文件。每个产品的文件共用同一个范围，`7.0.28` 表示指定版本，`7.x` 表示版本系列，`all` 限用于确认适用所有版本的资料。

## 单个产品

将示例路径替换为实际资料路径。可重复使用 `-file`，每份文件须为 UTF-8 编码的 `.md`、`.markdown` 或 `.txt`，上限 20 万字。文档标题采用文件名，原文件的 SHA-256 保存在知识记录的 `file_hash` 中。

```sh
go run -mod=readonly -tags sqlite_fts5 ./cmd/aftersales-init \
  -db ./pilot.sqlite -tenant 42 -agent support-agent \
  -product NSAG -name NSAG -scope 7.x -file ./manuals/nsag.md
```

## 多个产品

用 `-catalog` 替代单产品参数。示例清单 `products.json` 中的相对路径以清单所在目录为起点。

```json
[
  {"code":"NSAG","name":"NSAG","scope":"7.x","files":["manuals/nsag.md"]},
  {"code":"AISG","name":"AISG","scope":"all","files":["manuals/aisg.txt"]}
]
```

```sh
go run -mod=readonly -tags sqlite_fts5 ./cmd/aftersales-init \
  -db ./multi.sqlite -tenant 42 -agent support-agent -catalog ./products.json
```

## 接入和维护

- 如需登录管理试点空间，可另传 `-owner-email` 并通过环境变量 `WEKNORA_SUPPORT_OWNER_PASSWORD` 注入独立密码。默认不创建登录用户。
- 成功后标准输出以 JSON 返回租户、智能体、产品和知识库 ID，以及文档与分块数量。使用同一数据库、租户和智能体配置 `cmd/aftersales-bot` 的渠道与排班，产品 ID 以输出值为准。
- 导入是一次性操作，后续修改本地源文件不会同步。初始化命令不会覆盖已有数据库。

### 在管理页维护资料

售后机器人可直接检索已发布的分块。初始化命令不会创建模型或存储实例。要在管理页维护本地试点的资料，请先完成以下设置。

1. 用同一试点数据库启动 WeKnora 后台 `cmd/server`，设置 `STORAGE_TYPE=local` 并启用自动迁移（`AUTO_MIGRATE=true`）。后台会补齐租户默认存储和未绑定知识库的 `storage_backend_id`。已有试点也可这样补齐，无需重建数据库。仅运行 `aftersales-bot` 不会执行这一步。
2. 在该空间配置可用的 Ollama 对话模型（`KnowledgeQA`）和嵌入模型（`Embedding`）。以有管理权限的账号逐库调用原生接口 `PATCH /api/v1/knowledge-bases/{kb_id}`，首次绑定下列两个字段。值使用 WeKnora 模型记录的 ID。

   ```json
   {"summary_model_id":"<对话模型 ID>","embedding_model_id":"<嵌入模型 ID>"}
   ```

   已有文档时允许首次填入空缺的嵌入模型，绑定后不能直接换用其他嵌入模型。绑定本身不会为已有分块生成向量。
3. 在管理页确认两个模型和本地存储已绑定，再编辑知识中心的文档。内容变更后，等待解析完成并在产品中心重新审核发布。
