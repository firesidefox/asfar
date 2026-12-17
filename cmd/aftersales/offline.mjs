// An SDK fixture for local replay. It does not infer real product behavior.
import { randomUUID } from "node:crypto"

async function callTool(name, args) {
  const url = new URL(process.env.WEKNORA_SUPPORT_URL)
  if (url.protocol !== "http:" || url.hostname !== "127.0.0.1") throw new Error("expected local MCP")
  const response = await fetch(url, {
    method: "POST",
    redirect: "error",
    headers: {
      "Content-Type": "application/json",
      "Accept": "application/json, text/event-stream",
      "Authorization": "Bearer " + process.env.WEKNORA_SUPPORT_TOKEN,
    },
    body: JSON.stringify({
      jsonrpc: "2.0", id: 1, method: "tools/call",
      params: {name, arguments: args},
    }),
  })
  if (!response.ok) throw new Error("local MCP unavailable")
  const body = await response.text()
  const data = body.split(/\r?\n/).find(line => line.startsWith("data:"))
  const {result} = JSON.parse(data ? data.slice(5) : body)
  if (!result || result.isError) throw new Error("local MCP tool failed")
  return JSON.parse(result.content[0].text)
}

async function answer(prompt) {
  const {images = [], previous_case, message, available_products = [], group_default_products = []} = prompt
  if (images.length > 1 && !previous_case?.selected) {
    const options = images.map(image => ({...image, label: "第" + "一二三四"[image.image_no - 1] + "台"}))
    return [{
      kind: "clarify", field: "affected_object", options,
      question: "需要排查哪一台设备？请回复" + options.map(o => "“" + o.label + "”").join("或") + "。",
    }]
  }
  const selected = previous_case?.selected
  if (selected?.image_no && (images.length !== 1 || images[0].image_no !== selected.image_no ||
      images[0].message_ref !== selected.message_ref || images[0].object_ref !== selected.object_ref)) {
    throw new Error("mismatched replay image")
  }
  const text = [previous_case?.original, message].join(" ").trim()
  const {observations = [], previously_verified_usage} = prompt
  const ids = new Set(observations.map(row => row.product_id))
  for (const product of available_products) {
    if ([product.name, product.id, ...(product.aliases ?? [])].some(name => name && text.toLowerCase().includes(name.toLowerCase()))) {
      ids.add(product.id)
    }
  }
  // The fixture chooses roles only. Versions and decisions come from the
  // platform's message observations and the reviewed compatibility records.
  function roles(id) {
    const rows = observations.filter(row => row.product_id === id && row.observed_version)
    return rows.length ? [...new Set(rows.map(row => row.version_role))] : ["current"]
  }
  const usage = text.includes("登录") ? "client_certificate_login" : previously_verified_usage
  if (ids.size === 2 && ids.has("nsag") && ids.has("ca") && usage) {
    const facts = []
    for (const version_role of roles("nsag")) {
      for (const related_version_role of roles("ca")) {
        const check = await callTool("query_compatibility", {
          product_id: "nsag", related_product_id: "ca", usage, version_role, related_version_role,
        })
        const {verification_ref, outcome, result, conditions} = check
        facts.push({kind: "fact", verification_ref, outcome, result, conditions})
      }
    }
    return facts
  }
  const product = ids.size === 1 ? [...ids][0]
    : ids.size === 0 && group_default_products.length === 1 ? group_default_products[0] : null
  if (!product) return [{kind: "clarify", field: "product", question: "请补充产品名称。"}]
  const result = await callTool("search_product_knowledge", {
    product_id: product, version_role: roles(product)[0], query: text.includes("诊断日志") ? "诊断日志" : text,
  })
  const evidence = (result.evidence ?? []).filter(item => item.excerpt && item.evidence_id)
  if (!evidence.length) return [{kind: "clarify", field: "version", question: "请补充现场产品版本。"}]
  return evidence.map(item => ({kind: "guidance", text: item.excerpt, evidence_ids: [item.evidence_id]}))
}

export class Codex {
  startThread() { return this.resumeThread(randomUUID()) }

  resumeThread(id) {
    return {
      async runStreamed(input) {
        const prompt = JSON.parse(input[0].text)
        if ((prompt.images?.length ?? 0) !== input.length - 1) throw new Error("missing replay attachment")
        const text = JSON.stringify({answer_items: await answer(prompt), escalations: []})
        async function* events() {
          yield {type: "thread.started", thread_id: id}
          yield {type: "turn.started"}
          yield {type: "item.completed", item: {type: "agent_message", text}}
          yield {type: "turn.completed", usage: {input_tokens: 0, output_tokens: 0, cached_input_tokens: 0}}
        }
        return {events: events()}
      },
    }
  }
}
