import { useState } from 'react'
import { request } from './api'
import { ActionForm, Modal } from './ui'
import {
  outputPresets,
  type OutputSettings,
  type Project,
  type ProjectSpec,
  type Scene,
  type SourceAsset,
} from './workspaceData'

function OutputFields({ initial }: { initial: OutputSettings }) {
  const [settings, setSettings] = useState(initial)
  return (
    <div className="output-fields">
      <label>
        Aspect ratio
        <select
          name="aspectRatio"
          value={settings.aspectRatio}
          onChange={(event) => {
            const preset = outputPresets.find(
              (item) => item.aspectRatio === event.target.value,
            )!
            setSettings({ ...settings, ...preset })
          }}
        >
          {outputPresets.map((item) => (
            <option key={item.aspectRatio} value={item.aspectRatio}>
              {item.label}
            </option>
          ))}
        </select>
      </label>
      <div className="field-row">
        <label>
          Width
          <input
            name="width"
            type="number"
            min="16"
            max="3840"
            step="2"
            required
            value={settings.width}
            onChange={(event) =>
              setSettings({ ...settings, width: event.target.valueAsNumber })
            }
          />
        </label>
        <label>
          Height
          <input
            name="height"
            type="number"
            min="16"
            max="3840"
            step="2"
            required
            value={settings.height}
            onChange={(event) =>
              setSettings({ ...settings, height: event.target.valueAsNumber })
            }
          />
        </label>
        <label>
          FPS
          <input
            name="fps"
            type="number"
            min="1"
            max="60"
            required
            value={settings.fps}
            onChange={(event) =>
              setSettings({ ...settings, fps: event.target.valueAsNumber })
            }
          />
        </label>
      </div>
    </div>
  )
}
function readSettings(fields: FormData): OutputSettings {
  return {
    aspectRatio: String(fields.get('aspectRatio')),
    width: Number(fields.get('width')),
    height: Number(fields.get('height')),
    fps: Number(fields.get('fps')),
  }
}
export function ProjectForm({
  project,
  close,
  saved,
}: {
  project?: Project
  close: () => void
  saved: (project: Project) => void
}) {
  const initial = project?.spec.settings ?? { ...outputPresets[0], fps: 24 }
  return (
    <Modal
      title={project ? 'Project settings' : 'Create a video project'}
      close={close}
    >
      <ActionForm
        label={project ? 'Save project' : 'Create project'}
        submit={async (fields) => {
          const spec: ProjectSpec = {
            name: String(fields.get('name')).trim(),
            description: String(fields.get('description')),
            settings: readSettings(fields),
          }
          const result = await request<Project>(
            project ? `/projects/${project.id}` : '/projects',
            {
              method: project ? 'PUT' : 'POST',
              body: project ? { version: project.version, spec } : { spec },
            },
          )
          saved(result)
        }}
      >
        <label>
          Project name
          <input
            name="name"
            autoFocus
            required
            maxLength={200}
            placeholder="Give your next story a name"
            defaultValue={project?.spec.name}
          />
        </label>
        <label>
          Description
          <textarea
            name="description"
            maxLength={4096}
            rows={3}
            placeholder="What are you making?"
            defaultValue={project?.spec.description}
          />
        </label>
        <div className="form-section-label">Default output settings</div>
        <OutputFields initial={initial} />
        {project && (
          <p className="muted">
            These defaults apply to new scenes. Existing scene settings stay
            with their revisions.
          </p>
        )}
      </ActionForm>
    </Modal>
  )
}
export function SceneForm({
  project,
  scene,
  assets,
  close,
  saved,
}: {
  project: Project
  scene?: Scene
  assets: SourceAsset[]
  close: () => void
  saved: (scene: Scene) => void
}) {
  const visual = assets.filter(
    (item) => item.kind === 'image' || item.kind === 'video',
  )
  return (
    <Modal title={scene ? 'Edit scene' : 'Add a scene'} close={close}>
      <ActionForm
        label={scene ? 'Save new revision' : 'Add scene'}
        submit={async (fields) => {
          const selected = fields.getAll('assetIds').map(String)
          const existing = scene?.spec.assetIds ?? []
          const ordered = [
            ...existing.filter((id) => selected.includes(id)),
            ...selected.filter((id) => !existing.includes(id)),
          ]
          const chosen = assets.filter((asset) => selected.includes(asset.id))
          const images = chosen.filter((asset) => asset.kind === 'image')
          if (images.length && chosen.length !== 1)
            throw new Error(
              'Select one still image, or video clips without still images.',
            )
          if (images.length && Number(fields.get('durationSeconds')) <= 0)
            throw new Error('Set a positive duration for a still-image scene.')
          const preserved = existing.filter(
            (id) => !visual.some((asset) => asset.id === id),
          )
          const spec = {
            name: String(fields.get('name')).trim(),
            assetIds: [...ordered, ...preserved],
            settings: readSettings(fields),
            startSeconds: Number(fields.get('startSeconds')),
            durationSeconds: Number(fields.get('durationSeconds')),
          }
          // Refresh the parent version because upload/reorder can change membership.
          const current = await request<Project>(`/projects/${project.id}`)
          const result = await request<Scene>(
            `/projects/${project.id}/scenes${scene ? '/' + scene.id : ''}`,
            {
              method: scene ? 'PUT' : 'POST',
              body: scene
                ? { revision: scene.revision, spec }
                : { version: current.version, spec },
            },
          )
          saved(result)
        }}
      >
        <label>
          Scene name
          <input
            name="name"
            required
            maxLength={200}
            autoFocus
            placeholder="Opening scene"
            defaultValue={scene?.spec.name}
          />
        </label>
        <div className="form-section-label">Source video or image</div>
        <div className="asset-choices">
          {visual.length === 0 && (
            <p className="muted">
              Upload a video or image in Assets first. You can save an empty
              scene as a draft.
            </p>
          )}
          {visual.map((asset) => (
            <label key={asset.id} className="asset-choice">
              <input
                type="checkbox"
                name="assetIds"
                value={asset.id}
                defaultChecked={scene?.spec.assetIds.includes(asset.id)}
              />
              <span>
                {asset.name}
                <small>{asset.kind}</small>
              </span>
            </label>
          ))}
        </div>
        <p className="muted">
          Select one still image, or video clips in library order. Existing clip
          order is preserved when editing. A still image needs a duration.
        </p>
        <div className="field-row">
          <label>
            Start at (seconds)
            <input
              name="startSeconds"
              type="number"
              min="0"
              max="86400"
              step="0.1"
              defaultValue={scene?.spec.startSeconds ?? 0}
              required
            />
          </label>
          <label>
            Duration (seconds)
            <input
              name="durationSeconds"
              type="number"
              min="0"
              max="86400"
              step="0.1"
              defaultValue={scene?.spec.durationSeconds ?? 0}
              required
            />
            <small>0 uses the source duration.</small>
          </label>
        </div>
        <OutputFields initial={scene?.spec.settings ?? project.spec.settings} />
        {scene && (
          <p className="muted">
            Saving creates a new revision. Previous rendered outputs are
            preserved.
          </p>
        )}
      </ActionForm>
    </Modal>
  )
}
