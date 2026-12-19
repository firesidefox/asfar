<template>
  <button v-if="url" type="button" class="screenshot-preview" :aria-label="label" :title="label" @click="emit('preview', url, label)">
    <img :src="url" :alt="label" decoding="async" @error="imageFailed" />
    <span class="caption"><span>{{ label }}</span><t-icon name="fullscreen" size="15px" /></span>
  </button>
  <div v-else-if="loading" class="screenshot-state" role="status">
    <t-loading size="small" />{{ label }}
  </div>
  <button v-else type="button" class="screenshot-state retry" @click="load">
    <t-icon name="image" />{{ label }} · {{ t('common.retry') }}
  </button>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getTicketImage, getTicketReplyImage } from '@/api/support'

const props = defineProps<{ channelId: string; ticketId: string; turnId: string; number: number; label: string; taskId?: string; attemptNo?: number }>()
const emit = defineEmits<{ preview: [url: string, label: string] }>()
const { t } = useI18n()
const url = ref('')
const loading = ref(true)
let request = 0

function imageFailed() {
  if (url.value) URL.revokeObjectURL(url.value)
  url.value = ''
}

async function load() {
  const current = ++request
  loading.value = true
  try {
    const blob = props.taskId !== undefined && props.attemptNo !== undefined
      ? await getTicketReplyImage(props.channelId, props.ticketId, props.turnId, props.taskId, props.attemptNo, props.number)
      : await getTicketImage(props.channelId, props.ticketId, props.turnId, props.number)
    if (current !== request) return
    imageFailed()
    url.value = URL.createObjectURL(blob)
  } catch {
    if (current === request) imageFailed()
  } finally {
    if (current === request) loading.value = false
  }
}

onMounted(load)
onBeforeUnmount(() => {
  ++request
  imageFailed()
})
</script>

<style scoped>
.screenshot-preview, .screenshot-state {
  display: flex;
  box-sizing: border-box;
  width: 280px;
  max-width: 100%;
  height: 196px;
  border: 1px solid var(--td-component-stroke);
  border-radius: 7px;
  overflow: hidden;
  background: var(--td-bg-color-container);
  color: var(--td-text-color-secondary);
  font: inherit;
}
.screenshot-preview { flex-direction: column; padding: 0; cursor: zoom-in; }
.screenshot-preview img { flex: 1; min-height: 0; width: 100%; object-fit: contain; }
.caption {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 5px 8px;
  flex-shrink: 0;
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  font-size: 12px;
  border-top: 1px solid var(--td-component-stroke);
}
.screenshot-preview:hover, .retry:hover { border-color: var(--td-brand-color); }
.screenshot-preview:focus-visible, .retry:focus-visible { outline: 2px solid var(--td-brand-color); outline-offset: 2px; }
.screenshot-state { align-items: center; justify-content: center; gap: 8px; }
.retry { cursor: pointer; }
</style>
