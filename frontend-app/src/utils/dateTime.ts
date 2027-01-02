/**
 * Parse timestamps stored in SQLite/Turso as WIB wall-clock time without applying a +7h UTC shift.
 * `modernc.org/sqlite` scans `TIMESTAMP` columns as UTC RFC3339 with a trailing `Z` even when the
 * stored clock digits are already WIB (`2027-01-02 14:25:00` -> `2027-01-02T14:25:00Z`).
 */
export function parseWIBTimestamp(raw?: string | null): Date | null {
  if (!raw) return null
  const trimmed = String(raw).trim()
  if (!trimmed) return null

  const normalized = trimmed.replace('T', ' ').replace(/Z$/i, '').split('.')[0]
  const match = normalized.match(/^(\d{4})-(\d{2})-(\d{2})(?: (\d{2}):(\d{2})(?::(\d{2}))?)?$/)
  if (match) {
    const [, y, m, d, hh = '00', mm = '00', ss = '00'] = match
    const dt = new Date(
      Number(y),
      Number(m) - 1,
      Number(d),
      Number(hh),
      Number(mm),
      Number(ss)
    )
    return Number.isNaN(dt.getTime()) ? null : dt
  }

  const fallback = new Date(trimmed)
  return Number.isNaN(fallback.getTime()) ? null : fallback
}

export function formatWIBDateTime(
  raw?: string | null,
  options: Intl.DateTimeFormatOptions = {
    day: '2-digit',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }
): string {
  const dt = parseWIBTimestamp(raw)
  if (!dt) return raw ? String(raw) : '-'
  return dt.toLocaleString('id-ID', options)
}
