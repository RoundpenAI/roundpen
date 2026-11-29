import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { ingestUsageLine } from './usage.ts'

describe('ingestUsageLine', () => {
  it('reads usage from SSE data lines', () => {
    const line = 'data: {"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":6,"total_tokens":10}}'
    const u = ingestUsageLine(line, { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 })
    assert.equal(u.total_tokens, 10)
    assert.equal(u.prompt_tokens, 4)
  })

  it('reads usage from JSON bodies', () => {
    const u = ingestUsageLine(
      '{"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}',
      { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 },
    )
    assert.equal(u.total_tokens, 3)
  })
})