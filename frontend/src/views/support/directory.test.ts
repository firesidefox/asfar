import assert from 'node:assert/strict'
import test from 'node:test'
import { readFileSync } from 'node:fs'
import { ref } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'
import type { DirectoryPerson, Roster } from '@/api/support'
import { departmentLeaves, directoryMembers, filterMember, shortDepartment, shortID } from './directory.ts'

const people: DirectoryPerson[] = [
  { staff_id: '123456789001', name: '陈威', departments: ['研发中心 / 西安', '研发中心 / 西安 / 网关产品部', '研发中心 / 网关产品部'] },
  { staff_id: '123456789002', name: '陈威', departments: ['研发中心 / 信息部'], title: '工程师' },
  { staff_id: 'missing', name: '', departments: [] },
]

test('department summaries hide redundant ancestors while retaining distinct leaf memberships', () => {
  assert.deepEqual(departmentLeaves([
    '研发中心 / 产品技术部门 / 西安研发中心',
    '研发中心 / 产品技术部门 / 西安研发中心 / 网关产品部（西安）',
    '研发中心 / 网关产品部',
    '研发中心 / 网关产品部',
    '实施部',
  ]), ['网关产品部（西安）', '网关产品部', '实施部'])
  assert.deepEqual(departmentLeaves([]), [])
})

test('directory choices disambiguate names, filter full details and retain old names only for existing selections', () => {
  const members = directoryMembers(people, [{ staff_id: 'old', name: '旧姓名', enabled: true }])
  const first = members.get('123456789001')!
  assert.equal(first.enabled, true)
  assert.notEqual(first.label, members.get('123456789002')!.label)
  assert.equal(filterMember('研发中心', first), true)
  assert.equal(filterMember('9002', first), false)
  assert.equal(filterMember('9002', members.get('123456789002')!), true)
  assert.equal(members.get('old')?.enabled, false)
  assert.equal(members.get('old')?.label, '旧姓名')
  assert.equal(members.has('missing'), false)
  assert.equal(shortDepartment(people[0]), '网关产品部')
  assert.equal(shortID(first.value), '1234…9001')
})

test('read-only directory filters full paths and employee IDs across pages', async t => {
  const rows = people.concat(Array.from({ length: 15 }, (_, i) => ({ staff_id: String(i), name: '人员' + i, departments: ['研发中心 / 信息部'] })))
  const { vm } = fixture(t).component(new URL('./OrganizationDirectory.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ locale: ref('zh-CN'), t: (k: string) => k }) },
  }, { people: rows, busy: false })
  assert.equal(vm.filteredEmployees.length, 18)
  vm.employeeDepartment = '研发中心 / 信息部'
  await flush()
  assert.equal(vm.filteredEmployees.length, 16)
  vm.employeePage = 2
  assert.equal(vm.employeePageRows.length, 4)
  vm.employeeSearch = '9002'
  await flush()
  assert.equal(vm.employeePage, 1)
  assert.equal(vm.filteredEmployees.length, 1)
  vm.employeeSearch = '工程师'
  assert.equal(vm.filteredEmployees.length, 1)
  vm.employeeSearch = '网关'
  assert.equal(vm.filteredEmployees.length, 0)
})

test('saving a roster submits only the channel revision, verified groups and shifts', async t => {
  const put = t.mock.fn(async (_path: string, _data: unknown) => ({ success: true, data: {} }))
  const api = fixture(t).evaluate(readFileSync(new URL('../../api/support.ts', import.meta.url), 'utf8'), {
    '@/utils/request': { put },
  })
  const draft: Roster = { revision: 0, channel_id: 'one', channels: [], staff: [], groups: [], shifts: [] }
  await api.saveRoster(draft)
  assert.deepEqual(Object.keys(put.mock.calls[0].arguments[1] as object).sort(), ['channel_id', 'groups', 'revision', 'shifts'])
})
