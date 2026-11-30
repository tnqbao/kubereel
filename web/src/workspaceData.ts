export interface OutputSettings {
  width: number
  height: number
  fps: number
  aspectRatio: string
}
export interface ProjectSpec {
  name: string
  description: string
  settings: OutputSettings
}
export interface Project {
  id: string
  spec: ProjectSpec
  version: number
  createdAt: string
  updatedAt: string
}
export interface SceneSpec {
  name: string
  assetIds: string[]
  settings: OutputSettings
  startSeconds: number
  durationSeconds: number
}
export interface Scene {
  id: string
  projectId: string
  position: number
  revision: number
  spec: SceneSpec
  createdAt: string
  updatedAt: string
}
export interface SourceAsset {
  id: string
  projectId: string
  name: string
  kind: 'video' | 'image' | 'audio' | 'subtitle'
  contentType: string
  sizeBytes: number
  sha256: string
  media: {
    durationSeconds: number
    streams: { kind: string; codec: string; width?: number; height?: number }[]
  }
  createdAt: string
}
export type RenderState =
  | 'DRAFT'
  | 'QUEUED'
  | 'SCHEDULED'
  | 'RUNNING'
  | 'UPLOADING'
  | 'COMPLETED'
  | 'FAILED'
  | 'CANCELLED'
  | 'RETRYING'
export interface RenderTask {
  id: string
  projectId: string
  sceneId: string
  revision: number
  executionMode: string
  state: RenderState
  createdAt: string
  updatedAt: string
  attempt: { id: string; number: number; node?: string; progress: number }
  output?: { sizeBytes: number; sha256: string }
  error?: { code: string; message: string }
}
export interface Capabilities {
  executionMode: string
  canRender: boolean
  maxUploadBytes: number
  renderConcurrency: number
}

export const outputPresets = [
  { label: 'Landscape · 16:9', width: 1280, height: 720, aspectRatio: '16:9' },
  { label: 'Portrait · 9:16', width: 720, height: 1280, aspectRatio: '9:16' },
  { label: 'Square · 1:1', width: 720, height: 720, aspectRatio: '1:1' },
  { label: 'Classic · 4:3', width: 960, height: 720, aspectRatio: '4:3' },
  { label: 'Social · 4:5', width: 720, height: 900, aspectRatio: '4:5' },
] as const
export const isActiveTask = (task: RenderTask) =>
  !['COMPLETED', 'FAILED', 'CANCELLED'].includes(task.state)
export const stateLabel = (state: RenderState) =>
  ({
    DRAFT: 'Draft',
    QUEUED: 'Queued',
    SCHEDULED: 'Scheduled',
    RUNNING: 'Rendering',
    UPLOADING: 'Saving output',
    COMPLETED: 'Completed',
    FAILED: 'Failed',
    CANCELLED: 'Cancelled',
    RETRYING: 'Retrying',
  })[state]
export function latestSceneTask(
  tasks: RenderTask[],
  sceneId: string,
  revision: number,
) {
  return tasks
    .filter((task) => task.sceneId === sceneId && task.revision === revision)
    .sort((a, b) => b.createdAt.localeCompare(a.createdAt))[0]
}
export function latestSceneOutput(tasks: RenderTask[], sceneId: string) {
  return tasks
    .filter(
      (task) =>
        task.sceneId === sceneId && task.state === 'COMPLETED' && task.output,
    )
    .sort(
      (a, b) =>
        b.revision - a.revision || b.createdAt.localeCompare(a.createdAt),
    )[0]
}
export function orderedSceneIds(
  scenes: Scene[],
  id: string,
  direction: number,
) {
  const ids = [...scenes]
    .sort((a, b) => a.position - b.position)
    .map((scene) => scene.id)
  const index = ids.indexOf(id)
  const target = index + direction
  if (index < 0 || target < 0 || target >= ids.length) return ids
  ;[ids[index], ids[target]] = [ids[target], ids[index]]
  return ids
}
export function durationLabel(seconds: number) {
  if (!seconds) return 'Source duration'
  return `${seconds.toLocaleString(undefined, { maximumFractionDigits: 2 })}s`
}
export function workspaceRoute(hash: string) {
  const [target, id, section] = hash.replace(/^#\/?/, '').split('/')
  const page = target === 'queue' || target === 'settings' ? target : 'projects'
  const projectId =
    page === 'projects' && /^[a-f0-9]{32}$/.test(id ?? '') ? id : undefined
  const tab = ['overview', 'assets', 'scenes'].includes(section)
    ? section
    : 'overview'
  return { page, projectId, tab } as const
}
