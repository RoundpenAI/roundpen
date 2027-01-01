// The only operation available to the opaque frame is this preview's bounded JSON store.
addEventListener('message', async event => {
  const frame = document.querySelector('iframe')
  const port = event.ports[0]
  if (!frame || event.source !== frame.contentWindow || event.origin !== 'null' || !port) return
  const { key, method, body } = event.data || {}
  if (typeof key !== 'string' || !/^[a-zA-Z0-9_-]{1,64}$/.test(key) ||
      !['GET', 'PUT'].includes(method) || typeof body !== 'string' || body.length > 8192) {
    port.postMessage({ status: 400 })
    return
  }
  try {
    if (new TextEncoder().encode(body).length > 8192) {
      port.postMessage({ status: 413 })
      return
    }
    if (testing) {
      // The isolated test context is destroyed after each check.
      if (method === 'PUT') {
        try { JSON.parse(body) } catch {
          port.postMessage({ status: 400 })
          return
        }
        if (sessionStorage.length >= 32 && sessionStorage.getItem(key) === null) {
          port.postMessage({ status: 507 })
          return
        }
        sessionStorage.setItem(key, body)
        port.postMessage({ status: 204 })
      } else {
        const value = sessionStorage.getItem(key)
        port.postMessage({ status: value === null ? 404 : 200, body: value })
      }
      return
    }
    const r = await fetch('./_data/' + key + (method === 'GET' ? '?optional=1' : ''), {
      method, redirect: 'error', cache: 'no-store',
      ...(method === 'PUT' ? { body, headers: { 'Content-Type': 'application/json' } } : {})
    })
    if (r.status === 204 && method === 'GET') {
      // Keep the public _data contract identical in the frame and in Chrome tests.
      port.postMessage({ status: 404 })
    } else if (r.status === 200 && method === 'GET' && r.headers.get('content-type')?.startsWith('application/json')) {
      const text = await r.text()
      JSON.parse(text)
      port.postMessage({ status: 200, body: text })
    } else {
      port.postMessage({ status: r.status === 200 ? 502 : r.status })
    }
  } catch {
    port.postMessage({ status: 502 })
  }
})
