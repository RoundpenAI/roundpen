import { isFnOSApp } from '../api/client'
import type { FnosClientAction } from './fnosClientAction'
export { parseFnosClientAction } from './fnosClientAction'

type TrimOpenSdk = {
  isStandaloneWeb?: boolean
  openFile: (path: string) => Promise<unknown>
  showFileDetails: (paths: string[], options?: object) => Promise<unknown>
  openFileManager: (path: string) => Promise<unknown>
}

/** True when the SPA can call Trim host open APIs. */
export function canOpenOnFnOSHost(): boolean {
  return isFnOSApp()
}

/**
 * Open a host path via Trim JS SDK. Returns false when not in fnOS host UI.
 */
export async function fulfillFnosOpen(action: FnosClientAction): Promise<boolean> {
  if (!canOpenOnFnOSHost()) return false
  const mod = (await import('@trimjs/web-app')) as { TrimApp: new () => TrimOpenSdk }
  const sdk = new mod.TrimApp()
  if (sdk.isStandaloneWeb) {
    throw new Error('standalone')
  }
  switch (action.action) {
    case 'details':
      await sdk.showFileDetails([action.path])
      break
    case 'manager':
      await sdk.openFileManager(action.path)
      break
    default:
      await sdk.openFile(action.path)
  }
  return true
}
