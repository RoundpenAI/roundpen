// A sandboxed page has an opaque origin. Load its workers through a local
// Blob and import the real entry by URL so module-relative imports still work.
(() => {
  const NativeWorker = window.Worker
  if (!NativeWorker || self.origin !== 'null') return
  const base = new URL('.', location.href)
  window.Worker = class extends NativeWorker {
    constructor(input, options) {
      const entry = new URL(input, document.baseURI)
      if (!entry.href.startsWith(base.href)) {
        super(input, options)
        return
      }
      const source = JSON.stringify(entry.href)
      // Chrome cannot load module workers from opaque Blob origins. Queue
      // messages in a classic bootstrap while the module graph loads.
      const js = options?.type === 'module' ? `
        const early = []
        const hold = e => { e.stopImmediatePropagation(); early.push(new MessageEvent('message', { data: e.data, ports: e.ports, origin: e.origin })) }
        addEventListener('message', hold)
        import(${source}).then(() => {
          removeEventListener('message', hold)
          early.forEach(e => dispatchEvent(e))
        }, err => setTimeout(() => { throw err }))
      ` : 'importScripts(' + source + ')'
      const blob = URL.createObjectURL(new Blob([js], { type: 'text/javascript' }))
      // Emscripten workers can take a sibling WASM URL as their fragment
      // when location.pathname no longer refers to the original script.
      const wasm = new URL(entry)
      wasm.pathname = wasm.pathname.replace(/\.m?js$/i, '.wasm')
      const hash = entry.hash || (wasm.href === entry.href ? '' : '#' + encodeURIComponent(wasm.href))
      try {
        super(blob + hash, { ...options, type: 'classic' })
      } finally {
        URL.revokeObjectURL(blob)
      }
    }
  }
})()
