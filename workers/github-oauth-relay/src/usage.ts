/** Parse OpenAI-compatible token usage from JSON or SSE chunks. */

export type UsageDelta = {
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
}

export function emptyUsage(): UsageDelta {
  return { prompt_tokens: 0, completion_tokens: 0, total_tokens: 0 }
}

export function ingestUsageLine(line: string, into: UsageDelta): UsageDelta {
  const trimmed = line.trim()
  if (!trimmed) return into
  let payload = trimmed
  if (payload.startsWith('data:')) {
    payload = payload.slice('data:'.length).trim()
    if (payload === '[DONE]') return into
  }
  if (!payload.startsWith('{')) return into
  try {
    const raw = JSON.parse(payload) as { usage?: UsageDelta }
    if (!raw.usage) return into
    let total = raw.usage.total_tokens || 0
    if (total <= 0) {
      total = (raw.usage.prompt_tokens || 0) + (raw.usage.completion_tokens || 0)
    }
    if (total > 0) {
      return {
        prompt_tokens: raw.usage.prompt_tokens || 0,
        completion_tokens: raw.usage.completion_tokens || 0,
        total_tokens: total,
      }
    }
  } catch {
    /* ignore */
  }
  return into
}

/** Tee a byte stream, forwarding bytes while accumulating the latest usage. */
export function teeUsageStream(
  body: ReadableStream<Uint8Array> | null,
  onDone: (u: UsageDelta) => void,
): ReadableStream<Uint8Array> | null {
  if (!body) return null
  let usage = emptyUsage()
  let pending = ''
  const decoder = new TextDecoder()
  return body.pipeThrough(
    new TransformStream<Uint8Array, Uint8Array>({
      transform(chunk, controller) {
        controller.enqueue(chunk)
        pending += decoder.decode(chunk, { stream: true })
        let idx: number
        while ((idx = pending.indexOf('\n')) >= 0) {
          const line = pending.slice(0, idx)
          pending = pending.slice(idx + 1)
          usage = ingestUsageLine(line, usage)
        }
      },
      flush() {
        if (pending.trim()) {
          usage = ingestUsageLine(pending, usage)
        }
        onDone(usage)
      },
    }),
  )
}