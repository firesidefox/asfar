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

test('NSAG Git attempts keep their own last successful HEAD across failures and channel switches', async t => {
  const locale = ref('zh-CN')
  const last = { last_success_commit: 'abcdef012345', last_success_at: '2026-12-18T13:14:22Z' }
  const attempt = { product_id: 'nsag', attempted_at: '2026-12-19T01:20:30Z' }
  const ready = { ...attempt, ...last, state: 'ready', attempted_at: '2026-12-18T13:14:00Z' }
  const records: Record<string, unknown> = {
    ready,
    fetch: { ...attempt, ...last, state: 'failed', stage: 'fetch_knowledge', reason: 'connect_timeout' },
    publish: { ...attempt, ...last, state: 'failed', stage: 'publish_full', reason: 'failed' },
    started: { ...attempt, ...last, state: 'started' },
    firstFailure: { ...attempt, state: 'failed', stage: 'fetch_sources', reason: 'permission' },
    other: { ...ready, product_id: 'ca' },
    incomplete: { ...attempt, state: 'ready' },
    stale: { ...ready, attempted_at: attempt.attempted_at },
  }
  const { vm } = fixture(t).component(new URL('./PublicationStatus.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale, t: (key: string) => key }) },
    '@/api/support': {
      async getPublicationStatus(id: string) {
        return {
          publication: { version: 'local' },
          snapshot: { state: 'ready', loaded_at: '2026-12-19T01:30:00Z', needs_reload: false },
          git_sync: records[id],
        }
      },
    },
  }, { channelId: 'ready' })
  await flush()
  assert.equal(vm.gitSync.state, 'ready')
  assert.match(vm.syncMessage, /成功/)
  for (const [channel, label] of [['fetch', /拉取知识库.*连接超时/], ['publish', /完整发布/], ['started', /尚无完成记录/]] as const) {
    vm.$.props.channelId = channel
    await flush()
    assert.match(vm.syncMessage, label)
    assert.equal(vm.gitSync.last_success_commit, last.last_success_commit)
    assert.match(vm.date(vm.gitSync.last_success_at), /21:14:22/)
    assert.match(vm.date(vm.gitSync.attempted_at), /09:20:30/)
  }
  locale.value = 'en'
  assert.match(vm.syncMessage, /no completion record/i)
  vm.$.props.channelId = 'firstFailure'
  await flush()
  assert.match(vm.syncMessage, /Fetch source code.*Permission denied/)
  assert.equal(vm.gitSync.last_success_commit, undefined)
  assert.equal(vm.date(vm.gitSync.last_success_at), '—')
  for (const channel of ['other', 'incomplete', 'absent', 'stale']) {
    vm.$.props.channelId = channel
    await flush()
    assert.equal(vm.gitSync, undefined)
    assert.match(vm.syncMessage, /unavailable/i)
  }
})
