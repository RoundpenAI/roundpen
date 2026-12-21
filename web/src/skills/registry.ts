import type { ComponentType } from 'react'
import type { Pack } from '../api/skillStore'
import { tracker } from './tracker'
import { stock } from './stock'
import { yatslist } from './yatslist'

export type PanelProps = { pack: Pack; onSnapshot: (text:string)=>void }
type Extension = {
  icon?:string; notice:string; feature:(features:string[],sku:string)=>string
  Panel: ComponentType<PanelProps>
}
const panels = new Map<string,Extension>([['stock',stock],['tracker',tracker],['yatslist',yatslist]])
export const panelFor = (pack:Pack) => panels.get(pack.runtime?.panel ?? '')
const art: Record<string, string> = {
  bid: 'M20 3H6v26h20V9l-6-6v7h6 M11 15h10 M11 21l3 3 6-6',
  event: 'M4 7h24v21H4z M4 13h24 M10 4v6 M22 4v6 M11 20l4 4 7-7',
  video: 'M3 7h19v18H3z M22 14l7-5v14l-7-5 M10 12l6 4-6 4z',
  office: 'M4 5h24v22H4z M4 12h24 M4 19h24 M13 12v15',
  insurance: 'M16 3l11 4v8q0 9-11 14Q5 24 5 15V7z M11 15l4 4 6-7',
  sales: 'M5 27v-3q0-6 8-6t8 6v3 M13 14a5 5 0 1 0 0-10 5 5 0 1 0 0 10 M22 6q7 4 0 8 M24 18q5 1 5 8',
}

export const iconFor = (sku:string) => panels.get(sku)?.icon ?? art[sku] ?? art.office
