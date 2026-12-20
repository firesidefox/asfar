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

const latest = {
  loaded_at: '2026-12-20T00:27:36Z', connection_epoch: 131, publication: '6bf0d3be63f1',
  documents: 449, model: 'MiniMax-M3.1-Flash', guidance: 'guidance-v143', bridge: 'eeeeeeeeeeee',
  snapshot: '11147e760010', direct_images: true,
}

test('local Git publication stays independent of scheduled sync, manual publication and bot loads', async t => {
  const locale = ref('zh-CN')
  const pinned = { state: 'pinned', commit: '23df677a9f6d', recorded_at: '2026-12-20T00:45:03.123Z', revision: 13 }
  const invalid = {
    unavailable: { ...pinned, state: 'unavailable' },
    unknown: { ...pinned, state: 'ready' },
    malformed: { ...pinned, commit: 'main' },
    missingTime: { ...pinned, recorded_at: undefined },
    localTime: { ...pinned, recorded_at: '2026-12-20T00:45:03' },
    invalidTime: { ...pinned, recorded_at: '2026-13-20T00:45:03Z' },
    nextDay: { ...pinned, recorded_at: '2026-02-30T00:45:03Z' },
    midnight: { ...pinned, recorded_at: '2026-02-20T24:00:00Z' },
    invalidRevision: { ...pinned, revision: 0 },
    decimal: { ...pinned, revision: 1.5 },
  }
  const records: Record<string, unknown> = {
    ...invalid,
    pinned,
    following: { ...pinned, state: 'following', commit: '248e0c2cd395', revision: 14, recorded_at: '2026-12-20T09:01:02+08:00' },
  }
  const { vm } = fixture(t).component(new URL('./PublicationStatus.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale, t: (key: string) => key }) },
    '@/api/support': {
      async getPublicationStatus(id: string) {
        return {
          git_sync: { product_id: 'nsag', state: 'ready', attempted_at: '2026-12-20T00:39:00Z',
            last_success_at: '2026-12-20T00:40:00Z', last_success_commit: '248e0c2cd395' },
          git_release: records[id],
          publication: { version: 'aaaaaaaaaaaa' },
          history: { state: 'ready', current: false, loads: [latest] },
        }
      },
    },
  }, { channelId: 'pinned' })
  await flush()
  assert.equal(vm.gitRelease.commit, pinned.commit)
  assert.equal(vm.gitRelease.revision, 13)
  assert.match(vm.date(vm.gitRelease.recorded_at), /08:45:03/)
  assert.match(vm.releaseMessage, /已回退，自动发布已暂停.*main.*管理员/)
  assert.equal(vm.gitSync.last_success_commit, '248e0c2cd395')
  assert.equal(vm.publication.version, 'aaaaaaaaaaaa')
  assert.equal(vm.latestLoad.publication, latest.publication)
  assert.match(vm.matchLabel, /不同/)
  locale.value = 'en'
  assert.match(vm.releaseMessage, /paused.*main.*administrator/i)
  vm.$.props.channelId = 'following'
  await flush()
  assert.match(vm.releaseMessage, /following main/i)
  assert.equal(vm.gitRelease.revision, 14)
  assert.match(vm.date(vm.gitRelease.recorded_at), /09:01:02/)
  for (const id of Object.keys(invalid)) {
    vm.$.props.channelId = id
    await flush()
    assert.equal(vm.gitRelease, undefined, id)
    assert.match(vm.releaseMessage, /unavailable/i, id)
  }
  vm.$.props.channelId = 'absent'
  await flush()
  assert.equal(vm.gitRelease, undefined)
  assert.equal(vm.releaseMessage, '')
})

const prior = {
  ...latest, loaded_at: '2026-12-19T23:10:00Z', connection_epoch: 130, publication: '345678901abc',
  changes: { added: 0, removed: 0, originals: 0, scopes: 0, reviews: 148, references_changed: false, skills_changed: false },
}

test('load history compares a chosen record with the latest and keeps review changes separate', async t => {
  const older = {
    ...prior, loaded_at: '2026-12-19T22:10:00Z', connection_epoch: 129, documents: 448, model: 'another',
    guidance: 'guidance-v140', bridge: 'ffffffffffff', snapshot: undefined, direct_images: false,
    changes: { added: 2, removed: 1, originals: 1, scopes: 2, reviews: 3, references_changed: true, skills_changed: true },
  }
  const locale = ref('zh-CN')
  const { vm } = fixture(t).component(new URL('./PublicationStatus.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale, t: (key: string) => key }) },
    '@/api/support': {
      async getPublicationStatus(id: string) {
        const loads = id === 'second' ? [latest, prior] : [latest, prior, older]
        if (id === 'same-second') loads[2] = { ...prior, direct_images: false }
        return {
          publication: { version: latest.publication },
          history: { state: 'ready', current: true, loads },
        }
      },
    },
  }, { channelId: 'first' })
  await flush()
  assert.match(vm.matchLabel, /一致/)
  assert.equal(vm.earlierLoad.connection_epoch, 130)
  assert.equal(vm.loadOptions.length, 2)
  assert.match(vm.loadOptions[0].label, /07:10:00/)
  assert.equal(vm.earlierLoad.changes.reviews, 148)
  assert.equal(vm.earlierLoad.changes.originals, 0)
  vm.compareIndex = vm.loadOptions[1].value
  assert.equal(vm.earlierLoad.connection_epoch, 129)
  assert.equal(vm.earlierLoad.changes.skills_changed, true)
  assert.equal(vm.latestLoad.connection_epoch, 131)
  const rows = vm.loadRows
  assert.ok(rows.some((r: any) => r.before === 'another' && r.latest === latest.model))
  assert.ok(rows.some((r: any) => r.before === '—' && r.latest === latest.snapshot))
  assert.ok(rows.some((r: any) => r.before === '关闭' && r.latest === '开启'))
  assert.ok(rows.some((r: any) => r.before === older.guidance && r.latest === latest.guidance))
  assert.ok(rows.some((r: any) => r.before === older.bridge && r.latest === latest.bridge))
  locale.value = 'en'
  assert.match(vm.matchLabel, /matches/i)
  vm.$.props.channelId = 'second'
  await flush()
  assert.equal(vm.earlierLoad.connection_epoch, 130)
  assert.equal(vm.loadOptions.length, 1)
  vm.$.props.channelId = 'same-second'
  await flush()
  assert.notEqual(vm.loadOptions[0].label, vm.loadOptions[1].label)
  vm.compareIndex = vm.loadOptions[1].value
  assert.equal(vm.earlierLoad.direct_images, false)
})

test('an empty, missing or unavailable load history cannot report a match or a stale comparison', async t => {
  const records: Record<string, unknown> = {
    first: { state: 'ready', current: false, loads: [latest] },
    unknown: { state: 'ready', loads: [latest] },
    empty: { state: 'empty', loads: [] },
    failed: { state: 'unavailable', current: true, loads: [latest, prior] },
  }
  const { vm } = fixture(t).component(new URL('./PublicationStatus.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key }) },
    '@/api/support': {
      async getPublicationStatus(id: string) {
        return { publication: { version: 'aaaaaaaaaaaa' }, history: records[id] }
      },
    },
  }, { channelId: 'first' })
  await flush()
  assert.match(vm.matchLabel, /不同/)
  assert.equal(vm.latestLoad.publication, latest.publication)
  assert.equal(vm.earlierLoad, undefined)
  assert.equal(vm.loadOptions.length, 0)
  for (const channel of ['unknown', 'failed', 'empty', 'absent']) {
    vm.$.props.channelId = channel
    await flush()
    assert.equal(vm.matchLabel, '')
    assert.equal(vm.earlierLoad, undefined)
    if (channel !== 'unknown') {
      assert.equal(vm.latestLoad, undefined)
      assert.equal(vm.loadRows.length, 0)
    }
  }
})
