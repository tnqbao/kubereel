import assert from 'node:assert/strict'
import test from 'node:test'
import { request, setSessionToken } from '../src/api.ts'

test('raw media uploads preserve file bytes and carry session CSRF instead of JSON encoding', async (t) => {
  const file = new File([new Uint8Array([0, 1, 2, 255])], 'source.png', {
    type: 'image/png',
  })
  const previous = globalThis.fetch
  t.after(() => {
    globalThis.fetch = previous
    setSessionToken('')
  })
  setSessionToken('fixture-csrf')
  globalThis.fetch = async (url, options) => {
    assert.equal(url, '/api/v1/projects/project/assets?name=source.png')
    assert.equal(options.body, file)
    assert.equal(
      options.headers.get('Content-Type'),
      'application/octet-stream',
    )
    assert.equal(options.headers.get('X-CSRF-Token'), 'fixture-csrf')
    assert.equal(options.credentials, 'same-origin')
    return new Response(JSON.stringify({ id: 'asset' }), { status: 201 })
  }
  assert.deepEqual(
    await request('/projects/project/assets?name=source.png', {
      method: 'POST',
      body: file,
    }),
    { id: 'asset' },
  )
})
test('workspace conflicts retain the server error and JSON writes remain structured', async (t) => {
  const previous = globalThis.fetch
  t.after(() => {
    globalThis.fetch = previous
  })
  globalThis.fetch = async (_url, options) => {
    assert.equal(options.body, JSON.stringify({ revision: 2 }))
    assert.equal(options.headers.get('Content-Type'), 'application/json')
    return new Response(
      JSON.stringify({ message: 'Scene changed concurrently' }),
      { status: 409 },
    )
  }
  await assert.rejects(
    request('/projects/project/scenes/scene/render', {
      method: 'POST',
      body: { revision: 2 },
    }),
    /Scene changed concurrently/,
  )
})
