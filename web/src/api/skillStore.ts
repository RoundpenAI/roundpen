import { api } from './client'

export type Credential = { id:string; name:string; register?:string; manage?:string; help:string }
export type Pack = {
  analytics?: boolean
  runtime?: { panel?: string; features?: string[]; credentials?: Credential[] }
  fields?: { label:string; hint?:string }[]
  sku: string
  name: string
  category: string
  summary: string
  amount: number
  preview: boolean
  owned: boolean
  assistantId?: string
  input: string
  report: string
  samples: { title: string; detail: string; label: string }[]
  skills: { title: string }[] | null
}

export type Store = { analytics?: boolean; analyticsAvailable?: boolean; version?: number; products: Pack[]; payments: boolean; device: string }
export type Order = {
  number: string
  amount: number
  seller: string
  expires: number
  codeUrl?: string
  state: 'pending' | 'paid' | 'closed' | 'none' | 'refunded'
}

export const skillStore = {
  list: async () => {
    const store = await api<Store>('/v1/me/skill-store')
    for (const p of store.products) p.analytics = store.analytics
    return store
  },
  draft: (sku: string, skill: number | 'trial', version = 0) =>
    api<{ ticket?: string; template?: string; assistantId: string; prompt: string; title: string }>(
      `/v1/me/skill-store/${sku}/draft/${skill}`, { method: 'POST', headers: { 'X-Store-Version': String(version) } },
    ),
  order: (sku: string, action: 'checkout' | 'status', amount: number, version = 0) =>
    api<Order>(`/v1/admin/skill-store/${sku}/${action}`, { method: 'POST', body: JSON.stringify({ amount, version }) }),
}

type SkillEvent = { sku: string } & (
  | { kind: 'view' | 'click' | 'tool'; index?: number; version?: number }
  | { kind: 'attach'; session: string; template: string; ticket: string }
)

function record(data: SkillEvent | { enabled: boolean }) {
  return api<void>('/v1/me/skill-metrics', {
    method: 'POST', keepalive: true, headers: { 'X-Skill-Metrics': '1' }, body: JSON.stringify(data),
  })
}

export const skillMetrics = {
  event: (event: SkillEvent) => record(event).catch(() => {}),
  preference: (enabled: boolean) => record({ enabled }),
}
