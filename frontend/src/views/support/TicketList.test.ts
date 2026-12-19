import assert from 'node:assert/strict'
import test from 'node:test'
import { ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'
import type { Delivery, Roster, TicketDetail, TicketFilters, TicketReply, TicketTurn } from '@/api/support'

const roster: Roster = { revision: 1, channel_id: 'channel', channels: [], staff: [], groups: [], shifts: [] }
function ticket(id: string): TicketDetail {
  return { id, user_id: 'person', chat_id: 'room', sender_name: '张三', group_name: '售后群', question: '登录异常', available: true,
    created_ms: 1, updated_ms: 2, turn_count: 2, transfer_count: 0, transfer_status: 'none', product_ids: [], resolved_ms: 0,
    resolved_by: '', turns: [], transfers: [] }
}

test('ticket selection ignores a stale detail response and resolves the selected ticket only', async t => {
  let finish!: (value: TicketDetail) => void
  const pending = new Promise<TicketDetail>(resolve => { finish = resolve })
  const list = t.mock.fn(async () => ({ items: [ticket('first'), ticket('second')], total: 2, page_size: 20 }))
  const get = t.mock.fn(async (_channel: string, id: string) => id === 'first' ? pending : ticket(id))
  const resolve = t.mock.fn(async (_channel: string, _id: string, _value: boolean) => {})
  const { vm } = fixture(t).component(new URL('./TicketList.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key, te: () => true }) },
    '@/utils/clipboard': { copyWithToast: async () => true },
    '@/api/support': { listTickets: list, getTicket: get, setTicketResolution: resolve },
  }, { roster })
  await flush()
  assert.equal(vm.total, 2)
  const first = vm.open('first')
  await vm.open('second')
  finish(ticket('first'))
  await first
  assert.equal(vm.detail.id, 'second')
  await vm.resolveTicket(true)
  assert.deepEqual(Array.from(resolve.mock.calls[0].arguments), ['channel', 'second', true])
  assert.equal(vm.detail.id, 'second')
  vm.close()
  assert.equal(vm.detail, undefined)
})

test('filter changes reset pagination, preserve the applied query and persist conversation mode', async t => {
  const options = {
    senders: [{ id: 'person', name: '张三', departments: ['实施部'] }, { id: 'other', name: '李四', departments: ['研发部'] }],
    departments: [{ id: '实施部', name: '实施部' }, { id: '研发部', name: '研发部' }],
    groups: [{ id: 'room', name: '售后群' }], products: [{ id: 'nsag', name: 'NSAG' }],
  }
  const list = t.mock.fn(async (_channel: string, _page: number, _filters: TicketFilters) => ({ items: [ticket('match')], total: 30, page_size: 20, options }))
  const values = new Map<string,string>()
  const storage = { getItem: (key: string) => values.get(key) ?? null, setItem: (key: string, value: string) => { values.set(key,value) }, removeItem: (key: string) => { values.delete(key) } }
  const { vm } = fixture(t,storage).component(new URL('./TicketList.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key, te: () => true }) },
    '@/utils/clipboard': { copyWithToast: async () => true },
    '@/api/support': { listTickets: list },
  }, { roster })
  await flush()
  assert.equal(vm.senderOptions[0].label, '张三')
  assert.deepEqual(Array.from(vm.departmentOptions.map((item: {value: string}) => item.value)), ['实施部', '研发部'])
  vm.draft.q = ' TLS 正文 '
  await vm.applyFilters()
  assert.equal(list.mock.calls.at(-1)?.arguments[2].q, 'TLS 正文')
  await vm.setFilter('user_id','person')
  await vm.setFilter('department','实施部')
  assert.deepEqual(Array.from(vm.senderOptions.map((item: {value: string}) => item.value)), ['person'])
  assert.equal(list.mock.calls.at(-1)?.arguments[2].user_id, 'person')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].department, '实施部')
  await vm.setFilter('product_id','nsag')
  await vm.setDates(['2026-12-17','2026-12-18'])
  await vm.load(2)
  assert.equal(list.mock.calls.at(-1)?.arguments[1], 2)
  assert.equal(list.mock.calls.at(-1)?.arguments[2].user_id, 'person')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].department, '实施部')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].product_id, 'nsag')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].end_date, '2026-12-18')
  await vm.setFilter('resolution_status','open')
  assert.equal(list.mock.calls.at(-1)?.arguments[1], 1)
  assert.equal(list.mock.calls.at(-1)?.arguments[2].resolution_status, 'open')
  await vm.resetFilters()
  assert.equal(vm.hasFilters, false)
  assert.equal(list.mock.calls.at(-1)?.arguments[1], 1)
  assert.equal(list.mock.calls.at(-1)?.arguments[2].q, '')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].department, '')
  assert.equal(vm.senderOptions.length, 2)
  assert.equal(vm.conversationMode, 'split')
  vm.setConversationMode('left')
  assert.equal(vm.conversationMode, 'left')
  assert.equal(values.get('support-ticket-conversation-mode'), 'left')
  vm.setConversationMode('split')
  assert.equal(values.get('support-ticket-conversation-mode'), 'split')
})

test('hit navigation includes every matching message in conversation order and preserves the selected target', async t => {
  const reply: TicketReply = { task_id: 'task-2', kind: 'reply', attempt_no: 3, text: 'TLS 正文', available: true,
    status: 'accepted', late_status: '', handed_ms: 1, finished_ms: 2 }
  const turn: TicketTurn = { id: 'turn-1', text: 'TLS TLS', available: true, created_ms: 1, status: 'accepted', failure_code: '',
    sender_name: '张三', group_name: '售后群', image_count: 0, images: [], replies: [], related_messages: [] }
  const row: TicketDetail = { ...ticket('match'), search_hits: [{ turn_id: 'turn-2', kind: 'reply', task_id: 'task-2', attempt_no: 3, excerpt: reply.text }], search_hit_count: 4,
    turns: [
      turn,
      { ...turn, id: 'turn-2', text: '另一轮问题', replies: [{ ...reply, attempt_no: 2, available: false }, reply],
        related_messages: [{ source_message_id: 'group-1', sender_name: '李四', text: '正文', created_ms: 3 }] },
      { ...turn, id: 'turn-3', text: 'tls 后续' },
    ] }
  const { vm } = fixture(t).component(new URL('./TicketList.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key, te: () => true }) },
    '@/utils/clipboard': { copyWithToast: async () => true },
    '@/api/support': {
      listTickets: async () => ({ items: [row], total: 1, page_size: 20 }),
      getTicket: async () => row,
      setTicketResolution: async () => {},
    },
  }, { roster })
  await flush()
  vm.draft.q = 'TLS 正文'
  await vm.applyFilters()
  vm.draft.q = '尚未提交的输入'
  await vm.open(row.id, vm.hitKey(row.search_hits?.[0]))
  assert.equal(vm.detailQuery, 'TLS 正文')
  assert.deepEqual(Array.from(vm.detailHitKeys), ['turn-1:question', 'turn-2:reply:task-2:3', 'turn-2:group:group-1', 'turn-3:question'])
  assert.equal(vm.activeHitKey, 'turn-2:reply:task-2:3')
  assert.equal(vm.currentHitIndex, 1)
  await vm.navigateHit(-1)
  assert.equal(vm.currentHitIndex, 0)
  await vm.navigateHit(-1)
  assert.equal(vm.currentHitIndex, 0)
  await vm.navigateHit(1)
  await vm.navigateHit(1)
  assert.equal(vm.activeHitKey, 'turn-2:group:group-1')
  await vm.navigateHit(1)
  await vm.navigateHit(1)
  assert.equal(vm.currentHitIndex, 3)
  assert.equal(vm.activeHitKey, 'turn-3:question')
  await vm.resolveTicket(true)
  assert.equal(vm.activeHitKey, 'turn-3:question')
  assert.equal(vm.detailQuery, 'TLS 正文')
  await vm.open(row.id, '', 'match')
  assert.equal(vm.detailHitKeys.length, 0)
  assert.equal(vm.currentHitIndex, -1)
  assert.equal(vm.activeHitKey, '')
  vm.close()
  assert.equal(vm.activeHitKey, '')
  assert.equal(vm.detailQuery, '')
})

test('delivery attention combines with search and only outstanding or escalation tasks get inline cards', async t => {
  const sent: TicketReply = { task_id: 'normal', kind: 'reply', attempt_no: 1, status: 'sent', late_status: '', handed_ms: 1, finished_ms: 2, text: 'TLS 正文', available: true }
  const uncertain: TicketReply = { ...sent, task_id: 'uncertain', status: 'unknown' }
  const turn: TicketTurn = { id: 'turn', text: 'TLS 问题', available: true, created_ms: 1, status: 'sent', failure_code: '',
    sender_name: '张三', group_name: '售后群', image_count: 0, images: [], replies: [sent, uncertain] }
  const delivery = (id: string, kind: Delivery['kind'], status: string) => ({ id, kind, status, attempt_no: 1, turn_id: turn.id } as Delivery)
  const row: TicketDetail = { ...ticket('match'), delivery_attention: true, turns: [turn],
    deliveries: [delivery('normal', 'reply', 'sent'), delivery('uncertain', 'reply', 'unknown'), delivery('escalation', 'escalation', 'blocked')] }
  const list = t.mock.fn(async (_channel: string, _page: number, _filters: TicketFilters) => ({ items: [row], total: 1, page_size: 20 }))
  const { vm } = fixture(t).component(new URL('./TicketList.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (key: string) => key, te: () => true }) },
    '@/utils/clipboard': { copyWithToast: async () => true },
    '@/api/support': { listTickets: list, getTicket: async () => row },
  }, { roster })
  await flush()
  vm.draft.q = 'TLS'
  await vm.setFilter('department', '实施部')
  await vm.setFilter('delivery_status', 'attention')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].delivery_status, 'attention')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].department, '实施部')
  assert.equal(list.mock.calls.at(-1)?.arguments[2].q, 'TLS')
  await vm.open(row.id, vm.replyKey(turn.id, uncertain.task_id, 1))
  assert.deepEqual(Array.from(vm.turnDeliveryRows(turn).map((task: Delivery) => task.id)), ['uncertain', 'escalation'])
  assert.equal(vm.replyStatus(uncertain), 'unknown')
  row.deliveries![1] = delivery('uncertain', 'reply', 'sent')
  await vm.refreshTicket()
  assert.equal(vm.replyStatus(uncertain), 'sent')
  assert.equal(vm.activeHitKey, 'turn:reply:uncertain:1')
  assert.deepEqual(Array.from(vm.turnDeliveryRows(turn).map((task: Delivery) => task.id)), ['escalation'])
  await vm.resetFilters()
  assert.equal(list.mock.calls.at(-1)?.arguments[2].delivery_status, '')
})
