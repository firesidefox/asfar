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

function setup(t: TestContext, getRoster = async () => roster(), saveRoster = async (draft: Roster) => draft) {
  const auth = reactive({ effectiveTenantId: 42, hasRole: (): boolean => true })
  const { vm } = fixture(t).component(new URL('./SupportCenter.vue', import.meta.url), {
    'vue-i18n': i18n,
    'vue-router': { onBeforeRouteLeave() {} },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/products': { listProducts: async () => [{ id: 'nsag', code: 'NSAG', enabled: true }, { id: 'ca', code: 'CA', enabled: true }] },
    '@/api/support': { getRoster, saveRoster },
  })
  return { vm, auth }
}

test('editing one shift preserves all other product-days and the original channel revision', async t => {
  const get = async () => roster()
  const save = t.mock.fn(async (draft: Roster) => ({ ...draft, revision: 8 }))
  const { vm } = setup(t, get, save)
  await flush()
  vm.setShift('nsag', '2026-12-16', ['a', 'b', 'a'])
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
  const { vm } = setup(t, async () => roster(), async () => { throw { status: 409 } })
  await flush()
  assert.equal(vm.blocked('nsag','2026-12-16'), 'support.missing')
  vm.setShift('nsag','2026-12-16',['a'])
  await vm.submit()
  assert.equal(vm.saveError, 'support.stale')
  assert.equal(vm.dirty, true)
  assert.deepEqual(Array.from(vm.assigned('nsag', '2026-12-16')), ['a'])
  assert.equal(vm.blocked('nsag','2026-12-16'), '')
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

test('editing verified membership only updates the specified group and does not silently change shifts', async t => {
  const update = t.mock.fn((_r: Roster) => {})
  const original = roster()
  const { vm } = fixture(t).component(new URL('./DirectoryEditor.vue', import.meta.url), {
    'vue-i18n': i18n,
    '@/api/support': { getDirectory: async () => directorySnapshot() },
  }, { roster: original, products: [], section: 'groups', saving: false, onChange: update })
  vm.edit(0)
  vm.draft.staff_ids.push('c')
  assert.equal(original.groups[0].staff_ids.length, 2)
  vm.apply()
  const changed = update.mock.calls[0].arguments[0]
  assert.deepEqual(Array.from(changed.groups[0].staff_ids), ['a', 'b', 'c'])
  assert.equal(changed.groups[0].chat_id, 'room')
  assert.deepEqual(changed.shifts, original.shifts)
})

function directorySnapshot(): DirectorySync {
  return { state: 'idle', finished_ms: 10, next_check_ms: 20,
    organization: { status: 'ready', attempted_ms: 10, synced_ms: 10, full_scope: true,
      people: [{ staff_id: 'new', name: '新研发', departments: ['研发部'] }] },
    groups: { room: { status: 'ready', attempted_ms: 10, synced_ms: 10, member_ids: ['a','new'] } } }
}

test('selecting a synced engineer fills the identity and verifies known group membership without altering shifts', async t => {
  const original = roster()
  const update = t.mock.fn((_r: Roster) => {})
  const requestSync = t.mock.fn(async () => directorySnapshot())
  const { vm } = fixture(t).component(new URL('./DirectoryEditor.vue', import.meta.url), {
    'vue-i18n': i18n,
    '@/api/support': { getDirectory: async () => directorySnapshot(), requestDirectorySync: requestSync },
  }, { roster: original, products: [], section: 'staff', saving: false, onChange: update })
  await flush()
  assert.deepEqual(Array.from(vm.candidateOptions.map((o: {value:string}) => o.value)), ['new'])
  await vm.loadDirectory(true)
  assert.equal(requestSync.mock.calls.length, 1)
  vm.edit()
  vm.chooseCandidate('new')
  assert.equal(vm.draft.name, '新研发')
  assert.equal(vm.draft.staff_id, 'new')
  vm.apply()
  const changed = update.mock.calls[0].arguments[0]
  assert.equal(changed.staff.length, 4)
  assert.deepEqual(Array.from(changed.groups[0].staff_ids), ['a', 'b', 'new'])
  assert.deepEqual(changed.shifts, original.shifts)
  assert.deepEqual(original.groups[0].staff_ids, ['a','b'])
  assert.deepEqual(Array.from(vm.missingMembers(original.groups[0])), ['b'])
})

test('organization directory filters employees and adds selected people across pages in one roster draft', async t => {
  const original = roster()
  const update = t.mock.fn((_r: Roster) => {})
  const directory = directorySnapshot()
  directory.organization.people = [
    { staff_id: 'a', name: '已有研发', departments: ['研发部'] },
    ...Array.from({ length: 14 }, (_, i) => ({ staff_id: `new-${i}`, name: `研发${String(i).padStart(2, '0')}`, departments: ['研发部'] })),
    { staff_id: 'other', name: '行政专员', departments: ['行政部'] },
  ]
  const { vm } = fixture(t).component(new URL('./DirectoryEditor.vue', import.meta.url), {
    'vue-i18n': i18n,
    '@/api/support': { getDirectory: async () => directory },
  }, { roster: original, products: [], section: 'staff', saving: false, onChange: update })
  await flush()
  vm.openDirectory()
  assert.equal(vm.filteredEmployees.length, 16)
  vm.employeeDepartment = '研发部'
  await flush()
  assert.equal(vm.filteredEmployees.length, 15)
  vm.toggleEmployee('a')
  assert.equal(vm.employeeSelection.length, 0)
  vm.togglePage()
  const firstPage = vm.employeeSelection.length
  assert.ok(firstPage > 0 && firstPage <= 12)
  vm.employeePage = 2
  vm.togglePage()
  assert.equal(vm.employeeSelection.length, 14)
  vm.employeeSearch = '行政专员'
  await flush()
  assert.equal(vm.employeePage, 1)
  assert.equal(vm.filteredEmployees.length, 0)
  assert.equal(vm.employeeSelection.length, 14)
  vm.addEmployees()
  const changed = update.mock.calls[0].arguments[0]
  assert.equal(changed.staff.length, 17)
  assert.deepEqual(changed.shifts, original.shifts)
  assert.equal(original.staff.length, 3)
  assert.equal(vm.directoryOpen, false)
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
  const data = roster()
  data.staff[2].enabled = false
  const { vm } = setup(t, async () => data)
  await flush()
  assert.equal(vm.blocked('nsag','2026-12-16'), 'support.unavailable')
  assert.equal(vm.options('nsag','2026-12-16').some((s: { value: string }) => s.value === 'c'), true)
  vm.setShift('nsag','2026-12-16', ['a'])
  assert.equal(vm.options('nsag','2026-12-16').some((s: { value: string }) => s.value === 'c'), false)
  assert.equal(vm.blocked('nsag','2026-12-16'), '')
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
