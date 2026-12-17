import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

async function review(t: TestContext, kind: 'faq' | 'document', conflict = false) {
  const product = { id: 'nsag', code: 'NSAG' }
  const resource = { kind, ref: 'kb', purpose: 'answer', scope: { all: true } }
  const items = kind === 'faq' ? [
    { id: 'faq:f', kind, title: '问', content: '答', approved: false, scope: {}, changed: true },
    { id: 'faq:g', kind, title: '待审核', content: '答', approved: false, scope: {} },
  ] : [
    { id: 'document:d', kind, title: '说明', content: 'text', approved: true, scope: { series: ['7.x'] } },
    {
      id: 'wiki:w', kind: 'wiki', title: 'Wiki', content: 'text', approved: false, scope: {},
      sources: [{ id: 'chunk', revision: 'r' }], source_documents: ['document:d'],
    },
  ]
  const post = t.mock.fn(async (_url: string, _body: unknown) => ({
    success: true, data: { revision: 5, fingerprint: 'fp', items },
  }))
  const put = t.mock.fn(async (_url: string, _body: unknown) => {
    if (conflict) throw { status: 409 }
    return { success: true }
  })
  const saved = t.mock.fn()
  const { vm } = fixture(t).component(new URL('./ProductReview.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/utils/request': { post, put },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
  }, { product, resource, onSaved: saved })
  await flush()
  const endpoint = '/api/v1/support/products/nsag/review'
  assert.equal(post.mock.calls[0].arguments[0], endpoint)
  assert.deepEqual(JSON.parse(JSON.stringify(post.mock.calls[0].arguments[1])), { kb_id: 'kb', purpose: 'answer' })
  function submitted() {
    assert.equal(put.mock.calls[0].arguments[0], endpoint)
    return JSON.parse(JSON.stringify(put.mock.calls[0].arguments[1]))
  }
  return { vm, saved, put, submitted }
}

test('review requires explicit scope and submits only approved items under the current fingerprint', async t => {
  const { vm, saved, put, submitted } = await review(t, 'faq')
  vm.items[0].approved = true
  await vm.submit()
  assert.equal(put.mock.callCount(), 0)
  vm.items[0].scope = { include: ['7.0.29.2'] }
  await vm.submit()
  assert.equal(saved.mock.callCount(), 1)
  assert.deepEqual(submitted(), {
    kb_id: 'kb', purpose: 'answer', revision: 5, fingerprint: 'fp',
    items: [{ id: 'faq:f', scope: { include: ['7.0.29.2'] } }],
  })
})

test('Wiki approval requires its source document and maps a single passage to the exact chunk', async t => {
  const { vm, saved, put, submitted } = await review(t, 'document')
  vm.items[0].approved = false
  Object.assign(vm.items[1], { approved: true, scope: { all: true }, passage_ref: 'w/p1' })
  await vm.submit()
  assert.equal(put.mock.callCount(), 0)
  vm.items[0].approved = true
  await vm.submit()
  assert.equal(saved.mock.callCount(), 1)
  assert.deepEqual(submitted().items[1], {
    id: 'wiki:w', scope: { all: true }, source_id: 'chunk', passage_ref: 'w/p1',
  })
})

test('a conflict on withdrawal keeps edits and prevents overwriting the new revision', async t => {
  const { vm, saved, put, submitted } = await review(t, 'document', true)
  vm.items[0].approved = false
  await vm.submit()
  assert.deepEqual(submitted().items, [])
  assert.equal(vm.stale, true)
  assert.equal(vm.items[0].approved, false)
  assert.equal(saved.mock.callCount(), 0)
  await vm.submit()
  assert.equal(put.mock.callCount(), 1)
})
