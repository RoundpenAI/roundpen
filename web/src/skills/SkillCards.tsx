import { useEffect, useRef, useState, type ReactNode } from 'react'
import { skillStore, type Pack } from '../api/skillStore'
import { CredentialCard } from './CredentialCard'
import { panelFor } from './registry'
import './skill-cards.css'

export function SkillCards({pack, onSnapshot, fallback}: {
  pack:Pack; onSnapshot:(text:string)=>void; fallback?:ReactNode
}) {
  const Panel=panelFor(pack)?.Panel
  const [values,update]=useState<string[]>([])
  const [report,setReport]=useState('')
  const [generation,bump]=useState(0)
  const fields=pack.fields ?? []
  const currentValues = useRef(values)
  function emit(snapshot:string, answers:string[]) {
    const lines=fields.flatMap((f,i)=>answers[i]?.trim()?[f.label+'：'+answers[i].trim()]:[])
    onSnapshot([snapshot,...lines].filter(Boolean).join('\n'))
  }
  return <>
    {pack.runtime?.credentials?.map(spec=><CredentialCard key={spec.id} spec={spec} sku={pack.sku}
      changed={()=>{bump(n=>n+1);setReport('');emit('',values)}} />)}
    {Panel ? <Panel key={generation} pack={pack} onSnapshot={text=>{setReport(text);emit(text,currentValues.current)}}/> : fallback}
    {!!fields.length && <div className="skill-fields" data-clarity-mask="true">
      <small>填写后将加入可编辑的任务草稿。请勿填写密钥、密码等敏感信息。</small>
      {fields.map((field,i)=><label key={i}>{field.label}
        <input value={values[i]??''} placeholder={field.hint} maxLength={500} onChange={e=>{
          const next=values.slice();next[i]=e.target.value;currentValues.current=next;update(next);emit(report,next)
        }}/>
      </label>)}
    </div>}
  </>
}

// No API keys or card values pass through a model-generated message.
export function ChatSkillCards({sku,fill}:{sku:string;fill:(s:string)=>void}){
  const [pack,set]=useState<Pack>()
  const [text,snapshot]=useState('')
  useEffect(()=>{
    let active=true
    skillStore.list().then(data=>{if(active)set(data.products.find(p=>p.sku===sku))}).catch(()=>{})
    return ()=>{active=false}
  },[sku])
  if(!pack || (!pack.runtime && !pack.fields?.length))return null
  return <details className="chat-skill-tools">
    <summary>{pack.name} · 技能工具{pack.runtime?.credentials?.length?'与服务绑定':''}</summary>
    <SkillCards pack={pack} onSnapshot={snapshot}/>
    {text && <button type="button" className="rp-link" onClick={()=>fill(text)}>将结果加入消息草稿</button>}
  </details>
}
