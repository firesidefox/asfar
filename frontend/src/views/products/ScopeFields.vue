<template>
  <fieldset>
    <legend>{{ label }}</legend>
    <t-checkbox :checked="!!scope.all" @change="changeAll">{{ t('productCenter.allReleases') }}</t-checkbox>
    <div v-if="!scope.all" class="scope-grid">
      <label>{{ t('productCenter.series') }}
        <t-tag-input v-model="scope.series" placeholder="7.x" clearable />
      </label>
      <label>{{ t('productCenter.include') }}
        <t-tag-input v-model="scope.include" placeholder="7.0.29.2" clearable />
      </label>
      <label>{{ t('productCenter.from') }}<t-input v-model="scope.from" placeholder="7.0.1" /></label>
      <label>{{ t('productCenter.until') }}<t-input v-model="scope.until" placeholder="7.1.0" /></label>
    </div>
    <label>{{ t('productCenter.exclude') }}
      <t-tag-input v-model="scope.exclude" :placeholder="t('productCenter.tagHint')" clearable />
    </label>
  </fieldset>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { Scope } from '@/api/products'

defineProps<{ label: string }>()
const scope = defineModel<Scope>({ required: true })
const { t } = useI18n()

function changeAll(value: boolean) {
  scope.value = { all: value, exclude: scope.value.exclude ?? [] }
}
</script>

<style scoped lang="less">
fieldset { border-radius: var(--app-radius-md); border: 1px solid var(--td-component-stroke); padding: 12px; margin: 0; min-width: 0; }
legend { color: var(--td-text-color-primary); font-weight: 600; }
.scope-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(216px, 100%), 1fr)); gap: 0 12px; }
label { display: grid; gap: 5px; margin-top: 10px; min-width: 0; }
</style>
