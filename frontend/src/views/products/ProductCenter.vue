<template>
  <main class="product-page">
    <header style="--wails-draggable: drag">
      <div class="title-row">
        <h2 v-if="!id"><t-icon name="layers" size="23px" />{{ t('productCenter.title') }}</h2>
        <template v-else>
          <router-link class="back" to="/platform/products"><t-icon name="chevron-left" />{{ t('productCenter.title') }}</router-link>
          <h2 v-if="product">{{ product.name }}</h2>
          <code v-if="product">{{ product.code }}</code>
          <t-tag v-if="product" :theme="product.enabled ? 'success' : 'default'" variant="light" size="small">
            {{ t(product.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}
          </t-tag>
        </template>
        <div class="actions">
          <template v-if="!id">
            <t-input v-if="products.length" v-model="keyword" clearable class="filter" :placeholder="t('productCenter.search')">
              <template #prefix-icon><t-icon name="search" /></template>
            </t-input>
            <t-button theme="primary" :disabled="loading || !!error" @click="openEditor('overview')">
              <template #icon><t-icon name="add" /></template>{{ t('productCenter.create') }}
            </t-button>
          </template>
          <t-button v-else-if="product" theme="default" variant="outline" @click="searching = true" :disabled="!product.enabled">
            <template #icon><t-icon name="search" /></template>{{ t('productCenter.test') }}
          </t-button>
          <t-button shape="square" variant="text" theme="default" :title="t('common.refresh')" :aria-label="t('common.refresh')"
            :disabled="loading || saving" @click="load"><t-icon name="refresh" /></t-button>
        </div>
      </div>
      <p v-if="!id">{{ t('productCenter.subtitle') }}</p>
    </header>

    <div v-if="loading" class="loading"><t-loading :text="t('common.loading')" /></div>
    <EmptyState v-else-if="error" icon="error-circle" :title="error">
      <t-button variant="outline" @click="load">{{ t('common.retry') }}</t-button>
    </EmptyState>
    <section v-else-if="!id" class="content">
      <EmptyState v-if="!products.length" icon="layers" :title="t('productCenter.empty')" :description="t('productCenter.emptyHint')">
        <t-button variant="outline" @click="openEditor('overview')">{{ t('productCenter.create') }}</t-button>
      </EmptyState>
      <EmptyState v-else-if="!filtered.length" icon="search" :title="t('common.noResult')">
        <t-button variant="outline" @click="keyword = ''">{{ t('common.clear') }}</t-button>
      </EmptyState>
      <div class="cards" v-else>
        <router-link class="product-card" v-for="p in filtered" :key="p.id" :to="link(p)">
          <div class="line">
            <span class="tile"><t-icon name="layers" size="17px" /></span>
            <strong class="name">{{ p.name }}</strong>
            <t-tag :theme="p.enabled ? 'success' : 'default'" variant="light" size="small">
              {{ t(p.enabled ? 'productCenter.enabled' : 'productCenter.disabled') }}
            </t-tag>
          </div>
          <div class="line muted"><code>{{ p.code }}</code><span>{{ p.owner }}</span></div>
          <p class="snippet">{{ p.description || p.aliases.join(', ') || '—' }}</p>
          <div class="card-summary">
            <span>{{ t('productCenter.versions') }} <b>{{ p.versions.length }}</b></span>
            <span>{{ t('common.knowledgeBase') }} <b>{{ p.resources.filter(isKnowledge).length }}</b></span>
            <t-icon name="arrow-right" />
          </div>
        </router-link>
      </div>
    </section>
    <EmptyState v-else-if="!product" icon="search" :title="t('common.noResult')" />
    <template v-else>
      <nav>
        <router-link v-for="key in sections" :key="key" :to="link(product, key)" :class="{ selected: tab === key }">
          {{ t(`productCenter.${key}`) }}
          <span v-if="key !== 'overview'">{{ counts[key] }}</span>
        </router-link>
      </nav>
      <section class="content" :key="product.id + tab">
        <div class="section-top">
          <h3>{{ t(`productCenter.${tab}`) }}</h3>
          <t-button variant="outline" theme="default" :disabled="saving || (tab === 'knowledge' && !libraries.length)" @click="openEditor(tab)">
            <template #icon><t-icon :name="tab === 'overview' ? 'edit' : 'add'" /></template>
            {{ tab === 'overview' ? t('common.edit') : tab === 'knowledge' ? t('productCenter.bind') : t('common.add') }}
          </t-button>
        </div>
        <template v-if="tab === 'overview'">
          <dl class="overview">
            <div><dt>{{ t('productCenter.owner') }}</dt><dd>{{ product.owner || '—' }}</dd></div>
            <div><dt>{{ t('productCenter.aliases') }}</dt><dd>{{ product.aliases.join(', ') || '—' }}</dd></div>
            <div><dt>{{ t('productCenter.models') }}</dt><dd>{{ product.models.join(', ') || '—' }}</dd></div>
          </dl>
          <h3>{{ t('productCenter.description') }}</h3>
          <p class="description">{{ product.description || '—' }}</p>
        </template>
        <template v-else-if="tab === 'versions'">
          <details v-for="(v, index) in product.versions" :key="v.id" class="record">
            <summary>
              <strong>{{ v.version }}</strong>
              <t-tag :theme="v.status === 'active' ? 'success' : 'default'" size="small">{{ t(`productCenter.${v.status}`) }}</t-tag>
              <span>{{ [v.series, v.branch, v.model, v.build].filter(Boolean).join(' · ') }}</span>
              <span class="push">{{ v.released_at }}</span>
              <t-button variant="text" size="small" @click.stop.prevent="openEditor('versions', index)">{{ t('common.edit') }}</t-button>
            </summary>
            <div class="release-body">
              <p v-if="v.changes" class="description">{{ v.changes }}</p>
              <dl>
                <div v-for="field in ['series', 'branch', 'build', 'model', 'evidence_ref'] as const" :key="field">
                  <dt>{{ t(`productCenter.${field === 'evidence_ref' ? 'evidenceRef' : field}`) }}</dt><dd>{{ v[field] || '—' }}</dd>
                </div>
              </dl>
              <h4>{{ t('productCenter.effectiveKB') }}</h4>
              <div v-for="r in bound(v)" :key="r.ref + r.purpose" class="line">
                <router-link :to="kbLink(r)">{{ libraryName(r) }}</router-link>
                <span>{{ t(`productCenter.${r.purpose}`) }} · {{ describe(r.scope) }}</span>
              </div>
              <p v-if="!bound(v).length">—</p>
              <h4>{{ t('productCenter.signatures') }}</h4>
              <p>{{ product.signatures.filter(s => appliesToRelease(s.scope, v.version)).map(s => s.pattern).join(', ') || '—' }}</p>
              <h4>{{ t('productCenter.modules') }}</h4>
              <div v-for="m in v.modules" :key="m.module_id" class="line">
                <strong>{{ m.module_id }}</strong><span>{{ m.repository_ref }} · {{ m.ref }}</span><code>{{ m.commit_sha }}</code>
              </div>
              <p v-if="!v.modules.length">—</p>
              <h4>{{ t('productCenter.compatibilities') }}</h4>
              <p v-for="{ source, item } in related(v)" :key="source.id + item.id">
                {{ source.code }} → {{ item.related_product_id.toUpperCase() }} · {{ item.usage }} · {{ t(`productCenter.${item.result}`) }}
                · {{ describe(item.scope) }} → {{ describe(item.related_scope) }} · {{ item.conditions.join(', ') }} {{ item.evidence_ref }}
              </p>
              <p v-if="!related(v).length">—</p>
            </div>
          </details>
        </template>
        <template v-else-if="tab === 'compatibilities'">
          <article v-for="{ item, source, index } in relations" :key="source.id + item.id" class="record">
            <div class="line">
              <strong>{{ source.code }} → {{ item.related_product_id.toUpperCase() }}</strong>
              <span>{{ item.usage }}</span>
              <t-tag variant="light" size="small">{{ t(`productCenter.${item.status}`) }}</t-tag>
              <t-tag variant="light" size="small" :theme="item.status !== 'published' ? 'default' : item.result === 'supported' ? 'success' : item.result === 'conditional' ? 'warning' : 'danger'">
                {{ t(`productCenter.${item.result}`) }}
              </t-tag>
              <t-button v-if="source.id === product.id" class="push" variant="text" size="small" @click="openEditor('compatibilities', index)">{{ t('common.edit') }}</t-button>
              <router-link v-else class="push" :to="link(source, 'compatibilities')">{{ t('common.edit') }} · {{ source.code }} ↗</router-link>
            </div>
            <p>{{ describe(item.scope) }} → {{ describe(item.related_scope) }}</p>
            <p v-if="item.conditions.length">{{ item.conditions.join(', ') }}</p>
            <p v-if="item.evidence_ref">{{ t('productCenter.evidenceRef') }} · {{ item.evidence_ref }} · {{ item.verified_at }}</p>
          </article>
        </template>
        <template v-else-if="tab === 'signatures'">
          <article v-for="(item, index) in product.signatures" :key="index" class="record">
            <div class="line">
              <t-tag size="small">{{ t(`productCenter.${item.kind}`) }}</t-tag>
              <strong>{{ item.pattern }}</strong>
              <span class="push" />
              <t-button variant="text" size="small" @click="openEditor('signatures', index)">{{ t('common.edit') }}</t-button>
              <t-popconfirm :content="t('productCenter.removeConfirm')" @confirm="remove('signatures', index)">
                <t-button variant="text" size="small" theme="danger" :disabled="saving">{{ t('common.remove') }}</t-button>
              </t-popconfirm>
            </div>
            <p>{{ describe(item.scope) }}<span v-if="item.evidence_ref"> · {{ item.evidence_ref }}</span></p>
          </article>
        </template>
        <template v-else>
          <p v-if="tab === 'knowledge' && !libraries.length">
            {{ kbError || t('productCenter.noKB') }} <router-link to="/platform/knowledge-bases">{{ t('common.knowledgeBase') }} ↗</router-link>
          </p>
          <article v-for="{ item, index, pull } in resources" :key="item.kind + item.purpose + item.ref" class="record">
            <div class="line">
              <t-tag size="small">{{ t(`productCenter.${item.kind}`) }}</t-tag>
              <router-link v-if="isKnowledge(item)" :to="kbLink(item)">{{ libraryName(item) }} ↗</router-link>
              <strong v-else>{{ item.ref }}</strong>
              <t-tag v-if="item.kind === 'repository' && item.source_disabled" size="small">{{ t('productCenter.sourceDisabled') }}</t-tag>
              <span class="push" />
              <t-button v-if="canPull(item)" size="small" variant="outline" :loading="pull?.loading"
                :disabled="saving || pull?.loading" @click="pullSource(item)">{{ t('productCenter.pullSource') }}</t-button>
              <t-button v-if="isKnowledge(item)" variant="text" size="small" @click="reviewing = item">{{ t('productCenter.review') }}</t-button>
              <t-button variant="text" size="small" @click="openEditor(tab, index)">{{ t('common.edit') }}</t-button>
              <t-popconfirm v-if="!repositoryPinned(item)" :content="t('productCenter.unbindConfirm')" @confirm="remove('resources', index)">
                <t-button variant="text" theme="danger" size="small" :disabled="saving">{{ t('productCenter.unbind') }}</t-button>
              </t-popconfirm>
            </div>
            <p><span v-if="isKnowledge(item)">{{ t(`productCenter.${item.purpose}`) }} · </span>{{ describe(item.scope) }}</p>
            <template v-if="item.kind === 'repository'">
              <p v-if="item.git_url"><code>{{ item.git_url }} · {{ item.git_ref || 'HEAD' }}</code></p>
              <p v-else>{{ t('productCenter.localSource') }}</p>
              <div aria-live="polite">
                <p v-if="pull?.loading">{{ t('productCenter.pullingSource') }}</p>
                <p v-else-if="pull?.result">
                  {{ t('productCenter.pulledSource', { count: pull.result.verified_modules }) }}
                  <code>{{ pull.result.git_ref }} · {{ pull.result.commit }}</code>
                </p>
                <t-alert v-else-if="pull?.error" theme="error" :message="pull.error" />
              </div>
            </template>
          </article>
        </template>
        <EmptyState v-if="tab !== 'overview' && !counts[tab] && !(tab === 'knowledge' && !libraries.length)"
          compact icon="layers" :title="t('common.noData')" />
      </section>
    </template>
    <ProductEditor v-if="editor" :product="product" :products="products" :section="editor.section"
      :index="editor.index" :libraries="libraries" @saved="onSaved" @close="editor = undefined" />
    <ProductReview v-if="reviewing && product" :product="product" :resource="reviewing" @close="reviewing = undefined" @saved="reviewing = undefined" />
    <ProductSearch v-if="searching && product" :product="product" @close="searching = false" />
  </main>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { useAuthStore } from '@/stores/auth'
import { listKnowledgeBases } from '@/api/knowledge-base'
import { listProducts, pullProductSource, saveProduct, type Product, type Resource, type Scope, type SourcePullResult, type Version } from '@/api/products'
import EmptyState from '@/components/EmptyState.vue'
import ProductEditor from './ProductEditor.vue'
import ProductReview from './ProductReview.vue'
import ProductSearch from './ProductSearch.vue'
import { appliesToRelease, isKnowledge, scopeLabel, type Section, type Library } from './release'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const { t } = useI18n()
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const kbError = ref('')
const keyword = ref('')
const products = ref<Product[]>([])
const libraries = ref<Library[]>([])
const editor = ref<{ section: Section; index?: number }>()
const reviewing = ref<Resource>()
const searching = ref(false)
const sections: Section[] = ['overview', 'versions', 'signatures', 'knowledge', 'projects', 'compatibilities']
const tab = computed<Section>(() => sections.find(k => k === route.query.tab) ?? 'overview')
const id = computed(() => route.params.productId as string | undefined)
const product = computed(() => products.value.find(p => p.id === id.value))
const filtered = computed(() => {
  const q = keyword.value.trim().toLowerCase()
  return products.value.filter(p => [p.name, p.code, p.owner, ...p.aliases, ...p.models].some(s => s.toLowerCase().includes(q)))
})
const relations = computed(() => products.value.flatMap(source =>
  source.compatibilities.map((item, index) => ({ source, item, index }))
    .filter(({ item }) => source.id === id.value || item.related_product_id === id.value)))
const counts = computed(() => {
  const p = product.value
  const knowledge = p?.resources.filter(isKnowledge).length ?? 0
  return {
    versions: p?.versions.length ?? 0, signatures: p?.signatures.length ?? 0, knowledge,
    projects: (p?.resources.length ?? 0) - knowledge, compatibilities: relations.value.length,
  }
})
type PullState = { loading: boolean; result?: SourcePullResult; error?: string }
const pulls = reactive(new Map<string, PullState>())
const pullKey = (p: Product, item: Resource) => JSON.stringify([p.id, p.revision, item.ref])
const canPull = (item: Resource) => !!product.value?.enabled && item.kind === 'repository' && !!item.git_url && !item.source_disabled
const pinnedRepositories = computed(() => new Set(product.value?.versions
  .filter(v => v.status !== 'draft').flatMap(v => v.modules.map(m => m.repository_ref))))
const repositoryPinned = (item: Resource) => item.kind === 'repository' && pinnedRepositories.value.has(item.ref)
const resources = computed(() => {
  const p = product.value
  if (!p) return []
  return p.resources.map((item, index) => ({ item, index, pull: pulls.get(pullKey(p, item)) }))
    .filter(({ item }) => isKnowledge(item) === (tab.value === 'knowledge'))
})
const bound = (v: Version) => product.value?.resources.filter(r => isKnowledge(r) && appliesToRelease(r.scope, v.version)) ?? []
const related = (v: Version) => relations.value.filter(({ source, item }) => item.status === 'published' &&
  appliesToRelease(source.id === id.value ? item.scope : item.related_scope, v.version))
const describe = (scope: Scope) => scopeLabel(scope, t('productCenter.allReleases'), t('productCenter.exclude'))
const libraryName = (r: Resource) => libraries.value.find(k => k.id === r.ref)?.name || r.ref
const kbLink = (r: Resource) => ({ name: 'knowledgeBaseDetail', params: { kbId: r.ref } })
const link = (p: Product, section: Section = 'overview') => ({ name: 'productCenter', params: { productId: p.id }, query: { tab: section } })

function close() {
  reviewing.value = undefined
  searching.value = false
  editor.value = undefined
}

let generation = 0
async function load() {
  const request = ++generation
  close()
  products.value = []
  libraries.value = []
  error.value = ''
  kbError.value = ''
  loading.value = true
  try {
    if (!auth.hasRole('admin')) throw new Error(t('productCenter.adminOnly'))
    const [rows, kbs] = await Promise.all([listProducts(), listKnowledgeBases().catch(() => null)])
    if (request !== generation) return
    products.value = rows
    if (kbs?.data) libraries.value = kbs.data
    else kbError.value = t('productCenter.kbError')
  } catch (e) {
    if (request === generation) error.value = (e as Error)?.message || t('common.operationFailed')
  } finally {
    if (request === generation) loading.value = false
  }
}
watch([() => auth.effectiveTenantId, () => auth.hasRole('admin')], () => {
  pulls.clear()
  load()
}, { immediate: true })
watch([id, tab], close)

async function pullSource(item: Resource) {
  const p = product.value
  if (!p || saving.value || !p.resources.includes(item) || !canPull(item)) return
  const key = pullKey(p, item)
  if (pulls.get(key)?.loading) return
  // Only update the captured state, even if the operator navigates to a different product or workspace.
  const state = reactive<PullState>({ loading: true })
  pulls.set(key, state)
  try {
    state.result = await pullProductSource(p.id, p.revision, item.ref)
  } catch (e) {
    const failure = e as { status?: number; message?: string }
    state.error = failure.status === 409 ? t('productCenter.stale') : failure.message || t('common.operationFailed')
  } finally {
    state.loading = false
  }
}

function openEditor(section: Section, index?: number) {
  editor.value = { section, index }
}
function onSaved(saved: Product) {
  close()
  const i = products.value.findIndex(p => p.id === saved.id)
  if (i >= 0) products.value.splice(i, 1, saved)
  else {
    products.value.push(saved)
    router.push(link(saved))
  }
}
async function remove(key: 'signatures' | 'resources', index: number) {
  const p = product.value
  if (!p || saving.value) return
  if (key === 'resources' && repositoryPinned(p.resources[index])) return
  const request = generation
  saving.value = true
  const next = { ...p }
  if (key === 'resources') next.resources = p.resources.filter((_, i) => i !== index)
  else next.signatures = p.signatures.filter((_, i) => i !== index)
  try {
    const result = await saveProduct(next)
    if (request === generation) onSaved(result)
  } catch (e) {
    MessagePlugin.error((e as Error)?.message || t('common.saveFailed'))
  } finally {
    saving.value = false
  }
}
</script>

<style scoped lang="less">
@import (reference) '@/components/css/resource-card.less';
.product-page { .resource-list-content(); color: var(--td-text-color-primary); font-size: var(--app-text-base); }
.content { .resource-list-main(); }
header { margin-bottom: 14px; }
.title-row, .actions, .line, .section-top, .card-summary, h2, .back, nav, summary {
  display: flex; align-items: center; flex-wrap: wrap; gap: 10px;
}
.actions, .push { margin-left: auto; }
.actions, .back { --wails-draggable: no-drag; }
.actions .filter { width: min(230px, 100%); }
a { color: var(--td-brand-color); text-decoration: none; }
h2 { font-size: var(--app-text-4xl); font-weight: 600; margin: 0; line-height: 32px; }
h2 :deep(.t-icon) { color: var(--td-brand-color); }
h3 { margin: 0; font-size: var(--app-text-lg); font-weight: 600; }
h4 { margin: 16px 0 6px; }
p, .muted, summary span, dt, .card-summary { color: var(--td-text-color-secondary); }
p { margin: 6px 0 0; line-height: 1.6; }
.back { gap: 4px; color: var(--td-text-color-secondary); }
.back:hover { color: var(--td-brand-color); }
code { color: var(--td-text-color-secondary); overflow-wrap: anywhere; font-size: var(--app-text-sm); }
.loading { display: flex; justify-content: center; margin-top: 20vh; }
.cards { .resource-card-grid(); }
.product-card {
  .resource-card(); color: inherit; gap: 6px; padding: 16px;
  .name { font-size: var(--app-text-lg); flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .tile { display: grid; place-items: center; width: 28px; height: 28px; border-radius: var(--app-radius-sm); color: var(--td-brand-color); background: var(--td-brand-color-light); }
  .line { flex-wrap: nowrap; min-width: 0; }
  .muted { flex-wrap: wrap; gap: 8px; overflow-wrap: anywhere; }
  .snippet { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; margin: 0 0 10px; overflow-wrap: anywhere; }
  .card-summary { margin-top: auto; font-size: var(--app-text-sm); gap: 18px; }
  .card-summary :deep(.t-icon) { margin-left: auto; }
}
nav {
  gap: 22px; flex-wrap: nowrap; overflow-x: auto; border-bottom: 1px solid var(--td-component-stroke); flex-shrink: 0;
  a { display: inline-flex; align-items: center; gap: 6px; white-space: nowrap; padding: 12px 1px; color: var(--td-text-color-secondary); border-bottom: 2px solid transparent; }
  a.selected { color: var(--td-brand-color); border-color: currentColor; font-weight: 600; }
  span { font-size: var(--app-text-xs); font-variant-numeric: tabular-nums; }
}
.section-top { justify-content: space-between; margin: 10px 0 16px; }
.record {
  padding: 14px 0; border-top: 1px solid var(--td-component-stroke); overflow-wrap: anywhere;
  .line { gap: 8px; }
}
dl { display: grid; grid-template-columns: repeat(auto-fit, minmax(130px, 1fr)); gap: 12px; }
.overview { padding: 18px; margin: 0 0 22px; background: var(--td-bg-color-secondarycontainer); border-radius: var(--app-radius-md); }
dd { margin: 6px 0 0; overflow-wrap: anywhere; }
.description { white-space: pre-wrap; overflow-wrap: anywhere; }
summary { list-style: none; cursor: pointer; }
summary::-webkit-details-marker { display: none; }
summary::before { content: ''; width: 6px; height: 6px; border-right: 1.5px solid; border-bottom: 1.5px solid; transform: rotate(-45deg); margin: 0 6px 0 2px; }
details[open] summary::before { transform: rotate(45deg); }
.release-body { padding: 6px 14px 12px 24px; }
@media (max-width: 650px) {
  .actions { margin-left: 0; }
  .actions .filter { flex: 1; min-width: 120px; }
}
</style>
