<template>
  <div class="schedule-calendar">
    <div class="calendar-toolbar">
      <div class="period-controls">
        <t-button theme="default" variant="outline" size="small" @click="goToday">{{ labels.today }}</t-button>
        <t-button theme="default" variant="text" shape="square" :aria-label="labels.previous" @click="movePeriod(-1)"><t-icon name="chevron-left" /></t-button>
        <t-button theme="default" variant="text" shape="square" :aria-label="labels.next" @click="movePeriod(1)"><t-icon name="chevron-right" /></t-button>
        <t-date-picker :value="focusDate" value-type="YYYY-MM-DD" format="YYYY-MM-DD" :clearable="false" allow-input :popup-props="{ placement: 'bottom-left' }" @change="jumpDate">
          <template #prefix-icon><t-icon name="calendar" /></template>
        </t-date-picker>
        <h3>{{ periodTitle }}</h3>
      </div>
      <div class="calendar-controls">
        <t-select v-model="productFilter" :options="productOptions" :placeholder="labels.allProducts" filterable clearable class="product-filter" :aria-label="labels.product" />
        <div class="view-switch" role="group" :aria-label="labels.view">
          <button type="button" :class="{ active: view === 'month' }" :aria-pressed="view === 'month'" @click="view = 'month'">{{ labels.month }}</button>
          <button type="button" :class="{ active: view === 'week' }" :aria-pressed="view === 'week'" @click="view = 'week'">{{ labels.week }}</button>
        </div>
        <t-button theme="default" variant="outline" :disabled="saving || !editableProducts.length" @click="openCopy"><template #icon><t-icon name="copy" /></template>{{ labels.copyWeek }}</t-button>
        <t-button theme="primary" :disabled="saving || !editableProducts.length || !activeMembers.length" @click="openBatch"><template #icon><t-icon name="add" /></template>{{ labels.batch }}</t-button>
      </div>
    </div>

    <div class="calendar-summary">
      <div class="coverage"><span class="summary-title">{{ labels.coverage }}</span><strong>{{ summary.assigned }}<span class="summary-total"> / {{ summary.total }}</span></strong>
        <div class="coverage-track" role="progressbar" :aria-label="labels.coverage" :aria-valuenow="summary.assigned" :aria-valuemin="0" :aria-valuemax="summary.total || 1"><i :style="{ width: `${summary.total ? summary.assigned / summary.total * 100 : 0}%` }" /></div>
      </div>
      <span class="summary-item"><i class="status-dot vacant-dot" />{{ labels.vacant }} <b>{{ summary.total - summary.assigned }}</b></span>
      <span v-if="summary.blocked" class="summary-item"><i class="status-dot warning-dot" />{{ labels.attention }} <b>{{ summary.blocked }}</b></span>
      <span class="timezone">{{ t('support.timezone') }}</span>
    </div>

    <div class="calendar-scroll" :class="`calendar-${view}`">
      <div class="calendar-grid">
        <div v-for="(name, index) in weekdays" :key="name" class="weekday" :class="{ weekend: index >= 5 }">{{ name }}</div>
        <article v-for="day in calendarDays" :key="day" class="calendar-day" :class="{ outside: !inPeriod(day), current: day === today, focused: day === focusDate, weekend: isWeekend(day) }" :data-date="day">
          <button type="button" class="day-heading" :disabled="saving || (inPeriod(day) && !editableProducts.length)" :aria-label="labels.editDate(day)" @click="selectDay(day)">
            <span class="date-number">{{ Number(day.slice(-2)) }}</span>
            <span v-if="day === today" class="today-label">{{ labels.today }}</span>
            <t-icon v-else-if="inPeriod(day) && editableProducts.length" name="add" class="day-add" />
          </button>
          <div v-if="inPeriod(day)" class="day-slots">
            <button v-for="product in visibleProducts" :key="product.id" type="button" class="duty-slot" :class="{ assigned: assigned(product.id, day).length, vacant: !assigned(product.id, day).length, blocked: blocked(product.id, day), disabled: !product.enabled }"
              :disabled="saving || !product.enabled" :title="slotTitle(product, day)" :aria-label="`${product.code} ${day} ${assigned(product.id, day).map(memberName).join('、') || labels.vacant}`" @click="openDay(day, product.id)">
              <span class="slot-product"><strong>{{ product.code }}</strong><t-icon v-if="blocked(product.id, day)" name="error-circle" :title="blocked(product.id, day)" /><span v-else-if="!product.enabled" class="slot-status">{{ t('productCenter.disabled') }}</span></span>
              <span v-if="assigned(product.id, day).length" class="slot-staff">{{ assigned(product.id, day).map(memberName).join('、') }}</span>
              <span v-else class="slot-empty"><t-icon name="add" size="13px" />{{ labels.vacant }}</span>
            </button>
          </div>
        </article>
      </div>
    </div>
    <p class="schedule-hint">{{ t('support.shiftHint') }}</p>

    <t-dialog v-if="dayEdit" :visible="true" :header="labels.editDate(dayEdit.date)" width="min(480px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="{ content: labels.apply, disabled: saving || !dayEdit.product }" :cancel-btn="t('common.cancel')" @close="dayEdit = undefined" @confirm="confirmDay">
      <div class="schedule-form">
        <label>{{ labels.product }}<t-select :value="dayEdit.product" :options="enabledProductOptions" filterable @change="changeDayProduct" /></label>
        <label>{{ labels.engineers }}<t-select v-model="dayEdit.ids" :options="options(dayEdit.product, dayEdit.date)" multiple filterable clearable :placeholder="labels.vacant" /></label>
        <t-alert v-if="blockedFor(dayEdit.ids)" theme="warning" :message="blockedFor(dayEdit.ids)" />
        <small>{{ labels.draftHint }}</small>
      </div>
    </t-dialog>

    <t-dialog v-if="batch" :visible="true" :header="labels.batch" width="min(520px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="{ content: labels.apply, disabled: saving || !batchChanges.length }" :cancel-btn="t('common.cancel')" @close="batch = undefined" @confirm="confirmBatch">
      <div class="schedule-form">
        <label>{{ labels.product }}<t-select v-model="batch.product" :options="enabledProductOptions" filterable /></label>
        <label>{{ labels.dateRange }}<t-date-range-picker v-model="batch.dates" value-type="YYYY-MM-DD" :clearable="false" allow-input /></label>
        <label>{{ labels.days }}<t-select v-model="batch.days" :options="dayOptions" /></label>
        <label>{{ labels.engineers }}<t-select v-model="batch.ids" :options="activeMembers" multiple filterable clearable :placeholder="labels.chooseEngineers" /></label>
        <t-checkbox v-model="batch.overwrite">{{ labels.overwrite }}</t-checkbox>
        <div class="operation-preview"><strong>{{ labels.applyCount(batchChanges.length) }}</strong><span>{{ labels.draftHint }}</span></div>
        <t-alert v-if="blockedFor(batch.ids)" theme="warning" :message="blockedFor(batch.ids)" />
      </div>
    </t-dialog>

    <t-dialog v-if="copy" :visible="true" :header="labels.copyWeek" width="min(520px, 94vw)" placement="center" :close-on-overlay-click="false" :confirm-btn="{ content: labels.apply, disabled: saving || !copyPlan.changes.length }" :cancel-btn="t('common.cancel')" @close="copy = undefined" @confirm="confirmCopy">
      <div class="schedule-form">
        <label>{{ labels.targetWeek }}<t-date-picker v-model="copy.date" value-type="YYYY-MM-DD" :clearable="false" allow-input /></label>
        <div class="copy-period"><div><span>{{ labels.sourceWeek }}</span><strong>{{ copySourceRange }}</strong></div><t-icon name="arrow-right" /><div><span>{{ labels.targetWeek }}</span><strong>{{ copyTargetRange }}</strong></div></div>
        <label>{{ labels.product }}<t-select v-model="copy.product" :options="copyProductOptions" :placeholder="labels.allEnabledProducts" filterable /></label>
        <t-checkbox v-model="copy.overwrite">{{ labels.overwrite }}</t-checkbox>
        <div class="operation-preview"><strong>{{ labels.applyCount(copyPlan.changes.length) }}</strong><span>{{ labels.copySkipped(copyPlan.occupied, copyPlan.unavailable) }}</span><span>{{ labels.copyHint }}</span></div>
      </div>
    </t-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Product } from '@/api/products'
import type { Roster } from '@/api/support'

const props = defineProps<{ roster: Roster; products: Product[]; saving: boolean }>()
const emit = defineEmits<{ change: [roster: Roster] }>()
const { t, locale } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  today: '今天', previous: '上一期', next: '下一期', month: '月', week: '周', view: '日历视图', product: '产品', allProducts: '全部产品', allEnabledProducts: '全部启用产品',
  batch: '批量排班', copyWeek: '复制上周', coverage: '排班覆盖', vacant: '未排班', attention: '需核查', engineers: '值班研发',
  editDate: (date: string) => `${date} 排班`, apply: '应用到草稿', draftHint: '应用后请保存配置。', dateRange: '日期范围', days: '排班日期',
  allDays: '全部日期', workdays: '周一至周五', weekends: '周六、周日', chooseEngineers: '选择研发人员', overwrite: '覆盖目标日期已有排班',
  applyCount: (count: number) => `将更新 ${count} 个产品日`, sourceWeek: '来源周', targetWeek: '目标周', copyHint: '复制来源周已排班的日期，跳过含停用人员的班次。',
  copySkipped: (occupied: number, unavailable: number) => `已有排班 ${occupied} 项 · 含停用人员 ${unavailable} 项跳过`,
} : {
  today: 'Today', previous: 'Previous period', next: 'Next period', month: 'Month', week: 'Week', view: 'Calendar view', product: 'Product', allProducts: 'All products', allEnabledProducts: 'All enabled products',
  batch: 'Batch schedule', copyWeek: 'Copy last week', coverage: 'Duty coverage', vacant: 'Unscheduled', attention: 'Needs review', engineers: 'On-call engineers',
  editDate: (date: string) => `Schedule for ${date}`, apply: 'Apply to draft', draftHint: 'Save the configuration after applying.', dateRange: 'Date range', days: 'Days',
  allDays: 'Every day', workdays: 'Monday–Friday', weekends: 'Saturday–Sunday', chooseEngineers: 'Select engineers', overwrite: 'Replace existing shifts on target dates',
  applyCount: (count: number) => `${count} product-days will be updated`, sourceWeek: 'Source week', targetWeek: 'Target week', copyHint: 'Copy scheduled dates from the source week. Shifts with disabled engineers are skipped.',
  copySkipped: (occupied: number, unavailable: number) => `${occupied} existing shifts and ${unavailable} unavailable shifts skipped`,
})

const today = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai' }).format(new Date())
const focusDate = ref(today)
const view = ref<'month' | 'week'>('month')
const productFilter = ref('')
const dateValue = (value: string) => new Date(`${value}T00:00:00Z`)
const dateString = (date: Date) => date.toISOString().slice(0, 10)
function validDate(value: unknown): value is string {
  if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
  const date = dateValue(value)
  return !Number.isNaN(date.getTime()) && dateString(date) === value
}
function addDays(value: string, days: number) {
  const date = dateValue(value)
  date.setUTCDate(date.getUTCDate() + days)
  return dateString(date)
}
const weekStart = (value: string) => addDays(value, -(dateValue(value).getUTCDay() + 6) % 7)
function monthStart(value: string, offset = 0) {
  const date = dateValue(value)
  date.setUTCDate(1)
  date.setUTCMonth(date.getUTCMonth() + offset)
  return dateString(date)
}
const weekDates = (value: string) => Array.from({ length: 7 }, (_, i) => addDays(weekStart(value), i))
function datesBetween(start: unknown, end: unknown) {
  if (!validDate(start) || !validDate(end) || start > end) return []
  const days = Math.round((dateValue(end).getTime() - dateValue(start).getTime()) / 86400000) + 1
  return Array.from({ length: days }, (_, i) => addDays(start, i))
}
const isWeekend = (day: string) => [0, 6].includes(dateValue(day).getUTCDay())
const periodDays = computed(() => view.value === 'week' ? weekDates(focusDate.value) : datesBetween(monthStart(focusDate.value), addDays(monthStart(focusDate.value, 1), -1)))
const calendarDays = computed(() => view.value === 'week' ? periodDays.value : datesBetween(weekStart(periodDays.value[0]), addDays(weekStart(periodDays.value.at(-1)!), 6)))
const inPeriod = (day: string) => view.value === 'week' || day.slice(0, 7) === focusDate.value.slice(0, 7)
const weekdays = computed(() => Array.from({ length: 7 }, (_, i) => new Intl.DateTimeFormat(locale.value, { weekday: 'short', timeZone: 'UTC' }).format(dateValue(addDays('2026-01-05', i)))))
const monthTitle = computed(() => new Intl.DateTimeFormat(locale.value, { year: 'numeric', month: 'long', timeZone: 'UTC' }).format(dateValue(focusDate.value)))
const shortDate = (day: string) => new Intl.DateTimeFormat(locale.value, { month: 'numeric', day: 'numeric', timeZone: 'UTC' }).format(dateValue(day))
const periodTitle = computed(() => view.value === 'month' ? monthTitle.value : `${shortDate(periodDays.value[0])} – ${shortDate(periodDays.value[6])}`)
function movePeriod(direction: number) { focusDate.value = view.value === 'month' ? monthStart(focusDate.value, direction) : addDays(focusDate.value, direction * 7) }
function goToday() { focusDate.value = today }
function jumpDate(value: unknown) { if (validDate(value)) focusDate.value = value }

const enabledProducts = computed(() => props.products.filter(p => p.enabled))
const visibleProducts = computed(() => productFilter.value ? props.products.filter(p => p.id === productFilter.value) : props.products)
const editableProducts = computed(() => visibleProducts.value.filter(p => p.enabled))
const productOptions = computed(() => [{ value: '', label: labels.value.allProducts }, ...props.products.map(p => ({ value: p.id, label: p.name && p.name !== p.code ? `${p.code} · ${p.name}` : p.code }))])
const enabledProductOptions = computed(() => enabledProducts.value.map(p => ({ value: p.id, label: p.name && p.name !== p.code ? `${p.code} · ${p.name}` : p.code })))
const copyProductOptions = computed(() => [{ value: '', label: labels.value.allEnabledProducts }, ...enabledProductOptions.value])
watch(() => props.products, rows => { if (productFilter.value && !rows.some(p => p.id === productFilter.value)) productFilter.value = '' })

const members = computed(() => {
  const counts = new Map<string, number>()
  for (const s of props.roster.staff) counts.set(s.name, (counts.get(s.name) ?? 0) + 1)
  return props.roster.staff.map(s => ({ value: s.staff_id, enabled: s.enabled, label: counts.get(s.name) === 1 ? s.name : `${s.name} · ${s.staff_id}` }))
})
const activeMembers = computed(() => members.value.filter(s => s.enabled))
const memberName = (id: string) => members.value.find(s => s.value === id)?.label ?? id
const slotKey = (product: string, date: string) => `${product}/${date}`
const assignments = computed(() => {
  const cells = new Map<string, string[]>()
  for (const { product_id, date, staff_id } of props.roster.shifts) {
    const key = slotKey(product_id, date)
    if (!cells.has(key)) cells.set(key, [])
    cells.get(key)!.push(staff_id)
  }
  return cells
})
function assigned(product: string, date: string) { return assignments.value.get(slotKey(product, date)) ?? [] }
function options(product: string, date: string) { return members.value.filter(s => s.enabled || assigned(product, date).includes(s.value)) }
function blockedFor(ids: string[]) {
  if (!ids.length) return ''
  if (ids.some(id => !props.roster.staff.some(s => s.enabled && s.staff_id === id))) return t('support.unavailable')
  const missing = props.roster.groups.filter(g => g.enabled && ids.some(id => !g.staff_ids.includes(id)))
  return missing.length ? t('support.missing', { groups: missing.map(g => g.name).join(', ') }) : ''
}
function blocked(product: string, date: string) { return blockedFor(assigned(product, date)) }
function slotTitle(product: Product, date: string) { return [product.name || product.code, assigned(product.id, date).map(memberName).join('、') || labels.value.vacant, blocked(product.id, date)].filter(Boolean).join(' · ') }
const summary = computed(() => {
  let assignedCount = 0, blockedCount = 0
  for (const day of periodDays.value) for (const product of editableProducts.value) {
    if (assigned(product.id, day).length) assignedCount++
    if (blocked(product.id, day)) blockedCount++
  }
  return { total: periodDays.value.length * editableProducts.value.length, assigned: assignedCount, blocked: blockedCount }
})

type SlotChange = { product: string; date: string; ids: string[] }
function different(change: SlotChange) {
  const old = assigned(change.product, change.date)
  return old.length !== change.ids.length || change.ids.some(id => !old.includes(id))
}
function applyChanges(changes: SlotChange[]) {
  if (props.saving) return
  const changed = changes.filter(different)
  if (!changed.length) return
  const keys = new Set(changed.map(s => slotKey(s.product, s.date)))
  const shifts = props.roster.shifts.filter(s => !keys.has(slotKey(s.product_id, s.date)))
  for (const change of changed) for (const id of change.ids) shifts.push({ product_id: change.product, date: change.date, staff_id: id })
  emit('change', { ...props.roster, shifts })
}
function setShift(product: string, date: string, selection: unknown) {
  if (!validDate(date) || !enabledProducts.value.some(p => p.id === product) || !Array.isArray(selection)) return
  const allowed = options(product, date).map(s => s.value)
  const unique = [...new Set(selection)]
  const ids = unique.filter((id): id is string => typeof id === 'string' && allowed.includes(id))
  if (ids.length !== unique.length) return
  applyChanges([{ product, date, ids }])
}
const dayEdit = ref<{ date: string; product: string; ids: string[] }>()
function openDay(day: string, product: string) {
  if (props.saving || !enabledProducts.value.some(p => p.id === product)) return
  focusDate.value = day
  dayEdit.value = { date: day, product, ids: [...assigned(product, day)] }
}
function selectDay(day: string) {
  if (!inPeriod(day)) { focusDate.value = day; return }
  const product = editableProducts.value[0]
  if (product) openDay(day, product.id)
}
function changeDayProduct(value: unknown) {
  if (!dayEdit.value || typeof value !== 'string') return
  dayEdit.value.product = value
  dayEdit.value.ids = [...assigned(value, dayEdit.value.date)]
}
function confirmDay() {
  if (!dayEdit.value || props.saving) return
  setShift(dayEdit.value.product, dayEdit.value.date, dayEdit.value.ids)
  dayEdit.value = undefined
}

const batch = ref<{ product: string; dates: string[]; days: string; ids: string[]; overwrite: boolean }>()
const dayOptions = computed(() => [{ value: 'all', label: labels.value.allDays }, { value: 'workdays', label: labels.value.workdays }, { value: 'weekends', label: labels.value.weekends }])
function openBatch() {
  if (props.saving || !editableProducts.value.length || !activeMembers.value.length) return
  batch.value = { product: editableProducts.value[0].id, dates: [focusDate.value, focusDate.value], days: 'all', ids: [], overwrite: false }
}
const batchChanges = computed(() => {
  const form = batch.value
  if (!form || !Array.isArray(form.dates) || !Array.isArray(form.ids) || !enabledProducts.value.some(p => p.id === form.product)) return []
  const ids = [...new Set(form.ids)].filter(id => activeMembers.value.some(s => s.value === id))
  if (!ids.length) return []
  return datesBetween(form.dates[0], form.dates[1])
    .filter(date => (form.days === 'all' || isWeekend(date) === (form.days === 'weekends')) && (form.overwrite || !assigned(form.product, date).length))
    .map(date => ({ product: form.product, date, ids })).filter(different)
})
function confirmBatch() {
  if (props.saving || !batchChanges.value.length) return
  applyChanges(batchChanges.value)
  batch.value = undefined
}

const copy = ref<{ date: string; product: string; overwrite: boolean }>()
function openCopy() {
  if (props.saving || !editableProducts.value.length) return
  copy.value = { date: focusDate.value, product: editableProducts.value.length === 1 && productFilter.value ? productFilter.value : '', overwrite: false }
}
const copyTarget = computed(() => copy.value && validDate(copy.value.date) ? weekDates(copy.value.date) : [])
const copySource = computed(() => copyTarget.value.map(date => addDays(date, -7)))
const rangeLabel = (days: string[]) => days.length ? `${days[0]} – ${days.at(-1)}` : '—'
const copySourceRange = computed(() => rangeLabel(copySource.value))
const copyTargetRange = computed(() => rangeLabel(copyTarget.value))
const copyPlan = computed(() => {
  const changes: SlotChange[] = []
  let occupied = 0, unavailable = 0
  if (copy.value) for (const product of enabledProducts.value.filter(p => !copy.value?.product || p.id === copy.value.product)) {
    for (const [index, date] of copyTarget.value.entries()) {
      const ids = assigned(product.id, copySource.value[index])
      if (!ids.length) continue
      if (ids.some(id => !activeMembers.value.some(s => s.value === id))) { unavailable++; continue }
      if (!copy.value.overwrite && assigned(product.id, date).length) { occupied++; continue }
      const change = { product: product.id, date, ids: [...ids] }
      if (different(change)) changes.push(change)
    }
  }
  return { changes, occupied, unavailable }
})
function confirmCopy() {
  if (props.saving || !copyPlan.value.changes.length) return
  applyChanges(copyPlan.value.changes)
  copy.value = undefined
}
</script>

<style lang="less" scoped>
.calendar-toolbar, .period-controls, .calendar-controls, .calendar-summary, .coverage, .summary-item { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.calendar-toolbar { justify-content: space-between; margin: 6px 0 14px; gap: 12px; }
.period-controls { gap: 3px; }
.period-controls :deep(.t-date-picker) { width: 126px; }
.period-controls h3 { margin: 0 0 0 9px; font-size: 20px; font-weight: 600; letter-spacing: -.025em; font-variant-numeric: tabular-nums; }
.calendar-controls { gap: 8px; }
.product-filter { width: 168px; }
.view-switch { display: inline-flex; background: var(--td-bg-color-secondarycontainer); border: 1px solid var(--td-component-stroke); border-radius: 6px; padding: 2px; gap: 2px; }
.view-switch button { min-width: 40px; height: 26px; border: none; background: transparent; color: var(--td-text-color-secondary); font: inherit; cursor: pointer; border-radius: 4px; }
.view-switch button.active { background: var(--td-bg-color-container); color: var(--td-brand-color); font-weight: 600; box-shadow: 0 1px 3px color-mix(in srgb, var(--td-text-color-primary) 9%, transparent); }
.calendar-summary { padding: 9px 12px; border: 1px solid var(--td-component-stroke); border-radius: 7px; margin-bottom: 12px; gap: 16px; font-size: 12px; color: var(--td-text-color-secondary); }
.coverage { gap: 8px; }
.summary-title { font-weight: 500; }
.coverage strong, .summary-item b { color: var(--td-text-color-primary); font-variant-numeric: tabular-nums; }
.summary-total { font-weight: 400; color: var(--td-text-color-secondary); }
.coverage-track { width: 76px; height: 5px; background: var(--td-bg-color-secondarycontainer); border-radius: 5px; overflow: hidden; }
.coverage-track i { display: block; height: 100%; background: var(--td-brand-color); border-radius: 5px; }
.status-dot { width: 7px; height: 7px; border-radius: 50%; }
.vacant-dot { background: var(--td-warning-color); }.warning-dot { background: var(--td-error-color); }
.timezone { margin-left: auto; }
.calendar-scroll { overflow: auto; border: 1px solid var(--td-component-stroke); border-radius: 8px; background: var(--td-component-stroke); }
.calendar-grid { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 1px; min-width: 760px; }
.weekday { padding: 10px 11px; background: var(--td-bg-color-secondarycontainer); font-weight: 500; font-size: 12px; color: var(--td-text-color-secondary); }
.weekday.weekend { color: var(--td-text-color-placeholder); }
.calendar-day { min-height: 105px; padding: 7px 8px 8px; background: var(--td-bg-color-container); min-width: 0; transition: background 120ms; }
.calendar-week .calendar-day { min-height: 180px; }
.calendar-day.weekend { background: color-mix(in srgb, var(--td-bg-color-secondarycontainer) 28%, var(--td-bg-color-container)); }
.calendar-day.outside { background: var(--td-bg-color-secondarycontainer); }
.calendar-day.current { background: color-mix(in srgb, var(--td-brand-color-light) 22%, var(--td-bg-color-container)); }
.calendar-day.focused { box-shadow: inset 0 0 0 1px var(--td-brand-color); }
.day-heading { display: flex; align-items: center; width: 100%; gap: 6px; padding: 0; margin-bottom: 6px; border: none; background: transparent; color: var(--td-text-color-primary); font: inherit; text-align: left; cursor: pointer; }
.day-heading:disabled { cursor: default; }.day-heading .date-number { font-size: 14px; line-height: 25px; text-align: center; font-weight: 600; font-variant-numeric: tabular-nums; width: 25px; border-radius: 50%; }
.current .date-number { background: var(--td-brand-color); color: white; }.outside .date-number { color: var(--td-text-color-placeholder); }
.today-label { color: var(--td-brand-color); font-size: 11px; }.day-add { margin-left: auto; color: var(--td-text-color-placeholder); opacity: 0; }.day-heading:hover .day-add, .day-heading:focus-visible .day-add { opacity: 1; }
.day-slots { display: flex; flex-direction: column; gap: 5px; }
.duty-slot { display: flex; flex-direction: column; gap: 3px; text-align: left; padding: 6px 7px; border: 1px solid transparent; border-radius: 5px; font: inherit; font-size: 12px; cursor: pointer; min-width: 0; color: var(--td-text-color-primary); }
.duty-slot.assigned { background: var(--td-brand-color-light); border-left: 3px solid var(--td-brand-color); }
.duty-slot.vacant { background: color-mix(in srgb, var(--td-warning-color) 6%, var(--td-bg-color-container)); border: 1px dashed color-mix(in srgb, var(--td-warning-color) 42%, var(--td-component-stroke)); }
.duty-slot.blocked { border-left: 3px solid var(--td-warning-color); }
.duty-slot.disabled { opacity: .55; cursor: default; }
.duty-slot:not(:disabled):hover { border-color: var(--td-brand-color); }.duty-slot:focus-visible, .day-heading:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: 1px; }
.slot-product { display: flex; align-items: center; gap: 6px; justify-content: space-between; min-width: 0; }.slot-product strong { font-size: 11px; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }.slot-product .t-icon { color: var(--td-warning-color); flex-shrink: 0; }.slot-status { font-size: 10px; white-space: nowrap; }
.slot-staff { overflow-wrap: anywhere; line-height: 1.35; }.slot-empty { color: var(--td-warning-color-active); display: flex; gap: 3px; align-items: center; }
.schedule-hint { font-size: 12px; line-height: 1.6; margin: 12px 0 0; color: var(--td-text-color-secondary); }
.schedule-form, .schedule-form label { display: grid; gap: 8px; min-width: 0; }.schedule-form { gap: 15px; }.schedule-form small { color: var(--td-text-color-secondary); }
.copy-period { display: flex; gap: 8px; align-items: center; padding: 10px; background: var(--td-bg-color-secondarycontainer); border-radius: 6px; }.copy-period > div { flex: 1; display: grid; gap: 5px; min-width: 0; }.copy-period span { color: var(--td-text-color-secondary); font-size: 12px; }.copy-period strong { font-size: 12px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.operation-preview { display: grid; gap: 5px; padding: 10px; background: var(--td-bg-color-secondarycontainer); border-radius: 6px; font-size: 12px; }.operation-preview span { color: var(--td-text-color-secondary); }
@media (max-width: 960px) { .calendar-controls { justify-content: flex-start; }.timezone { margin-left: 0; } }
</style>
