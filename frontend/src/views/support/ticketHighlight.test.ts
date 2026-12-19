import assert from 'node:assert/strict'
import test from 'node:test'
import { ticketHighlight } from './ticketHighlight.ts'

test('highlights Chinese and mixed-case literal keywords without altering the source', () => {
  const text = '😊 TLS 握手 [a+b] 和 tls <tag>'
  const parts = ticketHighlight(text, 'tls 握手 [a+b] <tag>')
  assert.equal(parts.map(part => part.text).join(''), text)
  assert.deepEqual(parts.filter(part => part.matched).map(part => part.text), ['TLS', '握手', '[a+b]', 'tls', '<tag>'])
})

test('maintains original offsets for Unicode lowercase mapping and empty queries', () => {
  assert.deepEqual(ticketHighlight('İ😊 I', 'i'), [
    { text: 'İ', matched: true }, { text: '😊 ', matched: false }, { text: 'I', matched: true },
  ])
  assert.deepEqual(ticketHighlight('正文', ''), [{ text: '正文', matched: false }])
})
