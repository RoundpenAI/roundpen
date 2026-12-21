import { useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import type { Credential } from '../api/skillStore'

// Intentionally separate from the composer, drafts, message stream and tool
// inputs. Read once from the password element and clear before awaiting I/O.
export function CredentialCard({ sku, spec, changed }: {
  sku:string; spec:Credential; changed:(bound:boolean)=>void
}) {
  const endpoint = '/v1/me/skill-store/' + encodeURIComponent(sku) + '/credentials/' + encodeURIComponent(spec.id)
  const [bound,setBound] = useState<boolean>()
  const [editing,edit] = useState(false)
  const [busy,setBusy] = useState(false)
  const [error,fail] = useState('')
  const [result,inform] = useState('')
  const box = useRef<HTMLInputElement>(null)
  const alive = useRef(false)
  useEffect(()=>{
    alive.current=true
    const controller=new AbortController()
    api<{bound:boolean}>(endpoint,{signal:controller.signal}).then(v=>{
      if(!controller.signal.aborted) setBound(v.bound)
    }).catch(()=>{if(!controller.signal.aborted)fail('无法获取绑定状态，请刷新后重试。')})
    return ()=>{alive.current=false;controller.abort()}
  },[endpoint])
  async function update(remove:boolean) {
    if (busy) return
    if (remove && !window.confirm('解绑 '+spec.name+' 并停止使用此密钥？')) return
    const value = remove ? '' : box.current?.value.trim()
    if (!remove && (!value || !window.isSecureContext)) return
    if(box.current) box.current.value=''
    setBusy(true);fail('');inform('')
    try {
      const v=await api<{bound:boolean}>(endpoint,{
        method:remove?'DELETE':'PUT',redirect:'error',headers:{'X-Skill-Credential':'1'},
        body:remove?undefined:JSON.stringify({key:value}),
      })
      if(!alive.current)return
      setBound(v.bound);edit(false);changed(v.bound)
      inform(v.bound?'已验证并保存。请重新查询以使用新连接。':'凭证已从本机删除。')
    } catch {
      if(alive.current)fail(remove?'解绑失败，请刷新后重试。':'绑定未确认，请检查密钥、服务额度和网络，刷新后重试。')
    } finally {if(alive.current)setBusy(false)}
  }
  return <div className="skill-credential" data-clarity-mask="true">
    <div className="skill-actions">
      <b>{spec.name}</b>
      <small>{bound===undefined?'':bound?'已绑定 · 仅本人':'可选 · 未绑定'}</small>
      {!bound && spec.register && <a className="rp-link" target="_blank" rel="noopener noreferrer sponsored" href={spec.register}>免费注册 {spec.name} <span aria-hidden>↗</span></a>}
      {bound!==undefined && <button type="button" className="rp-link" disabled={busy}
        aria-expanded={editing} onClick={()=>{edit(!editing);fail('');inform('')}}>{editing?'取消':bound?'更换密钥':'绑定 API Key'}</button>}
      {bound && <button type="button" className="rp-link" disabled={busy} onClick={()=>void update(true)}>解绑</button>}
    </div>
    {!bound && spec.register && <small>邀请注册链接 · 当前试做无需注册</small>}
    {editing && <form onSubmit={e=>{e.preventDefault();void update(false)}} autoComplete="off">
      <p>{spec.help}</p>
      <small>仅在下方粘贴密钥，请勿发到聊天框。密钥由 NAS 加密保存，仅向 {spec.name} 验证和请求数据。</small>
      {spec.manage && <a className="rp-link" target="_blank" rel="noopener noreferrer" href={spec.manage}>前往官网获取 API Key ↗</a>}
      {window.isSecureContext ? <div className="skill-actions">
        <input required type="password" ref={box} maxLength={1024} aria-label={spec.name+' API Key'} placeholder="粘贴 API Key"
          autoComplete="new-password" spellCheck={false} disabled={busy} onKeyDown={e=>e.stopPropagation()}/>
        <button className="rp-primary" disabled={busy}>{busy?'正在验证…':'验证并绑定'}</button>
      </div> : <p role="alert">请通过 HTTPS 或本机 localhost 打开 Roundpen 后再输入密钥。</p>}
    </form>}
    {error && <small role="alert">{error}</small>}
    {result && <small role="status">{result}</small>}
  </div>
}
