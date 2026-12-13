import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { StoredRun } from '../api'
import { compareLink, patchPreview, pushCommand } from './runPatch.ts'

test('preview groups files, counts only hunk lines and bounds large previews', () => {
  const diff = 'diff --git a/file name b/file name\n--- a/file name\n+++ b/file name\n@@ -1 +1 @@\n-foo\n+bar\n+baz\n'
  const preview = patchPreview(diff + 'diff --git a/image b/image\nGIT binary patch\n')
  assert.equal(preview.files[0].title, 'file name')
  assert.equal(preview.files[0].plus, 2)
  assert.equal(preview.files[0].minus, 1)
  assert.equal(preview.files[1].title, 'image')
  assert.equal(preview.clipped, false)
  assert.equal(patchPreview(diff.repeat(400)).clipped, true)
})

test('compare links require a safe origin and encode branch names', () => {
  const git = { origin: 'https://git.example.org/team/project', target: 'feature/base', branch: 'roundpen-a' }
  assert.equal(compareLink(git, 'gitea'), git.origin + '/compare/feature%2Fbase...roundpen-a')
  const link = new URL(compareLink(git, 'gitlab')!)
  assert.equal(link.searchParams.get('merge_request[target_branch]'), git.target)
  assert.equal(link.searchParams.get('merge_request[source_branch]'), git.branch)
  for (const origin of ['file:///tmp/a', 'javascript:alert(1)', 'https://token@example.org/u/r']) {
    assert.equal(compareLink({ ...git, origin }, 'github'), undefined)
  }
})

test('a push command points to the reviewed commit and cannot execute path fragments', () => {
  const run = { repository: 'my repo', git: { branch: 'roundpen-a', commit: '1'.repeat(40) } } as StoredRun
  assert.equal(pushCommand(run), "git -C '/workspace/my repo' push origin " + run.git.commit + ':refs/heads/roundpen-a')
  assert.equal(pushCommand({ ...run, repository: "'; echo hi" }), undefined)
})
