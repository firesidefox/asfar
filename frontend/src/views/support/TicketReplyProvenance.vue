<template>
  <details v-if="record" class="provenance">
    <summary>{{ labels.title }}<span v-if="record.sources?.length"> · {{ labels.count(record.sources.length) }}</span></summary>
    <dl>
      <dt>{{ labels.runtime }}</dt>
      <dd v-if="record.runtime_called">
        {{ record.model || labels.called }}
        <span v-if="record.runtime_failed" class="call-error"> · {{ labels.error }}</span>
      </dd>
      <dd v-else>{{ labels.skipped }}</dd>
      <template v-for="version in versions" :key="version.label">
        <dt>{{ version.label }}</dt>
        <dd>
          <button type="button" :title="`${labels.copy} · ${version.id}`" :aria-label="`${version.label} · ${labels.copy}`"
            @click="copyWithToast(version.id, 'common.copied')">
            <code>{{ version.id.slice(0, 12) }}</code><t-icon name="copy" size="13px" />
          </button>
        </dd>
      </template>
      <dt>{{ labels.guidance }}</dt>
      <dd><code>{{ record.guidance }}</code></dd>
      <dt>{{ labels.sources }}</dt>
      <dd v-if="record.sources?.length" class="digests">
        <code v-for="digest in record.sources" :key="digest">{{ digest }}</code>
      </dd>
      <dd v-else>{{ labels.unrecorded }}</dd>
    </dl>
  </details>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TicketReply } from '@/api/support'
import { copyWithToast } from '@/utils/clipboard'

const props = defineProps<{ reply: TicketReply }>()
const { locale } = useI18n()
const labels = computed(() => locale.value.startsWith('zh') ? {
  title: '答复依据', count: (n: number) => `采信 ${n} 段`, runtime: '模型调用', called: '已调用', skipped: '未调用', error: '调用报错',
  publication: '知识发布版本', snapshot: '独立资料快照', guidance: '答复规则', sources: '文段标识', unrecorded: '未记录采信文段', copy: '复制完整标识',
} : {
  title: 'Response details', count: (n: number) => `${n} cited passage${n === 1 ? '' : 's'}`, runtime: 'Model call', called: 'Called', skipped: 'Not called', error: 'Call error',
  publication: 'Publication', snapshot: 'Snapshot', guidance: 'Response rules', sources: 'Passage IDs', unrecorded: 'No cited passages recorded', copy: 'Copy full ID',
})

// Use only the archive for this attempt, even when the current publication has changed.
const record = computed(() => props.reply.available ? props.reply.provenance : undefined)
const versions = computed(() => {
  if (!record.value) return []
  const values = [{ label: labels.value.publication, id: record.value.publication }]
  if (record.value.snapshot) values.push({ label: labels.value.snapshot, id: record.value.snapshot })
  return values
})
</script>

<style scoped>
.provenance { border-top: 1px solid var(--td-component-stroke); padding-top: 8px; margin-top: 10px; color: var(--td-text-color-secondary); font-size: 12px; line-height: 1.6; }
summary { cursor: pointer; width: fit-content; }
summary:hover, button:hover { color: var(--td-brand-color); }
summary:focus-visible, button:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: 2px; }
dl { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 5px 14px; margin: 10px 0 0; }
dd { margin: 0; overflow-wrap: anywhere; color: var(--td-text-color-primary); }
button { display: inline-flex; align-items: center; gap: 5px; padding: 0; border: 0; background: none; color: inherit; font: inherit; cursor: pointer; }
.call-error { color: var(--td-warning-color); }
.digests { display: flex; flex-wrap: wrap; gap: 3px 10px; }
</style>
