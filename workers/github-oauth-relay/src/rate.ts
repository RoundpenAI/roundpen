/** FREE quota: max distinct billing units per install_id (lifetime, no daily reset). */

export function nextRateCount(
  count: number,
  limit: number,
  quotaUnit: string,
  unitAlreadySeen: boolean,
): { allowed: boolean; count: number; markUnit: boolean } {
  const unit = quotaUnit.trim()
  if (unit && unitAlreadySeen) {
    return { allowed: true, count, markUnit: false }
  }
  if (count >= limit) {
    return { allowed: false, count, markUnit: false }
  }
  return { allowed: true, count: count + 1, markUnit: Boolean(unit) }
}