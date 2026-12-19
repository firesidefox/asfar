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
          <small v-if="key === 'directory' && directory">{{ people.length }}</small>
          <small v-if="key === 'groups'">{{ data.groups.length }}</small>
        </button>
      </nav>
      <t-alert v-if="saveError" theme="error" :message="saveError" class="alert" />
      <section class="content">
        <t-alert v-if="(tab === 'schedule' || tab === 'groups') && !people.length"
          :theme="syncBusy ? 'info' : 'warning'" :message="syncBusy ? t('common.loading') : (syncError || t('support.emptyDirectory'))" class="alert">
          <template #operation>
            <t-button theme="primary" variant="text" size="small" @click="tab = 'directory'">{{ t('support.directory') }}</t-button>
          </template>
        </t-alert>
        <template v-if="tab === 'schedule'">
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
        <OrganizationDirectory v-else-if="tab === 'directory'" :directory="directory" :people="people"
          :busy="syncBusy" :error="syncError" @sync="loadDirectory(true)" />
        <GroupEditor v-else-if="tab === 'groups'" :roster="data" :people="people"
          :products="products" :saving="saving" @change="data = $event" />
        <TicketList v-else-if="tab === 'tickets'" :key="data.channel_id" :roster="data" />
        <PublicationStatus v-else-if="tab === 'publication'" :channel-id="data.channel_id" />
        <DeliveryLog v-else :roster="data" :dirty="dirty" />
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
const sections = ['schedule', 'directory', 'groups', 'tickets', 'deliveries', 'publication'] as const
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
header, .actions, .meta, h2, nav {
  display: flex; align-items: center; flex-wrap: wrap; gap: 10px;
}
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
@media (max-width: 680px) { .actions { margin-left: 0; } }
</style>
