import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'
import { fixture } from '../../test-utils/vueFixture.ts'
import type { Product } from '@/api/products'

const product: Product = {
  id: 'nsag', code: 'NSAG', name: '网关', enabled: true, owner: '客服', revision: 3,
  aliases: [], models: [], description: '', compatibilities: [], signatures: [],
  versions: [], resources: [{ kind: 'document', ref: 'kb', purpose: 'answer', scope: { all: true } }],
}

function editor(t: TestContext, save: (next: Product) => Promise<Product>, props = {}) {
  const saved = t.mock.fn()
  const { vm } = fixture(t).component(new URL('./ProductEditor.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/api/products': { saveProduct: save },
    'tdesign-vue-next': { MessagePlugin: { success() {} } },
  }, { product, section: 'versions', products: [product], libraries: [], onSaved: saved, ...props })
  return { vm, saved }
}

test('adding a release sends the product revision and preserves unrelated knowledge bindings', async t => {
  const save = t.mock.fn(async (p: Product) => ({ ...p, revision: 4 }))
  const { vm, saved } = editor(t, save)
  vm.version.version = '7.0.29.2'
  vm.version.series = '7.x'
  await vm.submit()
  assert.equal(saved.mock.calls[0].arguments[0].revision, 4)
  const submitted = save.mock.calls[0].arguments[0]
  assert.equal(submitted.revision, 3)
  assert.equal(submitted.versions[0].version, '7.0.29.2')
  assert.equal(submitted.resources[0].ref, 'kb')
  assert.equal(product.versions.length, 0)
})

test('published release identifiers and existing snapshots stay locked while appending a module', t => {
  const release = {
    id: 'v1', status: 'active', version: '7.0.29.2', series: '7.x',
    modules: [{ module_id: 'admin', repository_ref: 'source', ref: 'release', commit_sha: 'a'.repeat(40) }],
  }
  const { vm } = editor(t, async p => p, { product: { ...product, versions: [release] }, index: 0 })
  assert.equal(vm.locked, true)
  vm.addModule()
  assert.equal(vm.version.modules.length, 2)
  assert.equal(vm.pinnedCount, 1)
  assert.equal(release.modules.length, 1)
})

test('a stale revision keeps the local draft and does not report a successful save', async t => {
  const { vm, saved } = editor(t, async () => { throw { status: 409 } })
  vm.version.version = '7.0.29.2'
  vm.version.series = '7.x'
  await vm.submit()
  assert.equal(saved.mock.callCount(), 0)
  assert.equal(vm.version.version, '7.0.29.2')
  assert.equal(vm.error, 'productCenter.stale')
})

test('the saved NSAG release index permits an undated release without repository bindings', async t => {
  const release = { id: 'v1', version: '7.0.29.2', series: '7.0.x', status: 'active', modules: [],
    model: '', build: '', branch: '', released_at: '', evidence_ref: 'git:release-component-index:7.0.29.2' }
  const save = t.mock.fn(async (p: Product) => p)
  const { vm } = editor(t, save, { product: { ...product, versions: [release] }, index: 0 })
  assert.equal(vm.indexedRelease, true)
  assert.equal(vm.dateRequired, false)
  vm.version.status = 'retired'
  await vm.submit()
  const saved = save.mock.calls[0].arguments[0].versions[0]
  assert.equal(saved.released_at, '')
  assert.equal(saved.evidence_ref, release.evidence_ref)
  vm.version.evidence_ref = 'git:release-component-index:7.0.29.3'
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
})

test('a documented manual release can keep its unknown date and optional source', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const { vm } = editor(t, save)
  Object.assign(vm.version, { status: 'active', version: '7.0.30.1', series: '7.0.x', evidence_ref: 'git:version-support-baseline:7.0.30.1' })
  assert.equal(vm.dateRequired, false)
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
  const saved = save.mock.calls[0].arguments[0].versions[0]
  assert.equal(saved.released_at, '')
  assert.equal(saved.modules.length, 0)
  assert.equal(saved.evidence_ref, 'git:version-support-baseline:7.0.30.1')
})

test('typing a release index cannot waive a manual release date', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const { vm } = editor(t, save)
  Object.assign(vm.version, { status: 'active', version: '7.0.29.2', series: '7.0.x', evidence_ref: 'git:release-component-index:7.0.29.2' })
  assert.equal(vm.indexedRelease, false)
  assert.equal(vm.dateRequired, true)
  await vm.submit()
  assert.equal(save.mock.callCount(), 0)
  vm.version.released_at = '2026-10-05'
  await vm.submit()
  assert.equal(save.mock.callCount(), 0)
  vm.version.evidence_ref = 'release-20261005'
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
})

test('an imported draft cannot be published without a date', async t => {
  const release = { id: 'v1', version: '7.0.29.2', series: '7.0.x', status: 'draft', modules: [],
    model: '', build: '', branch: '', released_at: '', evidence_ref: 'git:release-component-index:7.0.29.2' }
  const save = t.mock.fn(async (p: Product) => p)
  const { vm } = editor(t, save, { product: { ...product, versions: [release] }, index: 0 })
  vm.version.status = 'active'
  assert.equal(vm.dateRequired, true)
  await vm.submit()
  assert.equal(save.mock.callCount(), 0)
})

test('publishing a draft requires full remote module refs, including for retired releases', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const repo = { kind: 'repository', ref: 'gateway', git_url: 'https://git.example.com/team/gateway.git', scope: { all: true } }
  const release = { id: 'v1', status: 'draft', version: '7.0.29.2', series: '7.0.x', released_at: '2026-10-05',
    evidence_ref: 'release-29', modules: [{ module_id: 'admin', repository_ref: repo.ref, ref: 'v1', commit_sha: 'a'.repeat(40) }] }
  const { vm } = editor(t, save, { product: { ...product, resources: [repo], versions: [release] }, index: 0 })
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
  for (const status of ['active', 'retired']) {
    vm.version.status = status
    for (const ref of ['v1', 'HEAD', '', 'refs/remotes/origin/main', 'refs/tags/v1.lock', 'refs/heads/dev..old', 'refs/tags/']) {
      vm.version.modules[0].ref = ref
      await vm.submit()
      assert.equal(vm.error, 'productCenter.invalidModuleGitRef')
    }
  }
  assert.equal(save.mock.callCount(), 1)
  vm.version.modules[0].ref = 'refs/tags/v7.0.29.2'
  await vm.submit()
  assert.equal(save.mock.callCount(), 2)
})

test('only new online modules are checked when extending a legacy release', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const repo = { kind: 'repository', ref: 'gateway', git_url: 'git@git.example.com:team/gateway.git', scope: { all: true } }
  const resources = [repo, { ...repo, ref: 'local', git_url: '' }, { ...repo, ref: 'disabled', source_disabled: true }]
  const pin = { module_id: 'admin', repository_ref: repo.ref, ref: 'v1', commit_sha: 'a'.repeat(40) }
  const release = { id: 'v1', status: 'active', version: '7.0.29.2', series: '7.0.x', released_at: '2026-10-05',
    evidence_ref: 'release-29', modules: [pin] }
  const { vm } = editor(t, save, { product: { ...product, resources, versions: [release] }, index: 0 })
  for (const ref of ['local', 'disabled']) {
    vm.version.modules.push({ ...pin, module_id: ref, repository_ref: ref })
  }
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
  vm.version.modules.push({ ...pin, module_id: 'frontend' })
  await vm.submit()
  assert.equal(vm.error, 'productCenter.invalidModuleGitRef')
  assert.equal(save.mock.callCount(), 1)
  vm.version.modules[3].ref = 'refs/heads/release/7.0'
  await vm.submit()
  assert.equal(save.mock.callCount(), 2)
  assert.equal(save.mock.calls[1].arguments[0].versions[0].modules[0].ref, 'v1')
})

test('editing a pinned repository permits disabling and changing its Git source but preserves its identity', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const repo = { kind: 'repository', ref: 'ui', purpose: 'answer', scope: { all: true } }
  const versions = [{ status: 'retired', modules: [{ repository_ref: 'ui' }] }]
  const { vm } = editor(t, save, { product: { ...product, resources: [repo], versions }, section: 'projects', index: 0 })
  assert.equal(vm.repositoryPinned, true)
  vm.sourceEnabled = false
  vm.resource.git_url = 'https://git.example.com/front/ui.git'
  vm.resource.git_ref = 'refs/heads/dev'
  await vm.submit()
  assert.equal(save.mock.calls[0].arguments[0].resources[0].source_disabled, true)
  assert.equal(save.mock.calls[0].arguments[0].resources[0].git_ref, 'refs/heads/dev')
  vm.resource.ref = 'other'
  await vm.submit()
  vm.resource.ref = 'ui'
  vm.resource.kind = 'issue'
  await vm.submit()
  assert.equal(save.mock.callCount(), 1)
})

test('repositories can use a local source or a credential-free remote and retain pinned snapshots when disabled', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const modules = [{ module_id: 'ui', repository_ref: 'ui', ref: 'v1', commit_sha: 'a'.repeat(40) }]
  const resource = { kind: 'repository', ref: 'ui', scope: { all: true }, purpose: 'answer' }
  const { vm } = editor(t, save, { product: { ...product, resources: [resource], versions: [{ status: 'draft', modules }] }, section: 'projects', index: 0 })
  assert.equal(vm.sourceEnabled, true)
  await vm.submit()
  assert.deepEqual(Object.keys(save.mock.calls[0].arguments[0].resources[0]).sort(), Object.keys(resource).sort())
  vm.resource.git_url = ' git@git.example.com:group/ui.git '
  vm.resource.git_ref = ' refs/heads/main '
  vm.sourceEnabled = false
  await vm.submit()
  const next = save.mock.calls[1].arguments[0]
  assert.equal(next.resources[0].git_url, 'git@git.example.com:group/ui.git')
  assert.equal(next.resources[0].git_ref, 'refs/heads/main')
  assert.equal(next.resources[0].source_disabled, true)
  assert.equal(next.versions[0].modules[0].commit_sha, modules[0].commit_sha)
  assert.equal('source_disabled' in resource, false)
  vm.resource.git_url = 'https://git.example.com/team/ui.git'
  vm.resource.git_ref = 'refs/tags/v1'
  await vm.submit()
  assert.equal(save.mock.calls[2].arguments[0].resources[0].git_ref, 'refs/tags/v1')
  vm.resource.kind = 'issue'
  await vm.submit()
  assert.deepEqual(Object.keys(save.mock.calls[3].arguments[0].resources[0]).sort(), Object.keys(resource).sort())
})

test('the editor rejects credentials and ambiguous refs before saving', async t => {
  const save = t.mock.fn(async (p: Product) => p)
  const { vm } = editor(t, save, { section: 'projects' })
  vm.resource.ref = 'ui'
  for (const url of [
    'https://a:b@git.example.com/g/ui.git', 'https://git.example.com/g/ui.git?token=x', 'file:///opt/git',
    'https://host:443/g/ui.git', 'git@host:ui.git', 'git@host:org/../ui', 'git@host:org//ui',
  ]) {
    vm.resource.git_url = url
    await vm.submit()
    assert.equal(vm.error, 'productCenter.invalidGitURL')
  }
  vm.resource.git_url = 'https://git.example.com/g/ui.git'
  for (const ref of ['master', 'refs/tags/v1.lock', 'refs/heads/.name', 'refs/heads/foo..bar']) {
    vm.resource.git_ref = ref
    await vm.submit()
    assert.equal(vm.error, 'productCenter.invalidGitRef')
  }
  assert.equal(save.mock.callCount(), 0)
  vm.resource.git_ref = ''
  await vm.submit()
  assert.equal(save.mock.calls[0].arguments[0].resources[1].git_ref, undefined)
  vm.resource.git_ref = 'HEAD'
  await vm.submit()
  assert.equal(save.mock.calls[1].arguments[0].resources[1].git_ref, 'HEAD')
})
