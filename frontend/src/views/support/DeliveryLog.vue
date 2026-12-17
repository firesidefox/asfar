<template>
  <div class="bar">
    <div>
      <strong>{{ t('support.latest') }}</strong>
      <p>{{ t('support.channelHint') }}</p>
    </div>
    <div class="filters">
      <t-radio-group v-model="attention" variant="default-filled">
        <t-radio-button :value="false">{{ t('common.all') }}</t-radio-button>
        <t-radio-button :value="true">{{ t('support.attention') }} · {{ flagged.length }}</t-radio-button>
      </t-radio-group>
      <t-button theme="default" variant="outline" shape="square" :disabled="loading || saving"
        :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="load"><t-icon name="refresh" /></t-button>
    </div>
  </div>
  <t-alert v-if="dirty" theme="warning" :message="t('support.saveFirst')" />
  <t-loading v-if="loading" :text="t('common.loading')" />
  <t-alert v-else-if="error" theme="error" :message="error" />
  <EmptyState v-else-if="!visible.length" icon="check-circle" :title="t('common.noData')" />
  <article v-for="row in visible" v-else :key="row.id">
    <div class="entry">
      <div class="line">
        <t-tag :theme="theme(row)" variant="light" size="small">{{ caption('status', row.status) }}</t-tag>
        <span v-if="row.late_status && row.status === 'unknown'">{{ t('support.late', { result: caption('status', row.late_status) }) }}</span>
        <t-tag v-if="row.resolved_at" theme="success" variant="outline" size="small">{{ t('support.resolved') }}</t-tag>
        <strong>{{ row.product_id?.toUpperCase() }} {{ caption('kind', row.kind) }}</strong>
        <span>{{ groupName(row) }}</span>
        <time>{{ format(row.created_ms) }}</time>
      </div>
      <div class="line muted">
        <code>{{ row.event_id || row.turn_id }}</code>
        <span>{{ t('support.attempt', { n: row.attempt_no }) }}</span>
        <span v-if="row.event_id">{{ t('support.matters', { yes: row.confirmed, no: row.cancelled }) }}</span>
      </div>
      <div v-if="row.staff_ids?.length || row.date" class="muted">{{ row.date }} {{ names(row) }}</div>
      <div v-if="row.reason" class="reason">{{ caption('reason', row.reason) }}</div>
    </div>
    <div class="controls">
      <t-button v-for="action in allowed(row)" :key="action" theme="default" variant="outline"
        size="small" :disabled="dirty || saving" @click="open(row, action)">
        {{ t(`support.action.${action}`) }}
      </t-button>
    </div>
  </article>

  <t-dialog v-if="pending" :visible="true" width="min(490px, 94vw)" placement="center" :close-on-overlay-click="false"
    :header="t(`support.action.${pending.action}`)" :cancel-btn="t('common.cancel')" @close="!saving && (pending = undefined)"
    :confirm-btn="{ content: t('common.confirm'), disabled: !ready }" :confirm-loading="saving" @confirm="submit">
    <div class="form">
      <strong>{{ pending.row.product_id?.toUpperCase() }} · {{ groupName(pending.row) }}</strong>
      <code>{{ pending.row.event_id || pending.row.turn_id }}</code>
      <template v-if="pending.action === 'retry'">
        <p>{{ t('support.retryHint') }} {{ pending.row.date }} {{ names(pending.row) }}</p>
        <t-checkbox v-if="canRefreshRoster" v-model="refreshRoster">{{ t('support.refreshRoster') }}</t-checkbox>
        <p v-if="canRefreshRoster && refreshRoster">{{ t('support.refreshHint') }}</p>
      </template>
      <p v-else-if="pending.action === 'reopen'">{{ t('support.reopenHint') }}</p>
      <p v-else-if="pending.action !== 'resolve'">{{ t('support.checkHint') }}</p>
      <t-textarea v-model="reason" :placeholder="t('support.justification')" :maxlength="240" :autosize="{ minRows: 3, maxRows: 5 }" />
      <t-checkbox v-if="needsCheck" v-model="confirmed">{{ t(pending.action === 'retry' ? 'support.retryConfirm' : 'support.reopenConfirm') }}</t-checkbox>
      <t-alert v-if="actionError" theme="error" :message="actionError" />
    </div>
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { deliveryAction, listDeliveries, type Delivery, type Decision, type Roster } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'

type Action = Decision['action']
const props = defineProps<{ roster: Roster; dirty: boolean }>()
const { t, te, locale } = useI18n()
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const actionError = ref('')
const attention = ref(false)
const rows = ref<Delivery[]>([])
const flagged = computed(() => rows.value.filter(row => ['blocked', 'failed', 'unknown'].includes(row.status)))
const visible = computed(() => attention.value ? flagged.value : rows.value)
const pending = ref<{ row: Delivery; action: Action }>()
const reason = ref('')
const confirmed = ref(false)
const refreshRoster = ref(false)
const canRefreshRoster = computed(() => {
  const item = pending.value
  return item?.action === 'retry' && item.row.kind === 'escalation' && item.row.can_retry && !!item.row.staff_ids?.length
})
const needsCheck = computed(() => pending.value?.action === 'retry' || pending.value?.action === 'reopen')
const ready = computed(() => !props.dirty && !!reason.value.trim() && (!needsCheck.value || confirmed.value))
const groupName = (row: Delivery) => props.roster.groups.find(g => g.chat_id === row.chat_id)?.name ?? row.chat_id
const names = (row: Delivery) => (row.staff_ids ?? []).map(id => {
  const member = props.roster.staff.find(s => s.staff_id === id)
  return member ? `${member.name} (${id})` : id
}).join(', ')
const format = (ms: number) => new Date(ms).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false })
function caption(group: string, code: string) {
  const key = `support.${group}.${code}`
  return /^[a-z_]+$/.test(code) && te(key) ? t(key) : code
}
function theme(row: Delivery) {
  if (row.status === 'sent') return 'success'
  if (row.status === 'unknown') return 'warning'
  if (row.status === 'failed' || row.status === 'blocked') return 'danger'
  return 'default'
}
function allowed(row: Delivery): Action[] {
  if (row.status === 'unknown') {
    if (!row.can_reconcile) return []
    return row.late_status ? [row.late_status] : ['sent', 'failed']
  }
  if (row.status === 'sent') return row.can_resolve && !row.resolved_at ? ['resolve'] : []
  if (row.kind === 'registration') {
    return row.status === 'blocked' && row.can_reopen && !row.attempt_no && row.decision_revision > 0 ? ['reopen'] : []
  }
  return ['failed','blocked'].includes(row.status) && row.can_retry ? ['retry'] : []
}
async function load() {
  if (loading.value) return
  loading.value = true
  rows.value = []
  error.value = ''
  try {
    rows.value = await listDeliveries(props.roster.channel_id)
  } catch (e) {
    error.value = (e as Error)?.message || t('common.operationFailed')
  } finally {
    loading.value = false
  }
}
load()
function open(row: Delivery, action: Action) {
  if (props.dirty || saving.value || !allowed(row).includes(action)) return
  pending.value = { row, action }
  reason.value = ''
  confirmed.value = false
  refreshRoster.value = false
  actionError.value = ''
}
async function submit() {
  if (!pending.value || !ready.value || saving.value) return
  const { row, action } = pending.value
  if (!allowed(row).includes(action)) return
  saving.value = true
  try {
    await deliveryAction(row.id, {
      channel_id: props.roster.channel_id, attempt_no: row.attempt_no, action, reason: reason.value.trim(),
      ...(action === 'reopen' ? { decision_revision: row.decision_revision } : {}),
      ...(canRefreshRoster.value && refreshRoster.value ? { refresh_roster: true as const } : {}),
    })
    pending.value = undefined
    MessagePlugin.success(t('common.updateSuccess'))
    await load()
  } catch (e) {
    actionError.value = (e as Error)?.message || t('common.operationFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style lang="less" scoped>
.bar, .line, article, .controls, .filters { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.bar, article { justify-content: space-between; padding: 10px 0 16px; }
article { border-top: 1px solid var(--td-component-stroke); padding-top: 16px; }
.entry, .form { display: grid; gap: 8px; overflow-wrap: anywhere; }
.form { gap: 14px; }
.muted, time, p, code { color: var(--td-text-color-secondary); }
p { margin: 6px 0 0; }
.reason { color: var(--td-warning-color-active); }
</style>
