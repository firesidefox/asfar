import test from 'node:test'
import assert from 'node:assert/strict'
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
