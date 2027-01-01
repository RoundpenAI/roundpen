(() => {
  const base = new URL('./_data/', document.baseURI).href
  const nativeFetch = window.fetch.bind(window)
  window.fetch = async (input, init) => {
    const request = new Request(input, init)
    if (!request.url.startsWith(base)) return nativeFetch(request)
    const key = new URL(request.url).pathname.split('/').pop()
    const method = request.method
    const body = method === 'PUT' ? await request.text() : ''
    const { port1, port2 } = new MessageChannel()
    return new Promise((resolve, reject) => {
      const timeout = setTimeout(() => { port1.close(); reject(new Error('Preview data timeout')) }, 15000)
      port1.onmessage = ({ data }) => {
        clearTimeout(timeout)
        port1.close()
        resolve(new Response(data.body ?? null, { status: data.status, headers: { 'Content-Type': 'application/json' } }))
      }
      parent.postMessage({ key, method, body }, '*', [port2])
    })
  }
})()
