import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { pickSuggestionChips } from './suggestionPick.ts'

const i18n = [
  { key: 'a', text: 'default one' },
  { key: 'b', text: 'default two' },
]

describe('pickSuggestionChips', () => {
  it('empty chat: wait while loading (no flash of defaults)', () => {
    const out = pickSuggestionChips({
      emptyChat: true,
      remote: { state: 'loading' },
      i18n,
    })
    assert.equal(out.visible, false)
  })

  it('empty chat: use remote when ready', () => {
    const out = pickSuggestionChips({
      emptyChat: true,
      remote: { state: 'ready', prompts: ['动态 A'] },
      i18n,
    })
    assert.equal(out.visible, true)
    assert.equal(out.fromDefault, false)
    assert.equal(out.prompts[0]?.text, '动态 A')
  })

  it('empty chat: fallback to i18n when remote empty', () => {
    const out = pickSuggestionChips({
      emptyChat: true,
      remote: { state: 'ready', prompts: [] },
      i18n,
    })
    assert.equal(out.fromDefault, true)
    assert.deepEqual(
      out.prompts.map((p) => p.text),
      ['default one', 'default two'],
    )
  })

  it('empty chat: no assistant id uses defaults immediately', () => {
    const out = pickSuggestionChips({
      emptyChat: true,
      remote: { state: 'skip' },
      i18n,
    })
    assert.equal(out.fromDefault, true)
  })

  it('follow-up: only when remote has prompts', () => {
    assert.equal(
      pickSuggestionChips({
        emptyChat: false,
        remote: { state: 'loading' },
        i18n,
      }).visible,
      false,
    )
    assert.equal(
      pickSuggestionChips({
        emptyChat: false,
        remote: { state: 'ready', prompts: [] },
        i18n,
      }).visible,
      false,
    )
  })
})