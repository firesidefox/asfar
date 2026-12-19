import type { SelectOption } from 'tdesign-vue-next'
import type { DirectoryPerson, Staff } from '@/api/support'

export function shortID(id: string) {
  return id.length > 10 ? id.slice(0, 4) + '…' + id.slice(-4) : id
}

export function shortDepartment(person: DirectoryPerson) {
  // DingTalk may return both a parent and its child. Show the most specific path first.
  const paths = person.departments.map(path => path.split(' / '))
  return paths.reduce((best, next) => next.length > best.length ? next : best, [] as string[]).at(-1) || ''
}

export function departmentLeaves(departments: readonly string[]) {
  const paths = [...new Set(departments.map(path => path.trim()).filter(Boolean))]
  // Parent memberships are already represented by the more specific path.
  const specific = paths.filter(path => !paths.some(other => other.startsWith(path + ' / ')))
  return [...new Set(specific.map(path => path.split(' / ').at(-1) || path))]
}

export function filterMember(query: string, option: SelectOption) {
  return 'title' in option && String(option.title).toLowerCase().includes(query.trim().toLowerCase())
}

type Member = { value: string; label: string; content: string; title: string; enabled: boolean }

export function directoryMembers(people: DirectoryPerson[], saved: Staff[]) {
  const result = new Map<string, Member>()
  // Saved names keep existing assignments readable if the directory scope shrinks.
  for (const s of saved) {
    result.set(s.staff_id, { value: s.staff_id, label: s.name, content: s.name, title: s.name + ' · ' + s.staff_id, enabled: false })
  }
  const disabled = new Set(saved.filter(s => !s.enabled).map(s => s.staff_id))
  const counts = new Map<string, number>()
  for (const p of people) counts.set(p.name, (counts.get(p.name) ?? 0) + 1)
  for (const p of people) {
    const id = p.staff_id
    if (!p.name?.trim() || !id || /[\s@＠]|^all$|:\/\//i.test(id)) continue
    const duplicate = counts.get(p.name)! > 1
    const label = duplicate ? p.name + ' · ' + id : p.name
    result.set(id, {
      value: id, label, enabled: !disabled.has(id),
      content: [p.name, shortDepartment(p), duplicate ? id : shortID(id)].filter(Boolean).join(' · '),
      title: [p.name, ...p.departments, p.title, id].filter(Boolean).join(' · '),
    })
  }
  return result
}
