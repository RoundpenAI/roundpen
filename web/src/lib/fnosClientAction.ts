export type FnosOpenAction = 'open' | 'details' | 'manager'

export type FnosClientAction = {
  kind: 'fnos.open'
  action: FnosOpenAction
  path: string
}

/**
 * Parse an OpenHostPath (or similar) tool result for a fnOS client action.
 */
export function parseFnosClientAction(output: unknown): FnosClientAction | null {
  const obj = asObject(output)
  if (!obj) return null
  const raw = obj._clientAction
  const actionObj = asObject(raw)
  if (!actionObj || actionObj.kind !== 'fnos.open') return null
  const path = String(actionObj.path ?? '').trim()
  if (!path) return null
  let action = String(actionObj.action ?? 'open').trim().toLowerCase()
  if (action !== 'details' && action !== 'manager') action = 'open'
  return { kind: 'fnos.open', action: action as FnosOpenAction, path }
}

function asObject(v: unknown): Record<string, unknown> | null {
  if (!v) return null
  if (typeof v === 'string') {
    try {
      const parsed = JSON.parse(v) as unknown
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed as Record<string, unknown>
      }
    } catch {
      return null
    }
    return null
  }
  if (typeof v === 'object' && !Array.isArray(v)) {
    return v as Record<string, unknown>
  }
  return null
}
