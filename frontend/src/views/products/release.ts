import type { Product, Resource, Scope } from '@/api/products'

export type Section = 'overview' | 'versions' | 'signatures' | 'knowledge' | 'projects' | 'compatibilities'
export interface Library { id: string; name: string; type?: 'document' | 'faq' }

export function scopeLabel(scope: Scope, all: string, exclude: string) {
  const range = scope.from && scope.until ? `[${scope.from}, ${scope.until})` : ''
  const values = scope.all ? all : [...scope.series ?? [], ...scope.include ?? [], range].filter(Boolean).join(', ')
  return scope.exclude?.length ? `${values} · ${exclude} ${scope.exclude.join(', ')}` : values
}

const numeric = /^(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*))*$/
function compare(a: string, b: string) {
  const left = a.split('.')
  const right = b.split('.')
  for (let i = 0; i < Math.min(left.length, right.length); ++i) {
    if (left[i] !== right[i]) return BigInt(left[i]) < BigInt(right[i]) ? -1 : 1
  }
  return left.length - right.length
}

// Preview the scope of a concrete release, matching retrieval.Scope.Covers.
// The server still decides what may be searched and cited.
export function appliesToRelease(scope: Scope, version: string) {
  const matchesSeries = (s: string) => s.endsWith('.x')
    && (version === s.slice(0, -2) || version.startsWith(s.slice(0, -1)))
  if (scope.exclude?.includes(version)) return false
  if (!numeric.test(version)) return scope.include?.includes(version) ?? false
  if (scope.exclude?.some(matchesSeries)) return false
  if (scope.include?.includes(version)) return true
  if (scope.all || scope.series?.some(matchesSeries)) return true
  const { from, until } = scope
  return !!(from && until && numeric.test(from) && numeric.test(until) &&
    compare(version, from) >= 0 && compare(version, until) < 0)
}

export function isKnowledge(resource: Resource): boolean {
  return resource.kind === 'document' || resource.kind === 'faq'
}

export function productsForKB(products: Product[], kbID: string, version?: string) {
  return products.filter(product => product.resources.some(resource =>
    isKnowledge(resource) && resource.ref === kbID && (!version || appliesToRelease(resource.scope, version))))
}

export function matchesBinding(products: Product[], kbID: string, productID: string, version?: string) {
  if (!productID) return true
  const bound = productsForKB(products, kbID, version)
  return productID === '*' ? bound.length === 0 : bound.some(product => product.id === productID)
}
