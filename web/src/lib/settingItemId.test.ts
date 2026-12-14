import assert from 'node:assert/strict'
import { it } from 'node:test'
import { slugify, uniqueId } from './settingItemId.ts'

it('generates a distinct ID for each connection to the same provider', () => {
  assert.equal(uniqueId('DeepSeek', []), 'deepseek')
  assert.equal(uniqueId('DeepSeek', ['deepseek', 'deepseek-2']), 'deepseek-3')
  assert.equal(slugify('  Git.Example.com / CI  '), 'git.example.com-ci')
})

it('reserves room for a suffix even at the maximum ID length', () => {
  const host = 'a'.repeat(64)
  const second = uniqueId(host, [host])
  assert.equal(second, 'a'.repeat(62) + '-2')
  assert.equal(uniqueId(host, [host, second]), 'a'.repeat(62) + '-3')
})
