// An SDK fixture for local replay. It does not infer real product behavior.
import { randomUUID } from "node:crypto"

async function search(product_id, query) {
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
      params: {name: "search_product_knowledge", arguments: {product_id, query}},
    }),
  })
  if (!response.ok) throw new Error("local MCP unavailable")
  const body = await response.text()
  const data = body.split(/\r?\n/).find(line => line.startsWith("data:"))
  const {result} = JSON.parse(data ? data.slice(5) : body)
  if (!result || result.isError) throw new Error("search failed")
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
  const matches = available_products.filter(product =>
    [product.name, product.id, ...(product.aliases ?? [])].some(name => name && text.toLowerCase().includes(name.toLowerCase())))
  const product = matches.length === 1 ? matches[0].id
    : matches.length === 0 && group_default_products.length === 1 ? group_default_products[0] : null
  if (!product) return [{kind: "clarify", field: "product", question: "请补充产品名称。"}]
  const result = await search(product, text.includes("诊断日志") ? "诊断日志" : text)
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
