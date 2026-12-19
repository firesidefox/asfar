<template>
  <div class="delivery-records">
    <t-alert v-if="dirty && rows.some(row => allowed(row).length)" theme="warning" :message="t('support.saveFirst')" />
    <article v-for="row in rows" :key="row.id" class="delivery-record" :class="{ attention: needsAttention(row) }"
      :data-delivery-attention="needsAttention(row) ? row.id : undefined">
      <div class="entry">
        <div class="line">
          <t-icon v-if="needsAttention(row)" name="error-circle" class="reason" />
          <strong>{{ row.product_id?.toUpperCase() }} {{ caption('kind', row.kind) }}</strong>
          <t-tag :theme="theme(row)" variant="light" size="small">{{ caption('status', row.status) }}</t-tag>
          <t-tag v-if="row.resolved_at" theme="success" variant="outline" size="small">{{ t('support.resolved') }}</t-tag>
          <span v-if="row.attempt_no" class="muted">{{ t('support.attempt', { n: row.attempt_no }) }}</span>
        </div>
        <div v-if="row.late_status && row.status === 'unknown'" class="muted">{{ t('support.late', { result: caption('status', row.late_status) }) }}</div>
        <div v-if="row.staff_ids?.length || row.date" class="muted">{{ row.date }} {{ names(row) }}</div>
        <div v-if="row.event_id" class="muted">{{ t('support.matters', { yes: row.confirmed, no: row.cancelled }) }}</div>
        <div v-if="row.reason" class="reason">{{ caption('reason', row.reason) }}</div>
        <div v-if="row.status === 'unknown' && row.can_reconcile" class="muted">{{ t('support.checkHint') }}</div>
        <div v-else-if="['expired', 'invalid_webhook'].includes(row.reason)" class="muted">{{ t('support.deliveryExpiredHint') }}</div>
        <div v-else-if="row.reason === 'roster_unavailable' && row.can_retry" class="muted">{{ t('support.deliveryRosterHint') }}</div>
        <div v-else-if="row.reason === 'message_limit' && row.can_retry" class="muted">{{ t('support.deliveryLimitHint') }}</div>
      </div>
      <div v-if="allowed(row).length" class="controls">
        <t-button v-for="action in allowed(row)" :key="action" :theme="needsAttention(row) ? 'primary' : 'default'" variant="outline"
          size="small" :disabled="dirty || busy || saving" @click="open(row, action)">
          {{ t(`support.action.${action}`) }}
        </t-button>
      </div>
    </article>
  </div>

  <t-dialog v-if="pending" :visible="true" width="min(490px, 94vw)" placement="center" :close-on-overlay-click="false"
    :header="t(`support.action.${pending.action}`)" :cancel-btn="t('common.cancel')" @close="!saving && (pending = undefined)"
    :confirm-btn="{ content: t('common.confirm'), disabled: !ready }" :confirm-loading="saving" @confirm="submit">
    <div class="form">
      <strong>{{ pending.row.product_id ? pending.row.product_id.toUpperCase() + ' · ' : '' }}{{ groupName(pending.row) }}</strong>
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
import { deliveryAction, type Delivery, type Decision, type DirectoryPerson, type Roster } from '@/api/support'

type Action = Decision['action']
const props = defineProps<{ roster: Roster; rows: Delivery[]; dirty?: boolean; busy?: boolean; people?: DirectoryPerson[] }>()
const emit = defineEmits<{ changed: [] }>()
const { t, te } = useI18n()
const saving = ref(false)
const actionError = ref('')
const pending = ref<{ row: Delivery; action: Action }>()
const reason = ref('')
const confirmed = ref(false)
const refreshRoster = ref(false)
const canRefreshRoster = computed(() => {
  const item = pending.value
  return item?.action === 'retry' && item.row.kind === 'escalation' && item.row.can_retry && !!item.row.staff_ids?.length
})
const needsCheck = computed(() => pending.value?.action === 'retry' || pending.value?.action === 'reopen')
const ready = computed(() => !props.dirty && !props.busy && !!reason.value.trim() && (!needsCheck.value || confirmed.value))
const groupName = (row: Delivery) => props.roster.groups.find(g => g.chat_id === row.chat_id)?.name ?? row.chat_id
const names = (row: Delivery) => (row.staff_ids ?? []).map(id => {
  const member = props.people?.find(s => s.staff_id === id) ?? props.roster.staff.find(s => s.staff_id === id)
  return member?.name || id
}).join(', ')
const needsAttention = (row: Delivery) => ['blocked', 'failed', 'unknown'].includes(row.status)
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
function open(row: Delivery, action: Action) {
  if (props.dirty || props.busy || saving.value || !allowed(row).includes(action)) return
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
    emit('changed')
  } catch (e) {
    actionError.value = (e as Error)?.message || t('common.operationFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style lang="less" scoped>
.delivery-records { display: grid; gap: 8px; margin: 5px 0 3px; }
.line, .controls { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.delivery-record { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 10px; padding: 10px 12px; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); }
.delivery-record.attention { border-color: var(--td-warning-color); background: var(--td-warning-color-light); }
.entry, .form { display: grid; gap: 5px; overflow-wrap: anywhere; min-width: 0; }
.entry { flex: 1; }
.entry strong { font-weight: 600; }
.form { gap: 14px; }
.muted, p, code { color: var(--td-text-color-secondary); }
p { margin: 6px 0 0; }
.reason { color: var(--td-warning-color-active); }
</style>
