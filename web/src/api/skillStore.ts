import { api } from './client'

export type Credential = { id:string; name:string; register?:string; manage?:string; help:string }
export type Pack = {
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

export type Store = { version?: number; products: Pack[]; payments: boolean; device: string }
export type Order = {
  number: string
  amount: number
  seller: string
  expires: number
  codeUrl?: string
  state: 'pending' | 'paid' | 'closed' | 'none' | 'refunded'
}

export const skillStore = {
  list: () => api<Store>('/v1/me/skill-store'),
  draft: (sku: string, skill: number | 'trial', version = 0) =>
    api<{ assistantId: string; prompt: string; title: string }>(
      `/v1/me/skill-store/${sku}/draft/${skill}`, { method: 'POST', headers: { 'X-Store-Version': String(version) } },
    ),
  order: (sku: string, action: 'checkout' | 'status', amount: number, version = 0) =>
    api<Order>(`/v1/admin/skill-store/${sku}/${action}`, { method: 'POST', body: JSON.stringify({ amount, version }) }),
}
