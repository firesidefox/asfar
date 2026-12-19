<template>
  <t-loading v-if="loading" size="small" />
  <t-button v-else-if="loadFailed" variant="text" theme="danger" size="small" @click="load()">
    {{ t('model.loadFailed') }} · {{ t('common.retry') }}
  </t-button>
  <t-button v-else theme="primary" variant="text" size="small" :disabled="!canEdit" @click="edit">
    <span class="current" :title="label">{{ t('support.agentModel') }} · {{ label }}</span> <t-icon name="edit" />
  </t-button>
  <t-dialog v-if="visible" :visible="true" width="min(500px, 94vw)" :header="t('support.agentModel') + ' · ' + agentId"
    :confirm-btn="{ content: t('common.save'), loading: saving, disabled: !canSave }"
    :cancel-btn="t('common.cancel')" :close-on-overlay-click="false"
    @confirm="save" @close="!saving && (visible = false)">
    <p>{{ t('support.modelHint') }}</p>
    <t-select v-model="selected" filterable :options="options" :disabled="!canEdit"
      :placeholder="t('model.selectModelPlaceholder')" :aria-label="t('support.agentModel')" />
    <p v-if="!options.length" class="warning">{{ t('support.noModels') }}</p>
    <div class="links">
      <t-button theme="primary" variant="text" size="small" :disabled="!canEdit" @click="manage()">
        {{ t('settings.modelManagement') }}
      </t-button>
      <t-button theme="primary" variant="text" size="small" :disabled="!canEdit" @click="manage('tencent')">
        {{ t('support.addTokenPlan') }}
      </t-button>
      <t-button theme="primary" variant="text" size="small" :disabled="!canEdit" @click="manage('aliyun')">
        {{ t('support.addAliyunTokenPlan', { model: modelPresets.aliyun.model_name }) }}
      </t-button>
      <t-button theme="primary" variant="text" size="small" :disabled="!canEdit" @click="manage('deepseek')">
        {{ t('support.addDeepSeekFlash') }}
      </t-button>
      <t-button theme="primary" variant="text" size="small" :disabled="!canEdit" @click="manage('minimax')">
        {{ t('support.addMiniMaxFlash', { model: modelPresets.minimax.model_name }) }}
      </t-button>
    </div>
    <div class="image-setting">
      <span>{{ t('support.directImages') }}</span>
      <t-switch v-model="directImages" :disabled="!canEdit" :aria-label="t('support.directImages')" />
    </div>
    <p class="image-hint">{{ t('support.directImagesHint') }}</p>
    <t-alert v-if="error" theme="error" :message="error" />
  </t-dialog>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { getAgentById, updateAgentModel, type SupportModelUpdate } from '@/api/agent'
import { listModels, type ModelConfig } from '@/api/model'
import { useAssistantStore } from '@/stores/assistant'
import { useAuthStore } from '@/stores/auth'
import { useUIStore } from '@/stores/ui'
import { emitAssistantDataChange } from '@/utils/assistantDataChange'

const props = defineProps<{ agentId: string }>()
const { t } = useI18n()
const auth = useAuthStore()
const ui = useUIStore()
const assistant = useAssistantStore()
const modelPresets = {
  tencent: { provider: 'generic', model_name: 'hy4', base_url: 'https://tokenhub.tencentmaas.com/plan/v3' },
  aliyun: {
    provider: 'generic', model_name: 'qwen3.8-flash', supports_vision: true,
    base_url: 'https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1',
  },
  deepseek: { provider: 'deepseek', model_name: 'deepseek-flash', base_url: 'https://api.deepseek.com', supports_vision: true },
  minimax: { provider: 'minimax', model_name: 'MiniMax-M3.1-Flash', base_url: 'https://api.minimax.cn/v1', supports_vision: true },
}
const models = ref<ModelConfig[]>([])
const tenantId = ref<number>()
const current = ref('')
const selected = ref('')
const currentDirectImages = ref(false)
const directImages = ref(false)
const loading = ref(true)
const loadFailed = ref(false)
const visible = ref(false)
const saving = ref(false)
const error = ref('')

// Match cmd/aftersales-bot/agent_model.go. Only credential presence is exposed by the model API.
function compatible(model: ModelConfig) {
  if (!model.id || !model.name.trim() || model.is_builtin || model.tenant_id !== auth.effectiveTenantId ||
      model.type !== 'KnowledgeQA' || model.status !== 'active') return false
  const url = model.parameters.base_url || ''
  const base = url.replace(/\/$/, '')
  const hasKey = model.credentials?.api_key?.configured
  if (model.source === 'local') return !hasKey && (!url || base === 'http://127.0.0.1:11434/v1')
  if (model.source !== 'remote' || !hasKey) return false
  return base === 'https://api.openai.com/v1' || base === modelPresets.deepseek.base_url + '/v1' ||
    Object.values(modelPresets).some(preset => preset.base_url === base)
}
function modelName(model: ModelConfig) {
  return model.display_name && model.display_name !== model.name ? `${model.display_name} (${model.name})` : model.name
}
const options = computed(() => models.value.filter(compatible).map(m => ({ label: modelName(m), value: m.id! })))
const label = computed(() => {
  if (!current.value) return t('support.serviceDefault')
  const model = models.value.find(m => m.id === current.value)
  return model && compatible(model) ? modelName(model) : t('support.unavailableModel', { name: model ? modelName(model) : current.value })
})
const canEdit = computed(() => !loading.value && !saving.value && !loadFailed.value &&
  auth.hasRole('admin') && tenantId.value === auth.effectiveTenantId)
const changes = computed<SupportModelUpdate>(() => {
  const patch: SupportModelUpdate = {}
  if (selected.value && selected.value !== current.value) patch.model_id = selected.value
  if (directImages.value !== currentDirectImages.value) patch.support_direct_images = directImages.value
  return patch
})
const canSave = computed(() => canEdit.value && Object.keys(changes.value).length > 0 &&
  (!changes.value.model_id || options.value.some(o => o.value === changes.value.model_id)))

async function load() {
  loading.value = true
  loadFailed.value = false
  try {
    const [agent, rows] = await Promise.all([getAgentById(props.agentId), listModels('KnowledgeQA')])
    if (!agent.data.tenant_id || agent.data.tenant_id !== auth.effectiveTenantId || agent.data.is_builtin) {
      loadFailed.value = true
      return
    }
    models.value = [...rows]
    tenantId.value = agent.data.tenant_id
    current.value = agent.data.config.model_id || ''
    currentDirectImages.value = agent.data.config.support_direct_images === true
    resetDraft()
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}
onMounted(load)

function resetDraft() {
  selected.value = options.value.some(o => o.value === current.value) ? current.value : ''
  directImages.value = currentDirectImages.value
}

function edit() {
  if (!canEdit.value) return
  resetDraft()
  error.value = ''
  visible.value = true
}

let returnToModel = false
function manage(preset?: keyof typeof modelPresets) {
  visible.value = false
  returnToModel = true
  if (preset) assistant.setPageDraft({ kind: 'model', draft: {
    type: 'chat', source: 'remote', ...modelPresets[preset],
  } })
  ui.openSettings('models', 'knowledgeqa')
}
watch(() => ui.showSettingsModal, async open => {
  if (open || !returnToModel) return
  returnToModel = false
  await load()
  if (!loadFailed.value) edit()
})

async function save() {
  if (!canSave.value) return
  saving.value = true
  error.value = ''
  try {
    const patch = changes.value
    const { data } = await updateAgentModel(props.agentId, patch)
    current.value = data.config.model_id || ''
    currentDirectImages.value = data.config.support_direct_images === true
    if ((patch.model_id && current.value !== patch.model_id) ||
        (patch.support_direct_images !== undefined && currentDirectImages.value !== patch.support_direct_images)) {
      throw new Error(t('common.saveFailed'))
    }
    visible.value = false
    emitAssistantDataChange({ area: 'agent', operation: 'agent.update', ids: { agent_id: [props.agentId] } })
    MessagePlugin.success(t('common.saveSuccess'))
  } catch (e) {
    resetDraft()
    error.value = (e as Error)?.message || t('common.saveFailed')
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
p { margin: 0 0 12px; }
.current { max-width: min(360px, 67vw); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.warning { color: var(--td-warning-color-active); margin-top: 10px; }
.links { display: flex; gap: 8px; flex-wrap: wrap; margin: 10px -6px 0; }
.image-setting { display: flex; align-items: center; justify-content: space-between; gap: 12px; border-top: 1px solid var(--td-component-stroke); padding-top: 16px; margin: 16px 0 6px; }
.image-hint { font-size: 13px; color: var(--td-text-color-secondary); }
</style>
