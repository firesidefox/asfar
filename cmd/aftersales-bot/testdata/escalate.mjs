// Local SDK stub used only by the dedicated host integration test.
import { randomUUID } from 'node:crypto'

export class Codex {
  startThread() {
    return {
      async runStreamed(input) {
        const prompt = JSON.parse(input[0].text)
        const api = new URL(process.env.WEKNORA_SUPPORT_URL)
        if (api.protocol !== "http:" || api.hostname !== "127.0.0.1" ||
            !prompt.message.includes('NSAG') || !prompt.available_products.some(p => p.id === 'nsag') ||
            JSON.stringify(prompt).includes("private-webhook")) throw new Error("unexpected context")
        const response = await fetch(api, {
          method: "POST", redirect: "error",
          headers: {"Content-Type":"application/json", "Accept":"application/json, text/event-stream",
            "Authorization": "Bearer " + process.env.WEKNORA_SUPPORT_TOKEN},
          body: JSON.stringify({
            jsonrpc:"2.0",id:1,method:"tools/call",params:{name:"escalate",arguments:{
              product_id:"nsag",summary:"登录异常",reason:"核验现场",pending:["核对登录策略"]
            }}
          })
        })
        const body = await response.text()
        const data = body.split(/\r?\n/).find(line => line.startsWith("data:"))
        const result = JSON.parse(data ? data.slice(5) : body).result
        const {event_id, matter_ref: ref, mode} = JSON.parse(result.content[0].text)
        if (mode !== 'registered') throw new Error("expected registration")
        const text = JSON.stringify({answer_items:[],escalations:[{
          product_id:"nsag",event_id,confirm_refs:[ref],cancel_refs:[],cancel_reasons:{},
          details:{[ref]:{summary:"登录异常",pending:["核对登录策略"],verification_refs:[]}}
        }]})
        async function* events() {
          yield {type:"thread.started",thread_id:randomUUID()}
          yield {type:"item.completed",item:{type:"agent_message",text}}
          yield {type:"turn.completed",usage:{input_tokens:0,output_tokens:0,cached_input_tokens:0}}
        }
        return {events:events()}
      }
    }
  }
}
