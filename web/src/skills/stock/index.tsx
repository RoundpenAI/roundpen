import { StockResearch } from './StockResearch'
import type { PanelProps } from '../registry'

export const stock = {
  icon: 'M4 4v24h24 M8 22l6-8 5 4 9-12 M21 6h7v7',
  notice: '仅供资料整理与研究，不提供买卖建议或收益承诺。数据和分析可能延迟、缺失或有误，请独立核实。购买不含行情授权。本机试验功能可能中断，提醒不能保证送达。',
  feature: (features:string[])=>features.includes('watch') ? '本机试验 · 到价、日涨跌、均线、财报与收盘复盘' : '',
  Panel({pack,onSnapshot}:PanelProps) {
    const features=pack.runtime?.features ?? []
    return <StockResearch analytics={pack.analytics} onSnapshot={onSnapshot} watch={features.includes('watch')} personal={features.includes('personal')} owned={pack.owned}/>
  },
}
