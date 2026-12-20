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

    <article v-if="releaseMessage">
      <header>
        <h3>{{ copy.releaseTitle }}</h3>
        <t-tag v-if="gitRelease?.state === 'following'" theme="success" variant="light" size="small">{{ releaseMessage }}</t-tag>
      </header>
      <t-alert v-if="gitRelease?.state !== 'following'" theme="warning" :message="releaseMessage" />
      <template v-if="gitRelease">
        <dl>
          <div><dt>{{ copy.releaseCommit }}</dt><dd><code>{{ gitRelease.commit }}</code></dd></div>
          <div><dt>{{ copy.releaseTime }}</dt><dd>{{ date(gitRelease.recorded_at) }}</dd></div>
          <div><dt>{{ copy.releaseRevision }}</dt><dd>{{ gitRelease.revision }}</dd></div>
        </dl>
        <p>{{ copy.releaseNote }}</p>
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

    <article v-if="data.history">
      <header>
        <h3>{{ copy.history }}</h3>
        <t-tag v-if="matchLabel" :theme="data.history.current ? 'success' : 'warning'" variant="light" size="small">
          {{ matchLabel }}
        </t-tag>
      </header>
      <p v-if="data.history.state === 'empty'">{{ copy.emptyHistory }}</p>
      <t-alert v-else-if="!latestLoad" theme="warning" :message="copy.noHistory" />
      <template v-else>
        <p>{{ copy.historyNote }}</p>
        <div v-if="loadOptions.length" class="load-picker">
          <span>{{ copy.compareFrom }}</span>
          <t-select v-model="compareIndex" :options="loadOptions" :aria-label="copy.compareFrom" />
        </div>
        <table class="loads" :aria-label="copy.history">
          <thead><tr>
            <th scope="col">{{ copy.field }}</th>
            <th v-if="earlierLoad" scope="col">{{ copy.earlier }}</th>
            <th scope="col">{{ copy.latest }}</th>
          </tr></thead>
          <tbody>
            <tr v-for="row in loadRows" :key="row.label">
              <th scope="row">{{ row.label }}</th>
              <td v-if="earlierLoad">{{ row.before }}</td>
              <td :class="{ changed: earlierLoad && row.before !== row.latest }">{{ row.latest }}</td>
            </tr>
          </tbody>
        </table>
        <p v-if="!earlierLoad">{{ copy.oneLoad }}</p>
        <t-alert v-else-if="!changes" theme="warning" :message="copy.noChanges" />
        <template v-else>
          <strong>{{ copy.gitChanges }}</strong>
          <dl class="load-changes">
            <div><dt>{{ copy.added }}</dt><dd>{{ changes.added }}</dd></div>
            <div><dt>{{ copy.removed }}</dt><dd>{{ changes.removed }}</dd></div>
            <div><dt>{{ copy.originals }}</dt><dd>{{ changes.originals }}</dd></div>
            <div><dt>{{ copy.scopes }}</dt><dd>{{ changes.scopes }}</dd></div>
            <div><dt>{{ copy.reviews }}</dt><dd>{{ changes.reviews }}</dd></div>
            <div><dt>{{ copy.references }}</dt><dd>{{ changes.references_changed ? copy.changed : copy.unchanged }}</dd></div>
            <div><dt>{{ copy.skills }}</dt><dd>{{ changes.skills_changed ? copy.changed : copy.unchanged }}</dd></div>
          </dl>
          <p>{{ copy.changesNote }}</p>
        </template>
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
import { getPublicationStatus, type PublicationLoad, type PublicationStatus } from '@/api/support'

const props = defineProps<{ channelId: string }>()
const { locale, t } = useI18n()
const data = ref<PublicationStatus>()
const loading = ref(false)
const publication = computed(() => data.value?.publication)
const snapshot = computed(() => data.value?.snapshot)
const validDate = (value?: string): value is string => !!value && Number.isFinite(Date.parse(value))
const date = (value?: string) => validDate(value)
  ? new Date(value).toLocaleString(locale.value, { timeZone: 'Asia/Shanghai', hour12: false }) : '—'

const loads = computed(() => data.value?.history?.state === 'ready' ? data.value.history.loads : [])
const latestLoad = computed(() => loads.value[0])
const compareIndex = ref(1)
const earlierLoad = computed(() => loads.value[compareIndex.value])
const changes = computed(() => earlierLoad.value?.changes)
const loadOptions = computed(() => loads.value.slice(1).map((load, index) => ({
  value: index + 1,
  label: `${index + 1}. ${date(load.loaded_at)} · #${load.connection_epoch} · ${load.publication}`,
})))
const matchLabel = computed(() => {
  const current = data.value?.history?.current
  if (!latestLoad.value || !publication.value || current == null) return ''
  return current ? copy.value.match : copy.value.different
})
const loadRows = computed(() => {
  const latest = latestLoad.value
  if (!latest) return []
  const prior = earlierLoad.value
  const labels = copy.value
  const row = (label: string, value: (load: PublicationLoad) => string | number) => ({
    label, before: prior && value(prior), latest: value(latest),
  })
  return [
    row(labels.loadTime, l => date(l.loaded_at)),
    row(labels.connection, l => l.connection_epoch),
    row(labels.release, l => l.publication),
    row(labels.documents, l => l.documents),
    row(labels.model, l => l.model),
    row(labels.images, l => l.direct_images ? labels.on : labels.off),
    row(labels.guidance, l => l.guidance),
    row(labels.bridge, l => l.bridge),
    row(labels.snapshot, l => l.snapshot || '—'),
  ]
})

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

const gitRelease = computed(() => {
  const release = data.value?.git_release
  if (release?.state !== 'following' && release?.state !== 'pinned') return
  if (typeof release.commit !== 'string' || !/^[a-f0-9]{12}$/.test(release.commit)) return
  if (!Number.isSafeInteger(release.revision) || (release.revision ?? 0) < 1) return
  const at = release.recorded_at
  if (typeof at !== 'string' || !validDate(at)) return
  const parts = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.exec(at)
  // Date.parse can silently move impossible dates such as February 30 into the next month.
  if (!parts || !new Date(parts[1] + 'Z').toISOString().startsWith(parts[1])) return
  return release
})
const releaseMessage = computed(() => {
  if (!data.value?.git_release) return ''
  return copy.value.releaseStates[gitRelease.value?.state ?? 'unavailable']
})

watch(() => props.channelId, async (channel, _, cleanup) => {
  let current = true
  cleanup(() => { current = false })
  data.value = undefined
  compareIndex.value = 1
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
  releaseTitle: 'NSAG 知识库 · 最近一次本机 Git 全文发布',
  releaseStates: {
    following: '跟随 main 分支',
    pinned: '已回退，自动发布已暂停。仍可拉取 main 分支的更新，需管理员核对后恢复发布。',
    unavailable: '暂时无法核验本机 Git 全文发布记录。',
  },
  releaseCommit: '发布的 Git 提交', releaseTime: '记录时间（北京时间）', releaseRevision: '发布时的审批修订号',
  releaseNote: '此记录仅反映当次全文发布。后续人工审核和机器人实际加载情况请分别核对。',
  published: '本机发布 · 当前租户', missing: '暂时无法核对发布资料，请稍后刷新。',
  group: '检索组', documents: 'NSAG 正式文档', references: 'NSAG 参考文件', guide: '产品指南指纹', skills: '可查阅技能',
  unversioned: '未指定版本可检索',
  rules: '正式文档按已发布的 Git 文件去重。未指定版本时只检索通用文档，指定版本后按适用范围筛选。参考文件含指南与技能，仅用于导航和核对。',
  history: '机器人加载记录', match: '与当前知识发布一致', different: '与当前知识发布不同',
  historyNote: '仅列出机器人最近 20 次成功加载的记录。同一进程连续加载相同配置和资料时只记一次，未加载的发布不会显示。时间为北京时间。',
  emptyHistory: '当前频道尚无成功加载记录。', noHistory: '暂时无法核验加载记录。', oneLoad: '已有一条记录，后续加载后可对比变化。',
  compareFrom: '选择对比记录', field: '项目', earlier: '所选记录', latest: '最近加载', loadTime: '加载时间', connection: '连接序号',
  release: '知识发布版本', model: '模型', images: '图片直传模型', on: '开启', off: '关闭', guidance: '指令版本', bridge: '桥接文件指纹',
  gitChanges: 'NSAG Git 资料变化 · 所选记录 → 最近加载', noChanges: '暂时无法核对两次加载的资料变化。',
  added: '新增文档', removed: '移出文档', originals: '原文变化', scopes: '适用范围变化', reviews: '审核指纹变化',
  changed: '有变化', unchanged: '无变化',
  changesNote: '原文、适用范围和审核指纹分别统计两次都加载的 Git 全文。同一篇文档可计入多项，审核指纹变化不一定意味着原文变化。',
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
  releaseTitle: 'NSAG knowledge base · Latest local full Git publication',
  releaseStates: {
    following: 'Following main',
    pinned: 'Rolled back. Automatic publication is paused. Fetches from main can continue. An administrator must review the changes before resuming publication.',
    unavailable: 'Local Git publication record unavailable.',
  },
  releaseCommit: 'Published Git commit', releaseTime: 'Recorded at (UTC+8)', releaseRevision: 'Approval revision at publication',
  releaseNote: 'This record covers the full Git publication only. Check subsequent manual reviews and bot loads separately.',
  published: 'Local publication · Current tenant', missing: 'Publication unavailable. Please refresh later.',
  group: 'Retrieval group', documents: 'Published NSAG documents', unversioned: 'Available without a version', references: 'NSAG references', guide: 'Guide fingerprint', skills: 'Available skills',
  rules: 'Published documents count unique Git files. Without a version only general documents are eligible. References include guides and skills for navigation and verification only.',
  history: 'Bot load history', match: 'Matches current publication', different: 'Differs from current publication',
  historyNote: 'Up to 20 successful bot loads, in UTC+8. Consecutive identical loads in one process count once. Publications the bot has not loaded are omitted.',
  emptyHistory: 'No successful loads recorded for this channel.', noHistory: 'Load history unavailable.', oneLoad: 'One load recorded. The next load will enable comparison.',
  compareFrom: 'Compare from', field: 'Field', earlier: 'Selected load', latest: 'Latest load', loadTime: 'Load time', connection: 'Connection number',
  release: 'Publication version', model: 'Model', images: 'Direct image input', on: 'On', off: 'Off', guidance: 'Instruction version', bridge: 'Bridge fingerprint',
  gitChanges: 'NSAG Git changes · Selected load → Latest load', noChanges: 'Cannot verify changes between these loads.',
  added: 'Added documents', removed: 'Removed documents', originals: 'Originals changed', scopes: 'Scope changed', reviews: 'Review fingerprints changed',
  changed: 'Changed', unchanged: 'Unchanged',
  changesNote: 'Originals, scopes and review fingerprints count only full Git documents in both loads. A file may count in several categories. Review fingerprints can change even when the text stays the same.',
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
.load-picker { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-top: 12px; }
.load-picker > :deep(.t-select__wrap) { width: min(100%, 390px); }
.loads { width: 100%; table-layout: fixed; border-collapse: collapse; margin: 12px 0; }
.loads th, .loads td { padding: 6px 8px; text-align: left; overflow-wrap: anywhere; border-bottom: 1px solid var(--td-component-stroke); }
.loads thead { background: var(--td-bg-color-secondarycontainer); }
.loads tbody th { font-weight: 400; color: var(--td-text-color-secondary); }
.loads td { font-variant-numeric: tabular-nums; }
.loads .changed { font-weight: 600; color: var(--td-brand-color); }
.load-changes { grid-template-columns: repeat(auto-fit, minmax(min(120px, 100%), 1fr)); gap: 12px; margin: 8px 0; }
</style>
