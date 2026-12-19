<template>
  <div class="subtitle">
    <p>{{ isGroup ? t('support.groupHint') : labels.staffHint }}</p>
    <t-button v-if="isGroup" theme="default" variant="outline" @click="edit()" :disabled="saving">
      <template #icon><t-icon name="add" /></template>{{ t('support.addGroup') }}
    </t-button>
    <div v-else class="directory-actions">
      <t-button theme="default" variant="outline" @click="edit()" :disabled="saving">{{ labels.manualAdd }}</t-button>
      <t-button theme="primary" @click="openDirectory()" :disabled="saving">
        <template #icon><t-icon name="add" /></template>{{ labels.addFromDirectory }}
      </t-button>
    </div>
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
        <span v-if="directory?.organization.synced_ms">{{ people.length }} {{ labels.people }} · {{ directory.organization.full_scope ? labels.fullScope : labels.partialScope }}</span>
        <t-button v-if="!isGroup" theme="primary" variant="text" size="small" @click="openDirectory()">{{ labels.viewDirectory }}</t-button></span>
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

  <t-dialog v-if="directoryOpen" :visible="true" :header="labels.organization + ' · ' + people.length + ' ' + labels.people"
    width="min(960px, 96vw)" placement="center" :close-on-overlay-click="false" :close-btn="true" :footer="false" @close="directoryOpen = false">
    <div class="employee-picker">
      <div class="employee-toolbar">
        <t-input v-model="employeeSearch" clearable :placeholder="labels.choosePlaceholder" :aria-label="labels.choosePlaceholder">
          <template #prefix-icon><t-icon name="search" /></template>
        </t-input>
        <t-select v-model="employeeDepartment" :options="departmentOptions" filterable clearable :placeholder="labels.allDepartments" :aria-label="labels.allDepartments" />
        <t-checkbox v-model="onlyAvailable">{{ labels.onlyAvailable }}</t-checkbox>
      </div>
      <div class="employee-scroll">
        <table class="employee-table">
          <colgroup><col class="employee-check" /><col class="employee-name" /><col /><col class="employee-title" /><col class="employee-id" /><col class="employee-status" /></colgroup>
          <thead><tr>
            <th><t-checkbox :checked="allPageSelected" :indeterminate="somePageSelected" :disabled="!selectablePage.length" :aria-label="labels.selectPage" @change="togglePage" /></th>
            <th>{{ t('support.staffName') }}</th><th>{{ labels.department }}</th><th>{{ labels.jobTitle }}</th><th>{{ t('support.staffID') }}</th><th>{{ labels.registration }}</th>
          </tr></thead>
          <tbody>
            <tr v-for="person in employeePageRows" :key="person.staff_id" :class="{ 'employee-selected': employeeSelection.includes(person.staff_id) }" @click="toggleEmployee(person.staff_id)">
              <td @click.stop><t-checkbox :checked="employeeSelection.includes(person.staff_id)" :disabled="!canSelectEmployee(person.staff_id)" :aria-label="person.name || person.staff_id" @change="toggleEmployee(person.staff_id)" /></td>
              <td><strong>{{ person.name || '—' }}</strong></td>
              <td class="employee-department" :title="person.departments.join('、')">{{ person.departments.join('、') || '—' }}</td>
              <td class="employee-department" :title="person.title">{{ person.title || '—' }}</td>
              <td class="employee-code" :title="person.staff_id">{{ person.staff_id }}</td>
              <td><t-tag v-if="registeredIds.has(person.staff_id)" theme="success" variant="light" size="small">{{ labels.registered }}</t-tag><span v-else class="muted">{{ labels.notRegistered }}</span></td>
            </tr>
          </tbody>
        </table>
        <p v-if="!employeePageRows.length" class="employee-empty">{{ people.length ? labels.noMatches : labels.noCandidates }}</p>
      </div>
      <div class="employee-pagination">
        <span class="muted">{{ labels.matches(filteredEmployees.length) }}</span>
        <t-pagination v-if="filteredEmployees.length > employeePageSize" :current="employeePage" :page-size="employeePageSize" :total="filteredEmployees.length" :show-page-size="false" size="small" @current-change="employeePage = $event" />
      </div>
      <div class="employee-footer">
        <div class="employee-selection"><strong>{{ labels.selectedCount(employeeSelection.length) }}</strong>
          <t-button v-if="employeeSelection.length" theme="default" variant="text" size="small" @click="employeeSelection = []">{{ labels.clearSelection }}</t-button>
          <span class="muted">{{ labels.saveHint }}</span>
        </div>
        <div class="directory-actions"><t-button theme="default" variant="outline" @click="directoryOpen = false">{{ t('common.cancel') }}</t-button>
          <t-button theme="primary" :disabled="!employeeSelection.length || saving || isGroup" @click="addEmployees">{{ labels.addSelected }}</t-button></div>
      </div>
    </div>
  </t-dialog>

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
  staffHint: '在组织通讯录中搜索并选择研发人员，支持一次添加多人。',
  sync: '钉钉人员同步', manualSync: '立即同步', organization: '组织通讯录', groupMembers: '群成员', groupsChecked: '个群已同步', people: '人',
  daily: '每日自动校验', lastCheck: '最近检查', syncing: '同步中', queued: '等待同步', fullScope: '全部授权部门', partialScope: '部分授权范围',
  never: '未同步', ready: '已同步', permission_denied: '权限未开通', group_unsupported: '群模板或酷应用未配置', scope_unavailable: '未授权通讯录范围', unavailable: '同步失败',
  organizationPermission: '请在钉钉开放平台开通通讯录部门信息读权限和部门成员读权限。', groupPermission: '群成员读取需要 chat 相关接口管理权限。',
  groupTemplate: '当前群未关联本应用所属群模板或群聊酷应用，完成群配置后才能自动同步成员。',
  choosePerson: '从钉钉同步结果选择', choosePlaceholder: '搜索姓名、部门或员工 ID', noCandidates: '暂无可添加的同步人员，可先同步或手动填写。',
  synced: '已匹配', notInScope: '未在当前授权通讯录中', notVerified: '尚未同步核验', viewMembers: '查看群成员', membersMissing: '同步发现不在群内的研发人员',
  verifyFromSync: '采用同步结果核实群内研发', memberSearch: '搜索群成员', registered: '已登记研发', noMembers: '暂无匹配成员',
  manualAdd: '手动录入', addFromDirectory: '从通讯录添加', viewDirectory: '查看组织人员', allDepartments: '全部部门', onlyAvailable: '仅看未添加',
  selectPage: '选择本页可添加的员工', department: '部门', jobTitle: '职务', registration: '研发状态', notRegistered: '未添加', noMatches: '没有符合条件的员工',
  matches: (n: number) => `符合条件 ${n} 人`, selectedCount: (n: number) => `已选 ${n} 人`, clearSelection: '清空', saveHint: '添加后请保存配置', addSelected: '添加所选人员',
} : {
  staffHint: 'Search and select developers from your organization directory. Multiple employees can be added at once.',
  sync: 'DingTalk directory sync', manualSync: 'Sync now', organization: 'Organization directory', groupMembers: 'Group members', groupsChecked: 'groups synced', people: 'people',
  daily: 'Daily verification', lastCheck: 'Last check', syncing: 'Syncing', queued: 'Queued', fullScope: 'All authorized departments', partialScope: 'Limited authorized scope',
  never: 'Not synced', ready: 'Synced', permission_denied: 'Permission required', group_unsupported: 'Group template or app required', scope_unavailable: 'No authorized scope', unavailable: 'Sync failed',
  organizationPermission: 'Grant read access to departments and their members in the DingTalk developer console.', groupPermission: 'Group member reads require chat API permission.',
  groupTemplate: 'Link the group to this application’s group template or group app before automatic membership sync.',
  choosePerson: 'Choose from synced directory', choosePlaceholder: 'Search name, department or employee ID', noCandidates: 'No available synced employees. Sync or enter details manually.',
  synced: 'Matched', notInScope: 'Outside current directory results', notVerified: 'Not verified by sync', viewMembers: 'View members', membersMissing: 'Developers missing from group',
  verifyFromSync: 'Verify developers from synced membership', memberSearch: 'Search members', registered: 'Registered developer', noMembers: 'No matching members',
  manualAdd: 'Enter manually', addFromDirectory: 'Add from directory', viewDirectory: 'View employees', allDepartments: 'All departments', onlyAvailable: 'Not added only',
  selectPage: 'Select eligible employees on this page', department: 'Department', jobTitle: 'Job title', registration: 'Developer status', notRegistered: 'Not added', noMatches: 'No matching employees',
  matches: (n: number) => `${n} matching employees`, selectedCount: (n: number) => `${n} selected`, clearSelection: 'Clear', saveHint: 'Save the configuration after adding', addSelected: 'Add selected employees',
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
const directoryOpen = ref(false)
const employeeSearch = ref('')
const employeeDepartment = ref('')
const onlyAvailable = ref(false)
const employeePage = ref(1)
const employeePageSize = 12
const employeeSelection = ref<string[]>([])
let syncRequest = 0
let poll: ReturnType<typeof setTimeout> | undefined
const syncBusy = computed(() => requesting.value || directory.value?.state === 'queued' || directory.value?.state === 'running')
const people = computed(() => directory.value?.organization.people ?? [])
const personMap = computed(() => new Map(people.value.map(p => [p.staff_id, p])))
const registeredIds = computed(() => new Set(props.roster.staff.map(s => s.staff_id)))
const departmentOptions = computed(() => [...new Set(people.value.flatMap(p => p.departments))]
  .sort((a, b) => a.localeCompare(b, locale.value)).map(value => ({ label: value, value })))
const filteredEmployees = computed(() => {
  const query = employeeSearch.value.trim().toLowerCase()
  return people.value.filter(p => (!employeeDepartment.value || p.departments.includes(employeeDepartment.value)) &&
    (!onlyAvailable.value || !registeredIds.value.has(p.staff_id)) && [p.name, p.staff_id, p.title ?? '', ...p.departments].some(value => value.toLowerCase().includes(query)))
    .sort((a, b) => a.name.localeCompare(b.name, locale.value) || a.staff_id.localeCompare(b.staff_id))
})
const employeePageRows = computed(() => filteredEmployees.value.slice((employeePage.value - 1) * employeePageSize, employeePage.value * employeePageSize))
const selectablePage = computed(() => employeePageRows.value.filter(p => canSelectEmployee(p.staff_id)).map(p => p.staff_id))
const allPageSelected = computed(() => selectablePage.value.length > 0 && selectablePage.value.every(id => employeeSelection.value.includes(id)))
const somePageSelected = computed(() => !allPageSelected.value && selectablePage.value.some(id => employeeSelection.value.includes(id)))
watch([employeeSearch, employeeDepartment, onlyAvailable], () => { employeePage.value = 1 })
watch(filteredEmployees, rows => { employeePage.value = Math.min(employeePage.value, Math.max(1, Math.ceil(rows.length / employeePageSize))) })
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
function openDirectory() {
  directoryOpen.value = true
  employeeSearch.value = employeeDepartment.value = ''
  onlyAvailable.value = false
  employeePage.value = 1
  employeeSelection.value = []
}
function canSelectEmployee(id: string) { return Boolean(personMap.value.get(id)?.name && !registeredIds.value.has(id)) }
function toggleEmployee(id: string) {
  if (!canSelectEmployee(id)) return
  employeeSelection.value = employeeSelection.value.includes(id) ? employeeSelection.value.filter(value => value !== id) : [...employeeSelection.value, id]
}
function togglePage() {
  const page = selectablePage.value
  employeeSelection.value = allPageSelected.value ? employeeSelection.value.filter(id => !page.includes(id)) : [...new Set([...employeeSelection.value, ...page])]
}
function addVerifiedStaff(staff: Staff[]) {
  const selected = staff.filter(person => !registeredIds.value.has(person.staff_id))
  if (!selected.length) return
  const groups = props.roster.groups.map(group => {
    const synced = directory.value?.groups[group.chat_id]
    if (synced?.status !== 'ready') return group
    const confirmed = selected.filter(person => synced.member_ids?.includes(person.staff_id)).map(person => person.staff_id)
    return { ...group, staff_ids: [...new Set([...group.staff_ids, ...confirmed])] }
  })
  emit('change', { ...props.roster, staff: [...props.roster.staff, ...selected], groups })
}
function addEmployees() {
  if (props.saving || isGroup.value) return
  const selected = employeeSelection.value.filter(canSelectEmployee).map(id => ({ staff_id: id, name: personMap.value.get(id)!.name, enabled: true }))
  if (!selected.length) return
  addVerifiedStaff(selected)
  directoryOpen.value = false
}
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
  if (!('chat_id' in row) && index.value < 0 && candidateId.value === row.staff_id) addVerifiedStaff([row])
  else emit('change', updated)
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
.directory-actions, .employee-toolbar, .employee-pagination, .employee-footer, .employee-selection { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.employee-toolbar { margin-bottom: 12px; }
.employee-toolbar :deep(.t-input__wrap) { flex: 1 1 230px; min-width: 160px; }
.employee-toolbar :deep(.t-select__wrap) { flex: 0 1 250px; min-width: 140px; }
.employee-scroll { overflow: auto; max-height: min(55vh, 560px); border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); }
.employee-table { width: 100%; min-width: 740px; table-layout: fixed; border-collapse: collapse; font-size: 13px; text-align: left; }
.employee-check { width: 42px; }.employee-name { width: 110px; }.employee-title { width: 110px; }.employee-id { width: 160px; }.employee-status { width: 98px; }
.employee-table th { background: var(--td-bg-color-secondarycontainer); color: var(--td-text-color-secondary); font-weight: 500; position: sticky; top: 0; z-index: 1; }
.employee-table th, .employee-table td { padding: 10px 8px; border-bottom: 1px solid var(--td-component-stroke); }
.employee-table tbody tr:last-child td { border-bottom: 0; }
.employee-table tbody tr:hover, .employee-selected { background: var(--td-brand-color-light); cursor: pointer; }
.employee-department, .employee-code { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.employee-code { font-family: ui-monospace, monospace; font-size: 12px; color: var(--td-text-color-secondary); }
.employee-empty { text-align: center; padding: 28px 12px; }
.employee-pagination { justify-content: space-between; margin: 10px 0 16px; }
.employee-footer { padding-top: 14px; border-top: 1px solid var(--td-component-stroke); justify-content: space-between; }
.employee-selection { gap: 8px; font-size: 13px; }
.muted { color: var(--td-text-color-secondary); }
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
