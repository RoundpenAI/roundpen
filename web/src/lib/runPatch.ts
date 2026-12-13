import type { StoredRun } from '../api'

export type Forge = 'github' | 'gitlab' | 'gitea'

export function compareLink({ origin, target, branch }: StoredRun['git'], forge: Forge | '') {
  if (!origin || !target || !branch || !forge || !/^https:\/\/[\w.-]+(:\d+)?(\/[\w.-]+){2,}$/.test(origin)) return
  if (forge === 'gitlab') {
    const query = new URLSearchParams({
      'merge_request[source_branch]': branch,
      'merge_request[target_branch]': target,
    })
    return origin + '/-/merge_requests/new?' + query
  }
  return origin + '/compare/' + encodeURIComponent(target) + '...' + encodeURIComponent(branch)
    + (forge === 'github' ? '?expand=1' : '')
}

export function pushCommand({ repository, git: { commit, branch } }: StoredRun) {
  if (!repository || !commit || !branch || !/^[a-f0-9]{40,64}$/.test(commit) ||
    !/^roundpen-[a-zA-Z0-9-]+$/.test(branch) || !/^[\p{L}\p{N}_./ -]+$/u.test(repository)) return
  return `git -C '/workspace/${repository}' push origin ${commit}:refs/heads/${branch}`
}

// Retain exact text for the download. Bound DOM work even for minified files.
export function patchPreview(text: string) {
  const preview = text.slice(0, 120000)
  const lines = preview.split('\n', 1201)
  const clipped = preview.length < text.length || lines.length > 1200
  if (clipped) lines.pop()
  const files: { title: string; lines: string[]; plus: number; minus: number }[] = []
  let hunk = false
  for (const line of lines) {
    if (line.startsWith('diff --git ')) {
      const title = line.slice(11).replace(/^a\/(.*) b\/\1$/, '$1')
      files.push({ title, lines: [], plus: 0, minus: 0 })
      hunk = false
      continue
    }
    const file = files.at(-1)
    if (!file) continue
    if (line.startsWith('@@')) hunk = true
    if (hunk && line.startsWith('+')) file.plus++
    if (hunk && line.startsWith('-')) file.minus++
    file.lines.push(line)
  }
  return { files, clipped }
}
