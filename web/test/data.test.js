import assert from 'node:assert/strict'
import test from 'node:test'
import { overviewCounts, executionBody } from '../src/data.ts'

test('overview counts active and terminal runs and published videos', () => {
  const runs = [
    'Pending',
    'Running',
    'Cancelling',
    'Cancelled',
    'RequiresReview',
    'Succeeded',
    'Failed',
  ].map((phase) => ({ phase }))
  const artifacts = ['video/mp4', 'image/png', 'video/webm'].map(
    (contentType) => ({ contentType }),
  )
  assert.deepEqual(overviewCounts(1, runs, artifacts), [1, 3, 1, 1, 2])
})

test('execution form types values and preserves false and numeric inputs', () => {
  const definitions = [
    { name: 'enabled', type: 'boolean', required: true },
    { name: 'prompt', type: 'string', required: true },
    { name: 'seed', type: 'integer' },
    { name: 'temperature', type: 'number' },
    { name: 'optional', type: 'string' },
  ]
  const fields = new FormData()
  fields.set('enabled', 'on')
  fields.set('input:enabled', 'false')
  fields.set('input:prompt', 'Story')
  fields.set('input:seed', '42')
  fields.set('input:temperature', '0.5')
  assert.deepEqual(JSON.parse(executionBody(definitions, fields)).inputs, {
    enabled: { booleanValue: false },
    prompt: { stringValue: 'Story' },
    seed: { integerValue: 42 },
    temperature: { numberValue: 0.5 },
  })
})

test('execution form preserves signed int64 values and rejects out-of-range inputs', () => {
  const fields = new FormData()
  const seed = { name: 'seed', type: 'integer', required: true }
  assert.throws(() => executionBody([seed], fields), /Enter a value for seed/)
  for (const value of ['9223372036854775807', '-9223372036854775808']) {
    fields.set('input:seed', value)
    assert.equal(
      executionBody([seed], fields),
      `{"inputs":{"seed":{"integerValue":${value}}}}`,
    )
  }
  for (const invalid of [
    '9223372036854775808',
    '-9223372036854775809',
    '1.5',
  ]) {
    fields.set('input:seed', invalid)
    assert.throws(
      () => executionBody([seed], fields),
      /Enter a valid integer for seed/,
    )
  }
})
