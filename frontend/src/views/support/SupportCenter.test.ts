import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { reactive, ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'
import type { Roster, Delivery, Decision, DirectorySync } from '@/api/support'

const i18n = { useI18n: () => ({ locale: ref('zh-CN'), t: (k: string) => k }) }

function roster(): Roster {
  return {
    revision: 7, channel_id: 'one',
    channels: [{ id: 'one', name: '机器人', bot_identity: 'dingtalk:one', enabled: true }],
    groups: [{ chat_id: 'room', name: '售后群', enabled: true, default_products: ['nsag'], staff_ids: ['a','b'], footer: '' }],
    staff: ['a','b','c'].map(staff_id => ({ staff_id, name: staff_id, enabled: true })),
    shifts: [
      { product_id: 'ca', date: '2026-12-16', staff_id: 'b' },
      { product_id: 'nsag', date: '2026-12-16', staff_id: 'c' },
      { product_id: 'nsag', date: '2026-12-10', staff_id: 'b' },
    ],
  }
}

function setup(t: TestContext, getRoster = async () => roster(), saveRoster = async (draft: Roster) => draft,
  getDirectory = async (_channel: string) => directorySnapshot(), requestDirectorySync = getDirectory) {
  const auth = reactive({ effectiveTenantId: 42, hasRole: (): boolean => true })
  const testFixture = fixture(t)
  const { vm } = testFixture.component(new URL('./SupportCenter.vue', import.meta.url), {
    'vue-i18n': i18n,
    'vue-router': { onBeforeRouteLeave() {} },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/products': { listProducts: async () => [{ id: 'nsag', code: 'NSAG', enabled: true }, { id: 'ca', code: 'CA', enabled: true }] },
    '@/api/support': { getRoster, saveRoster, getDirectory, requestDirectorySync },
  })
  return { vm, auth, testFixture }
}

function schedule(t: TestContext, draft: Roster, testFixture = fixture(t), people = directorySnapshot().organization.people!) {
  return testFixture.component(new URL('./ScheduleCalendar.vue', import.meta.url), { 'vue-i18n': i18n }, {
    roster: draft, people, saving: false,
    products: [{ id: 'nsag', code: 'NSAG', name: 'NSAG 网关', enabled: true }, { id: 'ca', code: 'CA', name: 'CA', enabled: true }],
    onChange: (value: Roster) => Object.assign(draft, value),
  }).vm
}

test('tickets open first, delivery records belong to tickets, and settings share the roster draft', async t => {
  const { vm } = setup(t)
  await flush()
  assert.deepEqual(Array.from(vm.sections.map((section: { key: string }) => section.key)), ['tickets', 'schedule', 'settings'])
  assert.equal(vm.tab, 'tickets')
  vm.tab = 'deliveries'
  assert.equal(vm.activeSection, 'tickets')
  vm.openSection('schedule')
  assert.equal(vm.tab, 'schedule')
  vm.data.shifts.push({ product_id: 'nsag', date: '2026-12-19', staff_id: 'a' })
  vm.openSection('settings')
  assert.equal(vm.tab, 'groups')
  for (const section of vm.settingsSections) {
    vm.tab = section.key
    assert.equal(vm.activeSection, 'settings')
  }
  vm.openSection('tickets')
  assert.equal(vm.tab, 'tickets')
  assert.equal(vm.dirty, true)
  assert.equal(vm.data.shifts.at(-1).date, '2026-12-19')
})

test('editing one shift preserves all other product-days and the original channel revision', async t => {
  const get = async () => roster()
  const save = t.mock.fn(async (draft: Roster) => ({ ...draft, revision: 8 }))
  const { vm, testFixture } = setup(t, get, save)
  await flush()
  schedule(t, vm.data, testFixture).setShift('nsag', '2026-12-16', ['a', 'b', 'a'])
  assert.equal(vm.dirty, true)
  await vm.submit()
  const payload = save.mock.calls[0].arguments[0]
  assert.equal(payload.channel_id, 'one')
  assert.equal(payload.revision, 7)
  assert.deepEqual([...payload.shifts].map(s => [s.product_id, s.date, s.staff_id].join('/')).sort(), [
    'ca/2026-12-16/b', 'nsag/2026-12-10/b', 'nsag/2026-12-16/a', 'nsag/2026-12-16/b',
  ])
  assert.equal(vm.data.revision, 8)
  assert.equal(vm.dirty, false)
})

test('staff outside a verified group are flagged and stale saves keep the draft', async t => {
  const { vm, testFixture } = setup(t, async () => roster(), async () => { throw { status: 409 } })
  await flush()
  const calendar = schedule(t, vm.data, testFixture)
  assert.equal(calendar.blocked('nsag','2026-12-16'), 'support.missing')
  calendar.setShift('nsag','2026-12-16',['a'])
  await vm.submit()
  assert.equal(vm.saveError, 'support.stale')
  assert.equal(vm.dirty, true)
  assert.deepEqual(Array.from(calendar.assigned('nsag', '2026-12-16')), ['a'])
  assert.equal(calendar.blocked('nsag','2026-12-16'), '')
})

test('a slow roster response never exposes another tenant’s groups', async t => {
  let finish!: (value: Roster) => void
  const { vm, auth } = setup(t, () => new Promise(resolve => { finish = resolve }))
  auth.hasRole = () => false
  auth.effectiveTenantId = 43
  await flush()
  finish(roster())
  await flush()
  assert.equal(vm.data, undefined)
  assert.equal(vm.loadError, 'support.adminOnly')
})

function directorySnapshot(): DirectorySync {
  return { state: 'idle', finished_ms: 10, next_check_ms: 20,
    organization: { status: 'ready', attempted_ms: 10, synced_ms: 10, full_scope: true,
      people: [...['a', 'b', 'c'].map(staff_id => ({ staff_id, name: staff_id, departments: [] })),
        { staff_id: 'new', name: '新研发', departments: ['研发部'] }] } }
}

test('a new channel schedules directory users directly without registering them or granting group mentions', async t => {
  const original = { ...roster(), staff: [], shifts: [] }
  const requestSync = t.mock.fn(async () => directorySnapshot())
  const { vm, testFixture } = setup(t, async () => original, undefined, undefined, requestSync)
  await flush()
  assert.equal(vm.people.length, 4)
  await vm.loadDirectory(true)
  assert.equal(requestSync.mock.calls.length, 1)
  assert.equal(vm.dirty, false)
  const calendar = schedule(t, vm.data, testFixture, vm.people)
  calendar.openDay('2026-12-16', 'nsag')
  calendar.dayEdit.ids = ['new']
  calendar.confirmDay()
  assert.equal(calendar.memberName('new'), '新研发')
  assert.equal(calendar.blocked('nsag', '2026-12-16'), 'support.missing')
  assert.deepEqual(Array.from(calendar.assigned('nsag', '2026-12-16')), ['new'])
  assert.deepEqual(Array.from(vm.data.groups[0].staff_ids), ['a', 'b'])
  assert.equal(vm.data.staff.length, 0)
  assert.equal(vm.dirty, true)
})

test('editing group mentions uses directory choices independently of shifts', t => {
  const update = t.mock.fn((_r: Roster) => {})
  const original = roster()
  const { vm } = fixture(t).component(new URL('./GroupEditor.vue', import.meta.url), {
    'vue-i18n': i18n,
  }, { roster: original, people: directorySnapshot().organization.people, products: [], saving: false, onChange: update })
  vm.edit(0)
  assert.equal(vm.options.some((o: { value: string }) => o.value === 'new'), true)
  vm.draft.staff_ids.push('new')
  assert.equal(original.groups[0].staff_ids.length, 2)
  vm.apply()
  const changed = update.mock.calls[0].arguments[0]
  assert.deepEqual(Array.from(changed.groups[0].staff_ids), ['a', 'b', 'new'])
  assert.deepEqual(changed.shifts, original.shifts)
  assert.deepEqual(changed.staff, original.staff)
})

test('switching channels discards an outstanding directory response', async t => {
  let resolve!: (snapshot: DirectorySync) => void
  const { vm } = setup(t, async (id = 'one') => ({ ...roster(), channel_id: id }), undefined,
    async channel => channel === 'one' ? new Promise<DirectorySync>(done => { resolve = done }) : directorySnapshot())
  await flush()
  await vm.load('two')
  await flush()
  const stale = directorySnapshot()
  stale.organization.people = []
  resolve(stale)
  await flush()
  assert.equal(vm.people.length, 4)
  assert.equal(vm.data.channel_id, 'two')
})

test('a missing directory keeps old names but cannot supply new shifts', t => {
  const data = reactive(roster())
  const vm = schedule(t, data, undefined, [])
  assert.equal(vm.memberName('b'), 'b')
  assert.equal(vm.activeMembers.length, 0)
  assert.equal(vm.blocked('nsag','2026-12-16'), 'support.unavailable')
  vm.jumpDate('2026-12-16')
  vm.openCopy()
  assert.equal(vm.copyPlan.changes.length, 0)
  vm.setShift('nsag','2026-12-16', [])
  assert.equal(vm.assigned('nsag','2026-12-16').length, 0)
})

function deliveries(t: TestContext) {
  const row = {
    id: 'job', status: 'unknown', event_id: 'ev', chat_id: 'room', kind: 'escalation',
    attempt_no: 3, can_retry: true, can_reconcile: true, can_resolve: false,
  } as Delivery
  const listDeliveries = t.mock.fn(async () => [row])
  const act = t.mock.fn(async (_id: string, _decision: Decision) => {})
  const { vm } = fixture(t).component(new URL('./DeliveryLog.vue', import.meta.url), {
    'vue-i18n': i18n,
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
    '@/api/support': { listDeliveries, deliveryAction: act },
  }, { roster: roster(), dirty: false })
  return { vm, act, listDeliveries }
}

test('unknown receipts only accept investigation results with the original attempt and evidence', async t => {
  const { vm, act, listDeliveries } = deliveries(t)
  await flush()
  const row = vm.rows[0]
  assert.deepEqual(Array.from(vm.allowed(row)), ['sent', 'failed'])
  vm.open(row, 'retry')
  assert.equal(vm.pending, undefined)
  vm.open(row, 'sent')
  await vm.submit()
  assert.equal(act.mock.callCount(), 0)
  vm.reason = '  已在群核实  '
  await vm.submit()
  assert.equal(act.mock.callCount(), 1)
  assert.equal(act.mock.calls[0].arguments[0], 'job')
  assert.deepEqual({ ...act.mock.calls[0].arguments[1] }, {
    action: 'sent', channel_id: 'one', attempt_no: 3, reason: '已在群核实',
  })
  assert.equal(listDeliveries.mock.callCount(), 2)
})

test('retry requires an explicit second confirmation and never claims acceptance', async t => {
  const { vm, act } = deliveries(t)
  await flush()
  const row = vm.rows[0]
  row.status = 'failed'
  vm.open(row, 'retry')
  vm.reason = '已核实排班'
  await vm.submit()
  assert.equal(act.mock.callCount(), 0)
  vm.confirmed = true
  await vm.submit()
  assert.equal(act.mock.callCount(), 1)
  assert.equal(act.mock.calls[0].arguments[1].action, 'retry')
  assert.equal(vm.rows[0].status, 'failed')
})

test('late receipt evidence rules out contradictory reconciliation decisions', async t => {
  const { vm } = deliveries(t)
  await flush()
  const row = vm.rows[0]
  row.late_status = 'failed'
  assert.deepEqual(Array.from(vm.allowed(row)), ['failed'])
  vm.open(row, 'sent')
  assert.equal(vm.pending, undefined)
})

test('reopening an uncommitted registration requires confirmation and does not request a resend', async t => {
  const { vm, act } = deliveries(t)
  await flush()
  const row = vm.rows[0]
  Object.assign(row, { kind: 'registration', status: 'blocked', can_reopen: true, can_retry: false, attempt_no: 0, decision_revision: 4 })
  assert.deepEqual(Array.from(vm.allowed(row)), ['reopen'])
  vm.open(row, 'reopen')
  vm.reason = '模型恢复，核实没有投递'
  await vm.submit()
  assert.equal(act.mock.callCount(), 0)
  vm.confirmed = true
  await vm.submit()
  assert.equal(act.mock.calls[0].arguments[1].action, 'reopen')
  assert.equal(act.mock.calls[0].arguments[1].decision_revision, 4)
  assert.equal(act.mock.calls[0].arguments[1].attempt_no, 0)
})

test('a disabled engineer can be taken off an existing shift but cannot be selected for other slots', async t => {
  const data = reactive(roster())
  data.staff[2].enabled = false
  const vm = schedule(t, data)
  assert.equal(vm.blocked('nsag','2026-12-16'), 'support.unavailable')
  assert.equal(vm.options('nsag','2026-12-16').some((s: { value: string }) => s.value === 'c'), true)
  vm.setShift('nsag','2026-12-16', ['a'])
  assert.equal(vm.options('nsag','2026-12-16').some((s: { value: string }) => s.value === 'c'), false)
  assert.equal(vm.blocked('nsag','2026-12-16'), '')
})

test('monthly and weekly calendar navigation keeps the chosen day and handles month boundaries', t => {
  const vm = schedule(t, reactive(roster()))
  assert.equal(vm.view, 'month')
  vm.jumpDate('2026-12-19')
  assert.equal(vm.periodDays.length, 31)
  assert.equal(vm.calendarDays[0], '2026-11-30')
  assert.equal(vm.calendarDays.at(-1), '2027-01-03')
  vm.view = 'week'
  assert.deepEqual(Array.from(vm.periodDays), ['2026-12-14','2026-12-15','2026-12-16','2026-12-17','2026-12-18','2026-12-19','2026-12-20'])
  vm.movePeriod(1)
  assert.equal(vm.periodDays[0], '2026-12-21')
  vm.view = 'month'
  vm.movePeriod(1)
  assert.equal(vm.periodDays[0], '2027-01-01')
  vm.jumpDate('2028-02-15')
  assert.equal(vm.periodDays.length, 29)
  vm.productFilter = 'nsag'
  assert.equal(vm.visibleProducts.length, 1)
  assert.equal(vm.summary.total, 29)
})

test('batch scheduling respects weekdays, the selected product and existing shifts', t => {
  const data = reactive(roster())
  const vm = schedule(t, data)
  vm.jumpDate('2026-12-14')
  vm.productFilter = 'nsag'
  vm.openBatch()
  Object.assign(vm.batch, { dates: ['2026-12-14', '2026-12-20'], days: 'workdays', ids: ['a','a','b'] })
  assert.equal(vm.batchChanges.length, 4)
  vm.confirmBatch()
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-16')), ['c'])
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-14')), ['a','b'])
  assert.equal(vm.assigned('nsag', '2026-12-19').length, 0)
  assert.deepEqual(Array.from(vm.assigned('ca', '2026-12-16')), ['b'])
  vm.openBatch()
  Object.assign(vm.batch, { dates: ['2026-12-16', '2026-12-16'], ids: ['a'], overwrite: true })
  vm.confirmBatch()
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-16')), ['a'])
  assert.equal(data.revision, 7)
})

test('batch scheduling never drops only some of the selected people after directory refresh', t => {
  const data = reactive(roster())
  const people = reactive(directorySnapshot().organization.people!)
  const vm = schedule(t, data, undefined, people)
  vm.openBatch()
  Object.assign(vm.batch, { dates: ['2026-12-14', '2026-12-15'], ids: ['new', 'b'] })
  assert.equal(vm.batchChanges.length, 2)
  people.pop()
  assert.equal(vm.batchChanges.length, 0)
  vm.confirmBatch()
  assert.equal(data.shifts.length, 3)
})

test('copying last week skips occupied dates and disabled people, with explicit replacement available', t => {
  const data = reactive(roster())
  data.staff[2].enabled = false
  data.shifts.push({ product_id: 'nsag', date: '2026-12-09', staff_id: 'c' }, { product_id: 'nsag', date: '2026-12-17', staff_id: 'a' })
  const vm = schedule(t, data)
  vm.jumpDate('2026-12-17')
  vm.productFilter = 'nsag'
  vm.openCopy()
  assert.equal(vm.copySource[0], '2026-12-07')
  assert.equal(vm.copyTarget[0], '2026-12-14')
  assert.equal(vm.copyPlan.occupied, 1)
  assert.equal(vm.copyPlan.unavailable, 1)
  assert.equal(vm.copyPlan.changes.length, 0)
  vm.copy.overwrite = true
  assert.equal(vm.copyPlan.changes.length, 1)
  vm.confirmCopy()
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-17')), ['b'])
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-16')), ['c'])
  assert.deepEqual(Array.from(vm.assigned('ca', '2026-12-16')), ['b'])
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-10')), ['b'])
})

test('only explicitly corrected escalation retries request the latest roster', async t => {
  const { vm, act } = deliveries(t)
  await flush()
  const row = vm.rows[0]
  Object.assign(row, { status: 'failed', staff_ids: ['a', 'b'] })
  vm.open(row, 'retry')
  assert.equal(vm.canRefreshRoster, true)
  assert.equal(vm.refreshRoster, false)
  vm.refreshRoster = true
  vm.reason = '原值班日有调班，更正名单'
  vm.confirmed = true
  await vm.submit()
  assert.deepEqual({ ...act.mock.calls[0].arguments[1] }, {
    channel_id: 'one', attempt_no: 3, action: 'retry', reason: '原值班日有调班，更正名单', refresh_roster: true,
  })
  vm.open(row, 'retry')
  assert.equal(vm.refreshRoster, false)
  vm.reason = '沿用原名单'
  vm.confirmed = true
  await vm.submit()
  assert.equal('refresh_roster' in act.mock.calls[1].arguments[1], false)
})

test('switching to ordinary replies or empty rosters clears the previous correction', async t => {
  const { vm, act } = deliveries(t)
  await flush()
  const row = { ...vm.rows[0], status: 'blocked', staff_ids: ['a'] }
  for (const next of [{ ...row, id: 'reply', kind: 'reply' }, { ...row, id: 'empty', staff_ids: [] }]) {
    vm.open(row, 'retry')
    vm.refreshRoster = true
    vm.open(next, 'retry')
    assert.equal(vm.canRefreshRoster, false)
    assert.equal(vm.refreshRoster, false)
    vm.confirmed = true
    vm.reason = '已核实'
    await vm.submit()
  }
  assert.equal(act.mock.callCount(), 2)
  for (const call of act.mock.calls) assert.equal('refresh_roster' in call.arguments[1], false)
})
