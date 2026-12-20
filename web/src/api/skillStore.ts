import { api } from './client'

export type Pack = {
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

export type Store = { products: Pack[]; payments: boolean; device: string }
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
  draft: (sku: string, skill: number | 'trial') =>
    api<{ assistantId: string; prompt: string; title: string }>(
      `/v1/me/skill-store/${sku}/draft/${skill}`, { method: 'POST' },
    ),
  order: (sku: string, action: 'checkout' | 'status') =>
    api<Order>(`/v1/admin/skill-store/${sku}/${action}`, { method: 'POST', body: '{}' }),
}
