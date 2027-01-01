// Evaluated in the active document. A ref belongs to one logical control,
// never to a position in the document or a caller-provided selector.
async ({ prefix, settle, classifyOnly }) => {
  const selector = [
    'a', 'button', 'input', 'select', 'textarea', 'summary', 'h1', 'h2', 'h3', 'label',
    '[contenteditable]:not([contenteditable="false"])', '[onclick]', '[tabindex="0"]',
    ...['button', 'link', 'tab', 'menuitem', 'checkbox', 'radio', 'option', 'switch',
      'textbox', 'searchbox', 'combobox'].map(role => '[role="' + role + '"]'),
  ].join(',')

  // DOMContentLoaded is often just an empty app shell. Wait briefly for
  // rendering to settle, with a hard cap for pages that update continuously.
  if (settle > 0 && location.href !== 'about:blank') {
    await new Promise(resolve => {
      const finish = () => {
        observer.disconnect()
        clearTimeout(quiet)
        clearTimeout(limit)
        resolve()
      }
      const observer = new MutationObserver(() => {
        clearTimeout(quiet)
        quiet = setTimeout(finish, 85)
      })
      const limit = setTimeout(finish, settle)
      let quiet = setTimeout(finish, document.querySelector(selector) ? 85 : 320)
      observer.observe(document, { subtree: true, childList: true, characterData: true })
    })
  }

  const normalize = text => (text || '').replace(/\s+/g, ' ').trim()
  function describe(el) {
    const tag = el.localName
    const type = el.type || ''
    const button = tag === 'button' || (tag === 'input' && ['submit', 'button', 'reset', 'image'].includes(type))
    let role = el.getAttribute('role')?.toLowerCase()
    if (!role) {
      if (button) role = 'button'
      else if (el.isContentEditable || tag === 'textarea') role = 'textbox'
      else if (tag === 'input') role = ['radio', 'checkbox'].includes(type) ? type : 'textbox'
      else if (tag === 'select') role = 'combobox'
      else if (tag === 'a') role = 'link'
      else if (/^h[123]$/.test(tag)) role = 'heading'
      else role = el.hasAttribute('onclick') ? 'button' : tag
    }
    const labelled = (el.getAttribute('aria-labelledby') || '').split(/\s+/)
      .map(id => document.getElementById(id)?.textContent).join(' ')
    const name = normalize(labelled) || normalize(el.getAttribute('aria-label')) ||
      normalize(el.labels?.[0]?.innerText) || normalize(el.placeholder) || normalize(el.title) ||
      (button && tag === 'input' && normalize(el.value)) || normalize(el.getAttribute('alt')) ||
      (!el.isContentEditable && !['input', 'textarea', 'select'].includes(tag) && normalize(el.innerText)) ||
      normalize(el.querySelector('img[alt]')?.alt) || normalize(el.getAttribute('name'))
    const href = typeof el.href === 'string' ? el.href : ''
    const key = JSON.stringify([tag, type, role, name, href, el.id, el.getAttribute('name'),
      el.getAttribute('data-testid'), el.form?.id, el.form?.action])
    return { tag, role, name, href, key }
  }

  // Classify before collecting text or assigning any actionable references.
  const visible = el => el.getClientRects().length && getComputedStyle(el).visibility === 'visible'
  const body = document.body?.innerText || ''
  const fields = [...document.querySelectorAll('input,textarea,[contenteditable=true]')].filter(visible)
  const hints = fields.map(el => [el.autocomplete,el.name,el.id,el.placeholder,el.getAttribute('aria-label'),el.labels?.[0]?.innerText].join(' ')).join(' ')
  const challenge = [...document.querySelectorAll('iframe,img,canvas,[data-sitekey]')].some(el =>
    visible(el) && /captcha|turnstile|challenges\.cloudflare|人机验证|滑块验证/i.test([el.src,el.id,el.title,el.alt,el.className].join(' ')))
  let needsUser = ''
  if (challenge || /verify (?:that )?you(?: are|'re) (?:a )?human|checking your browser|are you a robot|人机验证|拖动.{0,12}滑块|请完成安全验证/i.test(body)) needsUser = 'challenge'
  else if (/(?:验证码|动态码|verification code|one.time code|security code)[^0-9\n]{0,16}[0-9]{4,8}\b/i.test(body) ||
    /one-time-code|(?:^|[^a-z])otp|验证码|verification.?code|security.?code|auth.?code|短信口令|动态码|captcha/i.test(hints) ||
    fields.length && /输入.{0,12}(?:验证码|动态码)|enter.{0,20}(?:verification|security) code/i.test(body)) needsUser = 'otp'
  else if (/扫码登录|请.{0,8}扫码.{0,8}(确认|授权)|approve (?:the )?(?:sign.in|request) on|use your passkey|请在手机.{0,12}确认/i.test(body)) needsUser = 'device'
  else if (fields.some(el => el.type==='password') || /current-password|new-password|密码|password|api.?key|access.?token|cc-(?:number|csc)/i.test(hints) ||
    fields.length && /sign in to continue|登录后继续|请先登录/i.test(body) ||
    /(?:^|\n)(?:API[ _-]?key|access[ _-]?token|password|密码)\s*[:：]\s*\S+/i.test(body)) needsUser = 'login'
  if (classifyOnly) return needsUser
  if (needsUser) {
    delete window.__rpSnapshot
    return { needsUser, url: location.origin, nodes: [] }
  }
  const state = window.__rpSnapshot
  const samePage = state?.url === location.href && state?.document === document
  const ids = samePage ? state.ids : new WeakMap()
  const refs = new Map()
  const counts = new Map()
  const nodes = []
  for (const el of document.querySelectorAll(selector)) {
    const rect = el.getBoundingClientRect()
    if (!rect.width || !rect.height || getComputedStyle(el).visibility !== 'visible') continue
    const { tag, role, name, href, key } = describe(el)
    const prev = ids.get(el)
    const ref = prev?.key === key ? prev.ref : prefix + (nodes.length + 1)
    if (el.getAttribute('data-rp-ref') !== ref) el.setAttribute('data-rp-ref', ref)
    ids.set(el, { key, ref })
    refs.set(ref, { el, key })
    counts.set(key, (counts.get(key) || 0) + 1)
    const node = {
      ref, role, name: name.slice(0, 120), tag, href,
      x: Math.round(rect.x + rect.width / 2), y: Math.round(rect.y + rect.height / 2),
      w: Math.round(rect.width), h: Math.round(rect.height),
    }
    if (['checkbox', 'radio', 'switch'].includes(role)) {
      node.checked = el.checked ?? el.getAttribute('aria-checked') === 'true'
    }
    if (el.matches(':disabled, [aria-disabled="true"]')) node.disabled = true
    nodes.push(node)
  }
  // The old element may have unmounted between snapshot and action. Rebind
  // only when there is a stable identifier and both matches are unique.
  function resolve(ref) {
    const record = refs.get(ref)
    if (!record || location.href !== window.__rpSnapshot.url) return false
    let { el, key } = record
    if (!el.isConnected) {
      if (counts.get(key) !== 1 || !(el.id || el.getAttribute('name') || el.getAttribute('data-testid') || el.href)) return false
      const matches = Array.from(document.querySelectorAll(selector)).filter(item => describe(item).key === key)
      if (matches.length !== 1 || ids.has(matches[0])) return false
      record.el = el = matches[0]
      ids.set(el, { key, ref })
    }
    if (!el.matches(selector) || describe(el).key !== key) return false
    if (el.getAttribute('data-rp-ref') !== ref) el.setAttribute('data-rp-ref', ref)
    return true
  }
  window.__rpSnapshot = { ids, url: location.href, document, resolve }
  // Receipts, validation messages and other results often have no control.
  // Read rendered text only. innerText on an unrendered body falls back to
  // textContent, which can include hidden elements and scripts.
  let visibleText = ''
  if (document.body?.getClientRects().length) {
    const labels = new Set(nodes.map(node => node.name))
    visibleText = document.body.innerText.split('\n').map(normalize)
      .filter(line => line && !labels.has(line)).join('\n')
    // Keep the end as well: submission errors often follow a long form.
    if (visibleText.length > 4000) {
      visibleText = visibleText.slice(0, 3000) + '\n…\n' + visibleText.slice(-1000)
    }
  }
  return { url: location.href, title: document.title, nodes, visibleText }
}
