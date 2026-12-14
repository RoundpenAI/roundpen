export function slugify(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9._]+/g, '-')
    .replace(/^[-._]+|[-._]+$/g, '')
    .slice(0, 64)
    .replace(/[-._]+$/, '')
}

export function uniqueId(base: string, existing: string[]): string {
  const root = slugify(base) || 'browser'
  if (!existing.includes(root)) return root
  for (let i = 2; ; i++) {
    const suffix = '-' + i
    const id = root.slice(0, 64 - suffix.length) + suffix
    if (!existing.includes(id)) return id
  }
}
