import { useState } from 'react'
import type { StoredRun } from '../api'
import { StoredApproval } from '../components/RunApproval'

export function useStoredApproval(refresh: () => void) {
  const [run, review] = useState<StoredRun>()
  const dialog = run && <StoredApproval key={run.id} run={run} close={() => { review(undefined); refresh() }} />
  return { review, dialog }
}
