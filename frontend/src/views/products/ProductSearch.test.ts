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
