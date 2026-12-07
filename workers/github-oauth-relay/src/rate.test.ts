import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { nextRateCount } from './rate.ts'

describe('nextRateCount', () => {
  it('dedupes repeated quota units for the same billing slot', () => {
    const first = nextRateCount(0, 10, 'turn-1', false)
    assert.equal(first.allowed, true)
    assert.equal(first.count, 1)
    assert.equal(first.markUnit, true)

    const again = nextRateCount(first.count, 10, 'turn-1', true)
    assert.equal(again.allowed, true)
    assert.equal(again.count, 1)
    assert.equal(again.markUnit, false)
  })

  it('counts each distinct unit until the limit', () => {
    let count = 0
    for (let i = 0; i < 100; i++) {
      const r = nextRateCount(count, 100, `turn-${i}`, false)
      assert.equal(r.allowed, true)
      count = r.count
    }
    const blocked = nextRateCount(count, 100, 'turn-extra', false)
    assert.equal(blocked.allowed, false)
    assert.equal(blocked.count, 100)
  })

  it('counts each request when no quota unit is provided', () => {
    const r = nextRateCount(99, 100, '', false)
    assert.equal(r.allowed, true)
    assert.equal(r.count, 100)
    assert.equal(r.markUnit, false)
  })
})