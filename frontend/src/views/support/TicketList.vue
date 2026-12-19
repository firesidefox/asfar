<template>
  <div class="ticket-toolbar">
    <div><strong>{{ labels.title }}</strong> <span class="muted">{{ total }} {{ labels.records }}</span></div>
    <t-button theme="default" variant="outline" :loading="loading" @click="load(page)">
      <t-icon name="refresh" /> {{ t('common.refresh') }}
    </t-button>
  </div>
  <div class="ticket-filters">
    <div class="ticket-search">
      <t-input v-model="draft.q" clearable :maxlength="256" :placeholder="labels.searchPlaceholder"
        :aria-label="labels.searchPlaceholder" @enter="applyFilters" @clear="clearSearch">
        <template #prefix-icon><t-icon name="search" /></template>
      </t-input>
      <t-button theme="primary" :loading="loading" @click="applyFilters">{{ labels.search }}</t-button>
      <t-button theme="default" variant="text" @click="resetFilters">{{ labels.reset }}</t-button>
    </div>
    <div class="filter-fields">
      <div class="filter-field"><span>{{ labels.sender }}</span>
        <t-select :value="draft.user_id" :options="senderOptions" filterable clearable :placeholder="labels.all" @change="setFilter('user_id', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.group }}</span>
        <t-select :value="draft.chat_id" :options="groupOptions" filterable clearable :placeholder="labels.all" @change="setFilter('chat_id', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.product }}</span>
        <t-select :value="draft.product_id" :options="productOptions" filterable clearable :placeholder="labels.all" @change="setFilter('product_id', $event)" />
      </div>
      <div class="filter-field date-filter"><span>{{ labels.created }}</span>
        <t-date-range-picker :value="dateRange" value-type="YYYY-MM-DD" :placeholder="[labels.startDate, labels.endDate]" clearable allow-input @change="setDates" />
      </div>
      <div class="filter-field"><span>{{ labels.transfer }}</span>
        <t-select :value="draft.transfer_status" :options="transferOptions" clearable :placeholder="labels.all" @change="setFilter('transfer_status', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.resolution }}</span>
        <t-select :value="draft.resolution_status" :options="resolutionOptions" clearable :placeholder="labels.all" @change="setFilter('resolution_status', $event)" />
      </div>
    </div>
  </div>
  <t-alert v-if="error" theme="error" :message="error" />
  <t-loading v-if="loading" />
  <EmptyState v-else-if="!rows.length" icon="file" :title="hasFilters ? labels.noMatches : labels.empty" />
  <div v-else class="ticket-scroll">
    <table class="ticket-table">
      <thead><tr>
        <th>{{ labels.question }}</th><th>{{ labels.sender }}</th><th>{{ labels.group }}</th><th>{{ labels.product }}</th>
        <th>{{ labels.created }}</th><th>{{ labels.updated }}</th><th>{{ labels.turns }}</th><th>{{ labels.transfer }}</th><th>{{ labels.resolution }}</th>
      </tr></thead>
      <tbody>
        <tr v-for="row in rows" :key="row.id">
          <td><button class="ticket-link" @click="open(row.id)">{{ title(row) }}</button><small class="muted">{{ row.id.slice(0, 8) }}</small></td>
          <td>{{ sender(row) }}</td><td>{{ groupName(row) }}</td>
          <td><div v-if="row.product_ids?.length" class="product-tags"><t-tag v-for="id in row.product_ids" :key="id" variant="light" size="small">{{ productName(id) }}</t-tag></div><span v-else class="muted">{{ labels.unknownProduct }}</span></td>
          <td>{{ format(row.created_ms) }}</td><td>{{ format(row.updated_ms) }}</td>
          <td>{{ row.turn_count }}</td>
          <td><t-tag :theme="transferTheme(row.transfer_status)" variant="light">{{ transferLabel(row.transfer_status) }}</t-tag></td>
          <td><t-tag :theme="row.resolved_ms ? 'success' : 'default'" variant="light">{{ row.resolved_ms ? labels.resolved : labels.open }}</t-tag></td>
        </tr>
      </tbody>
    </table>
  </div>
  <div v-if="total > pageSize" class="pagination">
    <t-pagination :current="page" :page-size="pageSize" :total="total" :show-page-size="false" @current-change="load" />
  </div>

  <t-drawer :visible="!!selected" :header="labels.detail" size="min(760px, 95vw)" :footer="false" @close="close">
    <t-loading v-if="detailLoading" />
    <t-alert v-if="detailError" theme="error" :message="detailError" />
    <template v-if="detail">
      <div class="ticket-heading">
        <h3>{{ title(detail) }}</h3>
        <div class="details-meta">
          <span>{{ labels.sender }} · {{ sender(detail) }}</span>
          <span>{{ labels.group }} · {{ groupName(detail) }}</span>
          <span>{{ labels.product }} · {{ detail.product_ids?.length ? detail.product_ids.map(productName).join(' / ') : labels.unknownProduct }}</span>
          <span>{{ labels.created }} · {{ format(detail.created_ms) }}</span>
          <code>{{ detail.id }}</code>
        </div>
        <div class="ticket-toolbar">
          <div class="status-tags">
            <t-tag :theme="transferTheme(detail.transfer_status)" variant="light">{{ transferLabel(detail.transfer_status) }}</t-tag>
            <t-tag :theme="detail.resolved_ms ? 'success' : 'default'" variant="light">{{ detail.resolved_ms ? labels.resolved : labels.open }}</t-tag>
            <small v-if="detail.resolved_ms" class="muted">{{ format(detail.resolved_ms) }}</small>
          </div>
          <t-button :theme="detail.resolved_ms ? 'default' : 'primary'" variant="outline" :loading="saving"
            :disabled="detail.turns.some(turn => ['queued', 'running'].includes(turn.status))" @click="resolveTicket(!detail.resolved_ms)">
            {{ detail.resolved_ms ? labels.reopen : labels.markResolved }}
          </t-button>
        </div>
      </div>

      <section class="ticket-content">
        <div class="conversation-header">
          <h4>{{ labels.conversation }} · {{ detail.turn_count }} {{ labels.turns }}</h4>
          <div class="mode-picker">
            <span class="muted">{{ labels.displayMode }}</span>
            <div class="mode-options" role="radiogroup" :aria-label="labels.displayMode">
              <button v-for="mode in conversationModes" :key="mode" type="button" class="mode-card" role="radio"
                :class="{ 'is-selected': conversationMode === mode }" :aria-checked="conversationMode === mode" @click="setConversationMode(mode)">
                <span class="mode-preview" :class="`preview-${mode}`" aria-hidden="true"><i /><i /><i /></span>
                <span>{{ mode === 'left' ? labels.alignLeft : labels.alignSplit }}</span>
              </button>
            </div>
          </div>
        </div>
        <div class="conversation-thread" :class="`mode-${conversationMode}`">
          <article v-for="turn in detail.turns" :key="turn.id" class="ticket-turn">
            <div class="question-block">
              <div class="message-meta"><strong>{{ turn.sender_name || sender(detail) }}</strong><time>{{ format(turn.created_ms) }}</time></div>
              <div class="message question-message">
                <div v-if="turn.available" class="message-text">{{ turn.text || labels.imageQuestion }}</div>
                <span v-else class="muted">{{ labels.historyMissing }}</span>
                <div v-if="turn.image_count" class="screenshots">
                  <div v-for="number in turn.image_count" :key="number">
                    <button v-if="turn.images.includes(number)" class="screenshot-button" @click="showImage(turn.id, number)">
                      <t-icon name="image" /> {{ labels.screenshot }} {{ number }}
                    </button>
                    <span v-else class="muted">{{ labels.screenshot }} {{ number }} · {{ labels.unavailable }}</span>
                  </div>
                </div>
              </div>
            </div>
            <div v-if="!turn.replies.length" class="message-meta muted">{{ labels.bot }} · {{ statusLabel(turn.status) }}</div>
            <div v-for="reply in turn.replies" :key="`${reply.task_id}-${reply.attempt_no}`" class="reply">
              <div class="message-meta"><strong>{{ labels.bot }}</strong><time v-if="reply.handed_ms">{{ format(reply.handed_ms) }}</time>
                <t-tag theme="default" variant="light" size="small">{{ statusLabel(reply.status) }}</t-tag>
                <span v-if="reply.late_status" class="muted">{{ t('support.late', { result: statusLabel(reply.late_status) }) }}</span>
              </div>
              <div class="message reply-message"><div v-if="reply.available" class="message-text">{{ reply.text }}</div><span v-else class="muted">{{ labels.noReplyContent }}</span></div>
            </div>
            <div v-for="reply in turn.related_messages" :key="reply.source_message_id" class="reply">
              <div class="message-meta"><strong>{{ reply.sender_name }}</strong><time>{{ format(reply.created_ms) }}</time>
                <t-tag theme="default" variant="light" size="small">{{ labels.groupReply }}</t-tag>
              </div>
              <div class="message reply-message"><div class="message-text">{{ reply.text }}</div></div>
            </div>
          </article>
        </div>
      </section>
      <section class="ticket-content">
        <h4>{{ labels.transfer }}</h4>
        <p v-if="!detail.transfers.length" class="muted">{{ labels.noTransfer }}</p>
        <article v-for="item in detail.transfers" :key="item.id" class="transfer-row">
          <div class="message-meta"><strong>{{ item.product_id.toUpperCase() }}</strong>
            <t-tag theme="default" variant="light" size="small">{{ statusLabel(item.status) }}</t-tag>
            <t-tag v-if="item.resolved_ms" theme="success" variant="light" size="small">{{ labels.resolved }}</t-tag>
            <time>{{ format(item.created_ms) }}</time>
          </div>
          <div v-if="item.staff_ids?.length">{{ labels.engineer }} · {{ item.staff_ids.map(staffName).join('、') }}</div>
          <div v-if="item.reason" class="muted">{{ tIfExists(`support.reason.${item.reason}`, item.reason) }}</div>
          <div v-if="item.resolved_ms" class="muted">{{ labels.resolved }} · {{ format(item.resolved_ms) }}</div>
        </article>
      </section>
    </template>
  </t-drawer>

  <t-dialog :visible="!!preview" :header="labels.screenshot" width="min(1000px, 95vw)" :close-btn="false" :cancel-btn="false"
    :confirm-btn="{ content: t('common.close'), theme: 'default' }" @confirm="closeImage" @close="closeImage">
    <t-loading v-if="imageLoading" />
    <t-alert v-if="imageError" theme="error" :message="imageError" />
    <img v-if="imageURL" class="preview-image" :src="imageURL" :alt="labels.screenshot" />
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getTicket, getTicketImage, listTickets, setTicketResolution, type Roster, type SupportTicket, type TicketDetail, type TicketFilters, type TicketOptions } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'

const props = defineProps<{ roster: Roster }>()
const { locale, t, te } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  title: '售后工单', records: '条', empty: '暂无售后工单', question: '问题', sender: '提问人', group: '来源群', updated: '最近更新', created: '发起时间',
  turns: '轮对话', transfer: '转研状态', resolution: '解决状态', resolved: '已解决', open: '待解决', detail: '工单详情', conversation: '完整对话',
  historyMissing: '历史正文未归档', imageQuestion: '图片提问', noReplyContent: '本次投递暂无可查看的正文', screenshot: '截图', unavailable: '未取得', bot: '售后机器人',
  engineer: '值班研发', noTransfer: '未转研', transferring: '转研处理中', transferred: '已通知研发', attention: '转研需核查', transferResolved: '转研已解决',
  markResolved: '标记已解决', reopen: '重新打开', unknownSender: '未知提问人', groupReply: '群内回复',
  search: '查询', searchPlaceholder: '搜索问题、完整对话或工单号', reset: '重置', all: '全部', product: '产品', unknownProduct: '未识别产品',
  startDate: '开始日期', endDate: '结束日期', noMatches: '没有符合条件的工单', displayMode: '会话显示模式',
  alignLeft: '消息气泡左对齐', alignSplit: '消息气泡左右分布',
} : {
  title: 'Support tickets', records: 'tickets', empty: 'No support tickets', question: 'Question', sender: 'Requester', group: 'Source group', updated: 'Updated', created: 'Created',
  turns: 'Turns', transfer: 'Escalation', resolution: 'Resolution', resolved: 'Resolved', open: 'Open', detail: 'Ticket details', conversation: 'Conversation',
  historyMissing: 'Historical content unavailable', imageQuestion: 'Image question', noReplyContent: 'No archived content for this delivery', screenshot: 'Screenshot', unavailable: 'Unavailable', bot: 'Support bot',
  engineer: 'On-call engineers', noTransfer: 'Not escalated', transferring: 'Escalation pending', transferred: 'Engineers notified', attention: 'Needs review', transferResolved: 'Escalation resolved',
  markResolved: 'Mark resolved', reopen: 'Reopen', unknownSender: 'Unknown requester', groupReply: 'Group reply',
  search: 'Search', searchPlaceholder: 'Search questions, conversations or ticket number', reset: 'Reset', all: 'All', product: 'Product', unknownProduct: 'Unidentified product',
  startDate: 'Start date', endDate: 'End date', noMatches: 'No matching tickets', displayMode: 'Conversation display mode',
  alignLeft: 'Left-aligned bubbles', alignSplit: 'Left and right bubbles',
})
const draft = reactive<TicketFilters>({ q: '', user_id: '', chat_id: '', product_id: '', transfer_status: '', resolution_status: '' })
const dateRange = ref<string[]>([])
const applied = ref<TicketFilters>({})
const options = ref<TicketOptions>({ senders: [], groups: [], products: [] })
const hasFilters = computed(() => Object.values(applied.value).some(Boolean))
const senderOptions = computed(() => options.value.senders.map(item => ({ value: item.id, label: item.name || `${labels.value.unknownSender} · ${item.id.slice(0, 8)}` })))
const groupOptions = computed(() => options.value.groups.map(item => ({ value: item.id, label: item.name || props.roster.groups.find(group => group.chat_id === item.id)?.name || item.id })))
const productOptions = computed(() => [...options.value.products.map(item => ({ value: item.id, label: item.name || item.id.toUpperCase() })), { value: '__unknown__', label: labels.value.unknownProduct }])
const transferOptions = computed(() => (['none', 'pending', 'sent', 'attention', 'resolved'] as const).map(value => ({ value, label: transferLabel(value) })))
const resolutionOptions = computed(() => [{ value: 'open', label: labels.value.open }, { value: 'resolved', label: labels.value.resolved }])
const conversationModes = ['left', 'split'] as const
type ConversationMode = typeof conversationModes[number]
const modeStorageKey = 'support-ticket-conversation-mode'
const conversationMode = ref<ConversationMode>(localStorage.getItem(modeStorageKey) === 'left' ? 'left' : 'split')
const rows = ref<SupportTicket[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const error = ref('')
const selected = ref('')
const detail = ref<TicketDetail>()
const detailLoading = ref(false)
const detailError = ref('')
const saving = ref(false)
const preview = ref('')
const imageURL = ref('')
const imageLoading = ref(false)
const imageError = ref('')
let listRequest = 0
let detailRequest = 0
let imageRequest = 0

function title(row: SupportTicket) { return row.available ? row.question || labels.value.imageQuestion : labels.value.historyMissing }
function sender(row: SupportTicket) { return row.sender_name || `${labels.value.unknownSender} · ${row.user_id.slice(0, 8)}` }
function groupName(row: SupportTicket) { return row.group_name || props.roster.groups.find(group => group.chat_id === row.chat_id)?.name || row.chat_id }
function staffName(id: string) { return props.roster.staff.find(staff => staff.staff_id === id)?.name || id }
function productName(id: string) { return options.value.products.find(product => product.id === id)?.name || id.toUpperCase() }
function setConversationMode(mode: ConversationMode) {
  conversationMode.value = mode
  localStorage.setItem(modeStorageKey, mode)
}
function format(ms: number) { return new Date(ms).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false }) }
function tIfExists(key: string, fallback: string) { return te(key) ? t(key) : fallback }
function statusLabel(status: string) { return tIfExists(`support.status.${status}`, status) }
function transferLabel(status: SupportTicket['transfer_status']) {
  return { none: labels.value.noTransfer, pending: labels.value.transferring, sent: labels.value.transferred, attention: labels.value.attention, resolved: labels.value.transferResolved }[status]
}
function transferTheme(status: SupportTicket['transfer_status']) {
  return status === 'resolved' ? 'success' : status === 'attention' ? 'warning' : status === 'none' ? 'default' : 'primary'
}
function applyFilters() {
  applied.value = { ...draft, q: draft.q?.trim(), start_date: dateRange.value[0] || '', end_date: dateRange.value[1] || '' }
  return load(1)
}
function setFilter(field: keyof TicketFilters, value: unknown) {
  draft[field] = typeof value === 'string' ? value : ''
  return applyFilters()
}
function setDates(value: unknown) {
  dateRange.value = Array.isArray(value) ? value.map(item => typeof item === 'string' ? item : '') : []
  return applyFilters()
}
function clearSearch() { draft.q = ''; return applyFilters() }
function resetFilters() {
  Object.assign(draft, { q: '', user_id: '', chat_id: '', product_id: '', transfer_status: '', resolution_status: '' })
  dateRange.value = []
  return applyFilters()
}
async function load(next: number) {
  const request = ++listRequest
  loading.value = true
  error.value = ''
  try {
    const data = await listTickets(props.roster.channel_id, next, { ...applied.value })
    if (request !== listRequest) return
    const last = Math.max(1, Math.ceil(data.total / data.page_size))
    if (next > last) return await load(last)
    rows.value = data.items ?? []
    options.value = data.options ?? { senders: [], groups: [], products: [] }
    page.value = next
    pageSize.value = data.page_size
    total.value = data.total
  } catch (e) {
    if (request === listRequest) error.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === listRequest) loading.value = false
  }
}
async function open(id: string) {
  closeImage()
  const request = ++detailRequest
  selected.value = id
  detail.value = undefined
  detailError.value = ''
  detailLoading.value = true
  try {
    const data = await getTicket(props.roster.channel_id, id)
    if (request === detailRequest) detail.value = data
  } catch (e) {
    if (request === detailRequest) detailError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === detailRequest) detailLoading.value = false
  }
}
function close() {
  ++detailRequest
  selected.value = ''
  detail.value = undefined
  closeImage()
}
async function resolveTicket(resolved: boolean) {
  const id = selected.value
  if (!id || saving.value) return
  saving.value = true
  detailError.value = ''
  try {
    await setTicketResolution(props.roster.channel_id, id, resolved)
    if (selected.value === id) await open(id)
    await load(page.value)
  } catch (e) {
    if (selected.value === id) detailError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    saving.value = false
  }
}
function closeImage() {
  ++imageRequest
  preview.value = ''
  imageLoading.value = false
  imageError.value = ''
  if (imageURL.value) URL.revokeObjectURL(imageURL.value)
  imageURL.value = ''
}
async function showImage(turn: string, number: number) {
  closeImage()
  const request = ++imageRequest
  preview.value = `${turn}-${number}`
  imageLoading.value = true
  try {
    const blob = await getTicketImage(props.roster.channel_id, selected.value, turn, number)
    if (request === imageRequest) imageURL.value = URL.createObjectURL(blob)
  } catch (e) {
    if (request === imageRequest) imageError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === imageRequest) imageLoading.value = false
  }
}
onBeforeUnmount(() => { ++listRequest; close() })
load(1)
</script>

<style scoped lang="less">
.ticket-toolbar, .status-tags, .message-meta, .screenshots { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.ticket-toolbar { justify-content: space-between; margin: 0 0 16px; }
.ticket-filters { padding: 12px 0 18px; border-bottom: 1px solid var(--td-component-stroke); margin-bottom: 12px; }
.ticket-search { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; margin-bottom: 14px; }
.ticket-search :deep(.t-input__wrap) { flex: 1; min-width: 230px; }
.filter-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(155px,1fr)); gap: 12px; }
.filter-field { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
.filter-field > span { font-size: 13px; color: var(--td-text-color-secondary); }
.date-filter { grid-column: span 2; }
.filter-field :deep(.t-date-range-picker) { width: 100%; }
.ticket-scroll { overflow: auto; }
.ticket-table { width: 100%; min-width: 1030px; border-collapse: collapse; text-align: left; font-size: 14px; }
.ticket-table th { color: var(--td-text-color-secondary); font-weight: 500; background: var(--td-bg-color-secondarycontainer); white-space: nowrap; }
.ticket-table th, .ticket-table td { padding: 12px; border-bottom: 1px solid var(--td-component-stroke); vertical-align: top; }
.ticket-table td:first-child { min-width: 235px; max-width: 415px; }
.ticket-table small { display: block; margin-top: 5px; }
.product-tags { display: flex; flex-wrap: wrap; gap: 4px; }
.ticket-link, .screenshot-button { border: 0; padding: 0; background: transparent; color: var(--td-brand-color); font: inherit; cursor: pointer; }
.ticket-link { text-align: left; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; }
.ticket-link:hover, .screenshot-button:hover { text-decoration: underline; }
.muted, time, .details-meta { color: var(--td-text-color-secondary); font-size: 13px; }
.pagination { display: flex; justify-content: flex-end; margin-top: 20px; }
.ticket-heading h3 { margin: 0 0 12px; font-size: 19px; overflow-wrap: anywhere; }
.details-meta { display: flex; flex-wrap: wrap; gap: 8px 16px; margin-bottom: 18px; }
.ticket-content { border-top: 1px solid var(--td-component-stroke); padding-top: 16px; margin-top: 18px; }
.ticket-content h4 { margin: 0 0 14px; }
.conversation-header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 18px; }
.conversation-header h4 { margin: 0; }
.mode-picker { display: flex; flex-direction: column; gap: 6px; }
.mode-options { display: flex; gap: 8px; flex-wrap: wrap; }
.mode-card { display: flex; align-items: center; gap: 7px; border: 1px solid var(--td-component-stroke); border-radius: 6px; background: var(--td-bg-color-container); color: var(--td-text-color-primary); padding: 7px 9px; font: inherit; font-size: 12px; cursor: pointer; }
.mode-card.is-selected { color: var(--td-brand-color); border-color: var(--td-brand-color); background: var(--td-brand-color-light); }
.mode-preview { display: flex; flex-direction: column; width: 28px; gap: 3px; }
.mode-preview i { height: 5px; border-radius: 2px; width: 18px; background: var(--td-bg-color-component); }
.mode-preview i:nth-child(2) { width: 22px; background: var(--td-brand-color-light); border: 1px solid var(--td-brand-color); }
.mode-preview i:last-child { width: 13px; }
.preview-split i:nth-child(2) { align-self: flex-end; }
.ticket-turn { display: flex; flex-direction: column; padding-bottom: 16px; margin-bottom: 18px; border-bottom: 1px solid var(--td-component-stroke); }
.question-block, .reply { align-self: flex-start; width: fit-content; max-width: 94%; min-width: 0; }
.mode-split .question-block { align-self: flex-end; max-width: 88%; }
.mode-split .question-block .message-meta { justify-content: flex-end; }
.mode-split .reply { max-width: 88%; }
.message-meta { margin-bottom: 7px; }
.message { padding: 12px 14px; border-radius: 6px; }
.question-message { background: var(--td-brand-color-light); }
.reply-message { background: var(--td-bg-color-container); border: 1px solid var(--td-component-stroke); }
.message-text { white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.65; }
.reply { margin: 14px 0 0; }
.screenshots { margin-top: 12px; }
.screenshot-button { border: 1px solid var(--td-component-stroke); border-radius: 4px; padding: 7px 10px; }
.transfer-row { padding: 12px 0; border-bottom: 1px solid var(--td-component-stroke); }
.preview-image { display: block; max-width: 100%; max-height: 72vh; object-fit: contain; margin: auto; }
@media (max-width: 560px) { .date-filter { grid-column: auto; } .conversation-header { align-items: flex-start; } }
</style>
