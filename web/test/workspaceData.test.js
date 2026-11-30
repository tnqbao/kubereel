import assert from 'node:assert/strict'
import test from 'node:test'
import {
  isActiveTask,
  latestSceneOutput,
  latestSceneTask,
  orderedSceneIds,
  workspaceRoute,
} from '../src/workspaceData.ts'

test('failed re-render retains the last successful scene output', () => {
  const tasks = [
    {
      id: 'older',
      sceneId: 'scene',
      revision: 1,
      state: 'COMPLETED',
      output: { sizeBytes: 50 },
      createdAt: '2026-11-29T01:00:00Z',
    },
    {
      id: 'recent',
      sceneId: 'scene',
      revision: 2,
      state: 'COMPLETED',
      output: { sizeBytes: 60 },
      createdAt: '2026-11-29T02:00:00Z',
    },
    {
      id: 'failed',
      sceneId: 'scene',
      revision: 3,
      state: 'FAILED',
      createdAt: '2026-11-29T03:00:00Z',
    },
    {
      id: 'unpublished',
      sceneId: 'scene',
      revision: 4,
      state: 'COMPLETED',
      createdAt: '2026-11-29T04:00:00Z',
    },
    {
      id: 'other',
      sceneId: 'different',
      revision: 5,
      state: 'COMPLETED',
      output: { sizeBytes: 70 },
      createdAt: '2026-11-29T05:00:00Z',
    },
  ]
  assert.equal(latestSceneOutput(tasks, 'scene')?.id, 'recent')
  assert.equal(latestSceneTask(tasks, 'scene', 3)?.id, 'failed')
  assert.equal(latestSceneTask(tasks, 'scene', 6), undefined)
  assert.equal(isActiveTask({ state: 'UPLOADING' }), true)
  assert.equal(isActiveTask({ state: 'COMPLETED' }), false)
})
test('scene reordering uses persisted positions and never mutates cached data', () => {
  const scenes = [
    { id: 'b', position: 1 },
    { id: 'a', position: 0 },
    { id: 'c', position: 2 },
  ]
  assert.deepEqual(orderedSceneIds(scenes, 'b', -1), ['b', 'a', 'c'])
  assert.deepEqual(orderedSceneIds(scenes, 'a', -1), ['a', 'b', 'c'])
  assert.deepEqual(orderedSceneIds(scenes, 'c', 1), ['a', 'b', 'c'])
  assert.deepEqual(
    scenes.map((scene) => scene.id),
    ['b', 'a', 'c'],
  )
})
test('production routes replace legacy landing pages and reject malformed project IDs', () => {
  const id = 'a'.repeat(32)
  assert.deepEqual(workspaceRoute(`#/projects/${id}/scenes`), {
    page: 'projects',
    projectId: id,
    tab: 'scenes',
  })
  assert.equal(workspaceRoute('#/workflows').page, 'projects')
  assert.equal(workspaceRoute('#/projects/%2f../scenes').projectId, undefined)
  assert.equal(workspaceRoute(`#/projects/${id}/unknown`).tab, 'overview')
  assert.equal(workspaceRoute('#/queue').page, 'queue')
})
