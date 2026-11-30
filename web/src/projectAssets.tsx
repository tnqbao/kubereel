import { useEffect, useRef, useState } from 'react'
import {
  FileAudio,
  FileText,
  Film,
  Image as ImageIcon,
  Plus,
  Upload,
  X,
} from 'lucide-react'
import { apiRoot, errorMessage, request } from './api'
import { Alert, bytes, Empty, Modal } from './ui'
import type { Capabilities, SourceAsset } from './workspaceData'

export const sourceURL = (asset: SourceAsset) =>
  `${apiRoot}/projects/${asset.projectId}/assets/${asset.id}/download`
const kindIcon = {
  video: Film,
  image: ImageIcon,
  audio: FileAudio,
  subtitle: FileText,
}
export function AssetThumbnail({ asset }: { asset: SourceAsset }) {
  const Icon = kindIcon[asset.kind]
  if (asset.kind === 'image')
    return <img src={sourceURL(asset)} alt={asset.name} loading="lazy" />
  if (asset.kind === 'video')
    return (
      <video
        src={sourceURL(asset)}
        preload="metadata"
        muted
        playsInline
        aria-label={asset.name}
      />
    )
  return <Icon size={30} />
}
export function AssetPreview({
  asset,
  close,
}: {
  asset: SourceAsset
  close: () => void
}) {
  return (
    <Modal title={asset.name} close={close}>
      <div className="asset-preview">
        {asset.kind === 'image' && (
          <img src={sourceURL(asset)} alt={asset.name} />
        )}
        {asset.kind === 'video' && (
          <video src={sourceURL(asset)} controls autoPlay playsInline />
        )}
        {asset.kind === 'audio' && <audio src={sourceURL(asset)} controls />}
        {asset.kind === 'subtitle' && (
          <div className="preview-placeholder">
            <FileText size={40} />
            <p>Subtitle source</p>
          </div>
        )}
        <p className="muted">
          {asset.kind} · {bytes(asset.sizeBytes)}
        </p>
        <a className="button" href={sourceURL(asset)} download={asset.name}>
          Download source
        </a>
      </div>
    </Modal>
  )
}
export function ProjectAssets({
  projectId,
  assets,
  capabilities,
  changed,
}: {
  projectId: string
  assets: SourceAsset[]
  capabilities: Capabilities
  changed: () => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const controller = useRef<AbortController | null>(null)
  const [uploading, setUploading] = useState('')
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<SourceAsset>()
  useEffect(() => () => controller.current?.abort(), [])
  async function upload(files: FileList | File[]) {
    if (uploading) return
    setError('')
    const abort = new AbortController()
    controller.current = abort
    try {
      for (const file of Array.from(files)) {
        if (file.size > capabilities.maxUploadBytes)
          throw new Error(
            `${file.name} exceeds the ${bytes(capabilities.maxUploadBytes)} upload limit.`,
          )
        setUploading(file.name)
        await request(
          `/projects/${projectId}/assets?name=${encodeURIComponent(file.name)}`,
          { method: 'POST', body: file, signal: abort.signal },
        )
        changed()
      }
    } catch (err) {
      if (!abort.signal.aborted) setError(errorMessage(err))
    } finally {
      setUploading('')
      controller.current = null
      if (input.current) input.current.value = ''
    }
  }
  async function remove(asset: SourceAsset) {
    if (
      !confirm(
        `Delete source “${asset.name}”? Sources referenced by a scene revision cannot be deleted.`,
      )
    )
      return
    try {
      await request(`/projects/${projectId}/assets/${asset.id}`, {
        method: 'DELETE',
      })
      changed()
    } catch (err) {
      setError(errorMessage(err))
    }
  }
  return (
    <div className="stack">
      {error && <Alert>{error}</Alert>}
      <div
        className={`upload-zone ${uploading ? 'is-uploading' : ''}`}
        onDragOver={(event) => event.preventDefault()}
        onDrop={(event) => {
          event.preventDefault()
          void upload(event.dataTransfer.files)
        }}
      >
        <div className="upload-emblem">
          <Upload size={24} />
        </div>
        <div>
          <h3>
            {uploading
              ? `Uploading ${uploading}`
              : 'Bring your media into the workspace'}
          </h3>
          <p>
            Drop video, images, audio or subtitles here. Up to{' '}
            {bytes(capabilities.maxUploadBytes)} per file.
          </p>
        </div>
        <input
          ref={input}
          type="file"
          multiple
          hidden
          accept=".mp4,.mov,.m4v,.mkv,.webm,.avi,.png,.jpg,.jpeg,.webp,.mp3,.wav,.m4a,.aac,.ogg,.flac,.srt,.ass,.vtt"
          onChange={(event) => {
            if (event.target.files) void upload(event.target.files)
          }}
        />
        {uploading ? (
          <button
            className="button"
            onClick={() => controller.current?.abort()}
          >
            <X size={16} /> Cancel upload
          </button>
        ) : (
          <button
            className="button primary"
            onClick={() => input.current?.click()}
          >
            <Plus size={16} /> Browse files
          </button>
        )}
      </div>
      {assets.length === 0 ? (
        <Empty>
          Your source library is empty. Upload media to start building scenes.
        </Empty>
      ) : (
        <div className="source-grid">
          {assets.map((asset) => (
            <article key={asset.id} className="source-card">
              <button
                className="source-thumbnail"
                onClick={() => setPreview(asset)}
                aria-label={`Preview ${asset.name}`}
              >
                <AssetThumbnail asset={asset} />
                <span className="media-kind">{asset.kind}</span>
              </button>
              <div className="source-info">
                <strong title={asset.name}>{asset.name}</strong>
                <small>
                  {bytes(asset.sizeBytes)} · {asset.kind}
                </small>
                <button
                  className="text-button danger"
                  onClick={() => void remove(asset)}
                >
                  Delete source
                </button>
              </div>
            </article>
          ))}
        </div>
      )}
      {preview && (
        <AssetPreview asset={preview} close={() => setPreview(undefined)} />
      )}
    </div>
  )
}
