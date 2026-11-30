import { useState } from 'react'
import {
  Clapperboard,
  Download,
  Film,
  FolderOpen,
  Pencil,
  Play,
  Plus,
  Search,
  Settings2,
  Trash2,
} from 'lucide-react'
import { apiRoot, errorMessage, request, useResource } from './api'
import { ProjectForm, SceneForm } from './projectForms'
import { AssetThumbnail, ProjectAssets, sourceURL } from './projectAssets'
import { Alert, bytes, date, Empty, Loading } from './ui'
import {
  durationLabel,
  isActiveTask,
  latestSceneOutput,
  latestSceneTask,
  orderedSceneIds,
  stateLabel,
  type Capabilities,
  type Project,
  type RenderTask,
  type Scene,
  type SourceAsset,
} from './workspaceData'

export function TaskState({ task }: { task?: RenderTask }) {
  return (
    <span
      className={`render-state state-${task?.state.toLowerCase() ?? 'draft'}`}
    >
      {task ? stateLabel(task.state) : 'Not rendered'}
    </span>
  )
}
export function Projects() {
  const data = useResource<Project[]>('/projects', true)
  const [creating, setCreating] = useState(false)
  const [query, setQuery] = useState('')
  const projects = data.value?.filter((item) =>
    item.spec.name.toLowerCase().includes(query.toLowerCase()),
  )
  return (
    <div className="stack">
      <section className="production-hero">
        <div>
          <span className="eyebrow">YOUR MACHINES. YOUR STORIES.</span>
          <h1>
            One workspace.
            <br />
            <span>Every scene.</span>
          </h1>
          <p>
            Bring your footage, build independent scenes, and turn your machines
            into a video production workspace.
          </p>
          <button className="button primary" onClick={() => setCreating(true)}>
            <Plus size={18} /> New project
          </button>
        </div>
        <div className="hero-sequence" aria-hidden="true">
          <div className="hero-screen">
            <Clapperboard size={46} />
            <span>KubeReel</span>
          </div>
          <div className="hero-filmstrip">
            <i />
            <i />
            <i />
            <i />
          </div>
          <div className="hero-audio">
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
            <i />
          </div>
        </div>
      </section>
      <div className="section-toolbar">
        <div>
          <h2>Your projects</h2>
          <p className="muted">
            {data.value
              ? `${data.value.length} video projects`
              : 'Loading your workspace'}
          </p>
        </div>
        <label className="project-search">
          <Search size={17} />
          <input
            aria-label="Search projects"
            placeholder="Find a project…"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
        </label>
      </div>
      {data.error && <Alert>{data.error}</Alert>}
      {!data.value && !data.error && <Loading />}
      {projects?.length === 0 && (
        <div className="workspace-empty">
          <FolderOpen size={35} />
          <h3>{query ? 'No matching projects' : 'A new story starts here'}</h3>
          <p>
            {query
              ? 'Try another project name.'
              : 'Create a project, upload your source media, then build your first scene.'}
          </p>
          {!query && (
            <button className="button" onClick={() => setCreating(true)}>
              <Plus size={16} /> Create your first project
            </button>
          )}
        </div>
      )}
      <div className="project-grid">
        {projects?.map((project, index) => (
          <a
            className="project-card"
            href={`#/projects/${project.id}/overview`}
            key={project.id}
          >
            <div className={`project-cover cover-${index % 4}`}>
              <Clapperboard size={34} />
              <span>{project.spec.settings.aspectRatio}</span>
            </div>
            <div className="project-card-copy">
              <h3>{project.spec.name}</h3>
              <p>
                {project.spec.description || 'Your next video, scene by scene.'}
              </p>
              <div className="project-card-meta">
                <span>
                  {project.spec.settings.width} × {project.spec.settings.height}{' '}
                  · {project.spec.settings.fps} fps
                </span>
                <time>{date(project.updatedAt)}</time>
              </div>
            </div>
          </a>
        ))}
      </div>
      {creating && (
        <ProjectForm
          close={() => setCreating(false)}
          saved={(project) => {
            setCreating(false)
            location.hash = `/projects/${project.id}/assets`
          }}
        />
      )}
    </div>
  )
}

export function ProjectWorkspace({
  id,
  tab,
  capabilities,
}: {
  id: string
  tab: string
  capabilities: Capabilities
}) {
  const path = `/projects/${id}`
  const project = useResource<Project>(path)
  const assets = useResource<SourceAsset[]>(`${path}/assets`, true)
  const sceneData = useResource<{ items: Scene[] }>(`${path}/scenes`)
  const tasks = useResource<RenderTask[]>(
    `/render-tasks?projectId=${id}`,
    true,
    4000,
  )
  const [projectEdit, setProjectEdit] = useState(false)
  const [sceneEdit, setSceneEdit] = useState<Scene | 'new'>()
  const [selected, setSelected] = useState('')
  const [working, setWorking] = useState('')
  const [error, setError] = useState('')
  const scenes = sceneData.value?.items ?? []
  const source = assets.value ?? []
  const renders = tasks.value ?? []
  const refresh = () => {
    project.refresh()
    assets.refresh()
    sceneData.refresh()
    tasks.refresh()
  }
  async function perform(name: string, operation: () => Promise<unknown>) {
    setWorking(name)
    setError('')
    try {
      await operation()
      refresh()
    } catch (err) {
      setError(errorMessage(err))
      refresh()
    } finally {
      setWorking('')
    }
  }
  function moveScene(scene: Scene, direction: number) {
    return perform('reorder', async () => {
      const parent = await request<Project>(path)
      await request(`${path}/scenes/order`, {
        method: 'PUT',
        body: {
          version: parent.version,
          sceneIds: orderedSceneIds(scenes, scene.id, direction),
        },
      })
    })
  }
  const loadError =
    project.error || assets.error || sceneData.error || tasks.error
  if (!project.value || !assets.value || !sceneData.value || !tasks.value)
    return <>{loadError ? <Alert>{loadError}</Alert> : <Loading />}</>
  const current = project.value
  const selectedScene =
    scenes.find((scene) => scene.id === selected) ?? scenes[0]
  const completed = scenes.filter((scene) =>
    latestSceneOutput(renders, scene.id),
  ).length
  const changeTab = (next: string) => {
    location.hash = `/projects/${id}/${next}`
  }
  return (
    <div className="stack">
      <header className="project-heading">
        <div>
          <a className="muted breadcrumb-link" href="#/projects">
            All projects
          </a>
          <h1>{current.spec.name}</h1>
          <p>
            {current.spec.description ||
              'Build your video one scene at a time.'}
          </p>
        </div>
        <button className="button" onClick={() => setProjectEdit(true)}>
          <Settings2 size={16} /> Project settings
        </button>
      </header>
      <div className="project-details-bar">
        <span>
          <Film size={16} /> {current.spec.settings.width} ×{' '}
          {current.spec.settings.height}
        </span>
        <span>{current.spec.settings.aspectRatio}</span>
        <span>{current.spec.settings.fps} fps</span>
        <span>{scenes.length} scenes</span>
        <span>{source.length} source files</span>
      </div>
      <nav className="project-tabs" aria-label="Project sections">
        {['overview', 'assets', 'scenes'].map((key) => (
          <a
            key={key}
            href={`#/projects/${id}/${key}`}
            aria-current={tab === key ? 'page' : undefined}
          >
            {key[0].toUpperCase() + key.slice(1)}
          </a>
        ))}
        <span
          title="Final assembly is not available yet"
          className="tab-unavailable"
        >
          Exports <small>Coming later</small>
        </span>
      </nav>
      {(error || assets.error || sceneData.error || tasks.error) && (
        <Alert>{error || assets.error || sceneData.error || tasks.error}</Alert>
      )}
      {tab === 'overview' && (
        <>
          <div className="production-metrics">
            <div>
              <small>Source media</small>
              <strong>{source.length}</strong>
              <span>
                {bytes(source.reduce((sum, item) => sum + item.sizeBytes, 0))}{' '}
                uploaded
              </span>
            </div>
            <div>
              <small>Scenes</small>
              <strong>{scenes.length}</strong>
              <span>Independent rendering tasks</span>
            </div>
            <div>
              <small>Rendered scenes</small>
              <strong>{completed}</strong>
              <span>
                {completed ? 'Ready to preview' : 'Your canvas is ready'}
              </span>
            </div>
          </div>
          <section className="project-next-step">
            <div className="upload-emblem">
              <Clapperboard size={25} />
            </div>
            <div>
              <h2>
                {source.length
                  ? 'Build your next scene'
                  : 'Start with your source media'}
              </h2>
              <p>
                {source.length
                  ? 'Turn your footage and images into independent scenes with their own output settings.'
                  : 'Add videos, images, audio and subtitles to your project library.'}
              </p>
            </div>
            <button
              className="button primary"
              onClick={() =>
                source.length ? setSceneEdit('new') : changeTab('assets')
              }
            >
              <Plus size={16} />{' '}
              {source.length ? 'Add a scene' : 'Upload media'}
            </button>
          </section>
          <div className="section-toolbar">
            <h2>Scene board</h2>
            <a className="text-button" href={`#/projects/${id}/scenes`}>
              Open scenes
            </a>
          </div>
          {!scenes.length && (
            <Empty>
              No scenes yet. Add source media and create your first scene.
            </Empty>
          )}
          <div className="scene-board">
            {scenes.map((scene) => {
              const asset = source.find(
                (asset) =>
                  scene.spec.assetIds.includes(asset.id) &&
                  ['video', 'image'].includes(asset.kind),
              )
              return (
                <button
                  key={scene.id}
                  className="board-scene"
                  onClick={() => {
                    setSelected(scene.id)
                    changeTab('scenes')
                  }}
                >
                  <div>
                    {asset ? (
                      <AssetThumbnail asset={asset} />
                    ) : (
                      <Clapperboard size={27} />
                    )}
                  </div>
                  <strong>{scene.spec.name}</strong>
                  <TaskState
                    task={latestSceneTask(renders, scene.id, scene.revision)}
                  />
                </button>
              )
            })}
          </div>
        </>
      )}
      {tab === 'assets' && (
        <ProjectAssets
          projectId={id}
          assets={source}
          capabilities={capabilities}
          changed={refresh}
        />
      )}
      {tab === 'scenes' && (
        <>
          {!capabilities.canRender && (
            <div className="workspace-notice">
              Scene rendering is not available in Kubernetes mode yet. You can
              organize source media and configure scenes here. CPU rendering is
              available in standalone mode.
            </div>
          )}
          <div className="scene-workspace">
            <section className="scene-list-panel">
              <div className="section-toolbar">
                <div>
                  <h2>Scene sequence</h2>
                  <p className="muted">{scenes.length} independent scenes</p>
                </div>
                <button
                  className="button primary"
                  onClick={() => setSceneEdit('new')}
                >
                  <Plus size={16} /> Add scene
                </button>
              </div>
              {!scenes.length && (
                <Empty>Add your first scene to start shaping the video.</Empty>
              )}
              {scenes.map((scene, index) => {
                const task = latestSceneTask(renders, scene.id, scene.revision)
                const first = source.find(
                  (asset) =>
                    scene.spec.assetIds.includes(asset.id) &&
                    ['video', 'image'].includes(asset.kind),
                )
                return (
                  <article
                    className={`scene-item ${selectedScene?.id === scene.id ? 'selected' : ''}`}
                    key={scene.id}
                  >
                    <button
                      className="scene-select"
                      onClick={() => setSelected(scene.id)}
                    >
                      <span className="scene-order">
                        {String(index + 1).padStart(2, '0')}
                      </span>
                      <span className="scene-thumb">
                        {first ? (
                          <AssetThumbnail asset={first} />
                        ) : (
                          <Clapperboard size={23} />
                        )}
                      </span>
                      <span className="scene-copy">
                        <strong>{scene.spec.name}</strong>
                        <small>
                          {durationLabel(scene.spec.durationSeconds)} · Revision{' '}
                          {scene.revision}
                        </small>
                        <TaskState task={task} />
                      </span>
                    </button>
                    <div className="scene-actions">
                      <button
                        className="text-button"
                        disabled={!!working || index === 0}
                        onClick={() => void moveScene(scene, -1)}
                      >
                        Earlier
                      </button>
                      <button
                        className="text-button"
                        disabled={!!working || index === scenes.length - 1}
                        onClick={() => void moveScene(scene, 1)}
                      >
                        Later
                      </button>
                      <button
                        className="icon-button"
                        title="Edit scene"
                        aria-label={`Edit ${scene.spec.name}`}
                        onClick={() => setSceneEdit(scene)}
                      >
                        <Pencil size={15} />
                      </button>
                      <button
                        className="icon-button"
                        aria-label={`Remove ${scene.spec.name}`}
                        onClick={() => {
                          if (
                            confirm(
                              `Remove scene “${scene.spec.name}” from this project?`,
                            )
                          )
                            void perform('delete', () =>
                              request(
                                `${path}/scenes/${scene.id}?revision=${scene.revision}`,
                                { method: 'DELETE' },
                              ),
                            )
                        }}
                      >
                        <Trash2 size={15} />
                      </button>
                    </div>
                    <button
                      className="button render-button"
                      disabled={
                        !!working ||
                        !capabilities.canRender ||
                        !!task ||
                        scene.spec.assetIds.length === 0
                      }
                      onClick={() =>
                        void perform(scene.id, () =>
                          request(`${path}/scenes/${scene.id}/render`, {
                            method: 'POST',
                            body: { revision: scene.revision },
                          }),
                        )
                      }
                    >
                      <Play size={14} />{' '}
                      {working === scene.id
                        ? 'Submitting…'
                        : task
                          ? 'Edit for a new render'
                          : 'Render scene'}
                    </button>
                  </article>
                )
              })}
            </section>
            <ScenePreview
              scene={selectedScene}
              assets={source}
              tasks={renders}
            />
          </div>
        </>
      )}
      {projectEdit && (
        <ProjectForm
          project={current}
          close={() => setProjectEdit(false)}
          saved={() => {
            setProjectEdit(false)
            refresh()
          }}
        />
      )}
      {sceneEdit && (
        <SceneForm
          project={current}
          scene={sceneEdit === 'new' ? undefined : sceneEdit}
          assets={source}
          close={() => setSceneEdit(undefined)}
          saved={(scene) => {
            setSceneEdit(undefined)
            setSelected(scene.id)
            refresh()
            changeTab('scenes')
          }}
        />
      )}
    </div>
  )
}
function ScenePreview({
  scene,
  assets,
  tasks,
}: {
  scene?: Scene
  assets: SourceAsset[]
  tasks: RenderTask[]
}) {
  const output = scene ? latestSceneOutput(tasks, scene.id) : undefined
  const source = scene
    ? assets.find(
        (asset) =>
          scene.spec.assetIds.includes(asset.id) &&
          ['video', 'image'].includes(asset.kind),
      )
    : undefined
  const task = scene
    ? latestSceneTask(tasks, scene.id, scene.revision)
    : undefined
  return (
    <aside className="scene-preview-panel">
      <div className="section-toolbar">
        <h2>Preview</h2>
        {output && (
          <span className="preview-label">
            Rendered output · Rev {output.revision}
          </span>
        )}
      </div>
      <div
        className="preview-screen"
        style={{
          aspectRatio:
            scene?.spec.settings.aspectRatio.replace(':', '/') ?? '16/9',
        }}
      >
        {output ? (
          <video
            key={output.id}
            src={`${apiRoot}/render-tasks/${output.id}/output`}
            controls
            playsInline
            preload="metadata"
          />
        ) : source?.kind === 'image' ? (
          <img src={sourceURL(source)} alt={source.name} />
        ) : source?.kind === 'video' ? (
          <video
            key={source.id}
            src={sourceURL(source)}
            controls
            playsInline
            preload="metadata"
          />
        ) : (
          <div className="preview-placeholder">
            <Clapperboard size={45} />
            <p>Select a scene to preview</p>
          </div>
        )}
      </div>
      {scene && (
        <div className="preview-description">
          <h3>{scene.spec.name}</h3>
          <p>
            {scene.spec.settings.width} × {scene.spec.settings.height} ·{' '}
            {scene.spec.settings.fps} fps ·{' '}
            {durationLabel(scene.spec.durationSeconds)}
          </p>
          {!output && source && (
            <span className="muted">
              Source preview. Render this scene to preview the processed output.
            </span>
          )}
          {output && output.revision < scene.revision && (
            <span className="muted">
              Showing a previous successful revision while your current scene is
              unrendered.
            </span>
          )}
          {task && isActiveTask(task) && (
            <div className="render-activity" role="status">
              {stateLabel(task.state)}…
            </div>
          )}
          {task?.error && <Alert>{task.error.message}</Alert>}
          {output && (
            <a
              className="button"
              href={`${apiRoot}/render-tasks/${output.id}/output`}
              download={`${scene.spec.name}.mp4`}
            >
              <Download size={16} /> Download scene
            </a>
          )}
        </div>
      )}
    </aside>
  )
}

export function RenderQueue() {
  const tasks = useResource<RenderTask[]>('/render-tasks', true, 4000)
  const projects = useResource<Project[]>('/projects', true)
  const [filter, setFilter] = useState('all')
  const all = tasks.value ?? []
  const shown = [...all]
    .filter(
      (task) =>
        filter === 'all' ||
        (filter === 'active' && isActiveTask(task)) ||
        (filter === 'completed' && task.state === 'COMPLETED') ||
        (filter === 'failed' && task.state === 'FAILED'),
    )
    .sort((a, b) => b.createdAt.localeCompare(a.createdAt))
  return (
    <div className="stack">
      <div className="project-heading">
        <div>
          <span className="eyebrow">YOUR PRODUCTION, IN MOTION</span>
          <h1>Render queue</h1>
          <p>Follow each scene from queued work to a saved output.</p>
        </div>
        <span className="queue-total">
          {all.filter(isActiveTask).length} active
        </span>
      </div>
      <div
        className="queue-filters"
        role="group"
        aria-label="Filter render queue"
      >
        {['all', 'active', 'completed', 'failed'].map((key) => (
          <button
            key={key}
            className={filter === key ? 'selected' : ''}
            onClick={() => setFilter(key)}
          >
            {key[0].toUpperCase() + key.slice(1)}
          </button>
        ))}
      </div>
      {tasks.error && <Alert>{tasks.error}</Alert>}
      {!tasks.value && !tasks.error && <Loading />}
      {tasks.value && shown.length === 0 && (
        <div className="workspace-empty">
          <Film size={34} />
          <h3>
            {filter === 'all' ? 'Ready when you are' : 'No matching renders'}
          </h3>
          <p>Rendering tasks appear here when you render a scene.</p>
          <a className="button" href="#/projects">
            Open projects
          </a>
        </div>
      )}
      {shown.length > 0 && (
        <div className="render-queue-list">
          {shown.map((task) => (
            <article key={task.id} className="queue-item">
              <span className="queue-item-icon">
                <Clapperboard size={22} />
              </span>
              <div className="queue-item-copy">
                <a href={`#/projects/${task.projectId}/scenes`}>
                  {projects.value?.find(
                    (project) => project.id === task.projectId,
                  )?.spec.name ?? 'Project'}{' '}
                  <span>· Scene revision {task.revision}</span>
                </a>
                <small>
                  {date(task.createdAt)} · {task.executionMode} · Attempt{' '}
                  {task.attempt.number}
                  {task.attempt.node ? ` · ${task.attempt.node}` : ''}
                </small>
                {task.error && (
                  <p className="queue-error">{task.error.message}</p>
                )}
              </div>
              <TaskState task={task} />
              {task.state === 'COMPLETED' && task.output && (
                <a
                  className="button"
                  href={`${apiRoot}/render-tasks/${task.id}/output`}
                  target="_blank"
                  rel="noreferrer"
                >
                  <Play size={14} /> Preview
                </a>
              )}
            </article>
          ))}
        </div>
      )}
    </div>
  )
}
