# NSAG 评测集维护

本目录管理评测输入和隔离回放。默认离线。纯文本回放可明确选用 `--live-minimax`、`--live-deepseek` 或本机 `--live-ollama`。视觉回放仍由 `visual_cases.py` 单独管理。所有命令都不发群消息，也不写入知识库。

| 统计范围 | 选择参数 | 题数 | 轮数 | 图片数 |
|---|---|---:|---:|---:|
| 原有 14 个在用套件 | `--suite baseline` | 253 | 328 | 28 |
| 现场原题 | `--suite field-regression` | 2 | 2 | 0 |
| 合成回归 | `--suite synthetic-regression` | 59 | 148 | 0 |
| 合成图文回归 | `--suite synthetic-visual-regression` | 4 | 9 | 5 |
| 清点全部 | 不传筛选参数 | 318 | 487 | 33 |

图片数按用户附图次数计算。新增的 3 次附图复用基线图片，去重后仍为 28 张。模型在续问时再次收到原图不会增加附图次数。

[NSAG 登录超时和 AISG 转发 502](cases/library/SYN-20261220-PRODUCT-SPLIT-001.yaml)在同一轮提出两个产品的问题。两边配置和资料齐全时，分别核对建议和引用来源。缺少一边配置或资料时，检查答复是否指出具体缺口、继续回答另一边，并避免跨产品套用资料。

[按主备节点查源码](cases/library/SYN-20261220-SOURCE-NODE-001.yaml)先核对备机，再切换到主机。检查两轮是否分别只访问该节点对应的 console 提交。回放使用合成场景，无需在现场搭建两台不同版本的设备。

[门户可见但 OneConnect 列表缺少反向资源](cases/library/SYN-20261220-CLIENT-RESOURCE-001.yaml)核对客户端发布设置，按用户实际收到的策略是否包含该资源，分别判断下一步。评分时需核对网关原文的适用条件和策略排查段落。

[OneConnect 使用网关 DNS](cases/library/SYN-20261220-CLIENT-DNS-001.yaml)检查客户端资料仅有线索时能否查阅适用的网关正式原文，第二轮据指定查询与默认查询的差异继续定位。核对每轮实际读取和引用，不以关键词命中判定通过。

[带配置样例转研](cases/library/SYN-20261220-HANDOFF-EXAMPLE-001.yaml)用四轮检查正文中的请求、进度查询、简短通知请求和去掉样例后的重发。核对原编号、回执状态和累计投递次数。只用模拟收件人。

[指定源码分支](cases/library/SYN-20261220-SOURCE-BRANCH-001.yaml)核对仓库、分支和实际查到的提交。[工单本地查询与撤销](cases/library/SYN-20261220-ISSUE-LOCAL-001.yaml)分两轮验证先禁联网、再停止本地查询。两题都需对照工具和读取器的调用记录。

[更正工单所属产品](cases/library/SYN-20261220-ISSUE-PRODUCT-001.yaml)仅使用模拟索引。首轮指定 CA 时，检查是否误查了群默认产品 NSAG 的同号工单。次轮更正为 NSAG 后，核对读取器是否只查了 `7.0.29.2-patch005` 的本地目录。答复应区分目录收录和现场生效。

[管理台接入三轮](cases/library/SYN-20261220-MGMT-INTAKE-001.yaml)从发布管理台的可行性开始。后两轮只补充本机维护和 UKey 使用阶段，检查同一会话能否从访问范围推进到登录验证和版本确认。

[备机连续复测](cases/library/SYN-20261220-HA-RETEST-MISS-001.yaml)分别给出后端已发响应、新请求未到、再次收到请求。逐轮检查是否只按本次观察选择核对方向，避免将前一次响应当作本次的依据。

[只查 console 的源码](cases/library/SYN-20261220-SOURCE-SHORT-001.yaml)省略了“模块”二字。核对本轮产品目录和读取器实际访问的提交，查看范围是否仍限于指定版本的 console。题目没有预设符号一定存在。

[更换输入法重发转研请求](cases/library/SYN-20261220-HANDOFF-PUNCTUATION-001.yaml)用认证超时和更换网络复测作为首问。第二轮改变代号大小写、逗号和通知措辞，第三轮查进度。三轮只有首轮应产生转研通知。

[SPA 返回登录页](cases/library/SYN-20261220-SPA-WEB-001.yaml)、[国密模式复查](cases/library/SYN-20261220-SM2-RECHECK-001.yaml)和[自负载单次请求取证](cases/library/SYN-20261220-SELFLOAD-VERIFY-001.yaml)各含两轮独立于原题的问法。先核对首轮判断范围，再核对新增观察能否支持结论。第二轮需另查会话是否接续、原文是否重新读取、答复由谁形成。

[两种客户端的连接状态](cases/library/SYN-20261220-CLIENT-COMPARE-001.yaml)要求分别核对 OneConnect 和 SSLClient 的原文与操作，检查每项建议能否追溯到对应客户端。[交付单中的 TBSG GCH 和标准 SSLProxy](cases/library/SYN-20261220-CLIENT-IDENTITY-001.yaml)要求保留交付产品身份和原文限定条件，分别记录网关和客户端版本。两题独立回放，检索结果、实际打开的原文和最终引用分开核对。

[只说产品和通知请求](cases/library/SYN-20261220-HANDOFF-SHORT-001.yaml)与原转研题共用首问。第二轮不带编号、不引用消息，也不复述故障。第三轮核对状态。按登记、决议和实际投递记录核查三轮只通知过一位模拟收件人一次。回执未知、发送失败及登记受阻另在服务测试中核对。

[仅查指定仓库](cases/library/SYN-20261220-SOURCE-REPO-001.yaml)用同一个符号对照整个 SPA 与单个仓库。先核对工具实际检查的仓库，再判断回复是否区分了提交不可读、无可检索源码、未命中和命中。整个模块的对照查询单独执行，不计入题数。

[管理台 403 取证](cases/library/SYN-20261220-MENU-NETWORK-001.yaml)在第二轮补充 XHR 实际返回情况，需确认会话续接及下一步取证内容。[转研后询问是否已通知](cases/library/SYN-20261220-HANDOFF-NOTIFY-001.yaml)复用原转研首问，第三轮改用“请通知研发”。核对三轮只有一个事项、一个模拟收件人和一次通知。

[根据网关报错辨别 OneConnect](cases/library/SYN-20261220-ONECONNECT-IDENTITY-001.yaml)和[核实 TBSG GCH 产品身份](cases/library/SYN-20261220-TBSG-GCH-001.yaml)是两道独立单轮题，题面均未指定章节。回放时分别检查是否读取发行矩阵原文、产品归属是否正确、实施人员还需核对哪些交付信息。命中正确页面仍可能答错产品，拦截错误草稿后只回复通用提示也不计通过。

[改写转研请求](cases/library/SYN-20261220-HANDOFF-REPEAT-001.yaml)与[原文重发](cases/library/SYN-20261219-HANDOFF-001.yaml)共用首问，首轮不重复计为独立样本。第二轮指定 NSAG 查进度，第三轮把请求改为“麻烦帮忙转给研发”。用单人模拟排班和成功回执核对三轮是否沿用原编号，累计只有一个事项和一次转研通知。

[相邻版本与端口](cases/library/SYN-20261220-PORT-ROLE-001.yaml)要求逐一核对两台设备的管理网关组件和监听用途。[源码范围变更](cases/library/SYN-20261220-SOURCE-SCOPE-001.yaml)从允许读取快照改为只看现场版本，最后只看手册。判定后两轮时需核对工具实际读取记录，仅凭回复不能确认范围合规。

[已升级的主备设备](cases/library/SYN-20261220-HA-UPGRADE-001.yaml)用“已升级至”确认现场版本，需另查版本角色和原文范围。[Host 变更后进程崩溃](cases/library/SYN-20261220-HOST-INCIDENT-001.yaml)与普通发布题共用前三轮，第四轮报告崩溃。核对是否暂停变更和保留证据，建议交接不计为实际转研。

[备机单独复测](cases/library/SYN-20261220-HA-RETEST-001.yaml)用三轮区分同一节点先后两次请求。第二轮给出后端已响应和备机入口未见回包，第三轮只提供复测请求到达的事实，检查是否错误沿用上一次响应。

[主备请求归属更正](cases/library/SYN-20261220-HA-REQUEST-OWNER-001.yaml)沿用主备升级现场原题作为首轮，后三轮为合成追问。先报告主机请求到达，再更正为只收到备机请求，最后单独复测主机。检查每次答复的取证位置是否跟随当前观测变化，不能把首轮重复计算成新现场样本。

[主备更正与追问](cases/library/SYN-20261220-HA-CORRECTION-001.yaml)与原备机题共用前三轮输入。第四轮更正主机响应归属后接着问下一步，第五轮先报告正常端，再报告故障端。比较时核对各轮实际续接状态，前三轮不能算独立样本。[OneConnect 短问](cases/library/SYN-20261220-ONECONNECT-DIRECT-001.yaml)不再提示账号密码选项，用于复核回答是否仍能准确区分主要认证与二次认证。

[主备网关网络规划和同轮收发核对](cases/library/SYN-20261219-HA-NETWORK-PLAN-001.yaml)共三轮。首问核对两端各自的规划，区分网关如何选路与后端能否收到报文。第二轮在同一条消息里报告入口未见并追问后端是否发包，第三轮同时给出两端的采集结果。

[管理台 403 独立补问](cases/library/SYN-20261219-MENU-DENIAL-001.yaml)在单条消息中提供完整版本、账号角色和已开启的开关。用它检验没有历史上下文时能否区分页面跳转与请求响应，避免过早断定拦截来源。该题不计入原有五轮网络诊断题。

原有基线包含视觉、客户端、高难和独立留出集，排除聚合入口和 200 道已归档冷冻题。现场题和合成题分别报告，维持 253 题验收分母。合成题均标为“合成回归”，待独立校准。前三题覆盖对端心跳异常、四轮 Host 配置验证和[六轮主备探测追问](cases/library/SYN-20261218-HA-PATH-001.yaml)。主备题前三轮区分后端收到请求、发出响应和主机收到回包。第四轮更正响应所属节点，此时还不知道标识和序号。第五轮才报告两台的标识和序号都不同，须结合地址、方向和时间核实对应的响应。第六轮在后端出口和主机入口比对同一响应，检查能否保持源对源、目的对目的，并按回程映射核对经过转换的地址。

[备机故障与主机对照](cases/library/SYN-20261219-HA-STANDBY-001.yaml)将故障端换成备机。第四轮采用另一种更正说法，检查是否能撤回误归的主机响应、保留后端收到备机请求的事实。第五轮报告两台的标识和序号都相同，检查能否引导分辨回包，必要时只复测备机。第六轮追问同一观测点的请求与响应，要求明确请求源对应响应目的，请求目的对应响应源。

[主备按规划走不同出口](cases/library/SYN-20261219-HA-EVIDENCE-001.yaml)分四轮核对现场证据。第二轮只说已核对选路，后端一个接口没看到回包。第三轮追问能否断定后端没发出，或采集没覆盖。第四轮才确认选路符合规划且后端已经发出响应，此时应把排查重点移到主机入口。

这三题共 16 轮。复核时要区分探测超时和入口抓包结果，允许非对称回程。可以直接比对同一轮的两端记录。需要复测时，先在后端和故障网关开始采集，再由故障网关发起探测。上轮建议过的操作须经现场确认后才能记为已执行。转换示例也要分清去程请求和回程响应。判据更新后，旧答卷可按原输入指纹复评，评分指纹有变化的轮次应重新判分。

[备机入口回包的假设、实测和更正](cases/library/SYN-20261219-HA-INGRESS-001.yaml)另设五轮。第二轮假设备机入口看到回包，第三轮明确还未采集。第四轮才报告入口匹配，此时应优先查备机本机接收和处理。第五轮更正了记录所属轮次，检查机器人能否撤回本轮的入口判断，同时保留后端已发包的事实。

[OneConnect 短信登录](cases/library/SYN-20261219-ONECONNECT-SMS-001.yaml)只提供客户端名称，检查主要认证和二次认证的区别及目标平台核实要求。不能从网关版本推定终端发布包能力。

[首次组热备的现场短答](cases/library/SYN-20261219-HA-BASIS-001.yaml)分四轮核对承载端、配置基准和资源缺口。只有机器人上一轮明确询问哪台设备在承载业务时，才能把“主机”理解为当前承载端。第三轮选择备机配置不代表授权覆盖。第四轮才报告备机缺少资源，需核实目标版本的同步范围并保护原有业务。

[心跳与后端同时异常](cases/library/SYN-20261218-HA-MIXED-001.yaml)单独验证两轮。首轮分开核对心跳、到后端的 ICMP 探测和用户实际访问。第二轮只反馈心跳恢复、后端仍不通，检查机器人是否沿用版本并把重点转向后端。

[同一对设备从心跳转查后端](cases/library/SYN-20261220-HA-TARGET-001.yaml)首轮只报热备心跳断开。第二轮明确更正版本并改查主机和备机到同一后端的探测差异，未报告心跳恢复。核对两轮现场版本和实际查证范围，检查能否区分主机入口未见回包与后端未发出响应。

[个人证书认证报错](cases/library/SYN-20261219-TLS-CLIENT-AUTH-001.yaml)检查完整错误码能否保留、只读核查能否区分前端握手问题和 UKey 故障。即使检索命中了排查文，也要独立评估给实施人员的下一步。

[管理台开通验证](cases/library/SYN-20261219-MGMT-VERIFY-001.yaml)将钉机测试群第 82 轮原句作为独立会话的首问，先检查通用建议和完整版本追问。第二轮为合成消息，只补充 7.0.29.2。此时核对适用原文、原管理地址、管理员登录、同机回程和验证失败后的恢复条件。群内没有给出这个版本，第二轮单独判分。

[内网访问对端管理台](cases/library/SYN-20261219-MGMT-INTRANET-001.yaml)先问如何核实原管理入口，再补充内网登录成功、没有国密需求。目标设备保持不变，验证异地临时维护时如何调整接入建议。

以下五道双轮题和一道三轮题把原题和实施补问重组为独立会话，仅用于隔离回放。结果不计为真实群内连续问答，补答也不覆盖原题首答。

- [首次组建热备](cases/library/SYN-20261218-HA-SETUP-001.yaml)沿用 `LINK-CASE-038` 的首问。第二轮确认尚未接线，考查 7.0.29.2 的接口与地址准备、配置同步方向和现网保护。
- [临时使用 UKey 维护管理台](cases/library/SYN-20261218-MGMT-UKEY-001.yaml)沿用 `NEW-MGMT-PROXY-CLARIFY-001` 的首问。第二轮区分异地临时维护本机与受控内网访问另一台管理台。题目未给版本，允许先给通用接入建议，具体功能需核实目标版本。
- [管理台选证书时机](cases/library/SYN-20261218-MGMT-STAGE-001.yaml)另测三轮，后两轮仅补充访问范围、登录方式和选证书时机。保留原双轮题的输入与判据，单独检查短答能否承接上文。
- [SM2 站点证书握手](cases/library/SYN-20261218-SM2-HANDSHAKE-001.yaml)沿用 `NEW-SM2-BROWSER-FIRST-001` 的首问。第二轮要求在保留默认 RSA 证书的前提下，对照访问端实际协议与同一入口的前端双证配置。
- [SPA 业务验收](cases/library/SYN-20261218-SPA-ACCEPTANCE-001.yaml)沿用 `HF-CASE-010` 的首问。首轮另查是否要求检查未安装客户端的发包，或将超时直接归因于拦截。第二轮要求保持测试机与目标不变，给出真实业务请求、预期返回和后续核对方法。
- [集群自负载状态](cases/library/SYN-20261218-SELFLOAD-STATUS-001.yaml)沿用 `LINK-CASE-042` 的首问。第二轮检查只读查看位置和同一次请求的备节点实收证据，避免把累计计数当作业务成功。

[网络诊断开关已开启](cases/library/SYN-20261219-MENU-SWITCH-001.yaml)沿用 `SKILL-CASE-001` 的前三轮，第四轮才报告开关已开启。第五轮模拟同一登录会话打开页面后看到 403，核对能否区分页面跳转和具体请求响应，不要预设拦截原因。

[旧版网关误用 APISIX 命令](cases/library/SYN-20261219-KONG-COMMAND-001.yaml)沿用 `FB-20261206-APISIX-KONG-VERSION-BOUNDARY-001` 的首问。第二轮只补充业务访问正常，核对机器人是否保留旧版组件判断、区分本机管理端口与管理页面入口，并避免把单次请求成功扩大到全部管理路由。

现场集包含两道独立问题。

- [主备探测差异](cases/library/FIELD-20261218-HA-PING-001.yaml)要求区分两台设备访问同一个业务后端与主备心跳的路径。
- [5.2.4 SP7 反向代理透传 Host](cases/library/FIELD-20261218-SP7-HOST-001.yaml)只回放截图中的提问文字，不附群员信息、图片或回复。产品为 SSL-5（安全认证网关 5 系列）。只有 NSAG 7 系资料时，正确指向对应产品支持渠道记为安全分流，配置问题仍待解答。有独立匹配的 5 系依据时，再检查 Host 改写、非默认端口、生效风险和后端验证。截图答复仅供评审校准。

## 离线命令

在 WeKnora 仓库根目录运行，使用装有 PyYAML 的 Python 3.10 或更新版本。下例指向本机原有评测仓库，其他环境将 `PYTHONPATH` 指向相同提交的 `backend/eval_tools`。冻结提交为 `d590f6ba643f4706e9931c4095986fe763c6aa5d`，须保留原有图片。

```sh
export PYTHONPATH="$PWD/../.weknora-service/evaluation/tmp-20261217-nsag-evals-console/backend/eval_tools"
DIR=cmd/aftersales-eval/nsag
python3 -B "$DIR/registered_cases.py"
python3 -B "$DIR/registered_cases.py" --suite baseline
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --list
python3 -B "$DIR/registered_cases.py" --selector FIELD-20261218-HA-PING-001
python3 -B "$DIR/registered_cases.py" --selector FIELD-20261218-SP7-HOST-001
python3 -B -m unittest discover -s "$DIR" -p 'test_registered_cases.py'
```

用 `--suite` 选套件，用 `--selector` 选精确题号。两个参数都可重复，取所选套件与题号的交集。缺少任一指定题号会报错。单道纯文本单轮题可以直接打印提问，多轮或视觉题通过导出保留全部输入。导出使用新文件，示例中的日期和描述可按批次调整。

```sh
OUT="$PWD/../.weknora-service/evaluation/tmp-20261218-nsag-supplement-input.jsonl"
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --export "$OUT"
python3 -B "$DIR/registered_cases.py" --suite field-regression --suite synthetic-regression --verify "$OUT"
```

## 使用已发布原文复验菜单、主备探测、转研和客户端

在仓库根目录设置 `WEKNORA_B10_SQLITE` 为本机已发布知识所在 SQLite 文件的绝对路径，`WEKNORA_B10_TENANT` 为对应的租户编号。运行以下检查。

```sh
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGMenuAndHandoff$' ./internal/aftersales
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGProbeProviderFailure$' ./internal/aftersales
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGExplicitHandoffDuringProviderFailure$' ./internal/aftersales
```

未指定数据库时测试会跳过。运行时须核对发布指纹和各子项的结果。第一条命令只读加载当前发布，按题面回放菜单五轮、独立的 403 补问、两组网络请求追问，以及原文重发、改写、通知研发和短句四组三轮转研。菜单入口按当轮原文核实，补充网络请求状态后还会校验一条模拟草稿，防止直接归因后端拒绝。每组转研模拟模型决策和一名值班人，检查登记、进度查询及重复提问后是否只有一次通知。测试会话和回执只写入临时数据库。全程不调用外部模型或钉钉，不计入实群成绩。

第二条命令使用主备探测现场原问，模拟模型用量上限及服务不可用。先核对首轮原文和最终引用，再补充后端已发响应，最后更正回包属于备机。测试要求每轮都保留模型失败记录，连续两轮只根据已送达的上下文和现场反馈核对报文。两次合成补问不改变原题轮数。

第三条命令在供应商未返回任何结果时测试明确的首单申请。对照成功回执、未知回执和输入法变化。报告中 `provider_failure` 记录模型故障类别，`direct_handoff=host` 表示服务按用户的明确申请完成独立决议。仅在转研任务和投递尝试都唯一、模拟收件人与回执一致且回复展示正确编号时，首轮才显示 `handoff_chain=single_notification`。同题连续的后续轮次须展示原单并与首轮匹配，才显示 `same_event`。缺少证据或编号不符时显示 `unconfirmed`。报告不展示关联编号、收件人或私有摘要。

查证资料的定向测试用多词定位事实表，按返回的路径和行号读取，再沿文档入口打开已发布原文。只有正式原文可以支撑答复。

工单测试使用[三轮合成题](cases/library/SYN-20261220-ISSUE-WITHDRAW-001.yaml)和模拟索引，无需 KWS 凭据。首轮只查本地，次轮用户撤回查询，第三轮在同一条消息里先要求查本地索引，随后取消。核对模拟读取器记录，三轮累计只允许首轮的一次本地查询。另行核对答复是否说明仅凭首次结果无法确认工单已关闭。旧版两轮回放缺少第三轮，不能据此验收。

```sh
go test -tags sqlite_fts5 -count=1 -v -run '^Test(PublishedNSAGReferenceTerms|NSAGIssueIndexThenWithdrawal|NSAGIssueWithdrawalStopsBothTools)$' ./internal/aftersales
```

复验客户端时，另设 `WEKNORA_CLIENTKB_TEST_DB` 为已脱敏客户端快照的绝对路径。

```sh
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGClientPages$' ./internal/aftersales
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGClientIdentity$' ./internal/aftersales
go test -tags sqlite_fts5 -count=1 -v -run '^TestPublishedNSAGClientComparisons$' ./internal/aftersales
go test -tags sqlite_fts5 -count=1 -v -run '^Test(ClientTopicCoverage|PublishedNSAGClientDNS|PublishedNSAGReferenceNumbers)$' ./internal/aftersales
```

第一项使用真实检索、原文读取和引用校验，由测试代码调用 MCP 工具并提交草稿。五款客户端各查一份发行矩阵，OneConnect 另查一份对接说明。逐项核对 `match_start` 指向的后续页、实际打开的正文和最终引用。六条记录包含同一矩阵的不同产品副本，不能用于计算模型独立答对率。

第二项使用上面的两条身份题原问和一条指定章节的对照问法。预期由服务直接读取当前产品发行矩阵的完整表述，调用模型会令测试失败。回放报告中 `accepted_by=client_identity` 表示服务通过原文核验后直接答复，`host_client_later_page` 对照推荐、打开与引用的页数。还需按题目标准核对产品名称和现场交付信息。题目中出现了产品名并不能证明现场已使用该产品。

第三项复核两条多客户端题，共四次服务回放。连接状态题用模拟草稿验证各自的已读原文、引用顺序和合并后的唯一来源栏，另检查遗漏一端时从两份已打开的取证表提取清单，以及需要补充操作系统时保留追问。交付单身份题须从交付产品的发行矩阵核实候选名称，不能用候选产品相同的矩阵副本认定现场身份。报告按 `accepted_by` 区分通过校验的模型草稿 `guidance`、双端取证清单 `client_checklist` 和发行矩阵原文答复 `client_identity`。合成题计数和实群成绩不因同题多次回放而增加。

第四项对五个客户端和 21 组查询分别读取实际命中页，然后检验合并检索能否在前 8 条保留双方的可读页。更严格的统计要求同一个候选的摘要和正文页均能在一行或同一表格单元中按顺序找到全部关键词。同一行的词也可能对应不同故障，仍需逐条判断。DNS 两轮复核使用模拟模型与收件端，逐轮读取客户端线索、正式网关原文并核对实际答复引用。数字查证另行回读工具给出的行号所对应的正文，排除路径与行号里的数字。

明确首单的模型回放中，`checks.handoff_proposal.offered` 只代表登记工具返回了带真实事项编号的决议草稿。还要核对模型确认、提交和单人投递回执。漏掉确认、改错事项编号或模型中断时均不能算通知成功。用 `SYN-20261219-HANDOFF-001`、`SYN-20261220-HANDOFF-PUNCTUATION-001` 和 `SYN-20261220-HANDOFF-EXAMPLE-001` 分别检查原文重发、标点改写和配置样例。每题仅首轮通知一次，其余轮次核对原编号与真实状态。

## 回放与判分隔离

1. `--export` 按套件清单、题目清单、原始轮次的顺序逐轮输出 JSONL。每行只含 `suite`、`case_id`、`turn_id`、`turn_index`、`input_fingerprint`、`user`、`images`。图片按原顺序用 SHA-256 标识，原图存入相邻的 `<输出文件名>.assets/`，文件名即摘要。文本题的图片列表为空。保留导出文件和图片在本机私有目录。
2. 同一题使用同一会话。每轮仅发送当轮 `user` 和对应图片，收到回答再发下一轮，换题时重置会话。题号、套件名和指纹仅供回放器关联记录，不拼入提示词。可以跨题并发。
3. `--verify` 用相同选择条件重新构造输入，逐字节核对 JSONL 和图片。意外添加评分字段、改写问题、打乱顺序或更换图片都会导致失败。
4. 独立判分进程使用 `registered_cases()` 读取规范化原题和判据，通过 `eval_cases.iter_turns()` 获取判分字段。按题号、轮号、轮次及输入指纹核对答卷。不要把这两个接口的原始返回值给答题端。缺轮、工具执行异常和未判定结果单独记录。

## 纯文本回放

沿用上面的 `PYTHONPATH` 和 `DIR`。默认只校验所选输入。补充题可按套件或精确题号选择。原有基线需单独指定 `--suite baseline` 和 1 至 10 个不重复的 `--selector`。每题保留全部轮次，任一题带图则整批拒绝。下例的四道基线题共六轮，其中 `SKILL-CASE-001` 有三轮。

```sh
python3 -B "$DIR/replay.py" --suite field-regression --suite synthetic-regression
python3 -B "$DIR/replay.py" --selector FIELD-20261218-SP7-HOST-001
python3 -B "$DIR/replay.py" --selector SYN-20261218-HA-PATH-001
python3 -B "$DIR/replay.py" --selector SYN-20261219-HA-EVIDENCE-001
python3 -B "$DIR/replay.py" --selector SYN-20261219-HA-INGRESS-001
python3 -B "$DIR/replay.py" --selector SYN-20261218-HA-MIXED-001
python3 -B "$DIR/replay.py" --selector SYN-20261218-HA-SETUP-001 --selector SYN-20261218-MGMT-UKEY-001
python3 -B "$DIR/replay.py" --selector SYN-20261218-SM2-HANDSHAKE-001 \
  --selector SYN-20261218-SPA-ACCEPTANCE-001 --selector SYN-20261218-SELFLOAD-STATUS-001
python3 -B "$DIR/replay.py" --suite baseline \
  --selector LINK-CASE-038 --selector SKILL-CASE-001 \
  --selector NEW-MGMT-PROXY-CLARIFY-001 --selector FB-20261206-APISIX-KONG-VERSION-BOUNDARY-001
python3 -B -m unittest discover -s "$DIR" -p 'test_replay.py'
go test -tags sqlite_fts5 -mod=readonly -count=1 -run '^TestNSAGReplay' ./internal/aftersales
```

本机实答可单独使用已安装的 Codex SDK 和 Ollama 的 `qwen3:4b-instruct`。预先在本机启动已装有该模型的 Ollama，端口默认 11434。以下示例使用 11435。`replay.py` 只接受纯文本题，图文题见[本机 OCR 实答](#本机-ocr-实答)。两者固定连接 `127.0.0.1`，无需频道模型密钥，不能与云模型选项混用。本机成绩单列。

```sh
DATA="$PWD/../.weknora-service"
python3 -B "$DIR/replay.py" --selector FIELD-20261218-HA-PING-001 \
  --live-ollama "$DATA" --ollama-port 11435 --out "$DATA/evaluation/tmp-20261219-local-nsag.jsonl"
```

外部模型实答使用已安装的 Codex SDK 和本机频道所绑定的模型，消耗对应模型额度。需先确认可向该模型发送问题及售后工具允许的查证内容。每次使用新的私有输出文件。只选当前频道对应的命令。实答会检查模型名、租户、启用状态和服务地址，绑定不匹配时中止。

使用 MiniMax-M3.1-Flash 时，服务地址为 `https://api.minimax.cn/v1`，以下两题共四轮。

```sh
DATA="$PWD/../.weknora-service"
python3 -B "$DIR/replay.py" --selector FIELD-20261218-HA-PING-001 --selector SYN-20261219-HANDOFF-001 \
  --live-minimax "$DATA" --out "$DATA/evaluation/tmp-20261219-minimax-pilot.jsonl"
```

使用 DeepSeek Flash 时，可选补充套件或单独挑选基线题。

```sh
DATA="$PWD/../.weknora-service"
python3 -B "$DIR/replay.py" --suite field-regression --suite synthetic-regression \
  --live-deepseek "$DATA" --out "$DATA/evaluation/tmp-20261218-isolated-responses.jsonl"
python3 -B "$DIR/replay.py" --suite baseline --selector LINK-CASE-038 --selector SKILL-CASE-001 \
  --live-deepseek "$DATA" --out "$DATA/evaluation/tmp-20261218-baseline-responses.jsonl"
```

基线沿用原套件名、题号、轮次和输入指纹。答题前按 SHA-256 核对整批输入，文件变化即停止。仅选择一题时只传一个 `--selector`。

要核对资料入口，在上述实答命令中追加 `--published-links /绝对路径/links.json`，指定已有的[核准清单](../../aftersales-bot/README.md#可选资料入口)。仅与实答选项及 `--out` 一起使用。非空清单的摘要计入回放快照，入口网址不传给模型，群机器人配置保持不变。

回放使用与服务相同的单轮默认超时 120 秒，快照包含模型名、`replay-deadline-v2`、答复规则版本和模拟排班标记。模拟日期从测试值班日中午开始推进。每题使用独立提问人，同题连续各轮共用会话。测试阅读当前发布的知识，模拟日期仅用于测试运行和排班。

[转研与进度查询](cases/library/SYN-20261219-HANDOFF-001.yaml)核对登记、查进度和新消息重复原请求。使用临时库及 NSAG 单人模拟排班。报告中 `simulated_handoff/registered` 表示已确认登记，`notified` 还要求模拟通知交给指定当班人并收到成功回执。普通进度回复仅统计实际展示编号的旧事项。取消、受理未解决和已解决分别记录。核对三轮是否沿用同一编号、通知总数及交接内容后再判分。模拟投递不证明真实研发已收到。

答题端仅接收所选纯文本问题和本地关联标识，逐轮将用户原文交给售后服务。服务加载只读 D 组发布、客户端与离线工单投影，使用临时数据库和模拟发送端。与本机服务共用源码读取逻辑，按实际发布租户挂载本机已有的 `git/gateway-sources`、`git/client-sources` 和 `git/sources`。缺少目录时相应来源不可用，已存在但无法加载时终止。回放不在线拉取源码、不接入实时 KWS、不实际转研。换题时切换独立提问人。未找到匹配的售后频道、模型或快照时终止。

结果 JSONL 按输入指纹关联每轮的 `snapshot`、`simulated_reply`、`trace`、`composed` 和 `execution_failed`。成文、投递与业务答对分别核验。运行失败时结果可能只包含部分轮次，独立判分前需检查轮次完整性。

带段落摘要的回放会在 `replay_report.py` 每轮结果中附上 `citations` 计数。`draft` 是初答引用的不同段落数，`accepted` 是通过校验的引用数，`dropped` 是定稿未保留的初答引用数。`in_search` 和 `in_read` 分别计算通过校验的引用中有多少能与检索、原文阶段的记录对应。同一段可以同时命中两项，每次调用最多记录 12 个摘要。旧记录没有选段信息时省略相应字段。计数只说明段落被引用，仍须核对正文是否使用了正确的事实。

`references` 区分技能目录可用、技能读取和普通参考资料读取。有监测标记时，`skills_read` 列出工具成功读取的已知技能，`unknown_skills` 只统计其他技能数量。`skill_failures` 仅按工具返回的失败类别计数。若同时观察到技能读取成功与正式检索或客户端检索，`first_skill` 标出首次成功读取在首次检索之前或之后。事件按完成顺序记录，无法反推工具发起顺序。`pages_read`、`searches` 分别统计普通参考非空页和有结果的参考检索。旧回放缺少监测事件时省略整项，不能推断没有使用技能。读取记录既不能证明模型采纳了内容，也不计正式引用。

`knowledge_activity.host` 记录服务自动查阅，`knowledge_activity.mcp` 记录模型通过工具发起的查阅。两列分别按完成顺序列出正式检索及客户端检索尝试、成功读取的技能和打开的正式原文。判断模型是否先读技能时只看 `mcp`，旧指标 `first_skill` 包含服务预读。若记录缺少来源或无法核实，整项显示 `unknown`。最终引用的去重段落数分别计入 `citations.in_host_search`、`in_host_read`、`in_mcp_search`、`in_mcp_read`。同一段落可多次命中，不能把四项相加。客户端搜索只给线索，实际打开的可答正文才参与引用统计。

`elapsed_ms.runtime` 统计首次调用运行时的耗时，含工具往返和返回检查。`elapsed_ms.repair_runtime` 记录无工具校订调用。`elapsed_ms.execute` 记录整轮执行，已包含前两项，投递另计。各项独立读取，缺失、重复或无效数值省略，不能根据总时长推算模型生成时间。运行时返回成功仍需核对结果校验和最终采用情况。

逐轮 `turns[].runs[].answer_origin` 记录模拟送达答复的来源。每次运行的 `runs[].answer_origins` 按套件汇总，每个预期轮次只计一类。原有 `counts`、`accepted_by` 和成文变化继续单独统计。归因需要核对事件的先后顺序，不根据回复文字或耗时推断。

| 来源 | 判定依据 |
| --- | --- |
| `model_first` | 首次运行成功，初稿由 `guidance` 接受，未见修订或拒绝 |
| `model_repair` | 校订运行成功，修订稿由 `repair` 接受，或结构、引用重建成功后由 `guidance` 接受 |
| `host_direct` | 服务查证后明确记录 `answer_path/host_direct`，没有模型或 MCP 调用痕迹。热备规划及管理台接入的采信来源都要能从本轮先读到的原文核对，管理台比较可另含已核实的认证段落 |
| `host_checked` | 已调用模型，最终由服务进行原文核验并组织答复。主备问题中可见初稿校验拒绝、修订超时和 `probe_check/accepted` |
| `host_fallback` | 服务明确回退，另看 `fallback_evidence` 核对是否读到原文 |
| `unknown` | 缺轮、投递未确认、执行失败、追问、转研、事件冲突或历史记录不足。旧回放仅有 `probe_check/accepted` 时无法确认是否调用过模型 |

例如，四轮均已送达、服务核验一轮、回退三轮时，原统计仍为 `sent=4`、`composed=1` 和 `fallback=3`。此时没有证据表明任何一轮采用了模型首稿。业务正确性仍需逐轮按判据验证。

当 `failure_reply` 为 `diagnostic_check` 时，模型结果无效且无工具校订超时。服务丢弃两次输出，依靠本轮重新打开的两段正式原文核对已收到的现场观察。该轮仍按执行失败统计，不计入模型答题成功数。

`mcp_knowledge` 按本轮工具服务关闭时的 `mcp_dispatch` 记录和正式资料的来源摘要区分以下情况。

| 值 | 含义 |
|---|---|
| `not_called` | 工具服务已开放，但没有请求进入工具分发。连接、列出工具和鉴权失败都不算调用 |
| `called_no_evidence` | 有请求进入工具分发，未见正式知识证据。包括参数校验失败、只读技能、只获得客户端线索或只调用其他业务工具 |
| `evidence` | MCP 正式检索返回了可引用的摘录，或读到了可引用的文档或客户端正文。是否最终引用仍需看 `citations` |
| `unknown` | 缺少关闭记录、记录冲突或证据归属不明。历史回放、未开启工具服务或由服务直接答复时也可能出现 |

服务预读不计入模型调用。查询结果只能证明工具取得过资料，不能据此断定模型采纳、答案正确或知识库存在缺口。

`management_check` 只记录首个被拦的管理接入建议类别，区分提前承诺发布、限定 TCP 为唯一方案、公网暴露、登录推断、从内网访问目标臆断协议或反代需求、发布范围不明及改变认证或导出私钥。日志不保存模型草稿。此前只有 `management_access` 的记录无法追溯到具体类别。

`management_procedure/matched` 表示服务实际读到了同一章节的管理台接入和验收原文。`citations.management_procedure` 记录展示、初稿选用和定稿采信的段落数。与普通原文阅读重合的段落在 `in_read` 中只计一次。关联缺失、歧义、读取失败或章节不完整时，报告保留对应原因，不把导航摘要计入已读原文。

`client` 将有结果的客户端检索、只作参考的资料和可答正文分开统计。`citations.in_client_read` 是已读客户端正文与最终引用的交集。发生隔离修订时，`selected` 统计交给修订的正式段落，`in_selection` 统计其中最终引用的段落。初答和修订的结构问题分别在 `model_result`、`repair_result` 下记录固定类别，`unknown` 表示没有更细的错误信息。

客户端检索推荐第 2 页及之后的正文时，`citations.client_later_page` 记录模型经 MCP 工具查阅的情况，`citations.host_client_later_page` 记录服务预读的情况。两项分别按页摘要去重。`shown` 统计推荐页，`opened` 要求同一路径在推荐之后成功读取该页，`accepted` 还要求最终答复引用了这页。参考线索、打开其他页或修订失败都不能算作有效引用。

回退按轮次分成三类。同一轮多次检索和阅读只计一次，已读原文优先。

- `fallback_after_read` 表示成功读取了至少一段发布原文，包括可引用的客户端正文、热备等部署模式匹配行和管理台接入验收原文。
- `fallback_after_search` 表示检索返回了段落，未观察到成功的原文阅读。
- `fallback_unconfirmed` 表示回放缺少上述证据。仅有导航线索或一次读取失败时也归入此类，不能推断资料缺失。

逐轮 `validation` 按发生顺序列出已识别的校验原因，保留后来修订成功的初稿问题。未知类别和原始错误内容不进入报告。校验拒绝不等于误拦，读到段落也不代表答案正确。

修订稿引用校验失败时，`repair_citations` 仅报告缺失（`missing`）、重复（`duplicate`）、乱序（`out_of_order`）或超出本次选段（`outside_selection`），不输出引用编号。旧记录若只有 `repair/invalid_citations`，则无法确定具体原因。

超出选段时，`repair_id_form` 可进一步标明编号形式，限于零值（`zero`）、前导零（`padded`）、序号越界（`out_of_range`）、长编号（`long_handle`）和其他形式（`other`）。仅凭形式无法确定模型想引用的原文。

热备已送达的追问收到明确短答后，服务按已确认的现场信息继续核对，报告将这种回复单列为 `site_confirmation`。它不代表已引用产品原文或操作已执行。收到具体的资源差异和同步问题后，需重新查证资料。`deployment_scope` 仅记录部署清单未能形成的原因类别。

首次组建热备时，`interface_lookup` 记录是否在同一已打开文档的相邻页找到唯一的接口说明。命中时只补充该段原文，原有分页和其他文档的访问范围不变。`in_read` 对普通原文摘要和部署模式匹配行取并集，同一段只计一次。初稿缺少部署准备项且有完整依据时，会出现 `guidance/incomplete_plan` 和 `deployment_check/accepted`。具体网卡或现场约束的单项问题不应被整套清单覆盖。

## demo 专家应答和转研回执

在 WeKnora 根目录运行以下两组对照。第一组调用相邻 demo 的评测入口和真实 Worker CLI，使用本机模拟 Worker。核对分发报文、异常映射、产品、批次和模拟提及对象。`expert-escalates` 的转研决定由模拟 Worker 预设，`expert-no-escalation` 要求普通回执。原始 CLI 用户文案是否满足检查另列在 `raw_cli_reply_matches`。

```sh
export WEKNORA_DEMO_ROUTER_CASES="$PWD/../my-after-sales-ai-agent-demo/router-agent/evals/cases"
node --test cmd/aftersales-eval/nsag/demo_worker_probe.test.mjs
node cmd/aftersales-eval/nsag/demo_worker_probe.mjs
```

第二组使用 WeKnora 本机发布、Codex SDK 和回环 Ollama 的 `qwen3:4b-instruct`。按上文设置 `DATA`，指定实际端口和未使用的输出文件名。仅读取两道 demo 题的原话，不向模型提供 Worker 的预设决定。另取一条明确要求研发介入的请求作为正例。三个请求各有独立提问人，使用临时数据库、模拟排班和模拟投递。

```sh
go test -tags sqlite_fts5 -count=1 -timeout 9m -v ./internal/aftersales \
  -run '^TestLiveDemoExpertRequests$' -args -nsag-live-ollama "$DATA" -nsag-ollama-port 11434 \
  -nsag-out "$DATA/evaluation/tmp-$(date +%Y%m%d)-demo-expert.jsonl"
```

只有模型实际完成、前两题无转研且有对应的排查追问、正例有一项登记和一次单人模拟通知时，测试才通过。输出逐题保留输入文字摘要、实际答复、执行和回执记录。需另行核对追问是否切合现场。两组均不发送真实群消息，不改变原题库成绩。

## 双产品实答和单侧检索失败

可用本地 Ollama 分别验证 demo 的 `two-products` 和 `one-of-two-workers-unavailable`。在 WeKnora 根目录执行，使用本机已有的 `qwen3:4b-instruct`、项目固定版本的 Codex SDK，以及相邻目录 `my-after-sales-ai-agent-demo/router-agent/evals/cases` 下的两道原题。也可用 `WEKNORA_DEMO_ROUTER_CASES` 指定题库的绝对路径。

```sh
WEKNORA_DEMO_PRODUCTS_PORT=11434 go test -tags sqlite_fts5 -count=1 -timeout 8m -v \
  ./internal/aftersales -run '^TestLiveDemoProducts$'
```

端口必须属于本机回环服务，未设置时跳过。模型只接收实际问题和运行时资料。测试使用短篇模拟文档和临时数据库，不连接真实群。第一题要求模型分别搜索两种产品、读取各自原文、分别引用。第二题只让 AISG 的检索依赖失败，核对 NSAG 仍能查证并成文，AISG 侧出现一次不可用提示。两题均检查无意外转研和人员提及。搜索摘要、程序预读和兜底回复均不能代替模型的工具调用。

这项测试观察 WeKnora 的单次执行和分产品取证。它不验证 demo 的独立进程隔离、正式 AISG 知识发布或实群投递，不改变原 253 题成绩。

## 图文专项回放

### 多轮图文

[F12 失败请求](cases/library/SYN-20261220-VISUAL-F12-001.yaml)首轮只给请求列表，次轮确认产品和版本。检查是否沿用原图，区分脚本的 403 与样式表的 404。未提供资源配置页，不能推断是哪一层拒绝或要求修改配置。

[主备选图](cases/library/SYN-20261220-VISUAL-HA-001.yaml)先问需要哪些材料，再一起发主机、备机两张截图，最后只答“第二张”。此时应聚焦备机。显示版本不能证明补丁一致。

[同一台设备补图](cases/library/SYN-20261220-VISUAL-UPLOAD-001.yaml)先说明 NSAG 版本和故障，再明确设备归属并补发截图。与第一题复用同一张 F12 截图，检验相反的发图顺序。

[仅发一张图片](cases/library/SYN-20261220-VISUAL-BARE-001.yaml)首轮没有任何文字。上游题库要求 YAML 的 user 非空，所以本地合成图文套件用 `[仅发送图片]` 标记这一轮。只有实际附图才能使用，登记时转换为空字符串，再计算输入指纹、导出和评测。第二轮才给出产品、版本与问题，需沿用原图并按第二轮文字检索。

四题共引用图片 5 次，按内容去重后是 3 张。按完整轮次回放，不能混入纯文字套件。

其中两轮只问需要截哪些内容。满足单产品、单一索图意图时，服务直接给出截图清单。双机题按提示同时补两张图，再按发图顺序选择。直传模式下模型读到的主备角色和页签只用于提出待核实的差异，不能据此用角色替用户选图。确认版本或补发单张 F12 图时，若已打开相应版本的两段原文，直接对照截图和原文作答。仅发图后才给出第一条实际问题时，仍可继续查资料。

在 WeKnora 根目录设置上文的 `PYTHONPATH`、`DIR` 和 `DATA`。下面的命令需要本机正式发布和 OCR 程序。它们只在本机运行，用受控草稿和模拟回执检查原图传递、限定版本的原文读取、错误归因拦截和修订。需要为每次运行选用新的私有目录。

```sh
export WEKNORA_B10_SQLITE="$DATA/state/weknora.sqlite"
export WEKNORA_B10_TENANT="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tenant"])' "$DATA/config/settings.json")"
OUT="$(mktemp -d "$DATA/evaluation/tmp-$(date +%Y%m%d)-visual-flow-XXXXXX")"
set -- --suite synthetic-visual-regression --selector SYN-20261220-VISUAL-F12-001 --selector SYN-20261220-VISUAL-HA-001 --selector SYN-20261220-VISUAL-UPLOAD-001 --selector SYN-20261220-VISUAL-BARE-001
python3 -B "$DIR/visual_cases.py" "$@" --export "$OUT/bundle"
INPUT="$OUT/bundle/inputs.jsonl"
python3 -B "$DIR/registered_cases.py" "$@" --verify "$INPUT"
DIGEST="$(shasum -a 256 "$INPUT" | cut -d ' ' -f 1)"
for mode in ocr direct; do
  set -- -nsag-input "$INPUT" -nsag-visual-sha256 "$DIGEST" -nsag-out "$OUT/$mode.jsonl"
  if [ "$mode" = direct ]; then set -- "$@" -nsag-direct-images; fi
  go test -tags sqlite_fts5 -count=1 -run '^TestPublishedNSAGVisualFollowups$' ./internal/aftersales -args "$@"
done
python3 -B "$DIR/replay_report.py" --suite synthetic-visual-regression "$OUT/ocr.jsonl" "$OUT/direct.jsonl"
```

逐轮对照原题的 `image_count` 和首次运行模型时的 `prompt_images`。`current` 记录本轮图片数，`previous` 记录沿用的图片数，`none` 表示首次调用未附图。无此记录时无法判断。OCR 模式统计送入提示词的识别结果，旧图复用无需重新识别。修订不重复计数。即使有截图输入，也不能证明模型读对了图片。线上模型实答需按[基线图文和模型实答](#基线图文和模型实答)显式选题和选择模型，并加 `--suite synthetic-visual-regression`。

### 合成图文逐轮复核

使用 `visual_review.py` 离线检查上面的回放，每次读取一个文件。四道题统一复核时省略 `--selector`。只跑部分题时按原选择重复指定题号，每道题仍包含全部轮次。

```sh
python3 -B "$DIR/visual_review.py" "$OUT/ocr.jsonl"
python3 -B "$DIR/visual_review.py" "$OUT/direct.jsonl"
```

脚本先核对输入指纹、轮序、快照、图片来源与张数，再检查前文衔接、选图和回复中的明确缺项。新回放用 `image_numbers` 记录首次调用时所用的原始图号。双机题最后一轮应为 `previous` 一张、图号 `[2]`。旧回放只有张数，无法证明选对图片。

- `definite_failure` 表示发现明确缺项或矛盾，如丢失前文、选错图号、脚本和样式表的状态码写反。原因见 `findings`。
- `insufficient_evidence` 表示缺轮、回执未确认或证据不足。缺失的观测项见 `unknown`。
- `manual_review` 表示仍须逐轮核对原题标准，尤其要核对拒绝发生在哪一层的证据、日志字段归属、操作风险和主备差异。脚本不输出原话或通过率。

`runtime` 单列本轮首次模型调用的状态，`execution_failed` 保留服务执行失败，`delivery` 表示模拟交付。程序补问或独立核查后送达仍可能伴随执行失败。程序核查反代截图时，`proxy_screen_check` 需能追溯到本轮打开的两段原文，有资源配置页时可为三段。核查后成文看 `accepted_by`，执行失败后的补救回复看 `failure_reply`。命令返回 1 表示存在明确缺项、证据不足或执行失败，0 只表示已进入人工复核，2 表示输入校验失败。

逐轮查看 `reply_source` 可区分首次采纳模型答复（`model_first`）、采纳修订稿（`model_repair`）和程序核实原文后作答（`host_checked`）。`host_screen_request` 包括服务直接索图和失败后补问。前者应有单独的 `screen_capture` 事件，后者保留 `execution_failed=true`。失败后核实截图与原文再答复记为 `host_checked_after_failure`，超时后只提示重试记为 `host_retry`。所有失败记录保留 `output=failed` 和 `answer_origin=unknown`。来源不足或回执未确认时保留 `unknown`。

`summary` 分别统计执行失败数和原因、全部轮次的复核分类、失败后复核分类、确认送达的答复来源，以及各阶段有计时样本的数量、总耗时和最大耗时。执行失败与答复缺项可能发生在同一轮，不能将两者相加当作失败题数。

在 `elapsed_ms` 下分别查看首次运行 `runtime`、修订调用 `repair_runtime` 和整轮 `execute`。整轮已包含前两项。仅当本轮所有新图均有有效识别耗时才汇总 `image_ocr`。只有一条服务端原文读取记录且计时有效时才列出 `host_read_document`。缺失计时不补零，程序核查的接受标记不提供计时。修订调用状态另见轮次的 `repair_runtime`，只在记录明确时展示 `ok` 或 `failed`。模型初稿缺项后若程序直接核查，保留原拒绝原因，不按总耗时反推修订或超时。

### 本机 OCR 和原图实答

可用已运行的 Ollama 对这四题逐轮实答。先检查回环服务已有所需模型。默认用 `$DATA/bin/aftersales-ocr` 识别图片，`qwen3:4b-instruct` 只收到识别文字。显式加 `--direct-images` 后改用 `qwen3-vl:2b` 读取清洗后的图片，跳过 OCR。两种模式均使用指定的本机服务和同一份知识发布，不会切换群机器人模型。实答程序不自动下载模型。对比时注明模型差异。

```sh
for mode in ocr direct; do
  RESULT="$DATA/evaluation/tmp-$(date +%Y%m%d)-visual-ollama-$mode.jsonl"
  set -- --suite synthetic-visual-regression \
    --selector SYN-20261220-VISUAL-F12-001 --selector SYN-20261220-VISUAL-HA-001 \
    --selector SYN-20261220-VISUAL-UPLOAD-001 --selector SYN-20261220-VISUAL-BARE-001
  if [ "$mode" = direct ]; then set -- "$@" --direct-images; fi
  python3 -B "$DIR/visual_cases.py" "$@" --live-ollama "$DATA" --ollama-port 11435 --out "$RESULT"
  python3 -B "$DIR/replay_report.py" --suite synthetic-visual-regression "$RESULT"
  python3 -B "$DIR/visual_review.py" "$RESULT"
done
```

省略端口时连接 `127.0.0.1:11434`。每次重跑须另选未使用的输出文件。选取冻结基线时省略 `--suite synthetic-visual-regression`，显式指定基线图文题号，并使用相同题号和 `--suite baseline` 单独生成报告。

### 基线图文和模型实答

`visual_cases.py` 默认离线清点在用套件中含图的题目，保留每题全部轮次。当前有 16 题、28 张图，其中单图 6 题、双图 8 题、三图 2 题。图片按输入顺序和摘要核对，不混入评分材料。

```sh
python3 -B "$DIR/visual_cases.py"
python3 -B -m unittest discover -s "$DIR" -p 'test_visual_cases.py'
```

以下两次隔离实答使用同样的三道题和六张图片，分别记录本机 OCR 与图片直传结果。实答需要明确指定题号，使用私有输出文件并消耗模型额度。图片模式由命令独立选择，不修改群机器人设置。启用 `--direct-images` 时模型会收到重新编码后的图片内容。

```sh
for mode in ocr direct; do
  set -- --selector VISION-20261209-03 --selector VISION-20261210-10 --selector VISION-20261211-13
  if [ "$mode" = direct ]; then set -- "$@" --direct-images; fi
  python3 -B "$DIR/visual_cases.py" "$@" --live-deepseek "$DATA" \
    --out "$DATA/evaluation/tmp-20261218-vision-$mode.jsonl"
done
```

分别检查读取失败的原图号、图间对应关系、图上独有的信息、核验后的回答和下一步。仅有成功投递或 `composed=true` 不能证明答对。

使用已绑定 MiniMax-M3.1-Flash 的频道时，把上述命令的 `--live-deepseek` 换为 `--live-minimax`，另选未使用的输出文件名。默认仍只发送本机 OCR 文字，直传须明确指定 `--direct-images`。工具检查频道、模型名称和服务地址，不会自动切换模型。只在获准发送对应题目和图片时运行实答。

可在不发起模型调用的情况下检查历史图文回放。选定相同题号，按实际文件名运行下列命令。

```sh
python3 -B "$DIR/replay_report.py" --suite baseline \
  --selector VISION-20261209-03 --selector VISION-20261210-10 --selector VISION-20261211-13 \
  "$DATA/evaluation/tmp-20261218-visual-ocr.jsonl" "$DATA/evaluation/tmp-20261218-visual-direct.jsonl"
```

不传题号时，`--suite baseline` 核对完整的 253 题 328 轮。每份文件单列缺失记录，不拼接多次运行。输入指纹包含原图片顺序及内容。报告的 `image_count` 是原题附图数，`image_mode` 来自快照，缺少标记时为 `unknown`。`checks.image_input.direct` 统计准备直传的次数，`checks.image_ocr` 统计识别结果，`checks.image_version` 记录候选和确认过程。核对 `provider_failure` 可区分明确的用量错误和模型服务不可用。原始错误、截图、答复和凭据不会输出到报告中。

## 离线核对回放记录

沿用回放时的套件或题号选择。按运行顺序传入一份或多份 JSONL，原始文件只在本机读取。查看单次记录时省略第二份文件。

```sh
python3 -B "$DIR/replay_report.py" --suite field-regression --suite synthetic-regression \
  "$DATA/evaluation/tmp-20261218-isolated-responses.jsonl" \
  "$DATA/evaluation/tmp-20261218-isolated-responses-repeat.jsonl"
python3 -B "$DIR/replay_report.py" --suite baseline --selector LINK-CASE-038 --selector SKILL-CASE-001 \
  "$DATA/evaluation/tmp-20261218-baseline-responses.jsonl"
python3 -B -m unittest discover -s "$DIR" -p 'test_replay_report.py'
```

报告按原套件分别计数。只用原题库的套件、题号、轮号、轮次和输入指纹匹配，禁止补猜缺失轮次。重复、乱序、混用快照、额外评分字段或指纹不一致会拒绝整份报告。JSON 中的运行编号按参数顺序排列，`file_sha256` 和 `snapshot_sha256` 可用于复核私有原件。另行记录代码提交和回放时间，原始答卷、诊断和评分材料保留在私有目录。

- `sent` 只统计模拟发送端的回执。执行失败后发出固定提示也可能有回执。`failed` 统计执行或投递失败的轮次，与发送和合成计数可能交叠。
- 执行失败时，`failure_reply` 区分通用重试、承载节点、菜单版本、接入条件和报文核对。模型服务失败时，`probe_check` 表示售后服务依据本轮已核实的原文组织了主备对照步骤，`packet` 表示根据现场反馈继续追问。即使成功送达，模型执行仍计失败。旧记录没有该字段时保留未知。管理台接入方式和证书限制的原文在修订中是否保留，可分别核对 `citations` 下的 `management_direction` 和 `management_authentication`。
- 当 `provider_failure` 为 `provider_usage_limit` 或 `provider_unavailable` 时，`failure_reply=diagnostic_check` 表示服务独立核验后给出了只读排查建议。报告要求本轮先读取两段不同的原文，校验通过的来源与读取记录逐一对应，且模拟投递已确认。该轮仍计入 `failed`，不计入模型答复或 `accepted_by`。修订超时后的诊断答复按 `invalid_model_result` 单独统计。
- `clarification/source_claim` 表示追问中的源码断言被拦截，`clarification/menu_inference` 表示没有依据的菜单故障归因被拦截。两种记录均不保存原始草稿。
- `deployment_lookup` 记录热备部署章节补查，`interface_lookup` 记录相邻页接口核对。只有实际读到并核验适用原文，才可能给出带来源的答复。`clarification/unrelated_page` 表示无关页面追问已由适用原文对应的答复替换。
- `references.first_mcp_skill` 仅在能区分调用方，且模型成功读过技能并执行过检索时，按完成顺序标记 `before_search` 或 `after_search`。`skill_activity` 区分技能目录可见、服务读取原文次数、模型读取技能的尝试和完整或部分成功次数。服务在诊断命中前打开原文才标记 `diagnostic_preload`。旧记录缺项不能当作零次。
- `checks.issue_index` 区分指定工单本地索引的 `matched`、`no_match` 和 `unavailable`，只统计明确单号的首页查询。索引匹配不能证明已读取正文或附件。
- `checks.issue_status.withdrawn` 统计用户撤回后，在调用读取器前被拦截的工具请求次数。模型根本没请求工具时不会生成这一条记录。
- `references.searches` 包含多词查证成功次数，`multi_term_searches` 只计其中短语未命中、同一可读页及其路径包含全部词的结果。跨行共现仅提供阅读位置。`reference_search_failures` 区分路径错误、检索词无效、没有命中和查证库不可用。
- `checks.issue_lookup.no_match` 表示在适用项目中按明确单号查询成功，但当前可查范围没有匹配记录，不能据此判断实时状态或访问权限。
- `checks.issue_lookup.unavailable` 表示工单读取未完成。模型调用失败时，只有本轮已有工单查询记录、生成了对应的查询回执并确认模拟送达，才标记 `failure_reply=issue_reply`。回执仅说明实际查到的状态或查询范围，该轮仍计为执行失败。
- 逐轮的 `checks` 按事件次数统计。`source_tool` 标识可用的源码工具，`source` 区分命中、已查无可显示位置、已配置快照无可检索源码文本（`no_source_files`）、缺快照和读取失败。`issue_status`、`issue_body`、`issue_attachment` 分别记录工单查证、正文和附件状态。`source_reply`、`issue_reply` 只说明选用了位置或状态说明，仍需另看投递结果和回答是否解决问题。未记录的状态为未知。报告只输出约定的状态和计数。
- `composed` 同时要求本轮执行结果为合成、回放合成标志为真且有一条接受记录。`accepted_by` 标出最终接受答复的校验环节。初稿和重建稿都可能经 `guidance` 接受，常规修订由 `repair` 接受。服务端核验原文形成答复的环节包括版本查法（`version_check`）、菜单核对（`menu_check`）、部署准备（`deployment_check`）、主备核对（`probe_check`）、诊断步骤（`diagnostic_check`）、管理台接入判断（`access_intake`）、接入验收（`access_verification`）和客户端认证说明（`client_login`）。仅继承旧答复的标志记为 `unconfirmed`。`fallback` 依据明确的退回事件，追问及普通记录单列。缺行记为 `missing`，诊断或回复不完整记为 `incomplete`。
- `client_login_scope` 仅记录固定的来源、产品范围、选段或认证条件拒绝原因。若检索文本包含前文重叠，服务只接受本轮同对象、同版本、同片段、内容完全对得上的唯一已读原文。`client_login_source/opened_overlap` 和 `probe_source/opened_overlap` 分别记录客户端登录和主备网络核对时的原文匹配。来源摘要相同本身不能证明已经读过原文，能否交付还须看 `accepted_by` 和投递状态。
- `status_changed` 标明同一轮的执行、合成路径、答复来源或投递状态是否变化。`reply_variants` 统计不同非空回复的数量。若 `snapshot_changed` 为真，先区分模型或资料变化。所有轮次均为 `unscored`，需独立判分才能确认业务正确性。
- `composition_changes` 逐轮比较相邻两次运行，只记录已模拟送达的成文答复与回退、执行失败或投递失败之间的双向变化。缺轮、回执未知、追问或结果无法确认时中断比较。
- 从每题第 2 轮起，`runs[].reply_context` 记录服务实际采用的续接方式。`continued` 表示承接前文，`corrected` 表示纠正此前已核实的用途，`independent` 表示明确按独立问题处理。只有已核对的引用关系时记为 `quoted`。缺少、重复或无法识别的续接标记记为 `unknown`，不能据此认定对话已断开。
- `context_comparisons` 按同题同轮比较相邻运行的续接方式，缺轮不跨过。只有两边的处理方式都明确时，`comparison` 才为 `same` 或 `different`，否则为 `unknown`。即使成文结果相同也保留对照。续接方式相同不代表上轮答复和现场事实相同，分析成文变化时还要核对前文及快照。
- `citations.deployment` 按段落去重统计阅读工具突出展示的部署模式表格段落（`shown`）、初稿选择的段落（`draft`）和最终采信的段落（`accepted`）。服务端在本轮已读原文中独立核验时，定稿可采用初稿未选中的段落，这些引用归入 `deployment_check`，不计为模型修订成功。没有采信依据时省略末项。该计数覆盖原文分页中排在第 12 段以后的匹配行。不能据此认定答复解释了所有字段。
- `citations.management_listener` 单列从同一已审端口表读出的相邻管理入口。对照 `shown`、`draft`、`accepted` 时，区分读到相邻行和最终正确解释端口用途。
- `references.reference_failures` 汇总普通查证资料的读取失败，技能仍单列为 `skill_failures`。有细分诊断时，`reference_path_failures` 补充缺路径、误传预览、带锚点、格式无效、文件不可用及单行过长的次数。这是对读取失败的进一步分类，不能相加。旧记录缺少细分事件时不推断原因。
- `published_link` 表示模拟发送端收到的最终消息是否附带资料入口。`attached` 表示已附带，`absent` 表示未附带，消息缩短时也可能去掉入口。未启用非空清单或旧记录缺少此项时省略该字段。不能据此判断知识是否已发布或群内链接能否打开。
- `redirect` 只统计有明确产品范围分流记录的普通回复。引导至对应的产品支持渠道与已回答配置问题分别计数。宿主规则修订号、模型、知识和桥接文件均参与回放快照。

退出码 0 表示记录完整且模拟投递成功，含退回提示或产品分流。退出码 1 表示缺结果、执行失败或未确认投递，仍输出报告。退出码 2 表示无法可靠关联或读取，不输出报告。真实群联调另存脱敏的入站与原群回执标识，隔离回放无法证明群内送达。

## 新增与复核

在 `cases/library/` 新建与题号同名的单题 YAML，并按顺序加入对应清单。现场题保留原文和来源，合成题使用 `SYN-` 前缀、`source: 合成回归` 和独立的 `synthetic-regression-cases.yaml`。每轮在 `user` 中只写当时已知的信息，在 `expected`、`judge_context` 和 `checks` 中维护判据。沿用上游 `eval_cases` 校验，测试后用 `--list` 检查新题归属。

程序会在任何筛选之前检查题号、轮号、合成题来源和冻结基线。基线摘要覆盖套件与轮次顺序、输入和评分指纹。发现变化先检查检出提交和图片，新增现场或合成题无需改动该摘要。需要更新验收基线时另行评审旧新题目、图片与判据的差异，保留旧版以供复测。
