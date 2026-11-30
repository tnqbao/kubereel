import { useEffect, useState } from 'react'
import { createRoot } from 'react-dom/client'
import {
  Clapperboard,
  FolderOpen,
  Layers3,
  LogOut,
  Settings as SettingsIcon,
} from 'lucide-react'
import { errorMessage, request, setSessionToken, useResource } from './api'
import { Projects, ProjectWorkspace, RenderQueue } from './projectWorkspace'
import { Settings } from './settings'
import type { User } from './types'
import { Alert, Loading } from './ui'
import { workspaceRoute, type Capabilities } from './workspaceData'
import './style.css'
import './production.css'

const pages = [
  { key: 'projects', label: 'Projects', icon: FolderOpen },
  { key: 'queue', label: 'Render queue', icon: Layers3 },
  { key: 'settings', label: 'Settings', icon: SettingsIcon },
] as const
function App() {
  const session = useResource<User>('/auth/me')
  const capabilities = useResource<Capabilities>('/workspace')
  const [route, setRoute] = useState(() => workspaceRoute(location.hash))
  const [error, setError] = useState('')
  useEffect(() => {
    const navigate = () => {
      setRoute(workspaceRoute(location.hash))
      window.scrollTo(0, 0)
    }
    window.addEventListener('hashchange', navigate)
    return () => window.removeEventListener('hashchange', navigate)
  }, [])
  useEffect(() => {
    if (session.value) setSessionToken(session.value.csrfToken)
  }, [session.value])
  const title = pages.find((page) => page.key === route.page)!.label
  return (
    <div className="shell production-shell">
      <aside className="sidebar">
        <a className="brand" href="#/projects">
          <span className="brand-mark">
            <Clapperboard size={23} />
          </span>
          <span>
            KubeReel<small>VIDEO PRODUCTION</small>
          </span>
        </a>
        <span className="navigation-label">WORKSPACE</span>
        <nav aria-label="Production workspace">
          {pages.map(({ key, label, icon: Icon }) => (
            <a
              key={key}
              href={`#/${key}`}
              aria-current={route.page === key ? 'page' : undefined}
            >
              <Icon size={18} />
              {label}
            </a>
          ))}
        </nav>
        <div className="sidebar-note">
          <Clapperboard size={19} />
          <strong>
            Your machines.
            <br />
            One creative workspace.
          </strong>
          <p>
            Source media, independent scenes, and the space to make them yours.
          </p>
        </div>
        {session.value && (
          <div className="sidebar-account">
            <span className="avatar">
              {session.value.username.slice(0, 1).toUpperCase()}
            </span>
            <span>
              <strong>{session.value.username}</strong>
              <small>Administrator</small>
            </span>
            <button
              className="icon-button"
              type="button"
              aria-label="Sign out"
              onClick={async () => {
                try {
                  await request('/auth/logout', { method: 'POST' })
                  location.assign('/login')
                } catch (err) {
                  setError(errorMessage(err))
                }
              }}
            >
              <LogOut size={17} />
            </button>
          </div>
        )}
      </aside>
      <main className="workspace">
        <header className="topbar">
          <span>Workspace</span>
          <span className="slash">/</span>
          <strong>{title}</strong>
          {capabilities.value && (
            <span className="execution-mode">
              {capabilities.value.executionMode === 'standalone'
                ? 'Standalone · CPU'
                : 'Kubernetes'}
            </span>
          )}
        </header>
        <div className="content">
          {(error || session.error || capabilities.error) && (
            <Alert>{error || session.error || capabilities.error}</Alert>
          )}
          {(!session.value || !capabilities.value) &&
            !session.error &&
            !capabilities.error && <Loading />}
          {session.value && capabilities.value && (
            <>
              {route.page === 'projects' && !route.projectId && <Projects />}
              {route.page === 'projects' && route.projectId && (
                <ProjectWorkspace
                  key={route.projectId}
                  id={route.projectId}
                  tab={route.tab}
                  capabilities={capabilities.value}
                />
              )}
              {route.page === 'queue' && <RenderQueue />}
              {route.page === 'settings' && (
                <>
                  <div className="project-heading">
                    <div>
                      <h1>Settings</h1>
                      <p>Your account and workspace access.</p>
                    </div>
                  </div>
                  <Settings user={session.value} />
                </>
              )}
            </>
          )}
        </div>
      </main>
    </div>
  )
}
createRoot(document.getElementById('root')!).render(<App />)
