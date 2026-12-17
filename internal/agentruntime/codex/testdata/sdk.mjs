// Offline stand-in for the demo's @openai/codex-sdk. No network or real credentials.
import assert from "node:assert/strict"
import { basename } from "node:path"
import { spawn } from "node:child_process"
import { writeFileSync } from "node:fs"

export class Codex {
  constructor(options) {
    this.options = options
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
          assert.deepEqual(input.slice(1).map(img => [img.type, basename(img.path)]), [
            ["local_image", "tmp-20261217-first.png"], ["local_image", "tmp-20261217-second.png"]
          ])
        }
        const canned = {
          "rogue-fact": {answer_items: [answer], escalations: [], facts: [{result: "verified"}]},
          "incomplete-option": {answer_items: [{...answer, options: [{label:"第二台", image_no:2}]}], escalations: []},
          "empty": {answer_items: [], escalations: []},
          "unsourced": {answer_items: [{kind:"guidance", text:"已确认兼容"}], escalations: []},
          "bad-escalation": {answer_items: [answer], escalations: ["@staff"]},
          "local-file": {answer_items: [answer], escalations: [], images:["/etc/passwd"]},
        }
        let text = JSON.stringify(canned[prompt] ?? {answer_items: [answer], escalations: []})
        if (prompt === "malformed") text = "private-input"
        if (prompt === "trailing") text += "{}"
        async function* events() {
          yield {type: "thread.started", thread_id: prompt === "changed-thread" ? "other" : id}
          yield {type: "turn.started"}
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
