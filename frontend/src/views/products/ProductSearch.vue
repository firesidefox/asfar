<template>
  <t-drawer :visible="true" :header="product.code + ' · ' + tr('验证中心', 'Verification')" size="min(680px, 96vw)"
    :footer="false" @close="emit('close')">
    <section v-if="reading" ref="reader" aria-live="polite" :aria-busy="pending" class="reader">
      <div class="tags">
        <t-button variant="outline" theme="default" @click="backToResults">{{ tr('返回检索结果', 'Back to results') }}</t-button>
        <t-button v-if="sectionOrigin" variant="text" :disabled="pending"
          @click="readPage(sectionOrigin)">{{ tr('返回目录', 'Back to contents') }}</t-button>
        <t-button v-if="relatedID || page && first !== reading.match_start && sectionOrigin !== reading.match_start" variant="text" :disabled="pending"
          @click="readPage(0, '')">{{ tr('返回命中段', 'Back to match') }}</t-button>
      </div>
      <p v-if="pending">{{ tr('正在读取已发布原文…', 'Loading published text…') }}</p>
      <template v-if="page">
        <small>{{ relatedID ? tr('关联文档', 'Linked document') : tr('已发布原文', 'Published text') }} · {{ form.version || tr('未知版本', 'Unknown version') }} · {{ label(form.version_role) }}</small>
        <h3>{{ page.title }}</h3>
        <p v-if="fromLead" class="lead">{{ tr('此条来自检索线索，未入选回答证据。', 'This lead was not selected as answer evidence.') }}</p>
        <nav v-if="sectionLinks.length" class="sections" :aria-label="tr('本篇章节', 'Sections in this document')">
          <h4>{{ tr('本篇章节', 'Sections in this document') }}</h4>
          <button v-for="link in sectionLinks" :key="link.start + ':' + link.anchor" type="button" class="link"
            :disabled="pending" @click="readSection(link.start)">{{ link.anchor }} · {{ tr('第 ' + link.start + ' 段', 'Passage ' + link.start) }}</button>
        </nav>
        <div class="tags">
          <t-button v-if="first > 2" variant="outline" size="small" :disabled="pending" @click="readPage(1)">{{ tr('从头阅读', 'Read from start') }}</t-button>
          <t-button v-if="first > 1" variant="outline" size="small" :disabled="pending" @click="readPage(first - 1)">{{ tr('补读前一段', 'Previous passage') }}</t-button>
        </div>
        <div v-for="part in page.passages" :key="part.start" class="passage" :class="{ match: !relatedID && part.start === reading.match_start }">
          <small>{{ tr('第 ' + part.start + ' 段', 'Passage ' + part.start) }}
            <b v-if="!relatedID && part.start === reading.match_start"> · {{ tr('检索命中', 'Search match') }}</b>
          </small>
          <p>{{ part.text }}</p>
        </div>
        <t-button v-if="page.next_start" variant="outline" :disabled="pending" @click="readPage(page.next_start)">{{ tr('继续阅读', 'Continue reading') }}</t-button>
        <h4 v-if="page.related_documents?.length">{{ tr('关联文档', 'Linked documents') }}</h4>
        <button v-for="link in page.related_documents" :key="link.document_id + ':' + link.anchor" class="link" type="button"
          :disabled="pending" @click="readPage(link.start || 1, link.document_id)">{{ link.title }}<span v-if="link.anchor"> · {{ link.anchor }}</span></button>
      </template>
    </section>
    <t-radio-group v-show="!reading" v-model="mode" variant="default-filled">
      <t-radio-button value="search">{{ tr('检索测试', 'Search test') }}</t-radio-button>
      <t-radio-button value="compatibility">{{ tr('兼容验证', 'Compatibility') }}</t-radio-button>
    </t-radio-group>
    <form v-show="!reading" @submit.prevent="run">
      <label>{{ product.code }} · {{ tr('版本角色', 'Role') }}<t-select v-model="form.version_role" :options="roles" /></label>
      <label>{{ tr('版本或系列', 'Release or series') }}
        <t-select v-model="form.version" filterable creatable clearable :options="versions(product)" :placeholder="tr('未知版本', 'Unknown version')" />
      </label>
      <template v-if="mode === 'search'">
        <label>{{ tr('检索方案', 'Search strategy') }}
          <t-select v-model="form.group" :options="groups" />
        </label>
        <label>{{ tr('用途', 'Purpose') }}<t-select v-model="form.purpose" :options="purposes" /></label>
        <label class="full">{{ tr('设备标识（可选）', 'Device reference (optional)') }}
          <t-input v-model="form.object_ref" placeholder="gw-1" />
        </label>
        <label class="full">{{ tr('用户原问', 'Original question') }}
          <t-input v-model="form.original" :placeholder="tr('留空时使用下方检索词', 'Defaults to search query')" />
        </label>
        <label class="full">{{ tr('检索词', 'Query') }}
          <t-input v-model="form.query" :placeholder="tr('例如，如何导出诊断日志？', 'How do I export logs?')" />
        </label>
      </template>
      <template v-else>
        <label>{{ tr('对端产品', 'Related product') }}
          <t-select v-model="form.related_product_id" filterable :options="peers.map(p => ({ label:p.code+' · '+p.name, value:p.id }))" @change="form.related_version=''" />
        </label>
        <label>{{ tr('业务用途', 'Usage') }}<t-select v-model="form.usage" filterable creatable :options="usages" /></label>
        <label>{{ tr('对端角色', 'Related role') }}<t-select v-model="form.related_version_role" :options="roles" /></label>
        <label>{{ tr('对端版本或系列', 'Related release or series') }}
          <t-select v-model="form.related_version" filterable creatable clearable :options="versions(peer)" :placeholder="tr('未知版本', 'Unknown version')" />
        </label>
      </template>
      <t-button theme="primary" type="submit" :loading="pending" :disabled="!canRun">{{ tr('开始验证', 'Run test') }}</t-button>
    </form>
    <t-alert v-if="error" theme="error" :message="error" />
    <section v-if="result && mode === 'compatibility'" aria-live="polite">
      <h3>{{ verdict }}</h3>
      <p v-for="c in result.conditions" :key="c">{{ c }}</p>
      <p v-if="result.missing?.length">{{ tr('需补充', 'Missing') }} · {{ result.missing.map(label).join(' / ') }}</p>
      <p v-for="source in result.evidence" :key="source.evidence_ref">{{ source.evidence_ref }} · {{ source.verified_at }}</p>
    </section>
    <section v-else-if="result && !reading" ref="results" aria-live="polite">
      <h3>{{ tr('命中证据', 'Evidence') }} · {{ result.evidence?.length || 0 }}</h3>
      <p>{{ label(result.status) }} · {{ tr('重排', 'Reranking') }} {{ result.rerank }}</p>
      <div class="tags"><t-tag v-for="(state, route) in result.routes" :key="route" variant="light" :theme="state === 'hit' ? 'success' : 'default'">{{ label(String(route)) }} · {{ label(state) }}</t-tag></div>
      <p v-for="gap in result.gaps" :key="gap">{{ gap }}</p>
      <article v-for="item in result.evidence" :key="item.evidence_id">
        <strong>{{ item.title }}</strong>
        <p>{{ item.excerpt }}</p>
        <small>{{ item.matched_by?.map(label).join(' + ') }} · {{ item.source_ref }} · {{ item.applicable_to }}</small>
        <small v-if="item.publication_ref">{{ tr('发布指纹', 'Publication') }} · {{ item.publication_ref }}</small>
        <button v-if="item.readable && result.snapshot_id" type="button" class="link" @click="openDocument(item)">{{ tr('查看原文', 'Read original') }} · {{ tr('第 ' + item.match_start + ' 段', 'Passage ' + item.match_start) }}</button>
      </article>
      <h4 v-if="result.leads?.length">{{ tr('仅供查找的线索', 'Navigation only') }}</h4>
      <p v-for="lead in result.leads" :key="lead.evidence_id">{{ lead.title }} · {{ lead.source_ref }}
        <button v-if="lead.readable && result.snapshot_id" type="button" class="link" @click="openDocument(lead)">{{ tr('查看线索原文', 'Read source of lead') }}</button>
      </p>
      <details v-if="result.groups?.length">
        <summary>{{ tr('各路候选与入围排名', 'Candidate groups and ranks') }}</summary>
        <p v-for="(g,i) in result.groups" :key="i">{{ label(g.Route) }} · {{ g.KBIDs?.join(', ') }} · {{ label(g.Status) }} · {{ g.ElapsedMS }} ms<br/><small>{{ g.Ranks }}</small></p>
      </details>
    </section>
  </t-drawer>
</template>

<script setup lang="ts">
import { ref, reactive, computed, watch, onMounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { listProducts, type Product } from '@/api/products'
import { post } from '@/utils/request'

interface Hit {
  evidence_id: string; title: string; source_ref: string; readable?: boolean; match_start?: number
}
interface Page {
  title: string
  passages: Array<{ start: number; text: string }>
  next_start?: number
  section_links?: Array<{ anchor: string; start: number }>
  related_documents?: Array<{ document_id: string; title: string; anchor?: string; start?: number }>
}
interface Result {
  snapshot_id?: string
  result?: string; status: string; missing?: string[]; conditions?: string[]
  routes?: Record<string, string>; gaps?: string[]; rerank?: string
  evidence: Array<Hit & { excerpt: string; applicable_to: string; matched_by: string[]; publication_ref?: string; evidence_ref?: string; verified_at?: string }>
  leads?: Hit[]
  groups?: Array<{ Route: string; Status: string; KBIDs: string[]; ElapsedMS: number; Ranks: Record<string, number> }>
}
const props = defineProps<{product: Product}>()
const emit = defineEmits<{close: []}>()
const { locale } = useI18n()
const tr = (zh:string, en:string) => locale.value.startsWith('zh') ? zh : en
const labels: Record<string, string> = {current:'现场',previous:'升级前',target:'目标',supported:'已验证兼容',conditional:'满足条件时兼容',unsupported:'已验证不兼容',conflict:'验证记录冲突',needs_verification:'尚无法确认',version:'产品版本',related_version:'对端版本',verified_report:'有效验证报告',product_or_usage:'产品与用途',vector:'向量',keyword:'关键词',faq:'FAQ',wiki:'Wiki',ok:'检索成功',partial:'结果不完整',hit:'命中',empty:'无命中',error:'失败',timeout:'超时',skipped:'跳过',unavailable:'无适用资源'}
const label = (key:string) => tr(labels[key] ?? key, key.replaceAll('_',' '))
const mode = ref('search')
const form = reactive({version:'',version_role:'current',purpose:'answer',query:'',original:'',object_ref:'',group:'D',
  related_product_id:'',related_version:'',related_version_role:'current',usage:'client_certificate_login'})
const peers = ref<Product[]>([])
const peer = computed(() => peers.value.find(p => p.id === form.related_product_id))
const pending = ref(false)
const error = ref('')
const result = ref<Result|null>(null)
const verdict = computed(() => label(result.value?.result || result.value?.status || ''))
const canRun = computed(() => mode.value === 'search' ? !!form.query.trim() : !!form.related_product_id && !!form.usage)
const options = (items:string[]) => [...new Set(items)].filter(Boolean).map(value => ({value,label:value}))
const versions = (p?:Product) => options(p?.versions.filter(v => v.status !== 'draft').flatMap(v => [v.version,v.series]) || [])
const usages = computed(() => options(['client_certificate_login','https',...props.product.compatibilities.filter(c=>c.related_product_id===form.related_product_id).map(c=>c.usage)]))
const roles = computed(() => [{value:'current',label:tr('现场','Current')},{value:'previous',label:tr('升级前','Previous')},{value:'target',label:tr('目标','Target')}])
const purposes = computed(() => [{value:'answer',label:tr('回答','Answer')},{value:'identify',label:tr('识别','Identify')}])
const groups = [{value:'A',label:'A · RAG'},{value:'B',label:'B · Wiki'},{value:'C',label:'C · RAG + Wiki'},{value:'D',label:'D · RAG + Wiki + FAQ'}]
onMounted(async () => {
  try { peers.value = (await listProducts()).filter(p => p.enabled && p.id !== props.product.id) }
  catch { error.value = tr('无法载入对端产品', 'Could not load related products') }
})
let sequence = 0
const reader = ref<HTMLElement>()
const results = ref<HTMLElement>()
const reading = ref<Hit | null>(null)
const page = ref<Page | null>(null)
const fromLead = computed(() => result.value?.leads?.some(hit => hit.evidence_id === reading.value?.evidence_id))
const first = computed(() => page.value?.passages[0]?.start ?? 1)
const relatedID = ref('')
const sectionOrigin = ref(0)
const sectionLinks = computed(() => (page.value?.section_links ?? []).filter(link =>
  typeof link.anchor === 'string' && link.anchor.trim() && Number.isSafeInteger(link.start) && link.start > 0 &&
  !page.value?.passages.some(part => part.start === link.start)))
const searchInput = computed(() => {
  const { version, version_role, group, purpose, object_ref, original, query } = form
  return { version, version_role, group, purpose, object_ref, original, query }
})

function resetReader() {
  sequence++
  reading.value = null
  relatedID.value = ''
  sectionOrigin.value = 0
  page.value = null
  pending.value = false
  error.value = ''
}
async function backToResults() {
  resetReader()
  await nextTick()
  results.value?.scrollIntoView({ block: 'start' })
}
function openDocument(hit: Hit) {
  if (!hit.readable || !result.value?.snapshot_id || pending.value) return
  reading.value = hit
  return readPage(0, '')
}
function readSection(start: number) {
  if (pending.value || !sectionLinks.value.some(link => link.start === start)) return
  sectionOrigin.value ||= first.value
  return readPage(start)
}
async function readPage(start: number, related = relatedID.value) {
  if (!reading.value || !result.value?.snapshot_id || pending.value) return
  const token = ++sequence
  pending.value = true
  error.value = ''
  try {
    const res = await post<{ success: boolean; data: Page }>(`/api/v1/support/products/${props.product.id}/document`, {
      ...searchInput.value, snapshot_id: result.value.snapshot_id, evidence_id: reading.value.evidence_id,
      start, related_document_id: related,
    })
    if (token !== sequence) return
    if (!res.success) throw new Error()
    if (!start || related !== relatedID.value || start === sectionOrigin.value) sectionOrigin.value = 0
    page.value = res.data
    relatedID.value = related
    await nextTick()
    reader.value?.scrollIntoView({ block: 'start' })
  } catch (err) {
    if (token !== sequence) return
    resetReader()
    if ((err as { status?: number })?.status === 409) {
      result.value = null
      error.value = tr('资料已更新，请重新检索。', 'The publication changed. Run the search again.')
    } else {
      error.value = tr('无法读取原文，请核对检索范围后重试。', 'Cannot load this text. Check the search scope and try again.')
    }
  } finally {
    if (token === sequence) pending.value = false
  }
}
watch([mode,form,() => props.product.id,() => props.product.revision], () => {
  resetReader()
  result.value = null
}, { deep:true, flush:'sync' })
async function run() {
  if (!canRun.value || pending.value) return
  const token = ++sequence
  pending.value=true
  result.value=null
  error.value=''
  const {version, version_role, related_product_id, related_version, related_version_role, usage} = form
  const payload = mode.value === 'search' ? searchInput.value :
    {version, version_role, related_product_id, related_version, related_version_role, usage}
  try {
    const res = await post<{success:boolean;data:Result}>(`/api/v1/support/products/${props.product.id}/${mode.value}`,payload)
    if (!res.success) throw new Error()
    if (token===sequence) result.value=res.data
  } catch {
    if (token===sequence) error.value=tr('验证失败，请检查已启用的产品和资料范围。','Check the enabled products and resource scopes.')
  } finally { if (token===sequence) pending.value=false }
}
</script>

<style scoped lang="less">
form{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(230px,100%),1fr));gap:14px;margin:20px 0}
label{display:grid;gap:6px;min-width:0;color:var(--td-text-color-secondary)}
.full{grid-column:1/-1}
form :deep(button){justify-self:start}
section{border-top:1px solid var(--td-component-stroke);padding:14px 0;overflow-wrap:anywhere}
h3,h4,strong{color:var(--td-text-color-primary)}
.tags{display:flex;gap:8px;flex-wrap:wrap}
article,details{margin-top:16px;border-radius:var(--app-radius-md);border:1px solid var(--td-component-stroke);padding:14px}
p{margin:8px 0;white-space:pre-wrap}
small{display:block;color:var(--td-text-color-secondary);margin-top:4px}
summary{cursor:pointer}
.link{display:block;cursor:pointer;text-align:start;max-width:100%;border:0;padding:6px 0;background:transparent;color:var(--td-brand-color);font:inherit;white-space:normal;overflow-wrap:anywhere}
.link:hover{text-decoration:underline}
.reader{border:0;line-height:1.65}
.reader small{margin-top:12px}
.reader h3{margin:4px 0 12px}
.sections{max-height:12rem;overflow:auto;margin:12px 0}
.sections h4{margin:0}
.passage{padding:1px 12px 6px;margin:12px 0;border-inline-start:3px solid var(--td-component-stroke)}
.match{border-color:var(--td-brand-color);background:var(--td-brand-color-light)}
.lead{color:var(--td-text-color-secondary)}
.match b{color:var(--td-brand-color)}
</style>
