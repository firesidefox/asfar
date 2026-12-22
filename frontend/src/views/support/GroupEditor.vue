<template>
  <div class="subtitle">
    <p>{{ t('support.groupHint') }}</p>
    <t-button theme="default" variant="outline" @click="edit()" :disabled="saving">
      <template #icon><t-icon name="add" /></template>{{ t('support.addGroup') }}
    </t-button>
  </div>
  <EmptyState v-if="!roster.groups.length" icon="chat" :title="t('support.emptyGroups')" />
  <article v-for="(row, i) in roster.groups" :key="row.chat_id">
    <div class="head">
      <strong>{{ row.name }}</strong>
      <t-tag :theme="row.enabled ? 'success' : 'default'" size="small" variant="light">
        {{ t(row.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}
      </t-tag>
      <code>{{ row.chat_id }}</code>
      <t-button theme="primary" variant="text" size="small" @click="edit(i)" :disabled="saving">{{ t('common.edit') }}</t-button>
    </div>
    <div class="detail"><span>{{ t('support.defaults') }}</span>{{ row.default_products.map(p => p.toUpperCase()).join(', ') || '—' }}</div>
    <div class="detail"><span>{{ t('support.members') }}</span>{{ row.staff_ids.map(name).join(', ') || '—' }}
      <t-tag v-if="row.staff_ids.some(id => !members.get(id)?.enabled)" size="small" theme="warning" variant="light">{{ t('support.unavailable') }}</t-tag>
    </div>
    <div class="detail"><span>{{ t('support.collaborators') }}</span>{{ (row.collaborator_ids ?? []).map(name).join(', ') || '—' }}</div>
    <div v-if="row.footer" class="detail"><span>{{ t('support.footer') }}</span>{{ row.footer }}</div>
  </article>
  <t-dialog v-if="draft" :visible="true" :header="t(index >= 0 ? 'common.edit' : 'support.addGroup')"
    width="min(520px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="t('common.confirm')"
    :cancel-btn="t('common.cancel')" @close="draft = undefined" @confirm="apply">
    <div class="fields">
      <label>{{ t('support.groupName') }} *
        <t-input v-model="draft.name" :maxlength="128" />
      </label>
      <label>{{ t('support.groupID') }} *
        <t-input v-model="draft.chat_id" :disabled="index >= 0" :maxlength="128" placeholder="conversationId" />
      </label>
      <label>{{ t('support.defaults') }}
        <t-select v-model="draft.default_products" multiple filterable clearable
          :options="products.map(p => ({ value: p.id, label: p.code, disabled: !p.enabled }))" />
      </label>
      <label>{{ t('support.members') }}
        <t-select v-model="draft.staff_ids" multiple filterable clearable :options="options" :filter="filterMember"
          :scroll="{ type: 'virtual' }" :placeholder="t('support.directorySearch')" />
        <small>{{ t('support.memberHint') }}</small>
      </label>
      <label>{{ t('support.collaborators') }}
        <t-select v-model="draft.collaborator_ids" multiple filterable clearable :options="options" :filter="filterMember"
          :scroll="{ type: 'virtual' }" :placeholder="t('support.directorySearch')" />
        <small>{{ t('support.collaboratorHint') }}</small>
      </label>
      <div class="head"><t-switch v-model="draft.enabled" />{{ t(draft.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}</div>
      <t-alert v-if="error" theme="error" :message="error" />
    </div>
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Product } from '@/api/products'
import type { Roster, Group, DirectoryPerson } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'
import { directoryMembers, filterMember } from './directory'

const props = defineProps<{ roster: Roster; people: DirectoryPerson[]; products: Product[]; saving: boolean }>()
const emit = defineEmits<{ change: [roster: Roster] }>()
const { t } = useI18n()
const members = computed(() => directoryMembers(props.people, props.roster.staff))
const name = (id: string) => members.value.get(id)?.label ?? id
const index = ref(-1)
const draft = ref<Group>()
const error = ref('')
const options = computed(() => [...members.value.values()].filter(s => s.enabled || draft.value?.staff_ids.includes(s.value) || draft.value?.collaborator_ids?.includes(s.value)))

function edit(i = -1) {
  index.value = i
  error.value = ''
  draft.value = i >= 0 ? JSON.parse(JSON.stringify(props.roster.groups[i]))
    : { chat_id: '', name: '', enabled: true, default_products: [], staff_ids: [], collaborator_ids: [], footer: '' }
  if (draft.value) draft.value.collaborator_ids ??= []
}
function apply() {
  const row = draft.value
  if (!row || props.saving) return
  row.name = row.name.trim()
  row.chat_id = row.chat_id.trim()
  if (!row.name || !row.chat_id || /[\s@＠]|^all$|:\/\//i.test(row.chat_id)) {
    error.value = t('support.invalid')
    return
  }
  if (props.roster.groups.some((item, i) => i !== index.value && item.chat_id === row.chat_id)) {
    error.value = t('support.duplicate')
    return
  }
  const current = props.roster.groups[index.value]?.staff_ids ?? []
  const currentCollaborators = props.roster.groups[index.value]?.collaborator_ids ?? []
  if (row.staff_ids.some(id => !members.value.get(id)?.enabled && !current.includes(id)) ||
      (row.collaborator_ids ?? []).some(id => !members.value.get(id)?.enabled && !currentCollaborators.includes(id))) {
    error.value = t('support.unavailable')
    return
  }
  const groups = [...props.roster.groups]
  groups[index.value < 0 ? groups.length : index.value] = row
  emit('change', { ...props.roster, groups })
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
