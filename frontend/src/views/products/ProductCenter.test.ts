import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { reactive } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'
import type { Product } from '@/api/products'

test('switching away from an admin workspace clears the active product filter and ignores its late response', async t => {
  const auth = reactive({ effectiveTenantId: 42, hasRole: (): boolean => auth.effectiveTenantId === 42 })
  const loaded = t.mock.fn()
  let resolve!: (value: Product[]) => void
  const pending = new Promise<Product[]>(done => { resolve = done })
  const listProducts = t.mock.fn(() => pending)
  const { vm } = fixture(t).component(new URL('./ProductFilter.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/products': { listProducts },
  }, { onLoaded: loaded })
  auth.effectiveTenantId = 43
  await flush()
  resolve([{ id: 'nsag' } as Product])
  await flush()
  assert.equal(listProducts.mock.callCount(), 1)
  assert.equal(loaded.mock.calls.at(-1)?.arguments[0].length, 0)
  assert.equal(vm.items.length, 0)
})

test('the issuing product shows the reverse link without turning it into a reverse compatibility claim', async t => {
  const base = { aliases: [], models: [], versions: [], resources: [], signatures: [], compatibilities: [] }
  const products = [
    { ...base, id: 'ca', code: 'CA', name: '认证中心' },
    { ...base, id: 'nsag', code: 'NSAG', name: '网关',
      compatibilities: [{ related_product_id: 'ca', usage: 'https', id: 'r1' }] },
  ] as unknown as Product[]
  const route = reactive({ params: { productId: 'ca' }, query: { tab: 'compatibilities' } })
  const { vm } = fixture(t).component(new URL('./ProductCenter.vue', import.meta.url), {
    'vue-router': { useRouter: () => ({ push() {}, replace() {} }), useRoute: () => route },
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/stores/auth': { useAuthStore: () => ({ effectiveTenantId: 42, hasRole: () => true }) },
    '@/api/products': { listProducts: async () => products },
    '@/api/knowledge-base': { listKnowledgeBases: async () => ({ data: [] }) },
    'tdesign-vue-next': { MessagePlugin: {} },
  })
  await flush()
  assert.equal(vm.product.id, 'ca')
  assert.equal(vm.relations[0].source.code, 'NSAG')
  assert.equal(vm.relations[0].item.related_product_id, 'ca')
  assert.equal(vm.product.compatibilities.length, 0)
  route.params.productId = 'nsag'
  await flush()
  assert.equal(vm.product.id, 'nsag')
  assert.equal(vm.relations.length, 1)
})

test('pulling uses the saved revision, prevents duplicate requests and keeps late results with the original repository', async t => {
  const auth = reactive({ effectiveTenantId: 42, hasRole: () => true })
  const route = reactive({ params: { productId: 'nsag' }, query: { tab: 'projects' } })
  const repository = { kind: 'repository', ref: 'ui', git_url: 'https://git.example.com/group/ui.git' }
  const products = ['nsag', 'ca'].map(id => ({
    id, enabled: true, revision: 3, versions: [], signatures: [], compatibilities: [],
    resources: [{ ...repository }, { kind: 'repository', ref: 'local' }, { ...repository, ref: 'disabled', source_disabled: true }],
  }))
  const result = { ref: 'ui', git_ref: 'HEAD', commit: 'b'.repeat(40), verified_modules: 2 }
  let resolve!: (value: typeof result) => void
  const pending = new Promise<typeof result>(done => { resolve = done })
  const pullProductSource = t.mock.fn(async (id: string, revision: number, ref: string) => {
    if (id === 'ca') throw { status: 409 }
    return pending
  })
  const { vm } = fixture(t).component(new URL('./ProductCenter.vue', import.meta.url), {
    'vue-router': { useRouter: () => ({}), useRoute: () => route },
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/products': { listProducts: async () => structuredClone(products), pullProductSource },
    '@/api/knowledge-base': { listKnowledgeBases: async () => ({ data: [] }) },
    'tdesign-vue-next': { MessagePlugin: {} },
  })
  await flush()
  const [remote, local, disabled] = vm.resources
  await vm.pullSource(local.item)
  await vm.pullSource(disabled.item)
  await vm.pullSource({ ...remote.item, ref: 'unsaved' })
  const first = vm.pullSource(remote.item)
  await vm.pullSource(remote.item)
  assert.equal(vm.resources[0].pull.loading, true)
  assert.equal(pullProductSource.mock.callCount(), 1)
  assert.deepEqual([...pullProductSource.mock.calls[0].arguments], ['nsag', 3, 'ui'])
  route.params.productId = 'ca'
  await flush()
  assert.equal(vm.resources[0].pull, undefined)
  await vm.pullSource(vm.resources[0].item)
  resolve(result)
  await first
  assert.equal(vm.resources[0].pull.error, 'productCenter.stale')
  assert.equal(vm.resources[0].pull.result, undefined)
  route.params.productId = 'nsag'
  await flush()
  assert.equal(vm.resources[0].pull.result.commit, result.commit)
  assert.equal(vm.resources[0].pull.loading, false)
  vm.onSaved({ ...vm.product, revision: 4 })
  assert.equal(vm.resources[0].pull, undefined)
  vm.onSaved({ ...vm.product, enabled: false, revision: 5 })
  assert.equal(vm.canPull(vm.resources[0].item), false)
  await vm.pullSource(vm.resources[0].item)
  assert.equal(pullProductSource.mock.callCount(), 2)
  auth.effectiveTenantId = 43
  await flush()
  assert.equal(vm.product.revision, 3)
  assert.equal(vm.resources[0].pull, undefined)
})

test('repository bindings used by active and retired modules remain attached', async t => {
  const resource = (ref: string, kind = 'repository') => ({ ref, kind, purpose: 'answer', scope: { all: true } })
  const versions = ['active', 'retired', 'draft'].map(status => ({ status, modules: [{ repository_ref: status }] }))
  const products = [{ id: 'nsag', enabled: true, versions, signatures: [], compatibilities: [],
    resources: [resource('active'), resource('retired'), resource('draft'), resource('active', 'issue')] }]
  const saveProduct = t.mock.fn(async (next: Product) => next)
  const { vm } = fixture(t).component(new URL('./ProductCenter.vue', import.meta.url), {
    'vue-router': { useRouter: () => ({}), useRoute: () => ({ params: { productId: 'nsag' }, query: { tab: 'projects' } }) },
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/stores/auth': { useAuthStore: () => ({ effectiveTenantId: 42, hasRole: () => true }) },
    '@/api/products': { listProducts: async () => products, saveProduct },
    '@/api/knowledge-base': { listKnowledgeBases: async () => ({ data: [] }) },
    'tdesign-vue-next': { MessagePlugin: {} },
  })
  await flush()
  for (const index of [0, 1]) {
    assert.equal(vm.repositoryPinned(vm.resources[index].item), true)
    await vm.remove('resources', index)
  }
  assert.equal(saveProduct.mock.callCount(), 0)
  assert.equal(vm.repositoryPinned(vm.resources[2].item), false)
  assert.equal(vm.repositoryPinned(vm.resources[3].item), false)
  await vm.remove('resources', 3)
  assert.equal(saveProduct.mock.callCount(), 1)
})

test('the source pull request sends only the revision and resource ID and allows a slow Git fetch', async t => {
  const post = t.mock.fn(async (url: string, body: object, config: { timeout: number }) => ({ success: true, data: { ref: 'ui' } }))
  const api = fixture(t).evaluate(readFileSync(new URL('../../api/products.ts', import.meta.url), 'utf8'), {
    '@/utils/request': { post },
  })
  const result = await api.pullProductSource('a/b', 3, 'ui')
  assert.equal(result.ref, 'ui')
  const [url, body, config] = post.mock.calls[0].arguments
  assert.equal(url, '/api/v1/support/products/a%2Fb/sources/pull')
  assert.equal(JSON.stringify(body), JSON.stringify({ revision: 3, ref: 'ui' }))
  assert.ok(config.timeout > 3 * 60_000)
})
