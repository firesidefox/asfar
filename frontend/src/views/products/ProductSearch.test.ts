import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import * as vue from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

const { ref } = vue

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

test('section buttons navigate within the open hit or linked document and discard stale targets', async t => {
  const f = fixture(t)
  const file = new URL('./ProductSearch.vue', import.meta.url)
  const props = { product: { id: 'nsag', code: 'NSAG', versions: [], compatibilities: [] } }
  const locale = ref('zh-CN')
  const hit = { evidence_id: 'E1', readable: true, title: '目录', match_start: 3 }
  const other = { ...hit, evidence_id: 'E2' }
  const anchor = '<img src=x onerror=alert(1)>'
  const requests: any[] = []
  let release!: (data: unknown) => void
  const { vm } = f.component(file, {
    'vue-i18n': { useI18n: () => ({ locale }) },
    '@/api/products': { listProducts: async () => [] },
    '@/utils/request': { post: async (url: string, body: any) => {
      requests.push({ ...body })
      if (url.endsWith('/search')) return { success: true, data: { snapshot_id: 's1', evidence: [hit, other] } }
      if (body.start === 20) return new Promise(resolve => { release = resolve })
      const start = body.start || hit.match_start
      const index = body.evidence_id === 'E1' && (start === 3 || start === 7)
      return { success: true, data: { title: '指南', passages: [{ start, text: '正文' }], next_start: start === 12 ? 15 : undefined,
        section_links: index ? [{ anchor, start: 12, document_id: 'untrusted' }, { anchor: '后续章节', start: 20 },
          { anchor: '无效', start: 0 }, { anchor: '无效', start: -1 }, { anchor: '无效', start: '8' },
          { anchor: '本页章节', start }] : undefined,
      } }
    } },
  }, props)
  const { descriptor } = parse(readFileSync(file, 'utf8'), { filename: file.pathname })
  const id = 'product-search-sections'
  const template = compileTemplate({ source: descriptor.template!.content, filename: file.pathname, id,
    compilerOptions: { bindingMetadata: compileScript(descriptor, { id }).bindings } })
  assert.deepEqual(template.errors, [])
  const { render } = f.evaluate(template.code, {
    vue: { ...vue, resolveComponent: (name: string) => name, withCtx: (fn: unknown) => fn, withDirectives: (node: unknown) => node },
  })
  function buttons(node: any): any[] {
    if (Array.isArray(node)) return node.flatMap(buttons)
    if (!node || typeof node !== 'object') return []
    return node.type === 'button' || node.type === 't-button' ? [node] : buttons(node.children)
  }
  const button = (text: string) => buttons(render(vm, [], props, vm)).find(n =>
    (Array.isArray(n.children) ? n.children.map((child: any) => child.children).join('') : n.children)?.includes(text))
  await flush()
  Object.assign(vm.form, { query: '发布', version: '7.0.29.2', object_ref: 'gw-1', original: '怎么发布？' })
  await vm.run()
  await vm.openDocument(hit)
  assert.equal(button('无效'), undefined)
  assert.equal(button('本页章节'), undefined)
  const section = button(anchor)
  assert.ok(section)
  assert.equal(section.props.innerHTML, undefined)
  assert.equal(section.props.href, undefined)
  await section.props.onClick()
  assert.deepEqual(requests.at(-1), { ...requests[1], start: 12 })
  assert.equal(button(anchor), undefined)
  await button('继续阅读').props.onClick()
  assert.equal(vm.first, 15)
  await button('返回目录').props.onClick()
  assert.equal(vm.first, 3)
  await vm.readPage(7, 'linked')
  locale.value = 'en'
  await button(anchor).props.onClick()
  assert.deepEqual(requests.at(-1), { ...requests[1], start: 12, related_document_id: 'linked' })
  await button('Back to contents').props.onClick()
  assert.deepEqual(requests.at(-1), { ...requests[1], start: 7, related_document_id: 'linked' })
  await button(anchor).props.onClick()
  await button('Back to match').props.onClick()
  assert.deepEqual(requests.at(-1), requests[1])
  assert.equal(button('Back to contents'), undefined)
  const late = button('后续章节').props.onClick()
  assert.equal(button(anchor).props.disabled, true)
  await vm.backToResults()
  await vm.openDocument(other)
  release({ success: true, data: { title: '过期结果' } })
  await late
  assert.equal(vm.reading.evidence_id, 'E2')
  assert.equal(vm.relatedID, '')
  assert.equal(button(anchor), undefined)
  assert.equal(button('Back to contents'), undefined)
  assert.equal(vm.page.title, '指南')
})
