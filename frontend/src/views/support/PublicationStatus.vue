<template>
  <t-loading v-if="loading" :text="t('common.loading')" />
  <t-alert v-else-if="!data" theme="error" :message="t('common.operationFailed')" />
  <section v-else class="publication">
    <header>
      <h3>{{ copy.config }}</h3>
      <t-tag :theme="data.enabled ? 'success' : 'warning'" variant="light" size="small">
        {{ data.enabled ? copy.enabled : t('support.channelOff') }}
      </t-tag>
      <span>{{ copy.mode }}</span>
    </header>
    <p>{{ copy.note }}</p>

    <article>
      <header>
        <h3>{{ copy.syncTitle }}</h3>
        <t-tag v-if="gitSync?.state === 'ready'" theme="success" variant="light" size="small">{{ syncMessage }}</t-tag>
      </header>
      <p v-if="gitSync?.state === 'unbound' || gitSync?.state === 'unknown'">{{ syncMessage }}</p>
      <t-alert v-else-if="gitSync?.state !== 'ready'" :theme="gitSync?.state === 'started' ? 'info' : 'warning'" :message="syncMessage" />
      <template v-if="gitSync && ['ready', 'failed', 'started'].includes(gitSync.state)">
        <dl>
          <div><dt>{{ copy.attempted }}</dt><dd>{{ date(gitSync.attempted_at) }}</dd></div>
          <div><dt>{{ copy.lastPublished }}</dt><dd>{{ date(gitSync.last_success_at) }}</dd></div>
          <div><dt>{{ copy.commit }}</dt><dd><code>{{ gitSync.last_success_commit || '—' }}</code></dd></div>
        </dl>
        <p>{{ copy.syncNote }}</p>
      </template>
    </article>

    <article>
      <header>
        <h3>{{ copy.published }}</h3>
        <code v-if="publication">{{ publication.version }}</code>
      </header>
      <t-alert v-if="!publication" theme="warning" :message="copy.missing" />
      <template v-else>
        <dl>
          <div><dt>{{ copy.group }}</dt><dd>{{ publication.group }}</dd></div>
          <div><dt>{{ copy.documents }}</dt><dd>{{ publication.git.published_documents }}</dd></div>
          <div><dt>{{ copy.unversioned }}</dt><dd>{{ publication.git.documents }}</dd></div>
          <div><dt>{{ copy.references }}</dt><dd>{{ publication.git.references }}</dd></div>
          <div><dt>{{ copy.guide }}</dt><dd><code>{{ publication.git.guide || '—' }}</code></dd></div>
        </dl>
        <div class="skills">
          <strong>{{ copy.skills }} · {{ publication.git.skills.length }}</strong>
          <t-tag v-for="name in publication.git.skills" :key="name" size="small" variant="light">{{ name }}</t-tag>
        </div>
        <p>{{ copy.rules }}</p>
      </template>
    </article>

    <article v-if="snapshot">
      <header>
        <h3>{{ copy.snapshot }}</h3>
        <t-tag v-if="snapshot.state === 'ready'" variant="light" theme="success" size="small">{{ copy.ready }}</t-tag>
        <t-tag v-if="snapshot.version" variant="light" :theme="snapshot.needs_reload ? 'warning' : 'success'" size="small">
          {{ snapshot.needs_reload ? copy.pending : copy.confirmed }}
        </t-tag>
      </header>
      <p v-if="snapshot.state === 'unbound'">{{ copy.unbound }}</p>
      <t-alert v-else-if="snapshot.state === 'unavailable'" theme="warning" :message="copy.unavailable" />
      <template v-else>
        <t-alert v-if="snapshot.state === 'failed' && snapshot.error_source" theme="warning"
          :message="copy.failed + ' · ' + copy[snapshot.error_source] + ' · ' + date(snapshot.attempted_at)" />
        <dl>
          <div><dt>{{ copy.installed }}</dt><dd><code>{{ snapshot.version || '—' }}</code></dd></div>
          <div><dt>{{ copy.refreshed }}</dt><dd>{{ date(snapshot.last_success_at) }}</dd></div>
          <div><dt>{{ copy.loaded }}</dt><dd><code>{{ snapshot.loaded_version || '—' }}</code></dd></div>
          <div><dt>{{ copy.loadedAt }}</dt><dd>{{ date(snapshot.loaded_at) }}</dd></div>
          <div v-if="snapshot.missing_mirrors != null"><dt>{{ copy.gaps }}</dt><dd>{{ snapshot.missing_mirrors }}</dd></div>
        </dl>
        <p>{{ copy.reload }}</p>
      </template>
    </article>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getPublicationStatus, type PublicationStatus } from '@/api/support'

const props = defineProps<{ channelId: string }>()
const { locale, t } = useI18n()
const data = ref<PublicationStatus>()
const loading = ref(false)
const publication = computed(() => data.value?.publication)
const snapshot = computed(() => data.value?.snapshot)
const validDate = (value?: string): value is string => !!value && Number.isFinite(Date.parse(value))
const date = (value?: string) => validDate(value)
  ? new Date(value).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false }) : '—'

const gitSync = computed(() => {
  const sync = data.value?.git_sync
  if (sync?.product_id !== 'nsag') return
  if (sync.state === 'ready') {
    if (!validDate(sync.attempted_at) || !validDate(sync.last_success_at)) return
    if (Date.parse(sync.last_success_at) < Date.parse(sync.attempted_at) || !/^[0-9a-f]{12}$/.test(sync.last_success_commit ?? '')) return
  }
  return sync
})
const syncMessage = computed(() => {
  const sync = gitSync.value
  const { states, stages, reasons } = copy.value
  if (sync?.state !== 'failed') return states[sync?.state ?? 'unavailable'] || states.unavailable
  return [states.failed, sync.stage && stages[sync.stage], sync.reason && reasons[sync.reason]].filter(Boolean).join(' · ')
})

watch(() => props.channelId, async (channel, _, cleanup) => {
  let current = true
  cleanup(() => { current = false })
  data.value = undefined
  loading.value = true
  try {
    const result = await getPublicationStatus(channel)
    if (current) data.value = result
  } catch {
    // Do not surface server errors containing local paths or stale tenant data.
  } finally {
    if (current) loading.value = false
  }
}, { immediate: true })

const copy = computed(() => locale.value.startsWith('zh') ? {
  config: '频道配置', enabled: '已启用', mode: '钉钉 Stream · 按提问人区分会话',
  note: '上方模型和频道设置为当前配置。此页不检测机器人是否在线。',
  syncTitle: 'NSAG 知识库 · 定时 Git 同步',
  states: {
    ready: '拉取并完整发布成功', started: '已发起同步，尚无完成记录。', failed: '最近同步失败',
    unbound: '当前频道未绑定 NSAG 同步状态。', unknown: '暂无同步记录。', unavailable: '暂时无法核验同步状态。',
  },
  stages: { list_source_modules: '读取源码清单', fetch_knowledge: '拉取知识库', fetch_sources: '拉取源码', publish_full: '完整发布' },
  reasons: { connect_timeout: '连接超时', process_timeout: '执行超时', host_key: '主机密钥校验失败', permission: '权限不足', git_error: 'Git 操作失败', invalid: '数据无效', failed: '' },
  attempted: '最近尝试时间', lastPublished: '上次完整发布成功时间', commit: '上次成功的 Git HEAD',
  syncNote: '拉取并完整发布后才记录成功，仓库没有变更时也会更新成功时间。时间为北京时间。',
  published: '本机发布 · 当前租户', missing: '暂时无法核对发布资料，请稍后刷新。',
  group: '检索组', documents: 'NSAG 正式文档', references: 'NSAG 参考文件', guide: '产品指南指纹', skills: '可查阅技能',
  unversioned: '未指定版本可检索',
  rules: '正式文档按已发布的 Git 文件去重。未指定版本时只检索通用文档，指定版本后按适用范围筛选。参考文件含指南与技能，仅用于导航和核对。',
  snapshot: '独立快照', ready: '刷新成功', pending: '待重载', confirmed: '已确认重载',
  unbound: '当前频道未绑定独立快照状态。', unavailable: '无法读取或核验快照状态。',
  installed: '已安装版本', refreshed: '最近成功刷新', loaded: '已确认重载版本', loadedAt: '重载确认时间', gaps: '可选清单中未镜像的仓库',
  failed: '最近刷新失败', scope: '工单范围', client: '客户端知识', client_sources: '客户端源码', gateway_sources: '网关源码', storage: '本地存储',
  reload: '独立快照包含客户端知识、工单范围和可选仓库清单。各产品可查的源码以产品中心配置为准。重载确认来自运维记录，时间为北京时间。',
} : {
  config: 'Channel settings', enabled: 'Enabled', mode: 'DingTalk Stream · Per-user sessions',
  note: 'The model and channel above show configuration. This page does not check bot availability.',
  syncTitle: 'NSAG knowledge base · Scheduled Git sync',
  states: {
    ready: 'Fetch and full publication succeeded', started: 'Sync started, no completion record yet.', failed: 'Latest sync failed',
    unbound: 'No NSAG sync status is bound to this channel.', unknown: 'No sync attempts recorded yet.', unavailable: 'Sync status unavailable.',
  },
  stages: { list_source_modules: 'Read source inventory', fetch_knowledge: 'Fetch knowledge base', fetch_sources: 'Fetch source code', publish_full: 'Full publication' },
  reasons: { connect_timeout: 'Connection timed out', process_timeout: 'Process timed out', host_key: 'Host key verification failed', permission: 'Permission denied', git_error: 'Git operation failed', invalid: 'Invalid data', failed: '' },
  attempted: 'Latest attempt', lastPublished: 'Last successful fetch and full publication', commit: 'Last successful Git HEAD',
  syncNote: 'A successful sync requires both a fetch and full publication, even when the content is unchanged. Times use UTC+8.',
  published: 'Local publication · Current tenant', missing: 'Publication unavailable. Please refresh later.',
  group: 'Retrieval group', documents: 'Published NSAG documents', unversioned: 'Available without a version', references: 'NSAG references', guide: 'Guide fingerprint', skills: 'Available skills',
  rules: 'Published documents count unique Git files. Without a version only general documents are eligible. References include guides and skills for navigation and verification only.',
  snapshot: 'Independent snapshot', ready: 'Refresh succeeded', pending: 'Reload pending', confirmed: 'Reload confirmed',
  unbound: 'No snapshot status is bound to this channel.', unavailable: 'Snapshot status cannot be read or verified.',
  installed: 'Installed version', refreshed: 'Last successful refresh', loaded: 'Confirmed version', loadedAt: 'Reload confirmed at', gaps: 'Optional repositories without mirrors',
  failed: 'Latest refresh failed', scope: 'Issue scope', client: 'Client knowledge', client_sources: 'Client sources', gateway_sources: 'Gateway sources', storage: 'Local storage',
  reload: 'This snapshot covers client knowledge, issue scope and optional repository lists. Product Center controls source access for each product. Reload confirmations come from operator records. Times use UTC+8.',
})
</script>

<style scoped>
.publication { padding: 6px 0 18px; line-height: 1.6; }
article { margin-top: 18px; padding-top: 18px; border-top: 1px solid var(--td-component-stroke); }
header, .skills { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
header { margin-bottom: 8px; }
h3 { margin: 0; font-size: var(--app-text-lg); font-weight: 600; }
p, dt, header span { color: var(--td-text-color-secondary); }
p { margin: 8px 0 0; }
dl { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(164px, 100%), 1fr)); gap: 16px; margin: 14px 0; }
dd { margin: 4px 0 0; font-variant-numeric: tabular-nums; font-weight: 500; }
code { overflow-wrap: anywhere; }
</style>
