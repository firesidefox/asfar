export interface HighlightPart { text: string; matched: boolean }

// Search uses Go's simple Unicode lowercase mapping. Preserve original text
// offsets even when a character's lowercase representation changes length.
function simpleLower(value: string) {
  return Array.from(value, char => Array.from(char.toLowerCase())[0]).join('')
}

export function ticketHighlight(text: string, query: string): HighlightPart[] {
  const terms = [...new Set(query.trim().split(/\s+/u).filter(Boolean).map(simpleLower))]
    .sort((a, b) => b.length - a.length)
  if (!terms.length || !text) return [{ text, matched: false }]

  const offsets: number[] = [0]
  let folded = ''
  let offset = 0
  for (const char of text) {
    folded += simpleLower(char)
    offset += char.length
    offsets[folded.length] = offset
  }
  const pattern = new RegExp(terms.map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|'), 'gu')
  const parts: HighlightPart[] = []
  let cursor = 0
  for (const match of folded.matchAll(pattern)) {
    const from = offsets[match.index]
    const to = offsets[match.index + match[0].length]
    if (cursor < from) parts.push({ text: text.slice(cursor, from), matched: false })
    parts.push({ text: text.slice(from, to), matched: true })
    cursor = to
  }
  if (cursor < text.length || !parts.length) parts.push({ text: text.slice(cursor), matched: false })
  return parts
}
