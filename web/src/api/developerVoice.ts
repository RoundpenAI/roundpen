import { api } from './client'

export type DeveloperVoiceBlock =
  | { type: 'markdown'; title?: string; body: string }
  | { type: 'image'; url: string; alt?: string }
  | { type: 'link'; label: string; href: string }

export type DeveloperVoice = {
  version?: number
  title?: string
  intro?: string
  blocks?: DeveloperVoiceBlock[]
}

export const developerVoiceApi = {
  get: () => api<{ voice: DeveloperVoice | null }>('/v1/developer-voice'),
}