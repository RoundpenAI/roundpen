import { useEffect, useRef, useState, type ClipboardEvent } from 'react'
import { IconImageStroked } from '@douyinfe/semi-icons'
import { meWorkspace } from '../api'
import { useT } from '../i18n'
import { splitImagePrompt, useRunDrafts, type DraftImage } from './runDrafts'
import { Preview } from '../components/RunImages'

const formats = new Map([['image/png', 'png'], ['image/jpeg', 'jpg'], ['image/gif', 'gif'], ['image/webp', 'webp']])

function newPath(file: File) {
  // crypto.randomUUID is unavailable on a plain HTTP LAN origin.
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
  return 'attachments/rp-' + id + '.' + formats.get(file.type)
}

// Paths, never base64, travel with the prompt through reconnects, steers and retries.
export function useRunImages(sessionId: string) {
  const t = useT()
  const drafts = useRunDrafts()
  const [images, setImages] = useState<DraftImage[]>(() => drafts.images.get(sessionId) ?? [])
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const picker = useRef<HTMLInputElement>(null)
  const uploaded = useRef(new Set<string>())
  const pending = useRef(false)
  useEffect(() => () => { pending.current = false }, [])
  const change = (next: DraftImage[]) => {
    if (next.length) drafts.images.set(sessionId, next)
    else drafts.images.delete(sessionId)
    setImages(next)
    setError('')
  }
  // Decode the wire format before editing. Restored workspace references
  // can be removed and reordered with fresh images without uploading again.
  const restore = (prompt: string) => {
    const { text, paths } = splitImagePrompt(prompt)
    const current = drafts.images.get(sessionId) ?? []
    const extra = [...new Set(paths)].filter(path => !current.some(img => img.path === path))
    if (extra.length) change([...current, ...extra.map(path => ({ path }))])
    return text
  }
  const add = (files: File[]) => {
    if (!files.length || pending.current) return
    if (images.length + files.length > 4 || files.some(f => !formats.has(f.type) || !f.size || f.size > 8 * 1024 * 1024)) {
      setError(t('run.imageLimit'))
      return
    }
    change([...images, ...files.map(file => ({ file, path: newPath(file) }))])
  }
  const paste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    const files = Array.from(e.clipboardData.files).filter(f => f.type.startsWith('image/'))
    if (!files.length) return
    e.preventDefault()
    add(files)
  }
  const send = async (draft: string, submit: (text: string) => Promise<boolean>) => {
    if (pending.current || images.length > 4) return
    if (!images.length) return submit(draft.trim())
    pending.current = true
    setSending(true)
    setError('')
    try {
      for (const image of images) {
        if (image.file && !uploaded.current.has(image.path)) {
          await meWorkspace.upload(image.path, image.file)
          uploaded.current.add(image.path)
        }
        if (!pending.current) return
      }
      const refs = images.map(({ path }, i) => `[Image #${i + 1}] /workspace/${path}`).join('\n')
      const text = (draft.trim() || t('run.imageOnly')) + '\n\n' + refs
      if (await submit(text)) {
        uploaded.current.clear()
        change([])
      }
    } catch {
      setError(t('run.imageError'))
    } finally {
      pending.current = false
      setSending(false)
    }
  }
  return {
    paste, send, sending, restore, attached: !!images.length,
    button: <>
      <input hidden type="file" ref={picker} multiple accept={[...formats.keys()].join(',')} onChange={e => {
        add(Array.from(e.target.files ?? []))
        e.target.value = ''
      }} />
      <button type="button" className="rp-icon" disabled={sending} title={t('run.addImage')}
        aria-label={t('run.addImage')} onClick={() => picker.current?.click()}><IconImageStroked /></button>
    </>,
    preview: <>
      {!!images.length && <div className="run-images">
        {images.map(({ file, path }, i) => <Preview key={path} path={path} file={file} index={i}
          remove={sending ? undefined : () => change(images.filter(img => img.path !== path))} />)}
        <small role="status">{t(sending ? 'run.uploadingImages' : 'run.imageHint')}</small>
      </div>}
      {(images.length > 4 || error) && <small role="alert">{images.length > 4 ? t('run.imageLimit') : error}</small>}
    </>,
  }
}
