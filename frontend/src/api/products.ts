import { get, post, put } from '@/utils/request'

export interface Scope {
  all?: boolean
  series?: string[]
  include?: string[]
  from?: string
  until?: string
  exclude?: string[]
}

export interface Module {
  module_id: string
  repository_ref: string
  ref: string
  commit_sha: string
}

export interface Version {
  id: string
  version: string
  series: string
  branch: string
  build: string
  model: string
  released_at: string
  status: 'draft' | 'active' | 'retired'
  changes: string
  evidence_ref: string
  modules: Module[]
}

export interface Resource {
  kind: 'document' | 'faq' | 'repository' | 'issue'
  ref: string
  purpose: 'answer' | 'identify'
  scope: Scope
  git_url?: string
  git_ref?: string
  source_disabled?: boolean
}

export interface SourcePullResult {
  ref: string
  git_ref: string
  commit: string
  verified_modules: number
}

export interface Signature {
  kind: 'menu' | 'log' | 'image' | 'model'
  pattern: string
  evidence_ref: string
  scope: Scope
}

export interface Compatibility {
  id: string
  related_product_id: string
  usage: string
  scope: Scope
  related_scope: Scope
  result: 'supported' | 'conditional' | 'unsupported'
  conditions: string[]
  evidence_ref: string
  verified_at: string
  status: 'draft' | 'published' | 'withdrawn'
}

export interface Product {
  id: string
  code: string
  name: string
  aliases: string[]
  models: string[]
  owner: string
  description: string
  enabled: boolean
  revision: number
  versions: Version[]
  resources: Resource[]
  signatures: Signature[]
  compatibilities: Compatibility[]
}

const url = '/api/v1/support/products'
type Response<T> = { success: boolean; data: T; message?: string }

function read<T>(response: Response<T>): T {
  if (!response.success) throw new Error(response.message)
  return response.data
}

// Go serializes nil slices as null. Always let the editor append new rows.
function normalize(item: Product): Product {
  return {
    ...item,
    aliases: item.aliases ?? [], models: item.models ?? [],
    versions: (item.versions ?? []).map(v => ({ ...v, modules: v.modules ?? [] })),
    resources: item.resources ?? [], signatures: item.signatures ?? [],
    compatibilities: (item.compatibilities ?? []).map(c => ({ ...c, conditions: c.conditions ?? [] })),
  }
}

export async function listProducts(): Promise<Product[]> {
  const rows = read(await get<Response<Product[]>>(url))
  return (rows ?? []).map(normalize)
}

export async function saveProduct(product: Product): Promise<Product> {
  const response = product.id
    ? await put<Response<Product>>(`${url}/${encodeURIComponent(product.id)}`, product)
    : await post<Response<Product>>(url, product)
  return normalize(read(response))
}

export async function pullProductSource(id: string, revision: number, ref: string): Promise<SourcePullResult> {
  // Allow the server's three-minute Git operation to finish.
  return read(await post<Response<SourcePullResult>>(
    `${url}/${encodeURIComponent(id)}/sources/pull`, { revision, ref }, { timeout: 200_000 },
  ))
}
