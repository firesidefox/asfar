import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { fixture } from '../../test-utils/vueFixture.ts'
import type { Product } from '@/api/products'

const product: Product = {
  id: 'nsag', code: 'NSAG', name: '网关', enabled: true, owner: '客服', revision: 3,
  aliases: [], models: [], description: '', compatibilities: [], signatures: [],
  versions: [], resources: [{ kind: 'document', ref: 'kb', purpose: 'answer', scope: { all: true } }],
}

function editor(t: TestContext, save: (next: Product) => Promise<Product>, props = {}) {
  const saved = t.mock.fn()
  const { vm } = fixture(t).component(new URL('./ProductEditor.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/api/products': { saveProduct: save },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
  }, { product, section: 'versions', products: [product], libraries: [], onSaved: saved, ...props })
  return { vm, saved }
}

test('adding a release sends the product revision and preserves unrelated knowledge bindings', async t => {
  const save = t.mock.fn(async (p: Product) => ({ ...p, revision: 4 }))
  const { vm, saved } = editor(t, save)
  vm.version.version = '7.0.29.2'
  vm.version.series = '7.x'
  await vm.submit()
  assert.equal(saved.mock.calls[0].arguments[0].revision, 4)
  const submitted = save.mock.calls[0].arguments[0]
  assert.equal(submitted.revision, 3)
  assert.equal(submitted.versions[0].version, '7.0.29.2')
  assert.equal(submitted.resources[0].ref, 'kb')
  assert.equal(product.versions.length, 0)
})

test('published release identifiers and existing snapshots stay locked while appending a module', t => {
  const release = {
    id: 'v1', status: 'active', version: '7.0.29.2', series: '7.x',
    modules: [{ module_id: 'admin', repository_ref: 'source', ref: 'release', commit_sha: 'a'.repeat(40) }],
  }
  const { vm } = editor(t, async p => p, { product: { ...product, versions: [release] }, index: 0 })
  assert.equal(vm.locked, true)
  vm.addModule()
  assert.equal(vm.version.modules.length, 2)
  assert.equal(vm.pinnedCount, 1)
  assert.equal(release.modules.length, 1)
})

test('a stale revision keeps the local draft and does not report a successful save', async t => {
  const { vm, saved } = editor(t, async () => { throw { status: 409 } })
  vm.version.version = '7.0.29.2'
  vm.version.series = '7.x'
  await vm.submit()
  assert.equal(saved.mock.callCount(), 0)
  assert.equal(vm.version.version, '7.0.29.2')
  assert.equal(vm.error, 'productCenter.stale')
})
