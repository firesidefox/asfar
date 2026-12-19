import test from 'node:test'
import assert from 'node:assert/strict'
import { ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

test('compatibility preview sends the two roles separately and discards a stale response', async t => {
  const product = { id: 'nsag', code: 'NSAG', versions: [], compatibilities: [] }
  let request: any
  let release!: (data: unknown) => void
  const { vm } = fixture(t).component(new URL('./ProductSearch.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN') }) },
    '@/api/products': { listProducts: async () => [{ id: 'ca', enabled: true, versions: [] }] },
    '@/utils/request': { post: async (url: string, body: any) => {
      request = { url, body }
      return new Promise(resolve => { release = resolve })
    } },
  }, { product })
  await flush()
  vm.mode = 'compatibility'
  vm.form.related_product_id = 'ca'
  vm.form.usage = 'https'
  vm.form.version_role = 'target'
  vm.form.version = '7.0.29.2'
  await flush()
  const done = vm.run()
  assert.equal(request.url, '/api/v1/support/products/nsag/compatibility')
  assert.equal(request.body.version_role, 'target')
  assert.equal(request.body.related_version_role, 'current')
  assert.equal(request.body.related_version, '')
  assert.ok(!('query' in request.body))
  vm.form.version = '7.0.28'
  await flush()
  release({ success: true, data: { result: 'unsupported' } })
  await done
  assert.equal(vm.result, null)
})

test('reading a published hit keeps its scope, follows a heading and drops a stale response', async t => {
  const requests: any[] = []
  const hit = { evidence_id: 'E1', readable: true, title: '入口', match_start: 3 }
  const related = { document_id: 'linked', title: '说明', start: 7 }
  let release!: (data: unknown) => void
  const { vm } = fixture(t).component(new URL('./ProductSearch.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN') }) },
    '@/api/products': { listProducts: async () => [] },
    '@/utils/request': { post: async (url: string, body: any) => {
      requests.push({ url, body })
      if (url.endsWith('/search')) return { success: true, data: { snapshot_id: 's1', leads: [hit] } }
      if (body.start === 8) return new Promise(resolve => { release = resolve })
      if (body.start === 1) throw { status: 409 }
      return { success: true, data: { title: body.related_document_id || '入口',
        passages: [{ start: body.start || 3, text: '<img src="untrusted">' }], related_documents: [related] } }
    } },
  }, { product: { id: 'nsag', code: 'NSAG', versions: [], compatibilities: [] } })
  await flush()
  Object.assign(vm.form, { version: '7.0.29.2', version_role: 'target', query: '入口', object_ref: 'gw-1', original: '配置入口在哪？' })
  await vm.run()
  await vm.openDocument(hit)
  assert.equal(requests[1].url, '/api/v1/support/products/nsag/document')
  assert.equal(requests[1].body.snapshot_id, 's1')
  assert.equal(requests[1].body.evidence_id, hit.evidence_id)
  for (const [key, value] of Object.entries(requests[0].body)) assert.equal(requests[1].body[key], value)
  assert.equal(vm.fromLead, true)
  assert.equal(vm.page.passages[0].start, 3)
  await vm.readPage(related.start, related.document_id)
  assert.equal(requests[2].body.related_document_id, 'linked')
  assert.equal(vm.page.passages[0].start, 7)
  const late = vm.readPage(8)
  assert.equal(requests[3].body.related_document_id, 'linked')
  vm.backToResults()
  release({ success: true, data: { title: '过期结果' } })
  await late
  assert.equal(vm.page, null)
  assert.equal(vm.result.leads[0].evidence_id, 'E1')
  await vm.openDocument(hit)
  await vm.readPage(1)
  assert.match(vm.error, /重新检索/)
  assert.equal(vm.page, null)
  assert.equal(vm.result, null)
  await vm.run()
  await vm.openDocument(hit)
  vm.form.version = '7.0.21.27'
  assert.equal(vm.page, null)
  assert.equal(vm.result, null)
})
