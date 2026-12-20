import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import * as vue from 'vue'
import { renderToString } from 'vue/server-renderer'
import type { TicketReply } from '@/api/support'
import { fixture } from '../../test-utils/vueFixture.ts'

const reply: TicketReply = {
  task_id: 'task', attempt_no: 1, kind: 'reply', status: 'sent', late_status: '', handed_ms: 1, finished_ms: 2,
  available: true, text: '同一标题的答复',
}
const proof = { publication: 'a'.repeat(64), guidance: 'guidance-v149', runtime_called: false }

function renderer(t: TestContext, locale = 'zh-CN') {
  const file = new URL('./TicketReplyProvenance.vue', import.meta.url)
  const { descriptor } = parse(readFileSync(file, 'utf8'), { filename: file.pathname })
  const script = compileScript(descriptor, { id: 'reply-provenance', inlineTemplate: true })
  const component = fixture(t).evaluate(script.content, {
    vue, 'vue-i18n': { useI18n: () => ({ locale: vue.ref(locale) }) },
    '@/utils/clipboard': { copyWithToast: async () => true },
  }).default
  return (reply: TicketReply) => {
    const app = vue.createSSRApp(component, { reply })
    app.component('t-icon', { render: () => null })
    return renderToString(app)
  }
}

test('legacy and unavailable replies have no provenance panel', async t => {
  const render = renderer(t)
  assert.doesNotMatch(await render(reply), /<details/)
  assert.doesNotMatch(await render({ ...reply, available: false, provenance: proof }), /<details|guidance-v149/)
})

test('each archived attempt shows its own versions, actual runtime and accepted passage digests only', async t => {
  const render = renderer(t)
  const first = { ...proof, model: 'unused-model', snapshot: 'b'.repeat(64), sources: ['1234567890abcdef'], prompt: 'private-draft' }
  const html = await render({ ...reply, provenance: first })
  assert.match(html, /<details[^>]*><summary[^>]*>答复依据/)
  assert.match(html, /未调用/)
  assert.match(html, /guidance-v149/)
  assert.match(html, /1234567890abcdef/)
  for (const hash of [first.publication, first.snapshot]) {
    assert.ok(html.includes(hash))
    assert.ok(html.includes('>' + hash.slice(0, 12) + '<'))
  }
  assert.doesNotMatch(html, /unused-model|private-draft/)

  const retry = await render({ ...reply, attempt_no: 2, provenance: {
    ...proof, publication: 'c'.repeat(64), runtime_called: true, runtime_failed: true, model: 'MiniMax-M3.1-Flash',
  } })
  assert.match(retry, /MiniMax-M3\.1-Flash/)
  assert.match(retry, /调用报错/)
  assert.match(retry, /未记录采信文段/)
  assert.doesNotMatch(retry, /未调用|无依据|1234567890abcdef|aaaaaaaaaaaa|bbbbbbbbbbbb/)
})

test('English reply details distinguish an unnamed runtime call from a skipped call', async t => {
  const render = renderer(t, 'en-US')
  const html = await render({ ...reply, provenance: { ...proof, runtime_called: true } })
  assert.match(html, /Response details/)
  assert.match(html, /Called/)
  assert.doesNotMatch(html, /Not called|Call error|未调用/)
})
