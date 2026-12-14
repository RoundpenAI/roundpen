/** Resolve a file under `web/public` with the Vite / fnOS base path. */
export function publicAsset(name: string): string {
  const base = import.meta.env.BASE_URL || '/'
  const path = name.replace(/^\//, '')
  return `${base}${path}`.replace(/([^:]\/)\/+/g, '$1')
}
