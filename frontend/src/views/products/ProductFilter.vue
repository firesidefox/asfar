<template>
  <div v-if="items.length" class="product-filter">
    <t-select v-model="productId" clearable filterable :placeholder="t('productCenter.productFilter')"
      :options="options" :aria-label="t('productCenter.productFilter')" @change="version = ''" />
    <t-select v-if="versions.length" v-model="version" clearable filterable
      :placeholder="t('productCenter.version')" :aria-label="t('productCenter.version')" :options="versions" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { listProducts, type Product } from '@/api/products'

const { t } = useI18n()
const auth = useAuthStore()
const items = ref<Product[]>([])
const productId = defineModel<string>('productId')
const version = defineModel<string>('version')
const emit = defineEmits<{ loaded: [Product[]] }>()

const options = computed(() => [
  { value: '*', label: t('productCenter.unbound') },
  ...items.value.map(p => ({ value: p.id, label: p.code + ' · ' + p.name })),
])
const versions = computed(() => {
  const p = items.value.find(item => item.id === productId.value)
  return [...new Set(p?.versions.map(v => v.version))].map(value => ({ label: value, value }))
})

watch([() => auth.effectiveTenantId, () => auth.hasRole('admin')], async ([, admin], _, cleanup) => {
  let current = true
  cleanup(() => { current = false })
  items.value = []
  emit('loaded', [])
  productId.value = ''
  version.value = ''
  if (!admin) return
  // The KB page must still work if the support service is unavailable.
  const rows = await listProducts().catch(() => [])
  if (current) {
    items.value = rows
    emit('loaded', rows)
  }
}, { immediate: true })
</script>

<style scoped>
.product-filter { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 10px; }
.product-filter > * { max-width: min(220px, 100%); }
</style>
