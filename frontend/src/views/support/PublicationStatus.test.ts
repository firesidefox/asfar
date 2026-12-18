import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

test('publication API uses the selected channel only and cannot trigger a reload', async t => {
  const calls: string[] = []
  const api = fixture(t).evaluate(readFileSync(new URL('../../api/support.ts', import.meta.url), 'utf8'), {
    '@/utils/request': {
      get(url: string, config: unknown) {
        calls.push(url + ' ' + JSON.stringify(config))
        return { success: true, data: { snapshot: { state: 'unbound' } } }
      },
    },
  })
  assert.equal((await api.getPublicationStatus('support')).snapshot.state, 'unbound')
  assert.deepEqual(calls, ['/api/v1/support/publication {"params":{"channel_id":"support"},"timeout":90000}'])
})

test('channel switches clear previous publication data and reject late results', async t => {
  let finish!: (data: unknown) => void
  const first = new Promise(resolve => { finish = resolve })
  const { vm } = fixture(t).component(new URL('./PublicationStatus.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key }) },
    '@/api/support': {
      async getPublicationStatus(id: string) {
        if (id === 'first') return first
        if (id === 'second') return { snapshot: { state: 'ready', version: 'second', needs_reload: true } }
        throw new Error('private reason')
      },
    },
  }, { channelId: 'first' })
  assert.equal(vm.loading, true)
  vm.$.props.channelId = 'second'
  await flush()
  assert.equal(vm.snapshot.version, 'second')
  assert.equal(vm.snapshot.needs_reload, true)
  finish({ snapshot: { state: 'ready', version: 'old', needs_reload: false } })
  await flush()
  assert.equal(vm.snapshot.version, 'second')
  vm.$.props.channelId = 'third'
  await flush()
  assert.equal(vm.loading, false)
  assert.equal(vm.snapshot, undefined)
  assert.equal(vm.data, undefined)
})
