<template>
  <div class="ticket-toolbar">
    <div class="ticket-list-title"><h3>{{ labels.title }}</h3><span class="ticket-count">{{ total }} {{ labels.records }}</span></div>
    <div class="ticket-search">
      <t-input v-model="draft.q" clearable :maxlength="256" :placeholder="labels.searchPlaceholder"
        :aria-label="labels.searchPlaceholder" @enter="applyFilters" @clear="clearSearch">
        <template #prefix-icon><t-icon name="search" /></template>
      </t-input>
      <t-button theme="primary" :loading="loading" @click="applyFilters">{{ labels.search }}</t-button>
      <t-button theme="default" variant="text" :disabled="!hasFilters && !draft.q" @click="resetFilters">{{ labels.reset }}</t-button>
      <t-button theme="default" variant="outline" shape="square" :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="load(page)">
        <t-icon name="refresh" />
      </t-button>
      <t-button :theme="draft.delivery_status === 'attention' ? 'primary' : 'default'" variant="outline"
        :aria-pressed="draft.delivery_status === 'attention'" @click="setFilter('delivery_status', draft.delivery_status === 'attention' ? '' : 'attention')">
        <template #icon><t-icon name="error-circle" /></template>{{ t('support.deliveryAttention') }}
      </t-button>
      <t-popup trigger="click" placement="bottom-end">
        <t-button theme="default" variant="outline" :title="labels.displayMode" :aria-label="labels.displaySettings">
          <template #icon><t-icon name="setting" /></template>{{ labels.displaySettings }}
        </t-button>
        <template #content>
          <div class="mode-picker" @click.stop>
            <strong>{{ labels.displayMode }}</strong>
            <div class="mode-options" role="radiogroup" :aria-label="labels.displayMode">
              <button v-for="mode in conversationModes" :key="mode" type="button" class="mode-card" role="radio"
                :class="{ 'is-selected': conversationMode === mode }" :aria-checked="conversationMode === mode" @click="setConversationMode(mode)">
                <span class="mode-preview" :class="`preview-${mode}`" aria-hidden="true"><i /><i /><i /></span>
                <span>{{ mode === 'left' ? labels.alignLeft : labels.alignSplit }}</span>
              </button>
            </div>
          </div>
        </template>
      </t-popup>
    </div>
  </div>
  <div class="ticket-filters">
    <span class="filter-heading"><t-icon name="filter" size="16px" />{{ labels.filter }}</span>
    <div class="filter-fields">
      <div class="filter-field department-filter"><span>{{ labels.department }}</span>
        <t-select :value="draft.department" :options="departmentOptions" filterable clearable borderless size="small" :placeholder="labels.all" :aria-label="labels.department" @change="setFilter('department', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.sender }}</span>
        <t-select :value="draft.user_id" :options="senderOptions" filterable clearable borderless size="small" :placeholder="labels.all" :aria-label="labels.sender" @change="setFilter('user_id', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.group }}</span>
        <t-select :value="draft.chat_id" :options="groupOptions" filterable clearable borderless size="small" :placeholder="labels.all" @change="setFilter('chat_id', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.product }}</span>
        <t-select :value="draft.product_id" :options="productOptions" filterable clearable borderless size="small" :placeholder="labels.all" @change="setFilter('product_id', $event)" />
      </div>
      <div class="filter-field date-filter"><span>{{ labels.created }}</span>
        <t-date-range-picker :value="dateRange" value-type="YYYY-MM-DD" :placeholder="[labels.startDate, labels.endDate]" clearable allow-input borderless size="small" @change="setDates" />
      </div>
      <div class="filter-field"><span>{{ labels.transfer }}</span>
        <t-select :value="draft.transfer_status" :options="transferOptions" clearable borderless size="small" :placeholder="labels.all" @change="setFilter('transfer_status', $event)" />
      </div>
      <div class="filter-field"><span>{{ labels.resolution }}</span>
        <t-select :value="draft.resolution_status" :options="resolutionOptions" clearable borderless size="small" :placeholder="labels.all" @change="setFilter('resolution_status', $event)" />
      </div>
    </div>
  </div>
  <t-alert v-if="error" theme="error" :message="error" />
  <t-loading v-if="loading" />
  <EmptyState v-else-if="!rows.length" icon="file" :title="hasFilters ? labels.noMatches : labels.empty" />
  <div v-else class="ticket-scroll">
    <table class="ticket-table">
      <colgroup><col /><col class="col-person" /><col class="col-group" /><col class="col-product" />
        <col class="col-date" /><col class="col-date" /><col class="col-turns" /><col class="col-transfer" /><col class="col-resolution" />
      </colgroup>
      <thead><tr>
        <th>{{ labels.question }}</th><th>{{ labels.sender }}</th><th>{{ labels.group }}</th><th>{{ labels.product }}</th>
        <th>{{ labels.created }}</th><th>{{ labels.updated }}</th><th>{{ labels.turns }}</th><th>{{ labels.transfer }}</th><th>{{ labels.resolution }}</th>
      </tr></thead>
      <tbody>
        <tr v-for="row in rows" :key="row.id">
          <td>
            <button class="ticket-link" @click="open(row.id, hitKey(row.search_hits?.[0]))"><TicketHighlight :text="title(row)" :query="resultQuery" /></button>
            <div class="row-meta"><span class="ticket-id"><TicketHighlight :text="resultQuery && !row.search_hit_count && ticketIDMatches(row.id) ? row.id : row.id.slice(0, 8)" :query="resultQuery" /></span>
              <span v-if="row.search_hit_count" class="match-count">{{ labels.matches(row.search_hit_count) }}</span>
              <t-tag v-if="row.delivery_attention" theme="warning" size="small" variant="light">{{ t('support.deliveryAttention') }}</t-tag>
            </div>
            <div v-if="row.search_hits?.length" class="search-hits">
              <button v-for="hit in row.search_hits" :key="hitKey(hit)" class="search-hit" @click="open(row.id, hitKey(hit))">
                <span class="hit-kind">{{ hitKind(hit.kind) }}</span>
                <span class="hit-excerpt"><TicketHighlight :text="hit.excerpt" :query="resultQuery" /></span>
                <t-icon name="chevron-right" aria-hidden="true" />
              </button>
            </div>
          </td>
          <td class="ticket-person">
            <span class="truncate person-name" :title="sender(row)">{{ sender(row) }}</span>
            <span v-if="row.sender_departments?.length" class="person-department" :title="senderDepartment(row)">{{ departmentSummary(row) }}</span>
          </td><td class="truncate" :title="groupName(row)">{{ groupName(row) }}</td>
          <td><div v-if="row.product_ids?.length" class="product-tags"><t-tag v-for="id in row.product_ids" :key="id" variant="light" size="small">{{ productName(id) }}</t-tag></div><span v-else class="muted">{{ labels.unknownProduct }}</span></td>
          <td class="ticket-date">{{ formatDate(row.created_ms) }}<span>{{ formatTime(row.created_ms) }}</span></td>
          <td class="ticket-date">{{ formatDate(row.updated_ms) }}<span>{{ formatTime(row.updated_ms) }}</span></td>
          <td class="turn-count">{{ row.turn_count }}</td>
          <td><t-tag :theme="transferTheme(row.transfer_status)" size="small" variant="light">{{ transferLabel(row.transfer_status) }}</t-tag></td>
          <td><t-tag :theme="row.resolved_ms ? 'success' : 'warning'" size="small" variant="light">{{ row.resolved_ms ? labels.resolved : labels.open }}</t-tag></td>
        </tr>
      </tbody>
    </table>
  </div>
  <div v-if="total > pageSize" class="pagination">
    <t-pagination :current="page" :page-size="pageSize" :total="total" :show-page-size="false" @current-change="load" />
  </div>

  <t-drawer :visible="!!selected" size="min(760px, 95vw)" :footer="false" :close-btn="true" @close="close">
    <template #header>
      <div class="ticket-drawer-header">
        <span>{{ labels.detail }}</span>
        <div class="hit-navigation" role="group" :aria-label="labels.hitNavigation">
          <template v-if="detail && detailQuery">
            <span class="hit-position" aria-live="polite">{{ labels.hitPosition(currentHitIndex + 1, detailHitKeys.length) }}</span>
            <t-button theme="default" variant="outline" size="small" shape="square" :disabled="currentHitIndex <= 0"
              :title="labels.previousHit" :aria-label="labels.previousHit" @click="navigateHit(-1)"><t-icon name="chevron-up" /></t-button>
            <t-button theme="default" variant="outline" size="small" shape="square" :disabled="currentHitIndex < 0 || currentHitIndex >= detailHitKeys.length - 1"
              :title="labels.nextHit" :aria-label="labels.nextHit" @click="navigateHit(1)"><t-icon name="chevron-down" /></t-button>
          </template>
          <t-button theme="default" variant="outline" size="small" shape="square" :disabled="detailLoading || saving"
            :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="refreshTicket"><t-icon name="refresh" /></t-button>
        </div>
      </div>
    </template>
    <t-loading v-if="detailLoading" />
    <t-alert v-if="detailError" theme="error" :message="detailError" />
    <template v-if="detail">
      <div class="ticket-heading">
        <div class="ticket-heading-title">
          <h3><TicketHighlight :text="title(detail)" :query="detailQuery" /></h3>
          <button type="button" class="ticket-number" :title="`${labels.copyTicketID} · ${detail.id}`" :aria-label="labels.copyTicketID"
            @click="copyWithToast(detail.id, 'common.copied')">
            <code>#<TicketHighlight :text="detail.id.slice(0, 8)" :query="detailQuery" /></code><t-icon name="copy" size="14px" />
          </button>
        </div>
        <div class="details-meta">
          <span>{{ labels.sender }} · {{ sender(detail) }}</span>
          <span class="detail-department">
            <span>{{ labels.department }} ·</span>
            <t-popup v-if="detail.sender_departments?.length" trigger="click" placement="bottom-left">
              <button type="button" class="department-summary" :title="senderDepartment(detail)" :aria-label="labels.department">
                <span>{{ departmentSummary(detail) }}</span><t-icon name="chevron-down" size="14px" />
              </button>
              <template #content>
                <div class="department-paths">
                  <strong>{{ labels.department }}</strong>
                  <ul><li v-for="path in detail.sender_departments" :key="path">{{ path }}</li></ul>
                </div>
              </template>
            </t-popup>
            <span v-else>—</span>
          </span>
          <span>{{ labels.group }} · {{ groupName(detail) }}</span>
          <span>{{ labels.product }} · {{ detail.product_ids?.length ? detail.product_ids.map(productName).join(' / ') : labels.unknownProduct }}</span>
          <span>{{ labels.created }} · {{ format(detail.created_ms) }}</span>
        </div>
        <div class="ticket-toolbar">
          <div class="status-tags">
            <t-tag :theme="transferTheme(detail.transfer_status)" variant="light">{{ transferLabel(detail.transfer_status) }}</t-tag>
            <t-tag :theme="detail.resolved_ms ? 'success' : 'warning'" variant="light">{{ detail.resolved_ms ? labels.resolved : labels.open }}</t-tag>
            <small v-if="detail.resolved_ms" class="muted">{{ format(detail.resolved_ms) }}</small>
            <t-button v-if="detail.delivery_attention" theme="warning" variant="outline" size="small" @click="focusDeliveryAttention">
              <template #icon><t-icon name="error-circle" /></template>{{ t('support.deliveryAttention') }}
            </t-button>
          </div>
          <t-button :theme="detail.resolved_ms ? 'default' : 'primary'" variant="outline" :loading="saving"
            :disabled="detail.turns.some(turn => ['queued', 'running'].includes(turn.status))" @click="resolveTicket(!detail.resolved_ms)">
            {{ detail.resolved_ms ? labels.reopen : labels.markResolved }}
          </t-button>
        </div>
      </div>

      <section class="ticket-content">
        <h4>{{ labels.conversation }} · {{ detail.turn_count }} {{ labels.turns }}</h4>
        <div ref="conversationThread" class="conversation-thread" :class="`mode-${conversationMode}`">
          <article v-for="turn in detail.turns" :key="turn.id" class="ticket-turn">
            <div class="question-block" :data-message-key="questionKey(turn.id)" :class="{ 'search-target': activeHitKey === questionKey(turn.id) }">
              <div class="message-meta"><strong>{{ turn.sender_name || sender(detail) }}</strong><time>{{ format(turn.created_ms) }}</time></div>
              <div class="message question-message">
                <div v-if="turn.available" class="message-text"><TicketHighlight :text="turn.text || labels.imageQuestion" :query="detailQuery" /></div>
                <span v-else class="muted">{{ labels.historyMissing }}</span>
                <div v-if="turn.image_count" class="screenshots">
                  <div v-for="number in turn.image_count" :key="number">
                    <TicketScreenshot v-if="turn.images.includes(number)" :key="`${detail.id}:${turn.id}:${number}`"
                      :channel-id="roster.channel_id" :ticket-id="detail.id" :turn-id="turn.id" :number="number"
                      :label="`${labels.screenshot} ${number}`" @preview="showImage" />
                    <span v-else class="muted">{{ labels.screenshot }} {{ number }} · {{ labels.unavailable }}</span>
                  </div>
                </div>
              </div>
            </div>
            <div v-if="!turn.replies.length && !turnDeliveryRows(turn).length" class="message-meta muted">{{ labels.bot }} · {{ statusLabel(turn.status) }}</div>
            <div v-for="reply in turn.replies" :key="`${reply.task_id}-${reply.attempt_no}`" class="reply" :data-message-key="replyKey(turn.id, reply.task_id, reply.attempt_no)" :class="{ 'search-target': activeHitKey === replyKey(turn.id, reply.task_id, reply.attempt_no) }">
              <div class="message-meta"><strong>{{ labels.bot }}</strong><time v-if="reply.handed_ms">{{ format(reply.handed_ms) }}</time>
                <t-tag :theme="replyStatusTheme(replyStatus(reply))" variant="light" size="small">{{ statusLabel(replyStatus(reply)) }}</t-tag>
                <span v-if="reply.late_status" class="muted">{{ t('support.late', { result: statusLabel(reply.late_status) }) }}</span>
              </div>
              <div class="message reply-message">
                <div v-if="reply.available" class="message-text"><TicketHighlight :text="reply.text" :query="detailQuery" /></div>
                <span v-else class="muted">{{ labels.noReplyContent }}</span>
                <div v-if="reply.images?.length" class="screenshots">
                  <div v-for="number in reply.images" :key="number">
                    <TicketScreenshot :key="`${detail.id}:${reply.task_id}:${reply.attempt_no}:${number}`" :channel-id="roster.channel_id"
                      :ticket-id="detail.id" :turn-id="turn.id" :task-id="reply.task_id" :attempt-no="reply.attempt_no" :number="number"
                      :label="`${labels.replyImage} ${number}`" @preview="showImage" />
                  </div>
                </div>
                <TicketReplyProvenance :reply="reply" />
              </div>
            </div>
            <div v-for="reply in turn.related_messages" :key="reply.source_message_id" class="reply" :data-message-key="groupReplyKey(turn.id, reply.source_message_id)" :class="{ 'search-target': activeHitKey === groupReplyKey(turn.id, reply.source_message_id) }">
              <div class="message-meta"><strong>{{ reply.sender_name }}</strong><time>{{ format(reply.created_ms) }}</time>
                <t-tag theme="default" variant="light" size="small">{{ labels.groupReply }}</t-tag>
              </div>
              <div class="message reply-message"><div class="message-text"><TicketHighlight :text="reply.text" :query="detailQuery" /></div></div>
            </div>
            <DeliveryLog v-if="turnDeliveryRows(turn).length" :rows="turnDeliveryRows(turn)" :roster="roster"
              :people="people" :dirty="dirty" :busy="detailLoading || saving" @changed="refreshTicket" />
          </article>
        </div>
      </section>
      <section v-if="unrepresentedTransfers.length" class="ticket-content">
        <h4>{{ labels.transfer }}</h4>
        <article v-for="item in unrepresentedTransfers" :key="item.id" class="transfer-row">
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

  <t-dialog :visible="!!preview" :header="preview?.label || labels.screenshot" width="min(1000px, 95vw)" :close-btn="false" :cancel-btn="false"
    :confirm-btn="{ content: t('common.close'), theme: 'default' }" @confirm="closeImage" @close="closeImage">
    <img v-if="preview" class="preview-image" :src="preview.url" :alt="preview.label" />
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getTicket, listTickets, setTicketResolution, type DirectoryPerson, type Roster, type SupportTicket, type TicketDetail, type TicketFilters, type TicketOptions, type TicketReply, type TicketSearchHit, type TicketTurn } from '@/api/support'
import { copyWithToast } from '@/utils/clipboard'
import EmptyState from '@/components/EmptyState.vue'
import DeliveryLog from './DeliveryLog.vue'
import TicketHighlight from './TicketHighlight.vue'
import TicketReplyProvenance from './TicketReplyProvenance.vue'
import TicketScreenshot from './TicketScreenshot.vue'
import { ticketHighlight } from './ticketHighlight'
import { departmentLeaves } from './directory'

const props = defineProps<{ roster: Roster; dirty?: boolean; people?: DirectoryPerson[] }>()
const { locale, t, te } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  title: '售后工单', records: '条', empty: '暂无售后工单', question: '问题', sender: '提问人', department: '所属部门', group: '来源群', updated: '最近更新', created: '发起时间',
  turns: '轮对话', transfer: '转研状态', resolution: '解决状态', resolved: '已解决', open: '待解决', detail: '工单详情', conversation: '完整对话',
  historyMissing: '历史正文未归档', imageQuestion: '图片提问', noReplyContent: '本次投递暂无可查看的正文', screenshot: '截图', replyImage: '回复图片', unavailable: '未取得', bot: '售后机器人',
  engineer: '值班研发', noTransfer: '未转研', transferring: '转研处理中', transferred: '已通知研发', attention: '转研需核查', transferResolved: '转研已解决',
  markResolved: '标记已解决', reopen: '重新打开', unknownSender: '未知提问人', groupReply: '群内回复',
  search: '查询', searchPlaceholder: '搜索问题、完整对话或工单号', reset: '重置', all: '全部', product: '产品', unknownProduct: '未识别产品',
  startDate: '开始日期', endDate: '结束日期', noMatches: '没有符合条件的工单', displayMode: '会话显示模式',
  alignLeft: '消息气泡左对齐', alignSplit: '消息气泡左右分布',
  filter: '筛选', matches: (n: number) => `命中 ${n} 条消息`, questionHit: '提问', replyHit: '机器人', groupHit: '群回复',
  displaySettings: '显示设置', hitNavigation: '搜索命中导航', hitPosition: (current: number, total: number) => `命中 ${current} / ${total}`,
  previousHit: '上一条命中消息', nextHit: '下一条命中消息',
  copyTicketID: '复制工单号',
} : {
  title: 'Support tickets', records: 'tickets', empty: 'No support tickets', question: 'Question', sender: 'Requester', department: 'Department', group: 'Source group', updated: 'Updated', created: 'Created',
  turns: 'Turns', transfer: 'Escalation', resolution: 'Resolution', resolved: 'Resolved', open: 'Open', detail: 'Ticket details', conversation: 'Conversation',
  historyMissing: 'Historical content unavailable', imageQuestion: 'Image question', noReplyContent: 'No archived content for this delivery', screenshot: 'Screenshot', replyImage: 'Reply image', unavailable: 'Unavailable', bot: 'Support bot',
  engineer: 'On-call engineers', noTransfer: 'Not escalated', transferring: 'Escalation pending', transferred: 'Engineers notified', attention: 'Needs review', transferResolved: 'Escalation resolved',
  markResolved: 'Mark resolved', reopen: 'Reopen', unknownSender: 'Unknown requester', groupReply: 'Group reply',
  search: 'Search', searchPlaceholder: 'Search questions, conversations or ticket number', reset: 'Reset', all: 'All', product: 'Product', unknownProduct: 'Unidentified product',
  startDate: 'Start date', endDate: 'End date', noMatches: 'No matching tickets', displayMode: 'Conversation display mode',
  alignLeft: 'Left-aligned bubbles', alignSplit: 'Left and right bubbles',
  filter: 'Filters', matches: (n: number) => `${n} matching messages`, questionHit: 'Question', replyHit: 'Bot', groupHit: 'Group reply',
  displaySettings: 'Display settings', hitNavigation: 'Search match navigation', hitPosition: (current: number, total: number) => `Match ${current} / ${total}`,
  previousHit: 'Previous matching message', nextHit: 'Next matching message',
  copyTicketID: 'Copy ticket number',
})
const draft = reactive<TicketFilters>({ q: '', user_id: '', department: '', chat_id: '', product_id: '', transfer_status: '', resolution_status: '', delivery_status: '' })
const dateRange = ref<string[]>([])
const applied = ref<TicketFilters>({})
const options = ref<TicketOptions>({ senders: [], departments: [], groups: [], products: [] })
const hasFilters = computed(() => Object.values(applied.value).some(Boolean))
const departmentOptions = computed(() => (options.value.departments ?? []).map(item => ({ value: item.id, label: item.name })))
const senderOptions = computed(() => options.value.senders
  .filter(item => !draft.department || item.departments?.includes(draft.department) || item.id === draft.user_id)
  .map(item => ({ value: item.id, label: item.name || `${labels.value.unknownSender} · ${item.id.slice(0, 8)}` })))
const groupOptions = computed(() => options.value.groups.map(item => ({ value: item.id, label: item.name || props.roster.groups.find(group => group.chat_id === item.id)?.name || item.id })))
const productOptions = computed(() => [...options.value.products.map(item => ({ value: item.id, label: item.name || item.id.toUpperCase() })), { value: '__unknown__', label: labels.value.unknownProduct }])
const transferOptions = computed(() => (['none', 'pending', 'sent', 'attention', 'resolved'] as const).map(value => ({ value, label: transferLabel(value) })))
const resolutionOptions = computed(() => [{ value: 'open', label: labels.value.open }, { value: 'resolved', label: labels.value.resolved }])
const conversationModes = ['left', 'split'] as const
type ConversationMode = typeof conversationModes[number]
const modeStorageKey = 'support-ticket-conversation-mode'
const conversationMode = ref<ConversationMode>(localStorage.getItem(modeStorageKey) === 'left' ? 'left' : 'split')
const rows = ref<SupportTicket[]>([])
const resultQuery = ref('')
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const error = ref('')
const selected = ref('')
const detail = ref<TicketDetail>()
const deliveries = computed(() => detail.value?.deliveries ?? [])
const unrepresentedTransfers = computed(() => (detail.value?.transfers ?? []).filter(item => !deliveries.value.some(row => row.id === item.id)))
const detailQuery = ref('')
const activeHitKey = ref('')
const detailHitKeys = computed(() => {
  const keys: string[] = []
  if (!detail.value || !detailQuery.value) return keys
  const matches = (text: string) => ticketHighlight(text, detailQuery.value).some(part => part.matched)
  for (const turn of detail.value.turns) {
    if (turn.available && matches(turn.text)) keys.push(questionKey(turn.id))
    for (const reply of turn.replies) {
      if (reply.available && matches(reply.text)) keys.push(replyKey(turn.id, reply.task_id, reply.attempt_no))
    }
    for (const reply of turn.related_messages ?? []) {
      if (matches(reply.text)) keys.push(groupReplyKey(turn.id, reply.source_message_id))
    }
  }
  return keys
})
const currentHitIndex = computed(() => detailHitKeys.value.indexOf(activeHitKey.value))
const conversationThread = ref<HTMLElement>()
const detailLoading = ref(false)
const detailError = ref('')
const saving = ref(false)
const preview = ref<{ url: string; label: string }>()
let listRequest = 0
let detailRequest = 0

function title(row: SupportTicket) { return row.available ? row.question || labels.value.imageQuestion : labels.value.historyMissing }
function sender(row: SupportTicket) { return row.sender_name || `${labels.value.unknownSender} · ${row.user_id.slice(0, 8)}` }
function senderDepartment(row: SupportTicket) { return row.sender_departments?.join('、') ?? '' }
function departmentSummary(row: SupportTicket) { return departmentLeaves(row.sender_departments ?? []).join('、') }
function groupName(row: SupportTicket) { return row.group_name || props.roster.groups.find(group => group.chat_id === row.chat_id)?.name || row.chat_id }
function staffName(id: string) { return props.people?.find(person => person.staff_id === id)?.name || props.roster.staff.find(staff => staff.staff_id === id)?.name || id }
function productName(id: string) { return options.value.products.find(product => product.id === id)?.name || id.toUpperCase() }
function setConversationMode(mode: ConversationMode) {
  conversationMode.value = mode
  localStorage.setItem(modeStorageKey, mode)
}
function format(ms: number) { return new Date(ms).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false }) }
function formatDate(ms: number) { return new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai' }).format(new Date(ms)) }
function formatTime(ms: number) { return new Intl.DateTimeFormat(locale.value, { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(new Date(ms)) }
function questionKey(turn: string) { return `${turn}:question` }
function replyKey(turn: string, task: string, attempt: number) { return `${turn}:reply:${task}:${attempt}` }
function groupReplyKey(turn: string, id: string) { return `${turn}:group:${id}` }
function hitKey(hit?: TicketSearchHit) {
  if (!hit) return ''
  if (hit.kind === 'reply') return replyKey(hit.turn_id, hit.task_id ?? '', hit.attempt_no ?? 0)
  if (hit.kind === 'group_reply') return groupReplyKey(hit.turn_id, hit.source_message_id ?? '')
  return questionKey(hit.turn_id)
}
function hitKind(kind: TicketSearchHit['kind']) {
  return { question: labels.value.questionHit, reply: labels.value.replyHit, group_reply: labels.value.groupHit }[kind]
}
function ticketIDMatches(id: string) {
  return resultQuery.value.toLowerCase().split(/\s+/u).filter(Boolean).some(term => id.toLowerCase().includes(term))
}
function tIfExists(key: string, fallback: string) { return te(key) ? t(key) : fallback }
function statusLabel(status: string) { return tIfExists(`support.status.${status}`, status) }
function turnDeliveryRows(turn: TicketTurn) {
  return deliveries.value.filter(row => row.turn_id === turn.id && (row.kind !== 'reply' || row.status !== 'sent' ||
    !turn.replies.some(reply => reply.task_id === row.id && reply.attempt_no === row.attempt_no)))
}
function replyStatus(reply: TicketReply) {
  const task = deliveries.value.find(row => row.id === reply.task_id && row.attempt_no === reply.attempt_no)
  return task && task.status !== 'pending' ? task.status : reply.status
}
function replyStatusTheme(status: string) {
  if (status === 'sent') return 'success'
  if (status === 'unknown') return 'warning'
  return status === 'failed' || status === 'blocked' ? 'danger' : 'default'
}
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
  Object.assign(draft, { q: '', user_id: '', department: '', chat_id: '', product_id: '', transfer_status: '', resolution_status: '', delivery_status: '' })
  dateRange.value = []
  return applyFilters()
}
async function load(next: number) {
  const request = ++listRequest
  const filters = { ...applied.value }
  loading.value = true
  error.value = ''
  try {
    const data = await listTickets(props.roster.channel_id, next, filters)
    if (request !== listRequest) return
    const last = Math.max(1, Math.ceil(data.total / data.page_size))
    if (next > last) return await load(last)
    rows.value = data.items ?? []
    resultQuery.value = filters.q ?? ''
    options.value = data.options ?? { senders: [], departments: [], groups: [], products: [] }
    page.value = next
    pageSize.value = data.page_size
    total.value = data.total
  } catch (e) {
    if (request === listRequest) error.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === listRequest) loading.value = false
  }
}
async function focusHit(key: string) {
  const request = detailRequest
  activeHitKey.value = key
  await nextTick()
  requestAnimationFrame(() => {
    if (request !== detailRequest || activeHitKey.value !== key) return
    const target = Array.from(conversationThread.value?.querySelectorAll<HTMLElement>('[data-message-key]') ?? [])
      .find(message => message.dataset.messageKey === key)
    const keyword = target?.querySelector('mark') ?? target
    keyword?.scrollIntoView({ block: 'center', inline: 'nearest' })
  })
}
function navigateHit(direction: number) {
  const key = detailHitKeys.value[currentHitIndex.value + direction]
  if (key) return focusHit(key)
}
function focusDeliveryAttention() {
  conversationThread.value?.querySelector('[data-delivery-attention]')?.scrollIntoView({ block: 'center', inline: 'nearest' })
}
async function open(id: string, requestedKey = '', query = resultQuery.value) {
  closeImage()
  const request = ++detailRequest
  selected.value = id
  detail.value = undefined
  detailQuery.value = query
  activeHitKey.value = ''
  detailError.value = ''
  detailLoading.value = true
  try {
    const data = await getTicket(props.roster.channel_id, id)
    if (request !== detailRequest) return
    detail.value = data
    const key = detailHitKeys.value.includes(requestedKey) ? requestedKey : detailHitKeys.value[0]
    if (key) await focusHit(key)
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
  detailQuery.value = ''
  activeHitKey.value = ''
  closeImage()
}
async function resolveTicket(resolved: boolean) {
  const id = selected.value
  if (!id || saving.value) return
  saving.value = true
  detailError.value = ''
  try {
    await setTicketResolution(props.roster.channel_id, id, resolved)
    if (selected.value === id) await open(id, activeHitKey.value, detailQuery.value)
    await load(page.value)
  } catch (e) {
    if (selected.value === id) detailError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    saving.value = false
  }
}
async function refreshTicket() {
  const id = selected.value
  if (!id || detailLoading.value) return
  const request = ++detailRequest
  detailLoading.value = true
  detailError.value = ''
  try {
    const updated = await getTicket(props.roster.channel_id, id)
    if (request !== detailRequest) return
    detail.value = updated
    if (activeHitKey.value && !detailHitKeys.value.includes(activeHitKey.value)) activeHitKey.value = detailHitKeys.value[0] ?? ''
  } catch (e) {
    if (request === detailRequest) detailError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === detailRequest) detailLoading.value = false
  }
  if (request === detailRequest) await load(page.value)
}
function closeImage() {
  preview.value = undefined
}
function showImage(url: string, label: string) {
  preview.value = { url, label }
}
onBeforeUnmount(() => { ++listRequest; close() })
load(1)
</script>

<style scoped lang="less">
.ticket-toolbar, .status-tags, .message-meta, .screenshots { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.ticket-toolbar { justify-content: space-between; margin: 0 0 12px; }
.ticket-list-title { display: flex; align-items: center; gap: 9px; flex-shrink: 0; }
.ticket-list-title h3 { font-size: 17px; font-weight: 600; margin: 0; line-height: 24px; }
.ticket-count { background: var(--td-bg-color-secondarycontainer); color: var(--td-text-color-secondary); padding: 2px 7px; border-radius: 4px; font-size: 12px; font-variant-numeric: tabular-nums; }
.ticket-search { display: flex; flex: 0 1 760px; flex-wrap: wrap; gap: 6px; align-items: center; justify-content: flex-end; }
.ticket-search :deep(.t-input__wrap) { flex: 1; min-width: 180px; }
.ticket-filters { display: flex; align-items: flex-start; gap: 10px; padding: 10px; margin-bottom: 14px; background: color-mix(in srgb, var(--td-bg-color-secondarycontainer) 50%, var(--td-bg-color-container)); border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); container-type: inline-size; container-name: ticket-filters; }
.filter-heading { display: inline-flex; align-items: center; gap: 5px; height: 32px; font-size: 12px; font-weight: 500; color: var(--td-text-color-secondary); white-space: nowrap; }
.filter-fields { display: grid; flex: 1; grid-template-columns: minmax(148px, 1.35fr) repeat(3, minmax(105px, 1fr)) minmax(240px, 1.8fr) repeat(2, minmax(112px, 1fr)); gap: 8px; min-width: 0; }
.filter-field { display: flex; align-items: center; gap: 5px; min-width: 0; padding: 0 7px; height: 32px; box-sizing: border-box; border: 1px solid var(--td-component-stroke); border-radius: 5px; background: var(--td-bg-color-container); transition: border-color 150ms; }
.filter-field:focus-within { border-color: var(--td-brand-color); }
.filter-field > span { font-size: 12px; color: var(--td-text-color-secondary); white-space: nowrap; flex-shrink: 0; }
.filter-field :deep(.t-select), .filter-field :deep(.t-select__wrap), .filter-field :deep(.t-date-range-picker) { flex: 1; min-width: 0; }
.filter-field :deep(.t-date-range-picker) { width: 100%; }
.ticket-scroll { overflow: auto; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); background: var(--td-bg-color-container); container-type: inline-size; container-name: ticket-table; }
.ticket-table { width: 100%; min-width: 1080px; table-layout: fixed; border-collapse: separate; border-spacing: 0; text-align: left; font-size: var(--app-text-base); }
.col-person { width: 144px; }
.col-group { width: 100px; }
.col-product { width: 116px; }
.col-date { width: 110px; }
.col-turns { width: 60px; }
.col-transfer { width: 98px; }
.col-resolution { width: 84px; }
.ticket-table th { color: var(--td-text-color-secondary); font-size: 12px; font-weight: 600; background: color-mix(in srgb, var(--td-bg-color-secondarycontainer) 65%, var(--td-bg-color-container)); white-space: nowrap; }
.ticket-table th, .ticket-table td { padding: 10px 12px; border-bottom: 1px solid var(--td-component-stroke); vertical-align: top; }
.ticket-table th:first-child, .ticket-table td:first-child { padding-left: 16px; }
.ticket-table tbody tr:last-child td { border-bottom: 0; }
.ticket-table tbody tr:hover { background: color-mix(in srgb, var(--td-bg-color-secondarycontainer) 28%, transparent); }
.truncate { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.person-name { display: block; font-weight: 500; }
.person-department { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; overflow-wrap: anywhere; margin-top: 3px; color: var(--td-text-color-secondary); font-size: 12px; line-height: 1.45; }
.ticket-date { font-size: 13px; font-variant-numeric: tabular-nums; white-space: nowrap; }
.ticket-date span { display: block; font-size: 12px; color: var(--td-text-color-secondary); margin-top: 3px; }
.turn-count, .ticket-table th:nth-child(7) { font-variant-numeric: tabular-nums; text-align: center; }
.row-meta { display: flex; gap: 9px; align-items: center; flex-wrap: wrap; margin-top: 4px; }
.ticket-id { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; font-size: 11px; color: var(--td-text-color-secondary); overflow-wrap: anywhere; }
.match-count { font-size: 11px; font-weight: 500; color: var(--td-text-color-secondary); }
.product-tags { display: flex; flex-wrap: wrap; gap: 4px; }
.ticket-link { border: 0; padding: 0; background: transparent; font: inherit; cursor: pointer; }
.ticket-link { text-align: left; display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; color: var(--td-text-color-primary); line-height: 1.45; font-weight: 500; }
.ticket-link:hover { color: var(--td-brand-color); text-decoration: underline; }
.search-hits { display: flex; flex-direction: column; gap: 5px; margin-top: 8px; }
.search-hit { display: flex; align-items: flex-start; text-align: left; gap: 6px; width: 100%; padding: 6px 8px; border: 1px solid var(--td-component-stroke); border-radius: 5px; background: var(--td-bg-color-secondarycontainer); color: var(--td-text-color-secondary); font: inherit; font-size: 12px; cursor: pointer; transition: border-color 150ms, background-color 150ms; }
.search-hit:hover { border-color: var(--td-brand-color); background: var(--td-bg-color-container); }
.hit-kind { font-size: 11px; font-weight: 600; line-height: 18px; white-space: nowrap; color: var(--td-text-color-secondary); }
.hit-excerpt { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; flex: 1; line-height: 18px; min-width: 0; }
.search-hit :deep(.t-icon) { margin-top: 2px; flex-shrink: 0; }
.ticket-link:focus-visible, .search-hit:focus-visible, .mode-card:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: 2px; }
.muted, time, .details-meta { color: var(--td-text-color-secondary); font-size: 13px; }
.pagination { display: flex; justify-content: flex-end; margin-top: 20px; }
.ticket-heading-title { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; margin-bottom: 12px; }
.ticket-heading h3 { margin: 0; min-width: 0; font-size: 19px; overflow-wrap: anywhere; }
.ticket-number { display: inline-flex; align-items: center; gap: 5px; flex-shrink: 0; padding: 4px 7px; border: 1px solid var(--td-component-stroke); border-radius: 5px; background: var(--td-bg-color-secondarycontainer); color: var(--td-text-color-secondary); cursor: pointer; font-size: 12px; }
.ticket-number:hover, .department-summary:hover { color: var(--td-brand-color); }
.ticket-number:focus-visible, .department-summary:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: 2px; }
.details-meta { display: flex; flex-wrap: wrap; gap: 8px 16px; margin-bottom: 18px; }
.detail-department { display: inline-flex; align-items: center; gap: 4px; min-width: 0; max-width: 100%; }
.detail-department > span:first-child { flex-shrink: 0; }
.department-summary { display: inline-flex; align-items: center; gap: 4px; max-width: 100%; min-width: 0; padding: 0; border: 0; background: transparent; font: inherit; color: var(--td-text-color-secondary); cursor: pointer; }
.department-summary > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.department-summary :deep(.t-icon) { flex-shrink: 0; }
.department-paths { max-width: min(420px, 80vw); padding: 4px; }
.department-paths ul { margin: 8px 0 0; padding-left: 18px; line-height: 1.6; overflow-wrap: anywhere; }
.ticket-content { border-top: 1px solid var(--td-component-stroke); padding-top: 16px; margin-top: 18px; }
.ticket-content h4 { margin: 0 0 14px; }
.ticket-drawer-header { display: flex; align-items: center; justify-content: space-between; gap: 10px; width: 100%; padding-right: 32px; box-sizing: border-box; }
.ticket-drawer-header > span { white-space: nowrap; }
.hit-navigation { display: flex; align-items: center; gap: 6px; }
.hit-position { color: var(--td-text-color-secondary); font-size: 13px; font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.mode-picker { display: flex; flex-direction: column; gap: 8px; padding: 4px; }
.mode-picker > strong { color: var(--td-text-color-primary); font-size: 13px; font-weight: 600; }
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
.search-target .message { outline: 2px solid #dca940; outline-offset: 2px; }
.reply { margin: 14px 0 0; }
.screenshots { margin-top: 12px; align-items: flex-start; }
.screenshots > div { min-width: 0; max-width: 100%; }
.transfer-row { padding: 12px 0; border-bottom: 1px solid var(--td-component-stroke); }
.preview-image { display: block; max-width: 100%; max-height: 72vh; object-fit: contain; margin: auto; }
@container ticket-filters (max-width: 1100px) {
  .filter-fields { grid-template-columns: repeat(4, minmax(0, 1fr)); }
  .date-filter { grid-column: span 2; }
}
@container ticket-filters (max-width: 780px) {
  .filter-fields { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .date-filter { grid-column: span 2; }
}
@container ticket-filters (max-width: 380px) {
  .filter-fields { grid-template-columns: minmax(0, 1fr); }
  .date-filter { grid-column: auto; }
}
@container ticket-table (max-width: 1070px) {
  .ticket-table { min-width: 922px; }
  .col-person { width: 112px; }
  .col-group { width: 76px; }
  .col-product { width: 96px; }
  .col-date { width: 92px; }
  .col-turns { width: 54px; }
  .col-transfer { width: 86px; }
  .col-resolution { width: 82px; }
  .ticket-table th, .ticket-table td { padding: 10px 8px; }
  .ticket-table th:first-child, .ticket-table td:first-child { padding-left: 12px; }
}
@media (max-width: 720px) {
  .ticket-search { flex-basis: 100%; justify-content: flex-start; }
  .ticket-filters { flex-direction: column; gap: 4px; }
  .filter-heading { height: 22px; }
  .filter-fields { width: 100%; }
}
@media (max-width: 480px) { .ticket-heading-title { flex-wrap: wrap; } }
</style>
