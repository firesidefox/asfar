<template>
  <div class="sync">
    <div class="summary">
      <t-icon name="refresh" />
      <strong>{{ labels.sync }}</strong>
      <t-tag :theme="busy ? 'primary' : status === 'ready' ? 'success' : status === 'never' ? 'default' : 'warning'" size="small" variant="light">
        {{ busy ? directory?.state === 'queued' ? labels.queued : labels.syncing : labels[status] }}
      </t-tag>
      <span v-if="directory?.organization.synced_ms">
        {{ directory.organization.full_scope ? labels.fullScope : labels.partialScope }} ·
        {{ labels.lastSync }} {{ formatTime(directory.organization.synced_ms) }}
      </span>
      <span v-if="directory?.state !== 'disabled'">{{ labels.daily }}</span>
    </div>
    <t-button theme="default" variant="outline" :loading="busy" :disabled="busy || directory?.state === 'disabled'" @click="emit('sync')">
      {{ labels.manualSync }}
    </t-button>
  </div>
  <t-alert v-if="error || status === 'permission_denied'" theme="warning" :message="error || labels.organizationPermission" />
  <div class="employee-toolbar">
    <t-input v-model="employeeSearch" clearable :placeholder="t('support.directorySearch')" :aria-label="t('support.directorySearch')">
      <template #prefix-icon><t-icon name="search" /></template>
    </t-input>
    <t-select v-model="employeeDepartment" :options="departmentOptions" filterable clearable :placeholder="labels.allDepartments" :aria-label="labels.allDepartments" />
  </div>
  <div class="employee-scroll">
    <table class="employee-table">
      <colgroup><col class="employee-name" /><col /><col class="employee-title" /><col class="employee-id" /></colgroup>
      <thead><tr>
        <th>{{ t('support.staffName') }}</th><th>{{ labels.department }}</th><th>{{ labels.jobTitle }}</th><th>{{ t('support.staffID') }}</th>
      </tr></thead>
      <tbody v-for="person in employeePageRows" :key="person.staff_id">
        <tr>
          <td>
            <button type="button" :aria-expanded="expanded === person.staff_id" @click="expanded = expanded === person.staff_id ? '' : person.staff_id">
              <t-icon :name="expanded === person.staff_id ? 'chevron-down' : 'chevron-right'" />{{ person.name || '—' }}
            </button>
          </td>
          <td :title="person.departments.join('、')">{{ shortDepartment(person) || '—' }}
            <small v-if="person.departments.length > 1">+{{ person.departments.length - 1 }}</small>
          </td>
          <td>{{ person.title || '—' }}</td>
          <td class="employee-code" :title="person.staff_id">{{ shortID(person.staff_id) }}</td>
        </tr>
        <tr v-if="expanded === person.staff_id" class="details"><td colspan="4">
          <div v-for="path in person.departments" :key="path">{{ path }}</div>
          <div>{{ t('support.staffID') }} · <code>{{ person.staff_id }}</code></div>
        </td></tr>
      </tbody>
    </table>
    <p v-if="!employeePageRows.length" class="employee-empty">
      {{ people.length ? labels.noMatches : busy ? labels.syncing : t('support.emptyDirectory') }}
    </p>
  </div>
  <div class="employee-pagination">
    <span>{{ labels.matches(filteredEmployees.length) }}</span>
    <t-pagination v-if="filteredEmployees.length > employeePageSize" :current="employeePage" :page-size="employeePageSize"
      :total="filteredEmployees.length" :show-page-size="false" size="small" @current-change="employeePage = $event" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DirectoryPerson, DirectorySync } from '@/api/support'
import { shortDepartment, shortID } from './directory'

const props = defineProps<{ directory?: DirectorySync; people: DirectoryPerson[]; busy: boolean; error?: string }>()
const emit = defineEmits<{ sync: [] }>()
const { t, locale } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  sync: '钉钉通讯录', manualSync: '立即同步', daily: '每日自动同步', lastSync: '上次成功同步', syncing: '同步中', queued: '等待同步',
  fullScope: '全部授权部门', partialScope: '部分授权范围', never: '未同步', ready: '已同步', permission_denied: '权限未开通',
  scope_unavailable: '未授权通讯录范围', unavailable: '同步失败',
  organizationPermission: '请在钉钉开放平台开通通讯录部门信息读权限和部门成员读权限。',
  allDepartments: '全部部门', department: '所属部门', jobTitle: '职务', noMatches: '没有符合条件的员工',
  matches: (n: number) => `共 ${n} 人`,
} : {
  sync: 'DingTalk directory', manualSync: 'Sync now', daily: 'Daily sync', lastSync: 'Last successful sync', syncing: 'Syncing', queued: 'Queued',
  fullScope: 'All authorized departments', partialScope: 'Limited authorized scope', never: 'Not synced', ready: 'Synced',
  permission_denied: 'Permission required', scope_unavailable: 'No authorized scope', unavailable: 'Sync failed',
  organizationPermission: 'Grant read access to departments and their members in the DingTalk developer console.',
  allDepartments: 'All departments', department: 'Department', jobTitle: 'Job title', noMatches: 'No matching employees',
  matches: (n: number) => `${n} employees`,
})
const status = computed(() => props.directory?.organization.status ?? 'never')
const formatTime = (ms: number) => new Date(ms).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false })
const employeeSearch = ref('')
const employeeDepartment = ref('')
const employeePage = ref(1)
const employeePageSize = 12
const expanded = ref('')
const departmentOptions = computed(() => [...new Set(props.people.flatMap(p => p.departments))]
  .sort((a, b) => a.localeCompare(b, locale.value)).map(value => ({ label: value, value })))
const filteredEmployees = computed(() => {
  const query = employeeSearch.value.trim().toLowerCase()
  return props.people.filter(p => (!employeeDepartment.value || p.departments.includes(employeeDepartment.value)) &&
    [p.name, p.staff_id, p.title ?? '', ...p.departments].some(value => value.toLowerCase().includes(query)))
})
const employeePageRows = computed(() => filteredEmployees.value.slice((employeePage.value - 1) * employeePageSize, employeePage.value * employeePageSize))
watch([employeeSearch, employeeDepartment], () => { employeePage.value = 1 })
watch(filteredEmployees, rows => { employeePage.value = Math.min(employeePage.value, Math.max(1, Math.ceil(rows.length / employeePageSize))) })
</script>

<style lang="less" scoped>
.sync, .summary, .employee-toolbar, .employee-pagination { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.sync, .employee-pagination { justify-content: space-between; margin: 4px 0 14px; }
.summary { font-size: 12px; color: var(--td-text-color-secondary); }
.summary strong { font-size: 14px; color: var(--td-text-color-primary); }
.employee-toolbar { margin: 14px 0 12px; }
.employee-toolbar :deep(.t-input__wrap) { flex: 0 1 340px; min-width: 160px; }
.employee-toolbar :deep(.t-select__wrap) { flex: 0 1 280px; min-width: 140px; }
.employee-scroll { overflow: auto; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); }
.employee-table { width: 100%; min-width: 620px; table-layout: fixed; border-collapse: collapse; font-size: 14px; text-align: left; }
.employee-name { width: 22%; }.employee-title { width: 20%; }.employee-id { width: 24%; }
th { background: var(--td-bg-color-secondarycontainer); color: var(--td-text-color-secondary); font-weight: 500; }
th, td { padding: 10px 14px; overflow-wrap: anywhere; }
tbody + tbody, tbody:first-of-type { border-top: 1px solid var(--td-component-stroke); }
tbody:hover, .details { background: var(--td-bg-color-secondarycontainer); }
button { background: none; border: none; font: inherit; font-weight: 500; display: flex; align-items: center; gap: 6px; padding: 0; color: inherit; cursor: pointer; text-align: left; }
button:hover { color: var(--td-brand-color); }
small { margin-left: 4px; }
.employee-code, code { font: 13px ui-monospace, monospace; }
.details, small, .employee-code, .employee-pagination, .employee-empty { color: var(--td-text-color-secondary); }
.details { font-size: 13px; line-height: 1.8; }
.employee-empty { text-align: center; padding: 28px 12px; }
.employee-pagination { margin-top: 12px; font-size: 13px; }
</style>
