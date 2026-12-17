<template>
  <t-drawer :visible="true" :header="product.code + ' · ' + t('productCenter.review')" :close-on-overlay-click="false"
    size="min(640px, 97vw)" attach="body" @close="!saving && emit('close')">
    <t-loading v-if="loading" :text="t('common.loading')" />
    <div v-else-if="!sheet" class="state">
      <span role="alert">{{ error }}</span>
      <t-button variant="outline" @click="load">{{ t('common.retry') }}</t-button>
    </div>
    <div v-else-if="!items.length" class="state">{{ t('common.noData') }}</div>
    <section v-else class="review">
      <div class="summary">
        <span>{{ t('productCenter.' + resource.kind) }} · {{ t('productCenter.' + resource.purpose) }}</span>
        <span>{{ t('productCenter.scope') }} · {{ scopeLabel(resource.scope, t('productCenter.allReleases'), t('productCenter.exclude')) }}</span>
      </div>
      <div class="picker">
        <t-button variant="outline" shape="square" theme="default" :title="t('common.back')" :aria-label="t('common.back')"
          :disabled="index === 0" @click="index--"><t-icon name="chevron-left" /></t-button>
        <t-select v-model="index" :options="options" filterable :disabled="saving" />
        <t-button variant="outline" shape="square" theme="default" :title="t('common.next')" :aria-label="t('common.next')"
          :disabled="index === items.length - 1" @click="index++"><t-icon name="chevron-right" /></t-button>
      </div>
      <template v-if="active">
        <div class="title">
          <t-tag v-if="active.changed" theme="warning" variant="light" size="small">{{ label('changed') }}</t-tag>
          <strong>{{ active.title }}</strong>
        </div>
        <div :key="active.id" class="content" tabindex="0">{{ active.content }}</div>
        <template v-if="active.kind === 'faq'">
          <div v-if="active.aliases?.length" class="notes">
            <b>{{ t('knowledgeEditor.faq.similarQuestions') }}</b>
            <span v-for="alias in active.aliases" :key="alias">{{ alias }}</span>
          </div>
          <div v-if="active.negatives?.length" class="notes">
            <b>{{ t('knowledgeEditor.faq.negativeQuestions') }}</b>
            <span v-for="term in active.negatives" :key="term">{{ term }}</span>
          </div>
        </template>
        <template v-if="active.kind === 'wiki'">
          <div class="notes">
            <b>{{ label('sources') }}</b>
            <button v-for="id in active.source_documents" :key="id" class="source" type="button"
              :disabled="!byID.has(id)" @click="showSource(id)">
              <t-icon :name="byID.get(id)?.approved ? 'check-circle' : 'time'" />{{ byID.get(id)?.title || id }}
            </button>
            <span v-if="!sourcesReady(active)" class="warning">{{ label('missing') }}</span>
            <span v-else>{{ label('navigation') }}</span>
          </div>
          <label v-if="active.approved && canMap(active)" class="notes">
            {{ label('reference') }}
            <t-input v-model="active.passage_ref" clearable :maxlength="128" placeholder="wiki-logs/w1/p1" />
          </label>
        </template>
        <t-checkbox v-model="active.approved" :disabled="saving || (!active.approved && !sourcesReady(active))">
          {{ label('approve') }}
        </t-checkbox>
        <div v-if="active.kind === 'document' && active.approved" :key="'publication-' + active.id" class="notes">
          <strong>{{ label('publication') }}</strong>
          <t-radio-group v-model="active.publication" :disabled="saving">
            <t-radio value="full">{{ label('full') }}</t-radio>
            <t-radio value="excerpt">{{ label('excerpt') }}</t-radio>
          </t-radio-group>
          <template v-if="active.publication === 'excerpt'">
            <t-textarea v-model="active.excerpt" :disabled="saving" :autosize="{ minRows: 3, maxRows: 8 }"
              :aria-label="label('excerpt')" :placeholder="label('excerptHint')" />
            <span>{{ label('excerptHint') }} · {{ excerptBytes(active.excerpt || '') }} / 4096 B</span>
          </template>
          <span v-else-if="!active.publication" class="warning">{{ label('choosePublication') }}</span>
        </div>
        <ScopeFields v-if="active.approved" :key="'scope-' + active.id" v-model="active.scope" :label="t('productCenter.scope') + ' *'" />
      </template>
    </section>

    <template #footer>
      <div v-if="error && sheet" class="error" role="alert">
        {{ error }}
        <t-button v-if="stale" variant="text" theme="primary" size="small" @click="load">{{ t('common.refresh') }}</t-button>
      </div>
      <div class="actions">
        <span v-if="sheet">{{ label('approved') }} {{ selected.length }} / {{ items.length }}</span>
        <t-button variant="outline" theme="default" :disabled="saving" @click="emit('close')">{{ t('common.cancel') }}</t-button>
        <t-popconfirm v-if="confirmation" :content="confirmation" theme="warning" @confirm="submit(true)">
          <t-button theme="primary" :loading="saving" :disabled="stale">{{ t('common.save') }}</t-button>
        </t-popconfirm>
        <t-button v-else theme="primary" :loading="saving" :disabled="stale || loading || !selected.length" @click="submit()">
          {{ t('common.save') }}
        </t-button>
      </div>
    </template>
  </t-drawer>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { post, put } from '@/utils/request'
import type { Product, Resource, Scope } from '@/api/products'
import ScopeFields from './ScopeFields.vue'
import { scopeLabel } from './release'

interface Entry {
  id: string
  kind: 'faq' | 'document' | 'wiki'
  title: string
  content: string
  excerpt?: string
  publication?: 'full' | 'excerpt'
  aliases?: string[]
  negatives?: string[]
  approved: boolean
  changed: boolean
  scope: Scope
  sources?: { id: string; revision: string }[]
  source_documents?: string[]
  passage_ref?: string
}
interface Sheet { revision: number; fingerprint: string; items: Entry[] }
interface Response { success: boolean; data: Sheet; message?: string }

const props = defineProps<{ product: Product; resource: Resource }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const { t } = useI18n({ useScope: 'global' })
const { t: label } = useI18n({ useScope: 'local', messages: {
  'zh-CN': {
    publication: '发布内容', full: '全文', excerpt: '仅发布摘录', excerptHint: '请从同一分块复制连续原文。',
    choosePublication: '原文已变更，请重新选择发布内容。', invalidExcerpt: '请核对摘录。须为同一分块的连续原文，最多 4096 字节。', expand: '将有 {count} 份文档从仅发布摘录改为发布全文，确认继续？',
    changed: '原文有变更，请重新审核', sources: '来源文档', missing: '请先批准全部来源文档。', navigation: '没有段落引用时，Wiki 只用于导航。',
    reference: '段落引用（可选）', approve: '已核对内容，批准用于本产品', approved: '已选', scope: '请选择适用版本或明确勾选通用。', withdraw: '保存后将撤回 {count} 项已发布的资料，是否继续？',
  },
  'zh-TW': {
    publication: '發布內容', full: '全文', excerpt: '只發布摘錄', excerptHint: '請從同一分塊複製連續原文。',
    choosePublication: '原文已變更，請重新選擇發布內容。', invalidExcerpt: '請核對摘錄。須為同一分塊的連續原文，最多 4096 位元組。', expand: '將有 {count} 份文件由摘錄改為發布全文，確認繼續？',
    changed: '原文有變更，請重新審核', sources: '來源文件', missing: '請先核准所有來源文件。', navigation: '沒有段落引用時，Wiki 僅用於導覽。',
    reference: '段落引用（選填）', approve: '已核對內容，核准用於本產品', approved: '已選', scope: '請選擇適用版本或明確勾選通用。', withdraw: '儲存後將撤回 {count} 項已發布資料，是否繼續？',
  },
  'en-US': {
    publication: 'Content to publish', full: 'Full document', excerpt: 'Excerpt only', excerptHint: 'Copy a continuous passage from a single chunk.',
    choosePublication: 'The source changed. Choose what to publish again.', invalidExcerpt: 'Copy an exact passage from one chunk, up to 4096 bytes.', expand: 'Publish the full text of {count} previously excerpted documents?',
    changed: 'Source changed. Review again.', sources: 'Source documents', missing: 'Approve every source document first.', navigation: 'Without a passage reference, Wiki pages are for navigation only.',
    reference: 'Passage reference (optional)', approve: 'Reviewed and approved for this product', approved: 'Selected', scope: 'Choose the applicable versions or explicitly select all versions.', withdraw: 'Withdraw {count} published items when saving?',
  },
  'ja-JP': {
    publication: '公開内容', full: '全文', excerpt: '抜粋のみ', excerptHint: '同じチャンクから連続した原文をコピーしてください。',
    choosePublication: '原文が変更されました。公開内容を選び直してください。', invalidExcerpt: '同じチャンクから連続した原文を4096バイト以内でコピーしてください。', expand: '抜粋のみを公開していた文書 {count} 件を全文公開しますか？',
    changed: '原文が変更されました。再確認してください。', sources: '参照元', missing: '先にすべての参照元を承認してください。', navigation: '段落の参照がない Wiki は案内専用です。',
    reference: '段落の参照（任意）', approve: '確認済み。この製品での使用を承認', approved: '選択済み', scope: '対象バージョンまたは全バージョンを選択してください。', withdraw: '保存時に公開済みの {count} 件を取り下げますか？',
  },
  'ko-KR': {
    publication: '게시할 내용', full: '전체 문서', excerpt: '발췌문만', excerptHint: '하나의 청크에서 연속된 원문을 복사하세요.',
    choosePublication: '원문이 변경되었습니다. 게시할 내용을 다시 선택하세요.', invalidExcerpt: '하나의 청크에서 연속된 원문을 4096바이트 이내로 복사하세요.', expand: '발췌문만 게시했던 문서 {count}개의 전체 내용을 게시할까요?',
    changed: '원문이 변경되었습니다. 다시 검토하세요.', sources: '출처 문서', missing: '먼저 모든 출처 문서를 승인하세요.', navigation: '단락 참조가 없는 Wiki는 탐색용으로만 사용합니다.',
    reference: '단락 참조 (선택)', approve: '검토 완료 및 이 제품에 사용 승인', approved: '선택', scope: '적용할 버전 또는 모든 버전을 선택하세요.', withdraw: '저장 시 게시된 {count}개 항목을 철회하시겠습니까?',
  },
  'ru-RU': {
    publication: 'Публикуемый текст', full: 'Весь документ', excerpt: 'Только фрагмент', excerptHint: 'Скопируйте непрерывный отрывок из одного блока.',
    choosePublication: 'Источник изменился. Выберите текст для публикации заново.', invalidExcerpt: 'Скопируйте точный отрывок из одного блока длиной до 4096 байт.', expand: 'Опубликовать целиком документы, ранее опубликованные частично ({count})?',
    changed: 'Источник изменился. Проверьте ещё раз.', sources: 'Документы-источники', missing: 'Сначала одобрите все источники.', navigation: 'Без ссылки на фрагмент Wiki служит только для навигации.',
    reference: 'Ссылка на фрагмент (необязательно)', approve: 'Проверено и одобрено для этого продукта', approved: 'Выбрано', scope: 'Укажите версии или явно выберите все версии.', withdraw: 'Снять с публикации {count} материалов при сохранении?',
  },
} })

const url = computed(() => `/api/v1/support/products/${encodeURIComponent(props.product.id)}/review`)
const binding = computed(() => ({ kb_id: props.resource.ref, purpose: props.resource.purpose }))
const sheet = ref<Sheet>()
const items = ref<Entry[]>([])
const index = ref(0)
const active = computed(() => items.value[index.value])
const selected = computed(() => items.value.filter(item => item.approved))
const byID = computed(() => new Map(items.value.map(item => [item.id, item])))
const removed = computed(() => sheet.value?.items.filter(item => item.approved && !byID.value.get(item.id)?.approved).length || 0)
const expanded = computed(() => sheet.value?.items.filter(item => {
  const next = byID.value.get(item.id)
  return item.excerpt && next?.approved && next.publication === 'full'
}).length || 0)
const confirmation = computed(() => [
  removed.value && label('withdraw', { count: removed.value }),
  expanded.value && label('expand', { count: expanded.value }),
].filter(Boolean).join(' '))
const options = computed(() => items.value.map((item, i) => ({
  value: i, label: `${i + 1} · ${item.kind === 'wiki' ? 'Wiki' : t('productCenter.' + item.kind)} · ${item.title}${item.approved && item.publication === 'excerpt' ? ' · ' + label('excerpt') : ''}${item.approved ? ' ✓' : ''}`,
})))
const saving = ref(false)
const loading = ref(false)
const stale = ref(false)
const error = ref('')

function showSource(id: string) {
  index.value = items.value.findIndex(item => item.id === id)
}
function sourcesReady(item: Entry) {
  if (item.kind !== 'wiki') return true
  return !!item.source_documents?.length && item.source_documents.every(id => byID.value.get(id)?.approved)
}
function canMap(item: Entry) {
  return item.kind === 'wiki' && item.sources?.length === 1 && !/[\r\n]/.test(item.content.trim())
}

function excerptBytes(text: string) {
  return encodeURIComponent(text).replace(/%[\dA-F]{2}/g, '_').length
}

watch([url, binding], load, { immediate: true })

async function load() {
  const target = binding.value
  const path = url.value
  loading.value = true
  error.value = ''
  stale.value = false
  sheet.value = undefined
  items.value = []
  index.value = 0
  try {
    const res = await post<Response>(path, target)
    if (!res.success) throw new Error(res.message)
    if (path !== url.value || target !== binding.value) return
    sheet.value = res.data
    items.value = res.data.items.map((item): Entry => ({
      ...item, scope: { ...item.scope },
      publication: item.kind !== 'document' || item.changed ? undefined : item.excerpt ? 'excerpt' : 'full',
    }))
  } catch (e) {
    if (path === url.value && target === binding.value) error.value = (e as Error).message || t('common.operationFailed')
  } finally {
    if (path === url.value && target === binding.value) loading.value = false
  }
}

async function submit(confirmed = false) {
  if (!sheet.value || saving.value || stale.value || (expanded.value && !confirmed)) return
  error.value = ''
  for (const item of selected.value) {
    const s = item.scope
    const valid = (s.all || s.series?.length || s.include?.length || !!s.from) && !!s.from === !!s.until
    if (!valid || !sourcesReady(item)) {
      showSource(item.id)
      error.value = label(valid ? 'missing' : 'scope')
      return
    }
    if (item.kind === 'document' && !item.publication) {
      showSource(item.id)
      error.value = label('choosePublication')
      return
    }
    if (item.publication === 'excerpt' && (!item.excerpt?.trim() ||
      !item.content.includes(item.excerpt) || excerptBytes(item.excerpt) > 4096)) {
      showSource(item.id)
      error.value = label('invalidExcerpt')
      return
    }
  }
  saving.value = true
  try {
    const { revision, fingerprint } = sheet.value
    const res = await put<Response>(url.value, {
      ...binding.value, revision, fingerprint,
      items: selected.value.map(item => ({
        id: item.id, scope: item.scope,
        ...(item.publication === 'excerpt' ? { excerpt: item.excerpt } : {}),
        ...(canMap(item) && item.passage_ref?.trim() ? { source_id: item.sources![0].id, passage_ref: item.passage_ref.trim() } : {}),
      })),
    })
    if (!res.success) throw new Error(res.message)
    MessagePlugin.success(t('common.saveSuccess'))
    emit('saved')
  } catch (e) {
    const failure = e as { status?: number; message?: string }
    stale.value = failure.status === 409
    error.value = stale.value ? t('productCenter.stale') : failure.message || t('common.saveFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped lang="less">
.review { display: grid; gap: 16px; overflow-wrap: anywhere; min-width: 0; grid-template-columns: minmax(0, 1fr); }
.state { display: flex; gap: 12px; align-items: center; justify-content: center; padding: 48px 0; }
.summary, .actions, .title { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
.summary, .actions span { color: var(--td-text-color-secondary); font-size: 13px; }
.summary { justify-content: space-between; }
.picker { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; gap: 8px; }
.content { max-height: 35vh; overflow: auto; white-space: pre-wrap; line-height: 1.7; padding: 16px; background: var(--td-bg-color-secondarycontainer); border-radius: var(--app-radius-md); }
.notes { display: grid; gap: 6px; color: var(--td-text-color-secondary); }
.source { background: transparent; border: 0; padding: 0; justify-self: start; color: var(--td-brand-color); cursor: pointer; text-align: start; }
.source .t-icon { margin-inline-end: 6px; }
.actions { justify-content: flex-end; }
.actions span { margin-inline-end: auto; }
.warning { color: var(--td-warning-color); }
.error { color: var(--td-error-color); margin-bottom: 10px; text-align: start; }
</style>
