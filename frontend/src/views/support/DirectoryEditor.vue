<template>
  <div class="subtitle">
    <p>{{ isGroup ? t('support.groupHint') : labels.staffHint }}</p>
    <t-button theme="default" variant="outline" @click="edit()" :disabled="saving">
      <template #icon><t-icon name="add" /></template>{{ t(isGroup ? 'support.addGroup' : 'support.addStaff') }}
    </t-button>
  </div>
  <div class="sync-panel">
    <div class="sync-heading">
      <div class="sync-title"><t-icon name="refresh" /><strong>{{ labels.sync }}</strong>
        <t-tag v-if="syncBusy" theme="primary" variant="light" size="small">{{ directory?.state === 'queued' ? labels.queued : labels.syncing }}</t-tag>
      </div>
      <t-button theme="default" variant="outline" size="small" :loading="syncBusy" :disabled="syncBusy || directory?.state === 'disabled'" @click="loadDirectory(true)">
        <template #icon><t-icon name="refresh" /></template>{{ labels.manualSync }}
      </t-button>
    </div>
    <div class="sync-summary">
      <span><strong>{{ labels.organization }}</strong> <t-tag :theme="statusTheme(directory?.organization.status)" size="small" variant="light">{{ statusLabel(directory?.organization.status) }}</t-tag>
        <span v-if="directory?.organization.synced_ms">{{ people.length }} {{ labels.people }} · {{ directory.organization.full_scope ? labels.fullScope : labels.partialScope }}</span></span>
      <span><strong>{{ labels.groupMembers }}</strong> {{ checkedGroups }} / {{ roster.groups.filter(g => g.enabled).length }} {{ labels.groupsChecked }}</span>
      <span>{{ labels.daily }}<span v-if="directory?.finished_ms"> · {{ labels.lastCheck }} {{ formatTime(directory.finished_ms) }}</span></span>
    </div>
    <p v-if="directory?.organization.status === 'permission_denied'" class="sync-note">{{ labels.organizationPermission }}</p>
    <p v-if="groupPermissionIssue" class="sync-note">{{ labels.groupPermission }}</p>
    <p v-if="groupTemplateIssue" class="sync-note">{{ labels.groupTemplate }}</p>
    <p v-if="syncError" class="sync-note">{{ syncError }}</p>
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
      <div class="detail">
        <span>{{ labels.groupMembers }}</span>
        <t-tag :theme="statusTheme(directory?.groups[row.chat_id]?.status)" size="small" variant="light">{{ statusLabel(directory?.groups[row.chat_id]?.status) }}</t-tag>
        <template v-if="directory?.groups[row.chat_id]?.synced_ms">
          <span>{{ (directory.groups[row.chat_id].member_ids ?? []).length }} {{ labels.people }} · {{ formatTime(directory.groups[row.chat_id].synced_ms) }}</span>
          <t-button theme="primary" variant="text" size="small" @click="viewGroup(row)">{{ labels.viewMembers }}</t-button>
        </template>
      </div>
      <div v-if="missingMembers(row).length" class="sync-note">{{ labels.membersMissing }} {{ missingMembers(row).map(name).join('、') }}</div>
      <div v-if="row.footer" class="detail"><span>{{ t('support.footer') }}</span>{{ row.footer }}</div>
    </template>
    <div v-else class="detail">
      <span>{{ labels.organization }}</span>
      <template v-if="personMap.has(row.staff_id)">
        <span>{{ personMap.get(row.staff_id)?.departments.join('、') || '—' }}</span>
        <span v-if="personMap.get(row.staff_id)?.title">{{ personMap.get(row.staff_id)?.title }}</span>
        <t-tag theme="success" variant="light" size="small">{{ labels.synced }}</t-tag>
      </template>
      <span v-else>{{ directory?.organization.status === 'ready' ? labels.notInScope : labels.notVerified }}</span>
    </div>
  </article>

  <t-dialog v-if="draft" :visible="true" :header="t(index >= 0 ? 'common.edit' : isGroup ? 'support.addGroup' : 'support.addStaff')"
    width="min(520px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="t('common.confirm')"
    :cancel-btn="t('common.cancel')" @close="draft = undefined" @confirm="apply">
    <div class="fields">
      <label v-if="!isGroup && index < 0">{{ labels.choosePerson }}
        <t-select :value="candidateId" :options="candidateOptions" filterable clearable :placeholder="labels.choosePlaceholder" @change="chooseCandidate" />
        <small v-if="!candidateOptions.length">{{ labels.noCandidates }}</small>
      </label>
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
          <t-button v-if="directory?.groups[draft.chat_id]?.status === 'ready'" theme="default" variant="outline" size="small" @click="verifyGroup(draft)">{{ labels.verifyFromSync }}</t-button>
        </label>
        <label>{{ t('support.footer') }}<t-input v-model="draft.footer" :maxlength="180" /></label>
      </template>
      <div class="head"><t-switch v-model="draft.enabled" />{{ t(draft.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}</div>
      <t-alert v-if="error" theme="error" :message="error" />
    </div>
  </t-dialog>

  <t-dialog v-if="memberGroup" :visible="true" :header="memberGroup.name + ' · ' + labels.groupMembers"
    width="min(620px, 94vw)" :footer="false" :close-btn="true" @close="memberGroup = undefined">
    <t-input v-model="memberSearch" clearable :placeholder="labels.memberSearch" />
    <div class="member-list">
      <div v-for="staffId in visibleMembers" :key="staffId" class="member-row">
        <div><strong>{{ personMap.get(staffId)?.name || name(staffId) }}</strong><small>{{ staffId }}</small></div>
        <t-tag v-if="roster.staff.some(s => s.staff_id === staffId)" theme="success" size="small" variant="light">{{ labels.registered }}</t-tag>
      </div>
      <p v-if="!visibleMembers.length">{{ labels.noMembers }}</p>
    </div>
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Product } from '@/api/products'
import { getDirectory, requestDirectorySync, type Roster, type Staff, type Group, type DirectorySync, type DirectorySyncStatus } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'

const props = defineProps<{ roster: Roster; products: Product[]; section: 'staff' | 'groups'; saving: boolean }>()
const emit = defineEmits<{ change: [roster: Roster] }>()
const { t, locale } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  staffHint: '从钉钉通讯录或服务群成员选择研发人员，也可手动登记员工 ID。',
  sync: '钉钉人员同步', manualSync: '立即同步', organization: '组织通讯录', groupMembers: '群成员', groupsChecked: '个群已同步', people: '人',
  daily: '每日自动校验', lastCheck: '最近检查', syncing: '同步中', queued: '等待同步', fullScope: '全部授权部门', partialScope: '部分授权范围',
  never: '未同步', ready: '已同步', permission_denied: '权限未开通', group_unsupported: '群模板或酷应用未配置', scope_unavailable: '未授权通讯录范围', unavailable: '同步失败',
  organizationPermission: '请在钉钉开放平台开通通讯录部门信息读权限和部门成员读权限。', groupPermission: '群成员读取需要 chat 相关接口管理权限。',
  groupTemplate: '当前群未关联本应用所属群模板或群聊酷应用，完成群配置后才能自动同步成员。',
  choosePerson: '从钉钉同步结果选择', choosePlaceholder: '搜索姓名、部门或员工 ID', noCandidates: '暂无可添加的同步人员，可先同步或手动填写。',
  synced: '已匹配', notInScope: '未在当前授权通讯录中', notVerified: '尚未同步核验', viewMembers: '查看群成员', membersMissing: '同步发现不在群内的研发人员',
  verifyFromSync: '采用同步结果核实群内研发', memberSearch: '搜索群成员', registered: '已登记研发', noMembers: '暂无匹配成员',
} : {
  staffHint: 'Select developers from the DingTalk directory or group membership, or enter an employee ID manually.',
  sync: 'DingTalk directory sync', manualSync: 'Sync now', organization: 'Organization directory', groupMembers: 'Group members', groupsChecked: 'groups synced', people: 'people',
  daily: 'Daily verification', lastCheck: 'Last check', syncing: 'Syncing', queued: 'Queued', fullScope: 'All authorized departments', partialScope: 'Limited authorized scope',
  never: 'Not synced', ready: 'Synced', permission_denied: 'Permission required', group_unsupported: 'Group template or app required', scope_unavailable: 'No authorized scope', unavailable: 'Sync failed',
  organizationPermission: 'Grant read access to departments and their members in the DingTalk developer console.', groupPermission: 'Group member reads require chat API permission.',
  groupTemplate: 'Link the group to this application’s group template or group app before automatic membership sync.',
  choosePerson: 'Choose from synced directory', choosePlaceholder: 'Search name, department or employee ID', noCandidates: 'No available synced employees. Sync or enter details manually.',
  synced: 'Matched', notInScope: 'Outside current directory results', notVerified: 'Not verified by sync', viewMembers: 'View members', membersMissing: 'Developers missing from group',
  verifyFromSync: 'Verify developers from synced membership', memberSearch: 'Search members', registered: 'Registered developer', noMembers: 'No matching members',
})
const isGroup = computed(() => props.section === 'groups')
const rows = computed(() => props.roster[props.section])
const name = (id: string) => props.roster.staff.find(s => s.staff_id === id)?.name ?? id
const id = (row: Staff | Group) => 'chat_id' in row ? row.chat_id : row.staff_id
const index = ref(-1)
const draft = ref<Group | Staff>()
const error = ref('')
const directory = ref<DirectorySync>()
const syncError = ref('')
const requesting = ref(false)
const candidateId = ref('')
const memberGroup = ref<Group>()
const memberSearch = ref('')
let syncRequest = 0
let poll: ReturnType<typeof setTimeout> | undefined
const syncBusy = computed(() => requesting.value || directory.value?.state === 'queued' || directory.value?.state === 'running')
const people = computed(() => directory.value?.organization.people ?? [])
const personMap = computed(() => new Map(people.value.map(p => [p.staff_id, p])))
const checkedGroups = computed(() => props.roster.groups.filter(g => g.enabled && directory.value?.groups[g.chat_id]?.synced_ms).length)
const groupPermissionIssue = computed(() => Object.values(directory.value?.groups ?? {}).some(g => g.status === 'permission_denied'))
const groupTemplateIssue = computed(() => Object.values(directory.value?.groups ?? {}).some(g => g.status === 'group_unsupported'))
const candidateOptions = computed(() => {
  const ids = new Set(people.value.map(p => p.staff_id))
  for (const group of Object.values(directory.value?.groups ?? {})) {
    for (const id of group.member_ids ?? []) ids.add(id)
  }
  return [...ids].filter(id => !props.roster.staff.some(s => s.staff_id === id)).map(id => {
    const p = personMap.value.get(id)
    const groups = props.roster.groups.filter(g => directory.value?.groups[g.chat_id]?.member_ids?.includes(id)).map(g => g.name)
    return { value: id, label: [p?.name, ...(p?.departments ?? []), ...groups, id].filter(Boolean).join(' · ') }
  })
})
const visibleMembers = computed(() => {
  const ids = directory.value?.groups[memberGroup.value?.chat_id ?? '']?.member_ids ?? []
  const query = memberSearch.value.trim().toLowerCase()
  return ids.filter(id => [id, personMap.value.get(id)?.name || name(id)].some(value => value.toLowerCase().includes(query)))
})
function statusLabel(status?: DirectorySyncStatus['status']) { return labels.value[status || 'never'] }
function statusTheme(status?: DirectorySyncStatus['status']) { return status === 'ready' ? 'success' : status && status !== 'never' ? 'warning' : 'default' }
function formatTime(ms: number) { return new Date(ms).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false }) }
function missingMembers(group: Group) {
  const state = directory.value?.groups[group.chat_id]
  return state?.synced_ms ? group.staff_ids.filter(id => !state.member_ids?.includes(id)) : []
}
function viewGroup(group: Group) { memberGroup.value = group; memberSearch.value = '' }
function chooseCandidate(value: unknown) {
  if (!draft.value || 'chat_id' in draft.value) return
  candidateId.value = typeof value === 'string' ? value : ''
  draft.value.staff_id = candidateId.value
  draft.value.name = personMap.value.get(candidateId.value)?.name || ''
}
function verifyGroup(group: Group) {
  const state = directory.value?.groups[group.chat_id]
  if (state?.status !== 'ready') return
  group.staff_ids = props.roster.staff.filter(s => state.member_ids?.includes(s.staff_id)).map(s => s.staff_id)
}
async function loadDirectory(manual = false) {
  const request = ++syncRequest
  clearTimeout(poll)
  if (manual) requesting.value = true
  syncError.value = ''
  try {
    const channel = props.roster.channel_id
    const result = await (manual ? requestDirectorySync(channel) : getDirectory(channel))
    if (request !== syncRequest) return
    directory.value = result
    if (result.state === 'queued' || result.state === 'running') poll = setTimeout(() => loadDirectory(), 2500)
  } catch (e) {
    if (request === syncRequest) syncError.value = (e as Error).message
  } finally {
    if (request === syncRequest) requesting.value = false
  }
}
watch(() => props.roster.channel_id, () => { directory.value = undefined; void loadDirectory() }, { immediate: true })
onBeforeUnmount(() => { ++syncRequest; clearTimeout(poll) })

function edit(i = -1) {
  index.value = i
  candidateId.value = ''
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
  const updated = { ...props.roster, [props.section]: next }
  if (!('chat_id' in row) && index.value < 0 && candidateId.value === row.staff_id) {
    updated.groups = props.roster.groups.map(group => {
      const synced = directory.value?.groups[group.chat_id]
      if (synced?.status !== 'ready' || !synced.member_ids?.includes(row.staff_id)) return group
      return { ...group, staff_ids: [...new Set([...group.staff_ids, row.staff_id])] }
    })
  }
  emit('change', updated)
  draft.value = undefined
}
</script>

<style lang="less" scoped>
.subtitle, .head, .detail { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.subtitle { justify-content: space-between; margin: 2px 0 14px; }
.sync-panel { margin-bottom: 16px; padding: 12px 14px; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); background: var(--td-bg-color-container); }
.sync-heading, .sync-title, .sync-summary, .sync-summary > span, .member-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.sync-heading { justify-content: space-between; }
.sync-summary { gap: 15px; margin-top: 10px; font-size: 12px; color: var(--td-text-color-secondary); }
.sync-summary strong { font-weight: 500; color: var(--td-text-color-primary); }
.sync-note { color: var(--td-warning-color); font-size: 12px; margin: 8px 0 0; }
.member-list { max-height: 440px; overflow: auto; margin-top: 12px; }
.member-row { justify-content: space-between; padding: 10px 0; border-bottom: 1px solid var(--td-component-stroke); }
.member-row small { display: block; }
p, code, small, .detail span { color: var(--td-text-color-secondary); }
article { padding: 16px 0; border-top: 1px solid var(--td-component-stroke); overflow-wrap: anywhere; }
.head :deep(.t-button) { margin-left: auto; }
.detail { margin: 10px 0 0; align-items: baseline; }
.detail span { min-width: 100px; }
.fields, label { display: grid; gap: 8px; min-width: 0; }
.fields { gap: 16px; }
</style>
