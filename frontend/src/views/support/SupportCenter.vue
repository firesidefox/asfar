<template>
  <main class="support">
    <header class="page-header" style="--wails-draggable: drag">
      <h2><t-icon name="service" size="23px" />{{ t('support.title') }}</h2>
      <div class="actions">
        <t-tag v-if="channel && !channel.enabled" theme="warning" variant="light" size="small">{{ t('support.channelOff') }}</t-tag>
        <t-select v-if="data?.channels.length" :value="data.channel_id" :disabled="saving" class="channel"
          :options="data.channels.map(c => ({ value: c.id, label: c.name || c.bot_identity }))"
          @change="reload(String($event))" />
        <t-button theme="default" variant="outline" shape="square" :disabled="loading || saving"
          :title="t('common.refresh')" :aria-label="t('common.refresh')" @click="reload(data?.channel_id)">
          <t-icon name="refresh" />
        </t-button>
        <span v-if="dirty" class="warning" role="status">{{ t('common.unsavedChanges.title') }}</span>
        <t-button v-if="data?.channel_id && (dirty || tab === 'schedule' || tab === 'groups')"
          :disabled="!dirty" :loading="saving" @click="submit">{{ t('support.save') }}</t-button>
      </div>
    </header>
    <div v-if="loading" class="loading"><t-loading :text="t('common.loading')" /></div>
    <EmptyState v-else-if="loadError" icon="error-circle" :title="loadError">
      <t-button variant="outline" @click="reload()">{{ t('common.retry') }}</t-button>
    </EmptyState>
    <EmptyState v-else-if="!data?.channel_id" icon="service" :title="t('support.noChannel')" :description="t('support.setup')" />
    <template v-else>
      <nav class="main-nav" :aria-label="t('support.title')">
        <button v-for="section in sections" :key="section.key" type="button"
          :class="{ selected: activeSection === section.key }" :aria-current="activeSection === section.key ? 'page' : undefined"
          @click="openSection(section.key)">
          <t-icon :name="section.icon" size="17px" />{{ t(`support.${section.key}`) }}
        </button>
      </nav>
      <t-alert v-if="saveError" theme="error" :message="saveError" class="alert" />
      <section ref="content" class="content">
        <template v-if="activeSection === 'tickets'">
          <div v-show="tab === 'tickets'">
            <TicketList :key="data.channel_id" :roster="data" :active="tab === 'tickets'">
              <template #actions>
                <t-button theme="default" variant="outline" @click="tab = 'deliveries'">
                  <template #icon><t-icon name="history" /></template>{{ t('support.deliveries') }}
                </t-button>
              </template>
            </TicketList>
          </div>
          <template v-if="tab === 'deliveries'">
            <div class="delivery-heading">
              <t-button theme="default" variant="text" @click="tab = 'tickets'">
                <template #icon><t-icon name="chevron-left" /></template>{{ t('support.backToTickets') }}
              </t-button>
              <h3>{{ t('support.deliveries') }}</h3>
            </div>
            <DeliveryLog :roster="data" :dirty="dirty" />
          </template>
        </template>
        <template v-else-if="tab === 'schedule'">
          <t-alert v-if="!people.length"
            :theme="syncBusy ? 'info' : 'warning'" :message="syncBusy ? t('common.loading') : (syncError || t('support.emptyDirectory'))" class="section-alert">
            <template #operation>
              <t-button theme="primary" variant="text" size="small" @click="tab = 'directory'">{{ t('support.directory') }}</t-button>
            </template>
          </t-alert>
          <EmptyState v-if="!products.length" icon="layers" :title="t('productCenter.empty')">
            <router-link to="/platform/products">{{ t('productCenter.title') }}</router-link>
          </EmptyState>
          <template v-else>
            <t-alert v-if="!data.groups.some(g => g.enabled)" theme="warning" :message="t('support.reason.inactive_group')" class="no-groups">
              <template #operation>
                <t-button theme="primary" variant="text" size="small" @click="tab = 'groups'">{{ t('support.groups') }}</t-button>
              </template>
            </t-alert>
            <ScheduleCalendar :key="data.channel_id" :people="people" :roster="data" :products="products" :saving="saving" @change="data = $event" />
          </template>
        </template>
        <div v-else class="settings-layout">
          <nav class="settings-nav" :aria-label="t('support.settings')">
            <button v-for="section in settingsSections" :key="section.key" type="button"
              :class="{ selected: tab === section.key }" :aria-current="tab === section.key ? 'page' : undefined" @click="tab = section.key">
              <t-icon :name="section.icon" size="17px" />
              <span>{{ t(`support.${section.key}`) }}</span>
              <small v-if="section.key === 'groups'">{{ data.groups.length }}</small>
              <small v-else-if="section.key === 'directory' && directory">{{ people.length }}</small>
            </button>
          </nav>
          <section class="settings-panel">
            <h3>{{ t(`support.${tab}`) }}</h3>
            <template v-if="tab === 'groups'">
              <t-alert v-if="!people.length"
                :theme="syncBusy ? 'info' : 'warning'" :message="syncBusy ? t('common.loading') : (syncError || t('support.emptyDirectory'))" class="section-alert">
                <template #operation>
                  <t-button theme="primary" variant="text" size="small" @click="tab = 'directory'">{{ t('support.directory') }}</t-button>
                </template>
              </t-alert>
              <GroupEditor :roster="data" :people="people" :products="products" :saving="saving" @change="data = $event" />
            </template>
            <OrganizationDirectory v-else-if="tab === 'directory'" :directory="directory" :people="people"
              :busy="syncBusy" :error="syncError" @sync="loadDirectory(true)" />
            <template v-else-if="tab === 'publication'">
              <div class="meta">
                <code>{{ channel?.bot_identity }}</code>
                <span v-if="channel?.agent_id">{{ t('menu.agents') }} · {{ channel.agent_id }}</span>
                <AgentModel v-if="channel?.agent_id" :key="channel.agent_id" :agent-id="channel.agent_id" />
              </div>
              <PublicationStatus :channel-id="data.channel_id" />
            </template>
          </section>
        </div>
      </section>
    </template>
  </main>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { useAuthStore } from '@/stores/auth'
import { listProducts, type Product } from '@/api/products'
import { getDirectory, requestDirectorySync, getRoster, saveRoster, type DirectorySync, type Roster } from '@/api/support'
import EmptyState from '@/components/EmptyState.vue'
import OrganizationDirectory from './OrganizationDirectory.vue'
import GroupEditor from './GroupEditor.vue'
import ScheduleCalendar from './ScheduleCalendar.vue'
import DeliveryLog from './DeliveryLog.vue'
import TicketList from './TicketList.vue'
import AgentModel from './AgentModel.vue'
import PublicationStatus from './PublicationStatus.vue'

const { t, locale } = useI18n()
const auth = useAuthStore()
const sections = [
  { key: 'tickets', icon: 'file' },
  { key: 'schedule', icon: 'calendar' },
  { key: 'settings', icon: 'setting' },
] as const
const settingsSections = [
  { key: 'groups', icon: 'chat' },
  { key: 'directory', icon: 'usergroup' },
  { key: 'publication', icon: 'service' },
] as const
type Section = typeof sections[number]['key']
type SettingsSection = typeof settingsSections[number]['key']
const tab = ref<'tickets' | 'deliveries' | 'schedule' | SettingsSection>('tickets')
const activeSection = computed<Section>(() => {
  if (tab.value === 'tickets' || tab.value === 'deliveries') return 'tickets'
  return tab.value === 'schedule' ? 'schedule' : 'settings'
})
function openSection(section: Section) {
  tab.value = section === 'settings' ? 'groups' : section
}
const content = ref<HTMLElement>()
watch(tab, () => { if (content.value) content.value.scrollTop = 0 }, { flush: 'post' })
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

// Keep the shared directory outside the editable roster. Refreshes must never dirty a draft.
const directory = shallowRef<DirectorySync>()
const people = computed(() => {
  const collator = new Intl.Collator(locale.value)
  return [...(directory.value?.organization.people ?? [])].sort((a, b) =>
    collator.compare(a.name, b.name) || a.staff_id.localeCompare(b.staff_id))
})
const syncError = ref('')
const requesting = ref(false)
const syncBusy = computed(() => requesting.value || (!syncError.value && (directory.value?.state === 'queued' || directory.value?.state === 'running')))
let poll: ReturnType<typeof setTimeout> | undefined

async function loadDirectory(manual = false) {
  const id = data.value?.channel_id
  if (!id || requesting.value) return
  const request = generation
  clearTimeout(poll)
  requesting.value = true
  syncError.value = ''
  try {
    const result = await (manual ? requestDirectorySync(id) : getDirectory(id))
    if (request !== generation) return
    directory.value = result
    if (result.state === 'queued' || result.state === 'running') poll = setTimeout(() => loadDirectory(), 2500)
  } catch (e) {
    if (request === generation) syncError.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (request === generation) requesting.value = false
  }
}
onBeforeUnmount(() => { ++generation; clearTimeout(poll) })

function accept(roster: Roster) {
  baseline.value = JSON.stringify(roster)
  data.value = roster
  saveError.value = ''
}
async function load(id?: string) {
  const request = ++generation
  clearTimeout(poll)
  requesting.value = false
  directory.value = undefined
  syncError.value = ''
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
    void loadDirectory()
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

</script>

<style lang="less" scoped>
@import (reference) '@/components/css/resource-card.less';
.support { .resource-list-content(); color: var(--td-text-color-primary); font-size: var(--app-text-base); }
.content { .resource-list-main(); }
.page-header, .actions, .meta, h2 {
  display: flex; align-items: center; flex-wrap: wrap; gap: 10px;
}
.page-header { flex-shrink: 0; margin-bottom: 12px; }
.actions { margin-left: auto; --wails-draggable: no-drag; }
.channel { width: min(210px, 46vw); }
a, h2 :deep(.t-icon) { color: var(--td-brand-color); }
h2 { font-size: var(--app-text-4xl); line-height: 32px; margin: 0; font-weight: 600; }
p, .meta, .muted { color: var(--td-text-color-secondary); }
.meta { margin-bottom: 18px; padding: 12px 14px; background: var(--td-bg-color-secondarycontainer); border-radius: var(--app-radius-md); overflow-wrap: anywhere; }
.warning { color: var(--td-warning-color-active); }
.main-nav, .settings-nav {
  display: flex; align-items: center;
  button {
    display: flex; align-items: center; gap: 8px; background: none; border: 0; color: var(--td-text-color-secondary);
    font: inherit; cursor: pointer; white-space: nowrap; text-align: left; transition: color 150ms, background-color 150ms;
    &:hover { color: var(--td-text-color-primary); background: var(--td-bg-color-secondarycontainer); }
    &:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: -2px; }
    &.selected { color: var(--td-brand-color); font-weight: 600; }
  }
}
.main-nav { overflow-x: auto; flex-shrink: 0; border-bottom: 1px solid var(--td-component-stroke); gap: 20px;
  button { padding: 12px 10px; border-bottom: 2px solid transparent; border-radius: 5px 5px 0 0; }
  button.selected { border-bottom-color: var(--td-brand-color); }
}
.delivery-heading { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; margin-bottom: 6px; }
.delivery-heading h3, .settings-panel h3 { font-size: var(--app-text-xl); font-weight: 600; margin: 0; }
.settings-layout { display: grid; grid-template-columns: 204px minmax(0, 1fr); align-items: start; gap: 24px; padding: 4px 0; }
.settings-nav { flex-direction: column; align-items: stretch; gap: 4px; padding: 4px 12px 4px 0; border-right: 1px solid var(--td-component-stroke);
  button { padding: 11px 10px; border-radius: var(--app-radius-md); white-space: normal; }
  :deep(.t-icon) { flex-shrink: 0; }
  button.selected { background: var(--td-brand-color-light); }
  small { margin-left: auto; font-size: var(--app-text-sm); color: var(--td-text-color-secondary); font-variant-numeric: tabular-nums; }
}
.settings-panel { min-width: 0; }
.settings-panel > h3 { margin: 9px 0 16px; }
.loading { margin: auto; }
.alert { margin-top: 10px; }
.section-alert, .no-groups { margin-bottom: 12px; }
@media (max-width: 780px) {
  .settings-layout { grid-template-columns: minmax(0, 1fr); gap: 12px; }
  .settings-nav { flex-direction: row; overflow-x: auto; border-right: 0; padding-right: 0; button { white-space: nowrap; } }
  .main-nav { gap: 8px; }
}
@media (max-width: 680px) { .actions { margin-left: 0; } }
</style>
