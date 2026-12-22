// Offline stand-in for the demo's @openai/codex-sdk. No network or real credentials.
import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { readFileSync, writeFileSync } from "node:fs"

export class Codex {
  constructor(options) {
    this.options = options
    const { config } = options
    assert.equal(config.skills.bundled.enabled, false)
    if (config.developer_instructions !== undefined) {
      assert.equal(config.model_instructions_file, undefined)
      assert.match(config.developer_instructions, /^你是售后技术支持工程师/)
      assert.match(config.developer_instructions, /field_history.*已排除/)
      return
    }
    const instructions = readFileSync(config.model_instructions_file, "utf8")
    assert.match(instructions, /^你是企业售后助手/)
    if (instructions.startsWith("你是企业售后助手。本轮只收集现场信息") ||
        instructions.startsWith("你是企业售后助手。本轮仅核对补充的网络面板")) {
      assert.match(instructions, /不调用工具/)
      assert.doesNotMatch(instructions, /search_product_knowledge|escalate/)
    } else if (!instructions.startsWith("你是企业售后助手，本轮仅校订")) {
      if (instructions.startsWith("你是企业售后助手。本轮仅登记")) {
        assert.doesNotMatch(instructions, /search_product_knowledge/)
      } else {
        assert.match(instructions, /search_product_knowledge/)
      }
      assert.match(instructions, /escalate/)
    }
  }

  startThread(opts) {
    return this.resumeThread("thread-new", opts)
  }

  resumeThread(id, opts) {
    return {
      runStreamed: async (input) => {
        const answer = input.length === 3
          ? {
              kind: "clarify", field: "affected_object", question: "哪台设备登录失败？",
              options: [
                {label: "第一台", object_ref: "gw-primary", message_ref: "msg-1", image_no: 1},
                {label: "第二台", object_ref: "gw-standby", message_ref: "msg-1", image_no: 2},
              ]
            }
          : {kind: "clarify", field: "product", question: "请补充产品名称。"}
        const prompt = input[0].text
        if (prompt === "published-guidance" || prompt.startsWith('{"manual":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.match(policy, /常规单资源故障优先恢复或验证业务.*低风险、可逆.*原失败业务验证/)
          assert.match(policy, /已有完整基础版本时不默认索取补丁号和全套升级历史/)
          assert.match(policy, /问题已经解决就收束，不追加例行追问/)
          if (prompt === "published-guidance") {
            assert.match(policy, /全局或整类核心业务中断.*立即停改.*调用 escalate.*不安排复现/)
            assert.match(policy, /首次检索未命中、内部查证源不可用或现场缺信息，不自动转研/)
            assert.match(policy, /有同范围的决定性原文就结束，不为使用每种工具继续查询/)
            assert.match(policy, /product_guide_documents 中的适用索引.*直接调用 read_document/)
            assert.match(policy, /不重复读取已提供的 AGENTS\.md/)
            assert.match(policy, /内部工具未开放或查证失败.*不要把内部故障改成向用户索取无关材料/)
            assert.doesNotMatch(policy, /关键事实无法核实时?或已排查仍无解时/)
          } else {
            assert.match(policy, /修订先覆盖用户问到的内容.*完整配置入口.*仅删除或修正/)
            assert.match(policy, /明确请求单资源试改.*保留有依据的试改、发布、回读及业务复测步骤/)
          }
          assert.match(policy, /版本分界.*端口用途.*分别引用/)
          assert.match(policy, /登录身份是否为系统管理员.*核对两端管理权限/)
          assert.match(policy, /应用层签名.*TLS.*客户端证书/)
          assert.match(policy, /管理员用 UKey 还是用口令？.*登录页.*握手选证书/)
          assert.match(policy, /管理台.*本机.*另一台.*访问来源.*认证方式.*公网.*独立管理通道/)
          assert.match(policy, /管理台.*未发布业务资源.*管理员登录.*只读.*不要求.*业务访问/)
          assert.match(policy, /用途未明.*访问来源.*本机还是另一台管理台/)
          assert.match(policy, /管理台.*未报告.*证书告警.*不展开/)
          assert.match(policy, /维护接入.*版本.*通用.*停止.*检索.*management_procedure.*恢复/)
          assert.match(policy, /维护接入.*同一条 guidance.*不另加 clarify/)
          if (prompt === "published-guidance") assert.match(policy, /images_by_evidence.*图片 ID/)
          else assert.doesNotMatch(policy, /images_by_evidence/)
          assert.match(policy, /外地.*上门.*management_direction.*版本.*端口/)
          assert.match(policy, /本机.*首句.*L3VPN.*另一台.*白名单/)
          assert.match(policy, /management_direction.*management_authentication.*分别引用.*若后端.*客户端证书.*HTTPS.*TLS/)
          assert.match(policy, /内网.*原入口.*实际登录.*仅适用于内网.*国密需求/)
          assert.match(policy, /同一台.*内网.*异地.*单独.*登录/)
          assert.match(policy, /management_listener.*本机.*管理页面.*分别引用/)
          assert.match(policy, /补答只讲新增判断.*避免重发/)
          assert.match(policy, /选证书.*接入目标.*不新增.*代理/)
          assert.match(policy, /浏览器.*证书.*TLS.*七层.*复验/)
          assert.match(policy, /证书.*握手.*协商协议/)
          assert.match(policy, /未安装客户端.*同一终端.*同一目标.*业务请求.*不能证明.*拦截/)
          assert.match(policy, /日志页面.*故障时间.*脱敏.*不展开菜单演进/)
          assert.match(policy, /客户端登录方式.*主要认证.*二次认证.*发布包/)
          assert.match(policy, /现网.*备份.*同步方向.*回退/)
          assert.match(policy, /当前承载端.*配置基准.*选择配置来源不代表授权覆盖或切换/)
          assert.match(policy, /配置差异.*同步范围.*分别备份.*停止/)
          assert.match(policy, /组建前.*双机同步.*组建后.*数据库/)
          assert.match(policy, /全量同步.*配置对比.*实际/)
          assert.match(policy, /403.*页面.*请求.*原因/)
          assert.match(policy, /HTTP 403.*前端.*代理.*后端.*权限/)
          assert.match(policy, /补充业务.*本次请求.*不重复.*端口表/)
          assert.match(policy, /承载业务.*实地址.*浮动地址.*心跳/)
          assert.match(policy, /主备角色.*规划.*一致.*其他版本/)
          assert.match(policy, /相邻版本反例.*自动拦截/)
          assert.match(policy, /浮动地址.*字段.*重复/)
          assert.match(policy, /请核对.*可用.*检查/)
          assert.match(policy, /部署.*编号.*接线.*验收.*可选/)
          assert.match(policy, /网络探测.*缺少实参.*省略命令.*参数名/)
          assert.match(policy, /开关.*关闭.*开启.*读取失败/)
          assert.match(policy, /隐藏页.*侧边栏.*拼接/)
          assert.match(policy, /手册.*隐藏标记.*链接/)
          assert.match(policy, /关闭.*误关.*不建议.*变更/)
          assert.match(policy, /符合预期.*排除.*故障/)
          assert.match(policy, /指定容器.*实际组件.*安装状态.*登录成功只验证本次请求/)
          assert.match(policy, /previous_case.*last_delivered_reply.*建议.*已执行/)
          assert.match(policy, /右上角.*不能.*完整.*最近.*成功/)
          assert.match(policy, /边界.*版本号.*不重叠/)
          assert.match(policy, /HA.*可用.*实测/)
        }
        if (prompt.startsWith('{"diagnostic_focus":') || prompt.startsWith('{"probe_target":') || prompt.startsWith('{"screen_focus":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.doesNotMatch(policy, /private-instruction|private-material|untrusted-value/)
          const example = policy.split("\n").find(line => line.startsWith("格式示意 "))
          if (prompt.includes("untrusted-value")) {
            assert.match(example, /本轮有效ID/)
          } else {
            const [item] = JSON.parse(example.slice(example.indexOf("{"), example.lastIndexOf("}") + 1)).answer_items
            assert.deepEqual(item.evidence_ids, ["ev_123456789012345"])
            assert.doesNotMatch(item.text, /具体值|```/)
            assert.ok(example.includes(Object.keys(JSON.parse(prompt))[0]))
            if (prompt.startsWith('{"screen_focus":')) assert.match(policy, /逐行对应失败请求与状态码/)
          }
        }
        if (prompt.startsWith('{"incident_intake":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          const q = JSON.parse(prompt)
          assert.doesNotMatch(policy, /private-incident|untrusted-value/)
          if (q.previous_case || q.existing_matters || q.images || q.handoff_hint) {
            assert.doesNotMatch(policy, /本轮收集首报/)
          } else {
            assert.ok(policy.length < 650)
            assert.match(policy, /本轮收集首报/)
            assert.match(policy, /登录前.*登录后/)
            assert.match(policy, /错误码/)
            assert.match(policy, /affected_object/)
          }
        }
        if (prompt.startsWith('{"handoff_brief":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          const q = JSON.parse(prompt)
          assert.doesNotMatch(policy, /untrusted-value|private-incident/)
          if (q.previous_case || q.existing_matters || q.images) {
            assert.doesNotMatch(policy, /本轮仅登记/)
          } else {
            assert.ok(policy.length < 850)
            assert.match(policy, /本轮仅登记.*先调用.*escalate/)
            assert.match(policy, /registered.*event_id.*matter_ref/)
            assert.match(policy, /未登记.*不得.*编号/)
          }
        }
        if (prompt.startsWith('{"screen_task":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.equal(this.options.config.mcp_servers, undefined)
          assert.ok(policy.length < 1000)
          assert.doesNotMatch(policy, /private-incident/)
          const task = JSON.parse(prompt).screen_task
          if (task === "compare_monitor") {
            assert.match(policy, /monitor_rows/)
            assert.doesNotMatch(policy, /移动接入VPN/)
            assert.deepEqual(JSON.parse(prompt), {screen_task:task, image_numbers:[1,2]})
          } else {
            assert.match(policy, /"kind":"clarify"/)
          }
          if (task === "verify_monitor") assert.match(policy, /Image #1 对应原图 2/)
          if (task === "identify_image") assert.match(policy, /image_version_hint/)
        }
        if (prompt.startsWith('{"screen_intake":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.ok(policy.length < 700)
          assert.doesNotMatch(policy, /untrusted-value/)
          assert.match(policy, /"field":"product".*产品名称.*完整安装版本.*无需重发/)
        }
        if (prompt.startsWith('{"transcribe_network":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.equal(input.length, 2)
          assert.equal(this.options.config.mcp_servers, undefined)
          assert.equal(prompt, '{"transcribe_network":1}')
          assert.match(policy, /"kind":"network_panel".*"image_no":1.*"rows"/)
          assert.doesNotMatch(policy, /private-material|private-instruction|ev_|upstream_status/)
        }
        if (prompt.startsWith('{"screen_brief":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          if (JSON.parse(prompt).screen_review_only) {
            assert.equal(input.length, 1)
            assert.match(policy, /不调用工具/)
            assert.doesNotMatch(policy, /search_product_knowledge|escalate/)
          }
          assert.doesNotMatch(policy, /private-instruction|private-material|untrusted-value/)
          const ids = JSON.parse(prompt).manual.map(p => p.evidence_id)
          if (ids.includes("untrusted-value")) {
            assert.match(policy, /版本分界.*端口用途/)
          } else {
            assert.ok(policy.length < 1400)
            assert.match(policy, /screen_focus/)
            assert.match(policy, /截图.*指令/)
            assert.match(policy, /upstream_status/)
            for (const id of ids) assert.ok(policy.includes(id))
          }
        }
        if (prompt.startsWith('{"probe_brief":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.doesNotMatch(policy, /private-instruction|private-material|untrusted-value/)
          if (JSON.parse(prompt).images_by_evidence) {
            assert.match(policy, /引用.*images_by_evidence.*顶层 images/)
            assert.doesNotMatch(policy, /private-image/)
          }
          const id = JSON.parse(prompt).manual[0].evidence_id
          if (id === "untrusted-value") {
            assert.match(policy, /版本分界.*端口用途/)
          } else {
            assert.ok(policy.length < 1400)
            assert.match(policy, /probe_target/)
            assert.match(policy, /只读/)
            assert.ok(policy.includes(id))
            assert.doesNotMatch(policy, /具体值如下|用户给出的完整值|本次现象能确认的范围/)
          }
        }
        if (prompt.startsWith('{"product_questions":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.ok(policy.length < 1600)
          assert.match(policy, /search_product_knowledge.*document_id.*read_document/)
          assert.match(policy, /passages.*evidence_id/)
          assert.match(policy, /失败.*另一/)
          assert.match(policy, /只读/)
          const example = policy.split("\n").find(line => line.startsWith("格式示意 "))
          const items = JSON.parse(example.slice(example.indexOf("{"), example.lastIndexOf("}") + 1)).answer_items
          assert.equal(items.length, 2)
          assert.match(items[0].text, /^\*\*AISG /)
          assert.match(items[1].text, /^\*\*NSAG /)
          assert.doesNotMatch(example, /现场现象|有依据的核对方法和判断条件/)
          assert.notDeepEqual(items[0].evidence_ids, items[1].evidence_ids)
          assert.match(policy, /product_questions.*read_document.*各自.*原文/)
          assert.doesNotMatch(policy, /private-symptom|other-symptom|除上述分客户端核对外/)
        }
        if (prompt.startsWith('{"available_products":[],"product_questions":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.match(policy, /版本分界.*端口用途/)
          assert.doesNotMatch(policy, /private-symptom|other-symptom|untrusted-value/)
        }
        if (prompt.startsWith('{"client_comparison":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          const example = policy.split("\n").find(line => line.startsWith("格式示意 "))
          const items = JSON.parse(example.slice(example.indexOf("{"), example.lastIndexOf("}") + 1)).answer_items
          assert.deepEqual(items.map(i => i.evidence_ids), [["ev_123456789012345"], ["ev_234567890123456"]])
          assert.match(items[0].text, /^\*\*OneConnect\*\*/)
          assert.match(items[1].text, /^\*\*SSLClient\*\*/)
          assert.doesNotMatch(policy, /将实际使用的 evidence_id 放进同一条/)
        }
        if (prompt === "published-guidance") {
          assert.match(readFileSync(this.options.config.model_instructions_file, "utf8"), /pending.*定位.*不预设原因/)
          assert.match(readFileSync(this.options.config.model_instructions_file, "utf8"), /matching_rows.*优先.*承载.*浮动地址.*next_start/)
          assert.match(readFileSync(this.options.config.model_instructions_file, "utf8"), /仅用端口号.*检索/)
          assert.ok(this.options.config.tool_output_token_limit >= 12000)
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          const example = policy.split("\n").find(line => line.startsWith("格式示意 "))
          const item = JSON.parse(example.slice(example.indexOf("{"), example.lastIndexOf("}") + 1)).answer_items[0]
          assert.equal(item.kind, "guidance")
          assert.match(item.text, /^\*\*.*\*\*/)
          assert.match(item.text, /\n\n```\n[^\n]+\n```\n\n/)
          assert.doesNotMatch(policy, /text":"核查操作步骤/)
          assert.doesNotMatch(policy, /不要用 read_document 重读/)
          assert.match(policy, /原问.*逐项.*请求路径/)
          assert.match(policy, /核对工单所属产品.*产品冲突.*未查询.*补丁分别查目录.*现场已安装/)
          assert.match(policy, /matching_rows.*同页.*evidence_id/)
          assert.match(policy, /请求路径.*不含.*查询串/)
          assert.match(policy, /仅凭.*404.*不能.*路径错误/)
          assert.match(policy, /ev_.*document_id/)
          assert.match(policy, /半角尖括号.*方括号.*早于.*从该版本起/)
          assert.match(policy, /简单.*直接查正式资料/)
          assert.match(policy, /技能或配套手册.*related_documents.*read_document.*document_id.*start.*passages.*evidence_id/)
          assert.match(policy, /readable=true.*match_start.*作为 start.*相邻/)
          assert.match(policy, /当前页未覆盖.*additional_starts.*同一文档的 start.*实际读到的 evidence_id/)
          assert.match(policy, /related_references.*_MODULE_REGISTRY\.toml.*_FACTS\.toml/)
          assert.match(policy, /事实表.*related_documents.*read_document/)
          assert.match(policy, /product_guide_documents.*AGENTS\.md.*原始素材.*related_documents.*read_document/)
          assert.match(policy, /配置样例.*工单.*源码.*转研/)
          assert.match(policy, /coverage\.unavailable.*已配置.*不可读.*status_evidence_id/)
          assert.match(policy, /coverage\.no_source_files.*可检索.*no_match.*status_evidence_id/)
          assert.match(policy, /reference_only.*search_product_knowledge.*read_document.*evidence_id/)
          assert.match(policy, /客户端检索为空.*线索.*客户端名.*search_product_knowledge.*read_document.*接入方式/)
          assert.match(policy, /策略下发.*VPN.*即使客户端.*网关原文.*本轮 manual.*不必重复/)
          assert.match(policy, /分别.*每个客户端.*guidance.*加粗.*仅引用.*原文/)
          assert.match(policy, /同一.*矩阵.*完整原句/)
          assert.match(policy, /description.*read_product_reference.*path.*正式资料/)
          assert.match(policy, /locations.*path.*start.*分别.*行号/)
          assert.doesNotMatch(policy, /先用 search_product_knowledge 定位资料|产品明确的操作问题先用|客户端问题先用它定位/)
          assert.match(policy, /源码核验.*资料.*本轮/)
          for (const field of ["readable", "read_document", "related_documents", "previous_start", "next_start", "passages", "product_guide", "product_skills", "read_product_reference", "search_product_references", "related_references", "reference_only"]) {
            assert.ok(policy.includes(field), field)
          }
        }
        const providers = {
          "check-tencent": ["Tencent_Cloud_Token_Plan", "hy4", "Token_Plan_API_KEY", "https://tokenhub.tencentmaas.com/plan/v3"],
          "check-aliyun": ["Aliyun_Token_Plan", "qwen3.8-flash", "ALIYUN_TOKEN_PLAN_API_KEY", "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"],
          "check-deepseek": ["DeepSeek", "deepseek-flash", "DEEPSEEK_API_KEY", "https://api.deepseek.com"],
          "check-minimax": ["MiniMax", "MiniMax-M3.1-Flash", "MINIMAX_API_KEY", "https://api.minimax.cn/v1"],
        }
        if (Object.hasOwn(providers, prompt)) {
          const [name, model, envKey, baseURL] = providers[prompt]
          const config = this.options.config
          if (name === "MiniMax" || name === "DeepSeek") assert.equal(config.model_reasoning_effort, "low")
          assert.equal(opts.model, model)
          assert.equal(opts.webSearchMode, "disabled")
          assert.equal(opts.networkAccessEnabled, false)
          assert.equal(this.options.apiKey, undefined)
          assert.equal(JSON.stringify([this.options, input, process.argv]).includes("test-plan-token"), false)
          for (const [, , key] of Object.values(providers)) {
            assert.equal(process.env[key], key === envKey ? "test-plan-token" : undefined)
          }
          for (const key of ["CODEX_API_KEY", "OPENAI_API_KEY", "HTTPS_PROXY", "WEKNORA_DINGTALK_SECRET"]) {
            assert.equal(process.env[key], undefined)
          }
          assert.equal(config.model_provider, name)
          assert.deepEqual(Object.keys(config.model_providers), [config.model_provider])
          const provider = config.model_providers[config.model_provider]
          assert.equal(provider.name, config.model_provider)
          assert.equal(provider.base_url, baseURL)
          assert.equal(provider.env_key, envKey)
          assert.equal(provider.wire_api, "responses")
          assert.equal(provider.requires_openai_auth, false)
          assert.equal(config.disable_response_storage, true)
          assert.equal(config.analytics.enabled, false)
          assert.equal(config.features.system_proxy_fallback, false)
          assert.equal(config.skills.bundled.enabled, false)
        }
        if (prompt === "check-ollama") {
          const { config, apiKey } = this.options
          assert.equal(apiKey, undefined)
          for (const env of ["OPENAI_API_KEY", "CODEX_API_KEY", "HTTPS_PROXY"]) assert.equal(process.env[env], undefined)
          assert.equal(config.model_provider, "local_ollama")
          const provider = config.model_providers[config.model_provider]
          assert.match(provider.base_url, /^http:\/\/127\.0\.0\.1:\d+\/[a-f0-9-]+\/v1$/)
          assert.notEqual(provider.base_url, "http://127.0.0.1:32224/v1")
          assert.equal(provider.wire_api, "responses")
          assert.equal(provider.requires_openai_auth, false)
          assert.equal(config.model_reasoning_effort, "none")
          assert.equal(config.features.system_proxy_fallback, false)
        }
        if (prompt === "hang") {
          const child = spawn(process.execPath, ["-e", "setTimeout(() => {}, 5000)"], {stdio:"ignore"})
          writeFileSync("../tmp-20261217-child-pid", String(child.pid))
          await new Promise(resolve => setTimeout(resolve, 5000))
        }
        if (prompt === "check-scope") {
          const config = this.options.config
          assert.equal(this.options.apiKey, "fixture")
          assert.equal(process.env.DB_PASSWORD, undefined)
          assert.equal(opts.sandboxMode, "read-only")
          assert.equal(opts.approvalPolicy, "never")
          assert.equal(opts.webSearchMode, "disabled")
          assert.equal(opts.networkAccessEnabled, false)
          assert.equal(opts.workingDirectory, process.cwd())
          assert.equal(config.features.shell_tool, false)
          assert.deepEqual(Object.keys(config.mcp_servers), ["support"])
          assert.equal(config.mcp_servers.support.url, "http://127.0.0.1:33100/mcp")
          assert.equal(process.env[config.mcp_servers.support.bearer_token_env_var], "turn-secret")
          assert.equal(JSON.stringify(input).includes("turn-secret"), false)
          assert.equal(input.length, 3)
          for (const [i, img] of input.slice(1).entries()) {
            assert.equal(img.type, "local_image")
            assert.match(img.path, new RegExp("^tmp-[0-9]{8}-screen-" + (i + 1) + "\\.png$"))
          }
        }
        const canned = {
          "guidance-only": {answer_items: [{kind:"guidance", text:"核对节点接收。", evidence_ids:["p"]}]},
          "null-decisions": {answer_items: [{kind:"guidance", text:"核对节点接收。", evidence_ids:["p"]}], escalations:null},
          "rogue-fact": {answer_items: [answer], escalations: [], facts: [{result: "verified"}]},
          "incomplete-option": {answer_items: [{...answer, options: [{label:"第二台", image_no:2}]}], escalations: []},
          "empty": {answer_items: [], escalations: []},
          "unsourced": {answer_items: [{kind:"guidance", text:"已确认兼容"}], escalations: []},
          "bad-escalation": {answer_items: [answer], escalations: ["@staff"]},
          "local-file": {answer_items: [answer], escalations: [], images:["/etc/passwd"]},
        }
        let text = JSON.stringify(canned[prompt] ?? {answer_items: [answer], escalations: []})
        if (prompt.startsWith('{"screen_task":"compare_monitor"')) {
          text = JSON.stringify({monitor_rows:[
            {image_no:1, role:"备机", tabs:["策略服务","代理服务"]},
            {image_no:2, role:"主机", tabs:["策略服务","认证服务","代理服务"]},
          ]})
        }
        if (prompt.startsWith('{"transcribe_network":')) {
          text = JSON.stringify({answer_items:[{kind:"network_panel",network_panel:{
            image_no:1,rows:[{name:"script.mjs",status:403,type:"script"}],
          }}],escalations:[]})
        }
        if (prompt.startsWith('{"manual":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          assert.match(policy, /本轮仅校订/)
          assert.match(policy, /按原顺序.*evidence_id/)
          assert.match(policy, /半角尖括号.*方括号.*早于.*从该版本起/)
          assert.match(policy, /源码核验.*资料.*本轮/)
          assert.match(policy, /repair_hint/)
          assert.doesNotMatch(policy, /search_product_knowledge|read_document|escalate|confirm_refs/)
          const passage = JSON.parse(prompt).manual[0]
          text = JSON.stringify({answer_items: [{kind:"guidance", text:passage.passage, evidence_ids:[passage.evidence_id]}], escalations: []})
        }
        if (prompt.startsWith('{"test_reply_images":')) {
          const { test_reply_images, manual: [passage] } = JSON.parse(prompt)
          text = JSON.stringify({
            answer_items: [{kind:"guidance", text:passage.passage, evidence_ids:[passage.evidence_id]}],
            escalations: [], images: test_reply_images,
          })
        }
        if (prompt.startsWith('{"test_image_version":')) {
          const policy = readFileSync(this.options.config.model_instructions_file, "utf8")
          if (input.length === 2) {
            assert.match(policy, /image_version_hint.*"image_no":2.*labels/)
            assert.match(policy, /安装版本.*用户确认/)
          } else {
            assert.doesNotMatch(policy, /image_version_hint/)
          }
          text = JSON.stringify({answer_items:[JSON.parse(prompt).test_image_version], escalations:[]})
        }
        if (prompt.startsWith('{"test_image_options":')) {
          text = JSON.stringify({
            answer_items: [{kind:"clarify",field:"affected_object",question:"要排查图一还是图三？",options:JSON.parse(prompt).test_image_options}],
            escalations: [],
          })
        }
        if (prompt === "malformed") text = "private-input"
        if (prompt === "read-guidance") text = "核对错误码。\nSOURCES: H2,H1"
        if (prompt === "read-link") text = "[资料] [[L1]]\nSOURCES: H1"
        if (prompt === "invalid-citation") text = "核对错误码。\nSOURCES: H0,fake"
        if (prompt === "trailing") text += "{}"
        async function* events() {
          yield {type: "thread.started", thread_id: prompt === "changed-thread" ? "other" : id}
          if (prompt === "busy-after-startup-notice") {
            yield {type:"item.completed",item:{type:"error",message:"configuration notice"}}
          }
          if (prompt === "busy-before-turn") {
            yield {type:"error",message:"We’re currently experiencing high demand, which may cause temporary errors."}
          }
          yield {type: "turn.started"}
          if (prompt === "busy-after-startup-notice" || prompt === "busy-after-turn-error") {
            if (prompt === "busy-after-turn-error") yield {type:"item.completed",item:{type:"error",message:"turn failed"}}
            yield {type:"error",message:"We’re currently experiencing high demand, which may cause temporary errors."}
          }
          if (prompt === "busy-after-start") {
            yield {type:"item.started",item:{type:"mcp_tool_call"}}
            yield {type:"error", message:"We’re currently experiencing high demand, which may cause temporary errors."}
          }
          if (prompt === "plan-after-output") {
            yield {type:"item.completed",item:{type:"agent_message",text:"private-input"}}
            yield {type:"turn.failed", error:{message:"unexpected status 500: Token Plan 套餐用量已达上限 private-input"}}
          }
          if (prompt === "busy") yield {type:"error", message:"We’re currently experiencing high demand, which may cause temporary errors."}
          if (prompt === "plan") yield {type:"turn.failed", error:{message:"unexpected status 500: Token Plan 套餐用量已达上限 private-input"}}
          if (prompt === "other-error") yield {type:"error", message:"private-input"}
          if (prompt === "unauthorized") yield {type:"error", message:"unexpected status 401 Unauthorized: private-input, url: https://example.invalid/responses"}
          if (prompt === "forbidden") yield {type:"turn.failed",error:{message:"unexpected status 403 Forbidden: private-input"}}
          if (prompt === "auth-after-start") {
            yield {type:"item.started",item:{type:"mcp_tool_call"}}
            yield {type:"error",message:"unexpected status 403 Forbidden: private-input"}
          }
          if (prompt === "user-403") yield {type:"error", message:"private-input: unexpected status 403 Forbidden: NSAG"}
          if (prompt === "rate-limited") yield {type:"error", message:"exceeded retry limit, last status: 429 Too Many Requests"}
          if (prompt === "quota") yield {type:"error", message:"Quota exceeded. Check your plan and billing details."}
          if (prompt === "service-down") yield {type:"error", message:"unexpected status 503 Service Unavailable: private-input"}
          if (prompt === "non-provider-status") yield {type:"error", message:"unexpected status 400 Bad Request: private-input 401 403 429 503 Quota exceeded."}
          yield {type: "item.completed", item: {type: "agent_message", text: "过程消息"}}
          yield {type: "item.completed", item: {type: "agent_message", text}}
          if (prompt === "interrupted") return
          if (prompt === "failed") yield {type:"turn.failed", error:{message:"private-input"}}
          yield {type: "turn.completed", usage: {input_tokens: 31, output_tokens: 17, cached_input_tokens: 2}}
        }
        return {events: events()}
      }
    }
  }
}
