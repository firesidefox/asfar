# NSAG 评测集维护

本目录管理评测输入和隔离回放。默认离线，只有显式启用 `replay.py --live-deepseek` 才会调用外部答题模型。所有命令都不发群消息，也不写入知识库。

| 统计范围 | 选择参数 | 题数 | 轮数 | 图片数 |
|---|---|---:|---:|---:|
| 原有 14 个在用套件 | `--suite baseline` | 253 | 328 | 28 |
| 现场原题 | `--suite field-regression` | 1 | 1 | 0 |
| 原创合成回归 | `--suite synthetic-regression` | 2 | 5 | 0 |
| 清点全部 | 不传筛选参数 | 256 | 334 | 28 |

原有基线包含视觉、客户端、高难和独立留出集，排除聚合入口和 200 道已归档冷冻题。现场题和合成题分别报告，维持 253 题验收分母。原题中的主备差异发生在访问同一后端时。合成题分别覆盖对端心跳异常、四轮 Host 配置验证，来源均标为“合成回归”，待独立校准。

## 离线命令

在 WeKnora 仓库根目录运行，使用装有 PyYAML 的 Python 3.10 或更新版本。下例指向本机原有评测仓库，其他环境将 `PYTHONPATH` 指向相同提交的 `backend/eval_tools`。冻结提交为 `d590f6ba643f4706e9931c4095986fe763c6aa5d`，须保留原有图片。

```sh
export PYTHONPATH="$PWD/../.weknora-service/evaluation/tmp-20261217-nsag-evals-console/backend/eval_tools"
DIR=cmd/aftersales-eval/nsag
python3 -B "$DIR/registered_cases.py"
python3 -B "$DIR/registered_cases.py" --suite baseline
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --list
python3 -B "$DIR/registered_cases.py" --selector FIELD-20261218-HA-PING-001
python3 -B -m unittest discover -s "$DIR" -p 'test_registered_cases.py'
```

用 `--suite` 选套件，用 `--selector` 选精确题号。两个参数都可重复，取所选套件与题号的交集。缺少任一指定题号会报错。单道纯文本单轮题可以直接打印提问，多轮或视觉题通过导出保留全部输入。导出使用新文件，示例中的日期和描述可按批次调整。

```sh
OUT="$PWD/../.weknora-service/evaluation/tmp-20261218-nsag-supplement-input.jsonl"
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --export "$OUT"
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --verify "$OUT"
```

## 回放与判分隔离

1. `--export` 按套件清单、题目清单、原始轮次的顺序逐轮输出 JSONL。每行只含 `suite`、`case_id`、`turn_id`、`turn_index`、`input_fingerprint`、`user`、`images`。图片按原顺序用 SHA-256 标识，原图存入相邻的 `<输出文件名>.assets/`，文件名即摘要。文本题的图片列表为空。保留导出文件和图片在本机私有目录。
2. 同一题使用同一会话。每轮仅发送当轮 `user` 和对应图片，收到回答再发下一轮，换题时重置会话。题号、套件名和指纹仅供回放器关联记录，不拼入提示词。可以跨题并发。
3. `--verify` 用相同选择条件重新构造输入，逐字节核对 JSONL 和图片。意外添加评分字段、改写问题、打乱顺序或更换图片都会导致失败。
4. 独立判分进程使用 `registered_cases()` 读取规范化原题和判据，通过 `eval_cases.iter_turns()` 获取判分字段。按题号、轮号、轮次及输入指纹核对答卷。不要把这两个接口的原始返回值给答题端。缺轮、工具执行异常和未判定结果单独记录。

## 仅回放新增用例

沿用上面的 `PYTHONPATH` 和 `DIR`。必须选择现场或合成补充套件，或用 `--selector` 指定其中的题号。此入口拒绝基线与图片，默认只校验所选输入。

```sh
python3 -B "$DIR/replay.py" --suite field-regression --suite synthetic-regression
python3 -B -m unittest discover -s "$DIR" -p 'test_replay.py'
go test -tags sqlite_fts5 -mod=readonly -count=1 -run '^TestNSAGReplay' ./internal/aftersales
```

以下可选命令会使用已安装的 Codex SDK 和本机频道所绑定的 DeepSeek Flash，消耗模型额度。需先确认可向该模型发送问题及售后工具允许的查证内容。每次使用新的私有输出文件。

```sh
DATA="$PWD/../.weknora-service"
python3 -B "$DIR/replay.py" --suite field-regression --suite synthetic-regression \
  --live-deepseek "$DATA" --out "$DATA/evaluation/tmp-20261218-isolated-responses.jsonl"
```

答题端仅接收所选纯文本问题和本地关联标识，逐轮将用户原文交给售后服务。服务加载只读 D 组发布、客户端与离线工单投影，使用临时数据库和模拟发送端。无需为回放启用真实工单、源码读取或转研。换题时切换独立提问人。未找到匹配的售后频道、模型或快照时终止。

结果 JSONL 按输入指纹关联每轮的 `snapshot`、`simulated_reply`、`trace`、`composed` 和 `execution_failed`。成文、投递与业务答对分别核验。运行失败时结果可能只包含部分轮次，独立判分前需检查轮次完整性。

## 新增与复核

在 `cases/library/` 新建与题号同名的单题 YAML，并按顺序加入对应清单。现场题保留原文和来源，合成题使用 `SYN-` 前缀、`source: 合成回归` 和独立的 `synthetic-regression-cases.yaml`。每轮在 `user` 中只写当时已知的信息，在 `expected`、`judge_context` 和 `checks` 中维护判据。沿用上游 `eval_cases` 校验，测试后用 `--list` 检查新题归属。

程序会在任何筛选之前检查题号、轮号、合成题来源和冻结基线。基线摘要覆盖套件与轮次顺序、输入和评分指纹。发现变化先检查检出提交和图片，新增现场或合成题无需改动该摘要。需要更新验收基线时另行评审旧新题目、图片与判据的差异，保留旧版以供复测。
