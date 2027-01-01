import { useEffect, useRef } from 'react'
import { IconClose } from '@douyinfe/semi-icons'
import { meWorkspace } from '../api'
import { useT } from '../i18n'

export function Preview({ file, path, index, remove }: { path: string; file?: File; index: number; remove?: () => void }) {
  const t = useT()
  const image = useRef<HTMLImageElement>(null)
  useEffect(() => {
    if (!file) return
    const src = URL.createObjectURL(file)
    if (image.current) image.current.src = src
    return () => URL.revokeObjectURL(src)
  }, [file])
  return <span>
    <img ref={image} alt={t('run.image', { n: index + 1 })} title={file?.name} src={file ? undefined : meWorkspace.contentUrl(path)} />
    <button type="button" className="rp-icon" aria-label={t('run.removeImage', { n: index + 1 })}
      disabled={!remove} onClick={remove}><IconClose size="small" /></button>
  </span>
}

export function SentImages({ paths }: { paths: string[] }) {
  const t = useT()
  if (!paths.length) return null
  return <div className="run-images">{paths.map((path, i) => {
    const src = meWorkspace.contentUrl(path)
    return <a href={src} target="_blank" rel="noreferrer" key={path}>
      <img src={src} loading="lazy" alt={t('run.image', { n: i + 1 })} />
    </a>
  })}</div>
}
