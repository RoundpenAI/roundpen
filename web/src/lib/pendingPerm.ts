import type { AssistTicket } from '../api'

export type PendingPerm = {
  runId?: string
  title: string
  options: { optionId: string; name: string; kind?: string }[]
  ticketId: string
  requestId?: string
  input?: unknown
}

type TicketPayload = {
  runId?: string
  requestId?: string
  toolTitle?: string
  input?: unknown
  options?: { optionId?: string; name?: string; kind?: string }[]
}

export function permFromTicket(ticket: AssistTicket): PendingPerm | null {
  if (ticket.kind !== 'permission' || ticket.status !== 'pending' || !ticket.sessionId) return null
  const payload = (ticket.payload ?? {}) as TicketPayload
  const options = (payload.options ?? [])
    .filter((option) => option.optionId)
    .map((option) => ({
      optionId: option.optionId!,
      name: option.name || option.optionId!,
      kind: option.kind,
    }))
  if (!payload.requestId || !options.length) return null
  return {
    runId: payload.runId,
    title: payload.toolTitle || ticket.contextSummary || ticket.title,
    options,
    ticketId: ticket.id,
    requestId: payload.requestId,
    input: payload.input,
  }
}

export function pendingPermForSession(tickets: AssistTicket[], sessionId: string): PendingPerm | null {
  for (const ticket of tickets) {
    if (ticket.sessionId !== sessionId) continue
    const perm = permFromTicket(ticket)
    if (perm) return perm
  }
  return null
}
