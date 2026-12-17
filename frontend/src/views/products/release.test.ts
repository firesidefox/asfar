import test from 'node:test'
import assert from 'node:assert/strict'
import { appliesToRelease, matchesBinding, productsForKB } from './release.ts'
import type { Product, Resource } from '@/api/products'

test('version preview respects exclusions, exact custom builds and numeric half-open ranges', () => {
  const scope = { series: ['7.x'], exclude: ['7.0.29.2', '7.2.x'] }
  assert.equal(appliesToRelease(scope, '7.0.28'), true)
  assert.equal(appliesToRelease(scope, '7.0.29.2'), false)
  assert.equal(appliesToRelease(scope, '7.2.5'), false)
  assert.equal(appliesToRelease(scope, '70.2'), false)
  assert.equal(appliesToRelease({ all: true }, '7.0.29.2-foo'), false)
  assert.equal(appliesToRelease({ include: ['7.0.29.2-foo'] }, '7.0.29.2-foo'), true)
  assert.equal(appliesToRelease({ include: ['7.0.29.2-foo'], exclude: ['7.x'] }, '7.0.29.2-foo'), true)
  assert.equal(appliesToRelease({ include: ['7.0.29.2-foo'], exclude: ['7.0.29.2-foo'] }, '7.0.29.2-foo'), false)
  const range = { from: '7.0.9', until: '7.0.20' }
  assert.equal(appliesToRelease(range, '7.0.9'), true)
  assert.equal(appliesToRelease(range, '7.0.10'), true)
  assert.equal(appliesToRelease(range, '7.0.20'), false)
})

test('one manual can serve multiple products with separate release filters', () => {
  const resources: Resource[] = [
    { kind: 'document', ref: 'shared', purpose: 'answer', scope: { series: ['7.x'], exclude: ['7.1'] } },
    { kind: 'document', ref: 'shared', purpose: 'identify', scope: { include: ['7.2'] } },
    { kind: 'issue', ref: 'unbound', purpose: 'answer', scope: { all: true } },
  ]
  const nsag = { id: 'nsag', resources } as Product
  const ca = { id: 'ca', resources: [{ ...resources[0], scope: { all: true } }] } as Product
  const all = [nsag, ca]
  assert.deepEqual(productsForKB(all, 'shared'), [nsag, ca])
  assert.equal(matchesBinding(all, 'shared', 'nsag', '7.1'), false)
  assert.equal(matchesBinding(all, 'shared', 'ca', '7.1'), true)
  assert.equal(matchesBinding(all, 'unbound', '*'), true)
  assert.equal(matchesBinding(all, 'shared', '*'), false)
  assert.equal(matchesBinding([{ ...nsag, resources: [] }, ca], 'shared', 'ca'), true)
})
