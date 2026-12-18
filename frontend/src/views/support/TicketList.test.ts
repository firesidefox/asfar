import assert from 'node:assert/strict'
import test from 'node:test'
import { ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'
import type { Roster, TicketDetail } from '@/api/support'

const roster: Roster = { revision: 1, channel_id: 'channel', channels: [], staff: [], groups: [], shifts: [] }
function ticket(id: string): TicketDetail {
  return { id, user_id: 'person', chat_id: 'room', sender_name: '张三', group_name: '售后群', question: '登录异常', available: true,
    created_ms: 1, updated_ms: 2, turn_count: 2, transfer_count: 0, transfer_status: 'none', resolved_ms: 0,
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
