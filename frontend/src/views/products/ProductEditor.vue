<template>
  <t-dialog :visible="true" :header="heading" width="min(680px, 94vw)" placement="center"
    :close-on-overlay-click="false" :confirm-btn="t('common.save')" :cancel-btn="t('common.cancel')"
    :confirm-loading="saving" @close="!saving && emit('close')" @confirm="submit">
    <div class="edit-grid">
      <template v-if="section === 'overview'">
        <label>{{ t('productCenter.code') }} *
          <t-input v-model="draft.code" :disabled="!!draft.id" :maxlength="48" placeholder="NSAG" />
        </label>
        <label>{{ t('productCenter.name') }} *
          <t-input v-model="draft.name" :maxlength="120" :placeholder="t('productCenter.name')" />
        </label>
        <label>{{ t('productCenter.owner') }}<t-input v-model="draft.owner" /></label>
        <label>{{ t('productCenter.enabled') }}<t-switch v-model="draft.enabled" /></label>
        <label>{{ t('productCenter.aliases') }}
          <t-tag-input v-model="draft.aliases" :placeholder="t('productCenter.tagHint')" clearable />
        </label>
        <label>{{ t('productCenter.models') }}
          <t-tag-input v-model="draft.models" :placeholder="t('productCenter.tagHint')" clearable />
        </label>
        <p v-if="ambiguous.length" class="full warning">{{ t('productCenter.ambiguous', { codes: ambiguous.join(', ') }) }}</p>
        <label class="full">{{ t('productCenter.description') }}
          <t-textarea v-model="draft.description" :placeholder="t('productCenter.descriptionHint')" :autosize="{ minRows: 4, maxRows: 9 }" />
        </label>
      </template>

      <template v-else-if="section === 'versions'">
        <p v-if="locked" class="full">{{ t('productCenter.releaseLocked') }}</p>
        <label>{{ t('productCenter.version') }} *<t-input v-model="version.version" :disabled="locked" placeholder="7.0.29.2" /></label>
        <label>{{ t('productCenter.series') }} {{ version.status !== 'draft' ? '*' : '' }}<t-input v-model="version.series" placeholder="7.x" /></label>
        <label>{{ t('productCenter.branch') }}<t-input v-model="version.branch" :disabled="locked" /></label>
        <label>{{ t('productCenter.build') }}<t-input v-model="version.build" :disabled="locked" /></label>
        <label>{{ t('productCenter.model') }}<t-input v-model="version.model" :disabled="locked" /></label>
        <label>{{ t('productCenter.status') }}
          <t-select v-model="version.status" :options="choices(locked ? ['active', 'retired'] : ['draft', 'active', 'retired'])" />
        </label>
        <label>{{ t('productCenter.releasedAt') }} {{ dateRequired ? '*' : '' }}
          <t-date-picker v-model="version.released_at" format="YYYY-MM-DD" value-type="YYYY-MM-DD" :allow-input="true" />
        </label>
        <label>{{ t('productCenter.evidenceRef') }} {{ version.status !== 'draft' ? '*' : '' }}
          <t-input v-model="version.evidence_ref" :readonly="indexedRelease" placeholder="release-2026-12" />
        </label>
        <label class="full">{{ t('productCenter.changes') }}
          <t-textarea v-model="version.changes" :autosize="{ minRows: 2, maxRows: 6 }" />
        </label>
        <p v-if="version.version" class="full">
          {{ t('productCenter.effectiveKB') }} · {{ effectiveKB.join(', ') || t('common.noData') }}
        </p>
        <div class="full line">
          <strong>{{ t('productCenter.modules') }}</strong>
          <t-button size="small" variant="outline" :disabled="!repositories.length" @click="addModule">
            {{ t('common.add') }}
          </t-button>
        </div>
        <p v-if="!repositories.length" class="full">{{ t('productCenter.noRepo') }}</p>
        <div v-for="(module, i) in version.modules" :key="i" class="full module">
          <label>{{ t('productCenter.moduleId') }}<t-input v-model="module.module_id" :disabled="i < pinnedCount" placeholder="admin" /></label>
          <label>{{ t('productCenter.repository') }}
            <t-select v-model="module.repository_ref" :disabled="i < pinnedCount" :options="repositories" filterable />
          </label>
          <label>{{ t('productCenter.ref') }}<t-input v-model="module.ref" :disabled="i < pinnedCount" placeholder="refs/tags/v7.0.29.2" /></label>
          <label>{{ t('productCenter.sha') }}<t-input v-model="module.commit_sha" :disabled="i < pinnedCount" :maxlength="64" /></label>
          <t-button size="small" variant="text" theme="danger" :disabled="i < pinnedCount" @click="version.modules.splice(i, 1)">{{ t('common.remove') }}</t-button>
        </div>
      </template>

      <template v-else-if="section === 'knowledge' || section === 'projects'">
        <template v-if="section === 'knowledge'">
          <label>{{ t('common.knowledgeBase') }} *
            <t-select v-model="resource.ref" filterable :options="kbOptions" @change="selectKB" />
          </label>
          <label>{{ t('productCenter.purpose') }}
            <t-select v-model="resource.purpose" :options="choices(resource.kind === 'faq' ? ['answer'] : ['answer', 'identify'])" />
          </label>
          <p class="full" v-if="!libraries.length">{{ t('productCenter.noKB') }}</p>
        </template>
        <template v-else>
          <label>{{ t('productCenter.kind') }}
            <t-select v-model="resource.kind" :disabled="repositoryPinned" :options="choices(['repository', 'issue'])" />
          </label>
          <label>{{ t('productCenter.resourceRef') }} *<t-input v-model="resource.ref" :disabled="repositoryPinned" placeholder="nsag-admin" /></label>
          <p v-if="repositoryPinned" class="full">{{ t('productCenter.releaseLocked') }}</p>
          <template v-if="resource.kind === 'repository'">
            <label class="full">{{ t('productCenter.gitURL') }}
              <t-input v-model="resource.git_url" placeholder="git@host:group/repo.git" clearable />
            </label>
            <p class="full">{{ t('productCenter.gitHint') }}</p>
            <label>{{ t('productCenter.gitRef') }}
              <t-input v-model="resource.git_ref" :disabled="!resource.git_url?.trim()" placeholder="HEAD" clearable />
            </label>
            <label>{{ t('productCenter.sourceQuery') }}<t-switch v-model="sourceEnabled" /></label>
            <p class="full">{{ t('productCenter.sourceHint') }}</p>
          </template>
        </template>
        <ScopeFields class="full" v-model="resource.scope" :label="t('productCenter.scope')" />
      </template>

      <template v-else-if="section === 'signatures'">
        <label>{{ t('productCenter.kind') }}
          <t-select v-model="signature.kind" :options="choices(['menu', 'log', 'model', 'image'])" />
        </label>
        <label>{{ t('productCenter.evidenceRef') }}<t-input v-model="signature.evidence_ref" /></label>
        <label class="full">{{ signature.kind === 'image' ? t('productCenter.imageRef') : t('productCenter.pattern') }} *
          <t-input v-model="signature.pattern" />
        </label>
        <ScopeFields class="full" v-model="signature.scope" :label="t('productCenter.scope')" />
      </template>

      <template v-else-if="section === 'compatibilities'">
        <label>{{ draft.code }} → {{ t('productCenter.related') }} *
          <t-select v-model="relation.related_product_id" filterable :options="others" />
        </label>
        <label>{{ t('productCenter.usage') }} *
          <t-input v-model="relation.usage" placeholder="client_certificate_login" />
        </label>
        <ScopeFields class="full" v-model="relation.scope" :label="draft.code + ' · ' + t('productCenter.scope')" />
        <ScopeFields class="full" v-model="relation.related_scope"
          :label="(relation.related_product_id.toUpperCase() || t('productCenter.related')) + ' · ' + t('productCenter.scope')" />
        <label>{{ t('productCenter.result') }}
          <t-select v-model="relation.result" :options="choices(['supported', 'conditional', 'unsupported'])" />
        </label>
        <label>{{ t('productCenter.status') }}
          <t-select v-model="relation.status" :options="choices(['draft', 'published', 'withdrawn'])" />
        </label>
        <label class="full">{{ t('productCenter.conditions') }} {{ relation.result === 'conditional' ? '*' : '' }}
          <t-tag-input v-model="relation.conditions" :placeholder="t('productCenter.tagHint')" clearable />
        </label>
        <label>{{ t('productCenter.verifiedAt') }} {{ relation.status === 'published' ? '*' : '' }}
          <t-date-picker v-model="relation.verified_at" format="YYYY-MM-DD" value-type="YYYY-MM-DD" :allow-input="true" />
        </label>
        <label>{{ t('productCenter.evidenceRef') }} {{ relation.status === 'published' ? '*' : '' }}
          <t-input v-model="relation.evidence_ref" placeholder="test-2026-12" />
        </label>
      </template>
      <p v-if="section !== 'overview' && !(section === 'projects' && resource.kind === 'repository')" class="full">{{ t('productCenter.referenceHint') }}</p>
    </div>
    <t-alert v-if="error" theme="error" :message="error" style="margin-top: 10px" />
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { saveProduct, type Compatibility, type Product, type Resource, type Signature, type Version } from '@/api/products'
import { appliesToRelease, isKnowledge, type Section, type Library } from './release'
import ScopeFields from './ScopeFields.vue'

const props = defineProps<{
  product?: Product
  products: Product[]
  section: Section
  index?: number
  libraries: Library[]
}>()
const emit = defineEmits<{ close: []; saved: [Product] }>()
const { t } = useI18n()
const saving = ref(false)
const error = ref('')
const heading = computed(() => {
  if (!props.product) return t('productCenter.create')
  const action = props.section === 'overview' || props.index !== undefined ? t('common.edit') : t('common.add')
  return action + ' · ' + t(`productCenter.${props.section}`)
})

const draft = reactive<Product>(props.product ? JSON.parse(JSON.stringify(props.product)) : {
  id: '', name: '', code: '', aliases: [], models: [], owner: '', description: '',
  revision: 0, enabled: true, resources: [], versions: [], signatures: [], compatibilities: [],
})
const row = props.index ?? -1
const version = reactive<Version>(draft.versions[row] ?? {
  id: '', version: '', series: '', branch: '', build: '', model: '', released_at: '',
  status: 'draft', changes: '', evidence_ref: '', modules: [],
})
const locked = props.section === 'versions' && !!version.id && version.status !== 'draft'
const pinnedCount = locked ? version.modules.length : 0
// Only a release already imported by the server may keep an unknown date.
const prior = props.product?.versions[row]
const indexPrefix = 'git:release-component-index:'
const indexedRelease = locked && draft.id === 'nsag' && !version.branch && !version.model && !version.build
  && /^7\.0\.(0|[1-9]\d{0,9})\.(0|[1-9]\d{0,9})$/.test(version.version)
  && version.evidence_ref === indexPrefix + version.version
const dateRequired = computed(() => {
  if (version.status === 'draft') return false
  if (version.evidence_ref?.startsWith(indexPrefix)) return !indexedRelease || !!prior?.released_at
  return !version.modules.some(m => m.module_id === draft.id && m.repository_ref === draft.id && m.ref === 'refs/tags/' + version.version)
})
const resource = reactive<Resource>(draft.resources[row] ?? {
  kind: props.section === 'knowledge' ? 'document' : 'repository', ref: '', purpose: 'answer', scope: { all: true },
})
const repositoryPinned = props.section === 'projects' && resource.kind === 'repository'
  && draft.versions.some(v => v.status !== 'draft' && v.modules.some(m => m.repository_ref === resource.ref))
const sourceEnabled = computed({
  get: () => !resource.source_disabled,
  set: (enabled: boolean) => { resource.source_disabled = !enabled },
})
const signature = reactive<Signature>(draft.signatures[row] ?? { kind: 'menu', pattern: '', evidence_ref: '', scope: { all: true } })
const relation = reactive<Compatibility>(draft.compatibilities[row] ?? {
  id: '', related_product_id: '', usage: '', scope: { all: true }, related_scope: { all: true },
  result: 'supported', conditions: [], evidence_ref: '', verified_at: '', status: 'draft',
})
const names = (p: Product) => [p.name, p.code, ...p.aliases, ...p.models].map(s => s.trim().toLowerCase()).filter(Boolean)
const ambiguous = computed(() => props.products.filter(p => p.id !== draft.id &&
  names(p).some(s => names(draft).includes(s))).map(p => p.code))
const choices = (keys: string[]) => keys.map(value => ({ value, label: t(`productCenter.${value}`) }))
const kbOptions = computed(() => props.libraries.map(kb => ({
  value: kb.id, label: kb.name + ' · ' + t(`productCenter.${kb.type || 'document'}`),
})))
const others = computed(() => props.products.filter(p => p.id !== draft.id).map(p => ({ value: p.id, label: p.code + ' · ' + p.name })))
const repositories = computed(() => draft.resources.filter(r => r.kind === 'repository' && appliesToRelease(r.scope, version.version))
  .map(r => ({ value: r.ref, label: r.ref })))
const effectiveKB = computed(() => draft.resources.filter(r => isKnowledge(r) && appliesToRelease(r.scope, version.version))
  .map(r => props.libraries.find(kb => kb.id === r.ref)?.name || r.ref))

function selectKB(value: unknown) {
  resource.kind = props.libraries.find(kb => kb.id === value)?.type || 'document'
  if (resource.kind === 'faq') resource.purpose = 'answer'
}
function addModule() {
  version.modules.push({ module_id: '', repository_ref: '', ref: '', commit_sha: '' })
}

function validGitPath(path: string) {
  return path.length <= 512 && !path.includes('..') && path.split('/').every(part =>
    /^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$/.test(part) && !part.endsWith('.') && !part.endsWith('.lock'))
}

function validGitRef(ref: string) {
  return /^refs\/(heads|tags)\//.test(ref) && validGitPath(ref)
}

function projectResource(): Resource {
  if (repositoryPinned && (resource.kind !== 'repository' || resource.ref !== props.product?.resources[row].ref)) {
    throw new Error(t('productCenter.releaseLocked'))
  }
  const { git_url, git_ref, source_disabled, ...base } = resource
  if (resource.kind !== 'repository') return base
  const item = source_disabled ? { ...base, source_disabled } : base
  const url = git_url?.trim()
  const ref = git_ref?.trim()
  if (!url) return item
  const path = /^(?:https:\/\/[a-zA-Z0-9][a-zA-Z0-9.-]*\/|git@[a-zA-Z0-9][a-zA-Z0-9.-]*:)(.+\/.+)$/.exec(url)?.[1]
  if (url.length > 768 || !path || !validGitPath(path)) throw new Error(t('productCenter.invalidGitURL'))
  if (ref && ref !== 'HEAD' && !validGitRef(ref)) {
    throw new Error(t('productCenter.invalidGitRef'))
  }
  return { ...item, git_url: url, ...(ref && { git_ref: ref }) }
}

async function submit() {
  if (saving.value) return
  const next = { ...draft }
  const upsert = <T,>(items: T[], item: T) => row < 0 ? [...items, item] : items.map((v, i) => i === row ? item : v)
  saving.value = true
  error.value = ''
  try {
    switch (props.section) {
      case 'versions':
        if ((indexedRelease || version.evidence_ref?.startsWith(indexPrefix)) && version.evidence_ref !== prior?.evidence_ref) {
          throw new Error(`${t('productCenter.evidenceRef')} · git:release-component-index · ${t('organization.share.permissionReadonly')}`)
        }
        if (dateRequired.value && !version.released_at) {
          throw new Error(`${t('productCenter.releasedAt')} · ${t('mcpMetadata.required')}`)
        }
        if (version.status !== 'draft') {
          for (const m of version.modules.slice(pinnedCount)) {
            const online = draft.resources.some(r => r.kind === 'repository' && r.ref === m.repository_ref
              && r.git_url?.trim() && !r.source_disabled)
            if (online && !validGitRef(m.ref)) {
              throw new Error(t('productCenter.invalidModuleGitRef', { module: m.module_id || m.repository_ref }))
            }
          }
        }
        next.versions = upsert(draft.versions, version)
        break
      case 'signatures': next.signatures = upsert(draft.signatures, signature); break
      case 'projects': next.resources = upsert(draft.resources, projectResource()); break
      case 'knowledge': next.resources = upsert(draft.resources, resource); break
      case 'compatibilities': next.compatibilities = upsert(draft.compatibilities, relation); break
    }
    const saved = await saveProduct(next)
    MessagePlugin.success(t('common.saveSuccess'))
    emit('saved', saved)
  } catch (e) {
    const failure = e as { status?: number; message?: string }
    error.value = failure.status === 409 && draft.id ? t('productCenter.stale') : failure.message || t('common.saveFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped lang="less">
.edit-grid, .module { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
.edit-grid { max-height: 62vh; overflow: auto; padding: 4px 4px 12px; }
.module { padding: 12px; border: 1px solid var(--td-component-stroke); border-radius: var(--app-radius-md); }
.module > button { justify-self: start; }
label { display: grid; gap: 5px; align-content: start; }
.full { grid-column: 1 / -1; }
.line { display: flex; align-items: center; justify-content: space-between; }
p { margin: 0; color: var(--td-text-color-secondary); overflow-wrap: anywhere; }
.warning { color: var(--td-warning-color); }
:deep(.t-date-picker) { width: 100%; }
@media (max-width: 570px) { .edit-grid, .module { grid-template-columns: minmax(0, 1fr); } }
</style>
