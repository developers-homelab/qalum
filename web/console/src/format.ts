// format.ts renders the values the tables show. Kept in one place so a
// duration or a byte count reads the same everywhere.

/** duration renders elapsed seconds the way an operator scans them. */
export function duration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '-'
  const s = Math.floor(seconds)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h ${m % 60}m`
  return `${Math.floor(h / 24)}d ${h % 24}h`
}

/** bytes renders a transfer count. Binary units, because that is what the
 * server's limits are expressed in. */
export function bytes(n: number): string {
  if (!Number.isFinite(n) || n < 0) return '-'
  if (n < 1024) return `${n} B`
  const units = ['KiB', 'MiB', 'GiB', 'TiB']
  let value = n / 1024
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${value < 10 ? value.toFixed(1) : Math.round(value)} ${units[i]}`
}

/** shortSubject abbreviates a long OIDC subject to its head and tail, the way a
 * commit hash is shortened: enough to tell two apart at a glance. A subject is
 * an identifier, not a name -- some providers issue a 64-character hash -- so
 * the full value belongs in a title, not in the row. Short ones are kept. */
export function shortSubject(subject: string): string {
  if (subject.length <= 20) return subject
  return `${subject.slice(0, 8)}…${subject.slice(-4)}`
}

/** stamp renders an RFC3339 time in the viewer's locale, or a dash. */
export function stamp(value?: string): string {
  if (!value) return '-'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleString()
}

/** tunnelUrl is the address a live tunnel answers on, for its link and its
 * copy button. The server reports a bare authority (CN-051's public host);
 * like the CLI's PublicURL it becomes https, because a public deployment is
 * TLS-only. Empty when there is no public host -- a prefix alone is not an
 * address anyone can open -- or when the value is more than an authority, so
 * a malformed one stays text instead of becoming a link somewhere else. */
export function tunnelUrl(host?: string): string {
  if (!host) return ''
  try {
    const url = new URL(`https://${host}`)
    const bare = url.pathname === '/' && !url.search && !url.hash && !url.username && !url.password
    return bare ? url.origin : ''
  } catch {
    return ''
  }
}

/** clock renders a wall-clock time, for the line that says when the live view
 * last heard from the server. Only the time: the date would be noise on a
 * value that is always a few seconds old. */
export function clock(ms: number): string {
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleTimeString()
}
