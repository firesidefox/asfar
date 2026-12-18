<template>
  <main class="support">
    <header style="--wails-draggable: drag">
      <h2><t-icon name="service" size="23px" />{{ t('support.title') }}</h2>
      <div class="actions">
        <t-select v-if="data?.channels.length" :value="data.channel_id" :disabled="saving" class="channel"
          :options="data.channels.map(c => ({ value: c.id, label: c.name || c.bot_identity }))"
          @change="reload(String($event))" />
        <t-button theme="default" variant="outline" shape="square" :disabled="loading || saving"
          :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="reload(data?.channel_id)">
          <t-icon name="refresh" />
        </t-button>
        <t-button v-if="data?.channel_id" :disabled="!dirty" :loading="saving" @click="submit">{{ t('support.save') }}</t-button>
      </div>
    </header>
    <div v-if="loading" class="loading"><t-loading :text="t('common.loading')" /></div>
    <EmptyState v-else-if="loadError" icon="error-circle" :title="loadError">
      <t-button variant="outline" @click="reload()">{{ t('common.retry') }}</t-button>
    </EmptyState>
    <EmptyState v-else-if="!data?.channel_id" icon="service" :title="t('support.noChannel')" :description="t('support.setup')" />
    <template v-else>
      <div class="meta">
        <code>{{ channel?.bot_identity }}</code>
        <span v-if="channel?.agent_id">{{ t('menu.agents') }} · {{ channel.agent_id }}</span>
        <AgentModel v-if="channel?.agent_id" :key="channel.agent_id" :agent-id="channel.agent_id" />
        <t-tag v-if="!channel?.enabled" theme="warning" variant="light" size="small">{{ t('support.channelOff') }}</t-tag>
        <span v-if="dirty" class="warning">{{ t('common.unsavedChanges.title') }}</span>
      </div>
      <nav>
        <button v-for="key in sections" :key="key" :class="{ selected: tab === key }" @click="tab = key">
          {{ key === 'publication' ? (locale.startsWith('zh') ? '发布与来源' : 'Publications and sources') : key === 'tickets' ? (locale.startsWith('zh') ? '售后工单' : 'Support tickets') : t(`support.${key}`) }}
          <small v-if="key === 'staff' || key === 'groups'">{{ data[key].length }}</small>
        </button>
      </nav>
      <t-alert v-if="saveError" theme="error" :message="saveError" class="alert" />
      <section class="content">
        <template v-if="tab === 'schedule'">
          <div class="bar">
            <div class="week">
              <t-button theme="default" variant="outline" shape="square" :aria-label="t('common.back')" @click="offset--">
                <t-icon name="chevron-left" />
              </t-button>
              <strong>{{ dates[0] }} – {{ dates[6] }}</strong>
              <t-button theme="default" variant="outline" shape="square" :aria-label="t('common.next')" @click="offset++">
                <t-icon name="chevron-right" />
              </t-button>
              <t-button theme="default" variant="text" @click="offset = 0">{{ t('support.currentWeek') }}</t-button>
            </div>
            <span class="muted">{{ t('support.timezone') }}</span>
          </div>
          <EmptyState v-if="!products.length" icon="layers" :title="t('productCenter.empty')">
            <router-link to="/platform/products">{{ t('productCenter.title') }}</router-link>
          </EmptyState>
          <EmptyState v-else-if="!data.staff.length" icon="usergroup" :title="t('support.emptyStaff')">
            <t-button @click="tab = 'staff'">{{ t('support.staff') }}</t-button>
          </EmptyState>
          <template v-else>
            <t-alert v-if="!data.groups.some(g => g.enabled)" theme="warning" :message="t('support.reason.inactive_group')" class="no-groups">
              <template #operation>
                <t-button theme="primary" variant="text" size="small" @click="tab = 'groups'">{{ t('support.groups') }}</t-button>
              </template>
            </t-alert>
            <div class="scroll">
              <table>
                <thead><tr>
                  <th>{{ t('productCenter.code') }}</th>
                  <th v-for="date of dates" :key="date" :class="{ today: date === today }">{{ label(date) }}</th>
                </tr></thead>
                <tbody>
                  <tr v-for="p in products" :key="p.id">
                    <th scope="row"><strong>{{ p.code }}</strong>
                      <span v-if="p.name !== p.code" class="muted">{{ p.name }}</span>
                      <span v-if="!p.enabled" class="muted">{{ t('productCenter.disabled') }}</span>
                    </th>
                    <td v-for="date of dates" :key="date" :class="{ today: date === today }">
                      <t-select :value="assigned(p.id, date)" multiple filterable clearable borderless
                        :disabled="saving || !p.enabled" :placeholder="t('support.vacant')" :options="options(p.id, date)"
                        @change="setShift(p.id, date, $event)" />
                      <small v-if="blocked(p.id, date)" class="warning">{{ blocked(p.id, date) }}</small>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <p class="muted">{{ t('support.shiftHint') }}</p>
          </template>
        </template>
        <DirectoryEditor v-else-if="tab === 'groups' || tab === 'staff'" :key="tab" :roster="data"
          :section="tab" :products="products" :saving="saving" @change="data = $event" />
        <TicketList v-else-if="tab === 'tickets'" :key="data.channel_id" :roster="data" />
        <PublicationStatus v-else-if="tab === 'publication'" :channel-id="data.channel_id" />
        <DeliveryLog v-else :roster="data" :dirty="dirty" />
      </section>
    </template>
  </main>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { useAuthStore } from '@/stores/auth'
import { listProducts, type Product } from '@/api/products'
import { getRoster, saveRoster, type Roster } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'
import DirectoryEditor from './DirectoryEditor.vue'
import DeliveryLog from './DeliveryLog.vue'
import TicketList from './TicketList.vue'
import AgentModel from './AgentModel.vue'
import PublicationStatus from './PublicationStatus.vue'

const { t, locale } = useI18n()
const auth = useAuthStore()
const sections = ['schedule', 'staff', 'groups', 'tickets', 'deliveries', 'publication'] as const
const tab = ref<typeof sections[number]>('schedule')
const loading = ref(false)
const saving = ref(false)
const loadError = ref('')
const saveError = ref('')
const products = ref<Product[]>([])
const data = ref<Roster>()
const channel = computed(() => data.value?.channels.find(c => c.id === data.value?.channel_id))
const baseline = ref('')
const dirty = computed(() => !!data.value && baseline.value !== JSON.stringify(data.value))
let generation = 0

function accept(roster: Roster) {
  baseline.value = JSON.stringify(roster)
  data.value = roster
  saveError.value = ''
}
async function load(id?: string) {
  const request = ++generation
  data.value = undefined
  products.value = []
  loadError.value = ''
  loading.value = true
  saving.value = false
  try {
    if (!auth.hasRole('admin')) throw new Error(t('support.adminOnly'))
    const [roster, rows] = await Promise.all([getRoster(id), listProducts()])
    if (request !== generation) return
    products.value = rows
    accept(roster)
  } catch (e) {
    if (request === generation) loadError.value = (e as Error)?.message || t('common.operationFailed')
  } finally {
    if (request === generation) loading.value = false
  }
}
watch([() => auth.effectiveTenantId, () => auth.hasRole('admin')], () => load(), { immediate: true })
function canLeave() {
  return !saving.value && (!dirty.value || window.confirm(t('common.unsavedChanges.body')))
}
onBeforeRouteLeave(canLeave)
function reload(id?: string) {
  if (canLeave()) load(id)
}
async function submit() {
  if (!data.value || !dirty.value || saving.value) return
  const request = generation
  saving.value = true
  try {
    const updated = await saveRoster(data.value)
    if (request !== generation) return
    accept(updated)
    MessagePlugin.success(t('common.saveSuccess'))
  } catch (e) {
    if (request === generation) saveError.value = (e as { status?: number })?.status === 409
      ? t('support.stale') : (e as Error)?.message || t('common.saveFailed')
  } finally {
    if (request === generation) saving.value = false
  }
}

const today = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai' }).format(new Date())
const offset = ref(0)
const dates = computed(() => {
  const date = new Date(today)
  const start = date.getUTCDate() - (date.getUTCDay() + 6) % 7 + 7 * offset.value
  date.setUTCDate(start)
  return Array.from({ length: 7 }, (_, i) => new Date(date.getTime() + i * 86400000).toISOString().slice(0, 10))
})
const label = (day: string) => new Intl.DateTimeFormat(locale.value, {
  month: 'numeric', day: 'numeric', weekday: 'short', timeZone: 'UTC',
}).format(new Date(day))

const members = computed(() => {
  const counts = new Map<string, number>()
  const staff = data.value?.staff ?? []
  for (const s of staff) counts.set(s.name, (counts.get(s.name) ?? 0) + 1)
  return staff.map(s => ({
    value: s.staff_id,
    enabled: s.enabled,
    label: counts.get(s.name) === 1 ? s.name : s.name + ' · ' + s.staff_id,
  }))
})
const assignments = computed(() => {
  const cells = new Map<string, string[]>()
  for (const { product_id, date, staff_id } of data.value?.shifts ?? []) {
    const key = product_id + '/' + date
    if (!cells.has(key)) cells.set(key, [])
    cells.get(key)!.push(staff_id)
  }
  return cells
})
function assigned(product: string, date: string) {
  return assignments.value.get(product + '/' + date) ?? []
}
function options(product: string, date: string) {
  const current = assigned(product, date)
  return members.value.filter(s => s.enabled || current.includes(s.value))
}
function blocked(product: string, date: string) {
  const ids = assigned(product, date)
  if (!ids.length || !data.value) return ''
  if (ids.some(id => !data.value?.staff.some(s => s.enabled && s.staff_id === id))) return t('support.unavailable')
  const missing = data.value.groups.filter(g => g.enabled && ids.some(id => !g.staff_ids.includes(id)))
  return missing.length ? t('support.missing', { groups: missing.map(g => g.name).join(', ') }) : ''
}
function setShift(product: string, date: string, selection: unknown) {
  if (!data.value || saving.value || !Array.isArray(selection)) return
  const shifts = data.value.shifts.filter(s => s.product_id !== product || s.date !== date)
  for (const id of new Set(selection)) shifts.push({ product_id: product, date, staff_id: id })
  data.value.shifts = shifts
}
</script>

<style lang="less" scoped>
@import (reference) '@/components/css/resource-card.less';
.support { .resource-list-content(); color: var(--td-text-color-primary); font-size: var(--app-text-base); }
.content { .resource-list-main(); }
header, .actions, .meta, h2, nav, .bar, .week {
  display: flex; align-items: center; flex-wrap: wrap; gap: 10px;
}
.bar { justify-content: space-between; margin: 6px 0 16px; }
.actions { margin-left: auto; --wails-draggable: no-drag; }
.channel { width: min(210px, 46vw); }
a, h2 :deep(.t-icon) { color: var(--td-brand-color); }
h2 { font-size: var(--app-text-4xl); line-height: 32px; margin: 0; font-weight: 600; }
p, .meta, .muted { color: var(--td-text-color-secondary); }
.meta { margin: 8px 0 6px; }
.warning { color: var(--td-warning-color-active); }
nav {
  overflow-x: auto; border-bottom: 1px solid var(--td-component-stroke); gap: 24px; flex-wrap: nowrap; flex-shrink: 0;
  button { background: none; border: none; color: var(--td-text-color-secondary); font: inherit; padding: 12px 0; cursor: pointer; white-space: nowrap; border-bottom: 2px solid transparent; }
  button.selected { color: var(--td-brand-color); border-color: currentColor; font-weight: 600; }
  small { margin-left: 4px; }
}
.loading { margin: auto; }
.alert { margin-top: 10px; }
.no-groups { margin-bottom: 12px; }
.scroll { overflow: auto; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); }
table { width: 100%; table-layout: fixed; border-spacing: 0; min-width: 1060px; }
td, th { padding: 10px 6px; border-right: 1px solid var(--td-component-stroke); vertical-align: top; text-align: left; }
th { padding: 14px; font-weight: 500; background: var(--td-bg-color-secondarycontainer); }
tbody th { overflow-wrap: anywhere; background: var(--td-bg-color-container); }
th:first-child { position: sticky; left: 0; z-index: 1; }
tr > :last-child { border-right: 0; }
tbody tr > * { border-top: 1px solid var(--td-component-stroke); }
td small, th span { display: block; margin: 4px 6px 0; overflow-wrap: anywhere; }
th span { margin-left: 0; font-weight: 400; }
.today { background: var(--td-brand-color-light); color: var(--td-brand-color); }
@media (max-width: 680px) { .actions { margin-left: 0; } }
</style>
