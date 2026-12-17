<template>
  <div class="subtitle">
    <p>{{ t(isGroup ? 'support.groupHint' : 'support.staffHint') }}</p>
    <t-button theme="default" variant="outline" @click="edit()" :disabled="saving">
      <template #icon><t-icon name="add" /></template>{{ t(isGroup ? 'support.addGroup' : 'support.addStaff') }}
    </t-button>
  </div>
  <EmptyState v-if="!rows.length" :icon="isGroup ? 'chat' : 'usergroup'" :title="t(isGroup ? 'support.emptyGroups' : 'support.emptyStaff')" />
  <article v-for="(row, index) in rows" :key="id(row)">
    <div class="head">
      <strong>{{ row.name }}</strong>
      <t-tag :theme="row.enabled ? 'success' : 'default'" size="small" variant="light">
        {{ t(row.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}
      </t-tag>
      <code>{{ id(row) }}</code>
      <t-button theme="primary" variant="text" size="small" @click="edit(index)" :disabled="saving">{{ t('common.edit') }}</t-button>
    </div>
    <template v-if="'chat_id' in row">
      <div class="detail"><span>{{ t('support.defaults') }}</span>{{ row.default_products.map(p => p.toUpperCase()).join(', ') || '—' }}</div>
      <div class="detail"><span>{{ t('support.members') }}</span>{{ row.staff_ids.map(name).join(', ') || '—' }}</div>
      <div v-if="row.footer" class="detail"><span>{{ t('support.footer') }}</span>{{ row.footer }}</div>
    </template>
  </article>

  <t-dialog v-if="draft" :visible="true" :header="t(index >= 0 ? 'common.edit' : isGroup ? 'support.addGroup' : 'support.addStaff')"
    width="min(520px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="t('common.confirm')"
    :cancel-btn="t('common.cancel')" @close="draft = undefined" @confirm="apply">
    <div class="fields">
      <label>{{ t(isGroup ? 'support.groupName' : 'support.staffName') }} *
        <t-input v-model="draft.name" :maxlength="128" />
      </label>
      <label>{{ t(isGroup ? 'support.groupID' : 'support.staffID') }} *
        <t-input v-if="'chat_id' in draft" v-model="draft.chat_id" :disabled="index >= 0" :maxlength="128" placeholder="conversationId" />
        <t-input v-else v-model="draft.staff_id" :disabled="index >= 0" :maxlength="128" placeholder="staffId" />
      </label>
      <template v-if="'chat_id' in draft">
        <label>{{ t('support.defaults') }}
          <t-select v-model="draft.default_products" multiple filterable clearable
            :options="products.map(p => ({ value: p.id, label: p.code, disabled: !p.enabled }))" />
        </label>
        <label>{{ t('support.members') }}
          <t-select v-model="draft.staff_ids" multiple filterable clearable
            :options="roster.staff.map(s => ({ value: s.staff_id, label: s.name + ' · ' + s.staff_id }))" />
          <small>{{ t('support.memberHint') }}</small>
        </label>
        <label>{{ t('support.footer') }}<t-input v-model="draft.footer" :maxlength="180" /></label>
      </template>
      <div class="head"><t-switch v-model="draft.enabled" />{{ t(draft.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}</div>
      <t-alert v-if="error" theme="error" :message="error" />
    </div>
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Product } from '@/api/products'
import type { Roster, Staff, Group } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'

const props = defineProps<{ roster: Roster; products: Product[]; section: 'staff' | 'groups'; saving: boolean }>()
const emit = defineEmits<{ change: [roster: Roster] }>()
const { t } = useI18n()
const isGroup = computed(() => props.section === 'groups')
const rows = computed(() => props.roster[props.section])
const name = (id: string) => props.roster.staff.find(s => s.staff_id === id)?.name ?? id
const id = (row: Staff | Group) => 'chat_id' in row ? row.chat_id : row.staff_id
const index = ref(-1)
const draft = ref<Group | Staff>()
const error = ref('')

function edit(i = -1) {
  index.value = i
  error.value = ''
  draft.value = i >= 0 ? JSON.parse(JSON.stringify(rows.value[i]))
    : isGroup.value ? { chat_id: '', name: '', enabled: true, default_products: [], staff_ids: [], footer: '' }
    : { staff_id: '', name: '', enabled: true }
}
function apply() {
  const row = draft.value
  if (!row || props.saving) return
  row.name = row.name.trim()
  if ('chat_id' in row) row.chat_id = row.chat_id.trim()
  else row.staff_id = row.staff_id.trim()
  if (!row.name || !id(row) || /[\s@＠]|^all$|:\/\//i.test(id(row))) {
    error.value = t('support.invalid')
    return
  }
  if (rows.value.some((item, i) => i !== index.value && id(item) === id(row))) {
    error.value = t('support.duplicate')
    return
  }
  const next = [...rows.value]
  next[index.value < 0 ? next.length : index.value] = row
  emit('change', { ...props.roster, [props.section]: next })
  draft.value = undefined
}
</script>

<style lang="less" scoped>
.subtitle, .head, .detail { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.subtitle { justify-content: space-between; margin: 2px 0 14px; }
p, code, small, .detail span { color: var(--td-text-color-secondary); }
article { padding: 16px 0; border-top: 1px solid var(--td-component-stroke); overflow-wrap: anywhere; }
.head :deep(.t-button) { margin-left: auto; }
.detail { margin: 10px 0 0; align-items: baseline; }
.detail span { min-width: 100px; }
.fields, label { display: grid; gap: 8px; min-width: 0; }
.fields { gap: 16px; }
</style>
