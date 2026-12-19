import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { reactive } from 'vue'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

const base = 'https://tokenhub.tencentmaas.com/plan/v3'
const aliyun = 'https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1'
function model(id: string, url = base, source = 'remote') {
  return {
    id, name: id, source, tenant_id: 42, type: 'KnowledgeQA', status: 'active',
    parameters: { base_url: url }, credentials: { api_key: { configured: source === 'remote' } },
  }
}

async function setup(t: TestContext, current = 'hy4', directImages?: boolean) {
  const f = fixture(t)
  const models = [
    model('hy4', base + '/'), model('openai', 'https://api.openai.com/v1'),
    model('local', '', 'local'), model('ollama', 'http://127.0.0.1:11434/v1', 'local'),
    model('unknown', base + '/anything'), model('proxy', 'https://api.openai.com.example/v1'),
    model('wrong-port', 'http://127.0.0.1:8080/v1', 'local'),
    { ...model('no-key'), credentials: { api_key: { configured: false } } },
    { ...model('other'), tenant_id: 41 }, { ...model('builtin'), is_builtin: true },
    { ...model('inactive'), status: 'downloading' }, { ...model('wrong-type'), type: 'Embedding' },
  ]
  const calls: unknown[] = []
  const changed: string[] = []
  f.window.addEventListener(f.dataChange.ASSISTANT_DATA_CHANGE_EVENT, event => {
    changed.push(...(event as CustomEvent).detail.ids.agentIds)
  })
  const ui = reactive({ showSettingsModal: false, openSettings(section: string) {
    assert.equal(section, 'models')
    this.showSettingsModal = true
  } })
  const drafts: any[] = []
  const auth = reactive({ effectiveTenantId: 42, hasRole: (role: string): boolean => role === 'admin' })
  const agent = { id: 'support', tenant_id: 42, config: { model_id: current, knowledge_bases: ['kb'], support_direct_images: directImages } }
  const respond = { patch: async (body: object) => ({ data: { ...agent, config: { ...agent.config, ...body } } }) }
  const api = f.evaluate(readFileSync(new URL('../../api/agent/index.ts', import.meta.url), 'utf8'), {
    '../../utils/request': {
      get: async () => ({ data: agent }),
      patch: async (url: string, body: any) => {
        calls.push([url, { ...body }])
        return respond.patch(body)
      },
    },
  })
  const { vm } = f.component(new URL('./AgentModel.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/stores/ui': { useUIStore: () => ui },
    '@/stores/assistant': { useAssistantStore: () => ({ setPageDraft: (d: unknown) => drafts.push(d) }) },
    '@/api/agent': api,
    '@/api/model': { listModels: async (type: string) => { assert.equal(type, 'KnowledgeQA'); return models } },
  }, { agentId: agent.id })
  await flush()
  return { vm, ui, drafts, calls, models, changed, auth, respond, agent }
}

test('screenshots default to local OCR and switching delivery alone patches only the flag', async t => {
  const { vm, calls, changed } = await setup(t)
  vm.edit()
  assert.equal(vm.directImages, false)
  assert.equal(vm.canSave, false)
  vm.directImages = true
  assert.equal(vm.canSave, true)
  const saving = vm.save()
  assert.equal(vm.canSave, false)
  await vm.save()
  await saving
  assert.deepEqual(calls, [['/api/v1/agents/support', { support_direct_images: true }]])
  assert.deepEqual(changed, ['support'])
  vm.edit()
  assert.equal(vm.directImages, true)
  assert.equal(vm.canSave, false)
})

for (const current of ['', 'proxy']) {
  test(`an explicit false can be saved without touching ${current || 'the service default'}`, async t => {
    const { vm, calls } = await setup(t, current, true)
    vm.edit()
    assert.equal(vm.directImages, true)
    vm.directImages = false
    await vm.save()
    assert.deepEqual(calls, [['/api/v1/agents/support', { support_direct_images: false }]])
    assert.equal(vm.current, current)
  })
}

test('model and screenshot changes are saved together without sending unrelated configuration', async t => {
  const { vm, calls } = await setup(t, 'hy4', true)
  vm.edit()
  vm.selected = 'openai'
  vm.directImages = false
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: 'openai', support_direct_images: false }]])
  assert.equal(vm.visible, false)
  assert.equal(vm.current, 'openai')
})

test('changing only the model preserves enabled image delivery', async t => {
  const { vm, calls } = await setup(t, 'hy4', true)
  vm.edit()
  vm.selected = 'openai'
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: 'openai' }]])
  vm.edit()
  assert.equal(vm.directImages, true)
})

test('failed or ignored image updates restore saved values and never claim success', async t => {
  const { vm, respond, agent, changed } = await setup(t)
  vm.edit()
  for (const fail of [true, false]) {
    respond.patch = async () => {
      if (fail) throw new Error('denied')
      return { data: agent }
    }
    vm.directImages = true
    await vm.save()
    assert.equal(vm.directImages, false)
    assert.equal(vm.visible, true)
    assert.equal(vm.canSave, false)
    assert.ok(vm.error)
    assert.deepEqual(changed, [])
  }
})

test('a stale workspace or loss of admin privileges prevents image changes', async t => {
  const { vm, auth, calls } = await setup(t)
  vm.edit()
  vm.directImages = true
  auth.effectiveTenantId = 41
  await vm.save()
  auth.effectiveTenantId = 42
  auth.hasRole = () => false
  await vm.save()
  assert.equal(vm.canSave, false)
  assert.deepEqual(calls, [])
})

test('only compatible active workspace chat models can be bound, using a model-only PATCH', async t => {
  const { vm, calls, changed } = await setup(t)
  assert.equal(vm.current, 'hy4')
  assert.deepEqual(Array.from(vm.options, (o: any) => o.value), ['hy4', 'openai', 'local', 'ollama'])
  vm.selected = 'other'
  await vm.save()
  assert.equal(calls.length, 0)
  vm.selected = 'openai'
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: 'openai' }]])
  assert.equal(vm.current, 'openai')
  assert.deepEqual(changed, ['support'])
})

test('an existing incompatible selection is never silently replaced', async t => {
  const { vm, calls } = await setup(t, 'proxy')
  vm.edit()
  assert.equal(vm.label, 'support.unavailableModel')
  assert.equal(vm.selected, '')
  await vm.save()
  assert.equal(calls.length, 0)
  assert.equal(vm.current, 'proxy')
})

test('Tencent Token Plan setup hands a draft to model management and refreshes choices without binding', async t => {
  const { vm, calls, drafts, ui, models } = await setup(t, '')
  vm.manage('tencent')
  await flush()
  assert.equal(ui.showSettingsModal, true)
  assert.equal(drafts[0].kind, 'model')
  assert.deepEqual({ ...drafts[0].draft }, {
    type: 'chat', source: 'remote', provider: 'generic', model_name: 'hy4', base_url: base,
  })
  models.push(model('added'))
  ui.showSettingsModal = false
  await flush()
  assert.ok(vm.options.some((o: any) => o.value === 'added'))
  assert.equal(vm.current, '')
  assert.equal(calls.length, 0)
})

test('Alibaba Cloud Token Plan prefills Flash and only binds a compatible configured model on save', async t => {
  const { vm, calls, drafts, ui, models } = await setup(t)
  vm.manage('aliyun')
  await flush()
  assert.equal(ui.showSettingsModal, true)
  assert.deepEqual({ ...drafts[0].draft }, {
    type: 'chat', source: 'remote', provider: 'generic', model_name: 'qwen3.8-flash', base_url: aliyun, supports_vision: true,
  })
  models.push(
    model('qwen3.8-flash', aliyun), model('another', aliyun + '/'),
    model('extra-path', aliyun + '/responses'), model('proxy-host', aliyun.replace('.com/', '.com.example/')),
    { ...model('unconfigured', aliyun), credentials: { api_key: { configured: false } } },
  )
  ui.showSettingsModal = false
  await flush()
  assert.deepEqual(Array.from(vm.options, (o: any) => o.value), ['hy4', 'openai', 'local', 'ollama', 'qwen3.8-flash', 'another'])
  assert.equal(vm.current, 'hy4')
  assert.equal(calls.length, 0)
  vm.selected = 'qwen3.8-flash'
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: 'qwen3.8-flash' }]])
  assert.equal(vm.label, 'qwen3.8-flash')
})

test('DeepSeek Flash uses the native provider and accepts only official root and v1 endpoints', async t => {
  const { vm, calls, drafts, ui, models } = await setup(t)
  const endpoint = 'https://api.deepseek.com'
  vm.manage('deepseek')
  await flush()
  assert.equal(ui.showSettingsModal, true)
  assert.deepEqual({ ...drafts[0].draft }, {
    type: 'chat', source: 'remote', provider: 'deepseek', model_name: 'deepseek-flash', base_url: endpoint, supports_vision: true,
  })
  models.push(
    model('deepseek-flash', endpoint), model('root-slash', endpoint + '/'),
    model('v1', endpoint + '/v1'), model('v1-slash', endpoint + '/v1/'),
    model('extra-path', endpoint + '/v1/responses'), model('extra-slash', endpoint + '//'),
    model('proxy-host', endpoint + '.example'), model('insecure', 'http://api.deepseek.com'),
    { ...model('unconfigured', endpoint), credentials: { api_key: { configured: false } } },
  )
  ui.showSettingsModal = false
  await flush()
  assert.deepEqual(Array.from(vm.options, (o: any) => o.value), [
    'hy4', 'openai', 'local', 'ollama', 'deepseek-flash', 'root-slash', 'v1', 'v1-slash',
  ])
  assert.equal(calls.length, 0)
  vm.selected = 'deepseek-flash'
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: 'deepseek-flash' }]])
  assert.equal(vm.label, 'deepseek-flash')
})

test('MiniMax Flash binds the saved model ID at the mainland v1 endpoint and preserves screenshot settings', async t => {
  const { vm, calls, drafts, ui, models } = await setup(t, 'hy4', true)
  const endpoint = 'https://api.minimax.cn/v1'
  const name = 'MiniMax-M3.1-Flash'
  vm.manage('minimax')
  await flush()
  assert.deepEqual({ ...drafts[0].draft }, {
    type: 'chat', source: 'remote', provider: 'minimax', model_name: name, base_url: endpoint, supports_vision: true,
  })
  const configured = { ...model('saved-minimax', endpoint), name }
  models.push(
    configured, { ...model('trailing-slash', endpoint + '/'), name },
    model('extra-path', endpoint + '/chat/completions'), model('extra-slash', endpoint + '//'),
    model('root', 'https://api.minimax.cn'), model('global', 'https://api.minimax.io/v1'),
    model('proxy-host', 'https://api.minimax.cn.example/v1'), model('insecure', 'http://api.minimax.cn/v1'),
    { ...model('unconfigured', endpoint), credentials: { api_key: { configured: false } } },
  )
  ui.showSettingsModal = false
  await flush()
  assert.deepEqual(Array.from(vm.options, (o: any) => o.value), [
    'hy4', 'openai', 'local', 'ollama', 'saved-minimax', 'trailing-slash',
  ])
  assert.equal(calls.length, 0)
  vm.selected = configured.id
  await vm.save()
  assert.deepEqual(calls, [['/api/v1/agents/support', { model_id: configured.id }]])
  vm.edit()
  assert.equal(vm.label, name)
  assert.equal(vm.selected, configured.id)
  assert.equal(vm.directImages, true)
})
