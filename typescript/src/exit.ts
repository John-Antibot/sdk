// Where a DataDome session leaves from: the zone of its exit, found through the caller's own transport.
//
// The browser a payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC offset, the date
// strings) is checked against the address that posts it, and a session that leaves from the UK and reports America/Chicago is answered
// t=bv by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are anywhere
// else names the zone of its exit: `timezone`, or what `Session.resolveExit` finds out for it.
//
// `lookupExit` asks free geolocation services (ipwho.is, then get.geojs.io, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN EXIT,
// which zone the exit is in. Called without an address they answer for whoever asks, so one request gives the exit's address and its
// zone and nothing has to be known beforehand; given an address (`Session.ip`) they are asked about that address instead. Everything is
// bounded (`EXIT_LOOKUP_TIMEOUT_MS` per service) and optional: an exit that cannot be placed is reported without a zone, and the
// service then places the address (when it is known) or takes its default.

/** Each geolocation request gets this long, in milliseconds. */
export const EXIT_LOOKUP_TIMEOUT_MS = 3000

/** What a request function answers: the status and the (decoded) body. */
export interface GetReply {
  status: number
  body: string | Uint8Array
}

/**
 * One GET through the caller's exit (the proxy the session's other requests use), without cookies. It should end when `signal` aborts
 * (the lookup does not wait for it past the timeout either way); a failure of any kind is no answer.
 */
export type ExitGetter = (url: string, signal: AbortSignal) => Promise<GetReply>

/** What is known about where a session leaves from: the address and the IANA zone of its place; either may be empty. */
export interface Exit {
  ip: string
  zone: string
}

interface Source {
  own: string
  at: (ip: string) => string
  read: (doc: Record<string, unknown>) => [ip: string, zone: string]
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '')

const sources: Source[] = [
  {
    own: 'https://ipwho.is/',
    at: (ip) => 'https://ipwho.is/' + ip,
    read: (d) => {
      if (d.success === false) return ['', '']
      const tz = d.timezone as Record<string, unknown> | undefined
      return [str(d.ip), tz && typeof tz === 'object' ? str(tz.id) : '']
    },
  },
  {
    own: 'https://get.geojs.io/v1/ip/geo.json',
    at: (ip) => 'https://get.geojs.io/v1/ip/geo/' + ip + '.json',
    read: (d) => [str(d.ip), str(d.timezone)],
  },
  {
    own: 'https://ipinfo.io/json',
    at: (ip) => 'https://ipinfo.io/' + ip + '/json',
    read: (d) => [str(d.ip), str(d.timezone)],
  },
]

// ---- addresses

type Addr = { v: 4; b: number[] } | { v: 6; b: number[] }

function parseV4(s: string): number[] | undefined {
  const parts = s.split('.')
  if (parts.length !== 4) return undefined
  const b: number[] = []
  for (const p of parts) {
    if (!/^(0|[1-9]\d{0,2})$/.test(p)) return undefined
    const n = Number(p)
    if (n > 255) return undefined
    b.push(n)
  }
  return b
}

function parseV6(s: string): number[] | undefined {
  if (!/^[0-9a-fA-F:.]+$/.test(s) || s.includes(':::')) return undefined
  const halves = s.split('::')
  if (halves.length > 2) return undefined
  const groups = (h: string): number[] | undefined => {
    if (h === '') return []
    const out: number[] = []
    const parts = h.split(':')
    for (let i = 0; i < parts.length; i++) {
      const p = parts[i]
      if (p.includes('.')) {
        if (i !== parts.length - 1) return undefined
        const v4 = parseV4(p)
        if (!v4) return undefined
        out.push((v4[0] << 8) | v4[1], (v4[2] << 8) | v4[3])
      } else {
        if (!/^[0-9a-fA-F]{1,4}$/.test(p)) return undefined
        out.push(parseInt(p, 16))
      }
    }
    return out
  }
  const head = groups(halves[0])
  const tail = halves.length === 2 ? groups(halves[1]) : []
  if (!head || !tail) return undefined
  let words: number[]
  if (halves.length === 2) {
    const fill = 8 - head.length - tail.length
    if (fill < 1) return undefined
    words = [...head, ...new Array<number>(fill).fill(0), ...tail]
  } else {
    words = head
  }
  if (words.length !== 8) return undefined
  return words.flatMap((w) => [w >> 8, w & 255])
}

function parseAddr(input: string): Addr | undefined {
  let s = (input ?? '').trim()
  const zone = s.indexOf('%')
  if (zone >= 0) s = s.slice(0, zone)
  if (s.startsWith('[') && s.endsWith(']')) s = s.slice(1, -1)
  if (s.includes(':')) {
    const b = parseV6(s)
    if (!b) return undefined
    // IPv4-mapped IPv6 is the IPv4 address
    if (b.slice(0, 10).every((x) => x === 0) && b[10] === 255 && b[11] === 255) return { v: 4, b: b.slice(12) }
    return { v: 6, b }
  }
  const b = parseV4(s)
  return b ? { v: 4, b } : undefined
}

function format(a: Addr): string {
  if (a.v === 4) return a.b.join('.')
  const w: string[] = []
  for (let i = 0; i < 16; i += 2) w.push(((a.b[i] << 8) | a.b[i + 1]).toString(16))
  // compress the longest run of zero groups (RFC 5952), as the other SDKs' parsers print it
  let best = -1
  let bestLen = 0
  for (let i = 0; i < 8; ) {
    if (w[i] !== '0') {
      i++
      continue
    }
    let j = i
    while (j < 8 && w[j] === '0') j++
    if (j - i > bestLen) [best, bestLen] = [i, j - i]
    i = j
  }
  if (bestLen < 2) return w.join(':')
  return w.slice(0, best).join(':') + '::' + w.slice(best + bestLen).join(':')
}

/**
 * `ip` as an address that has a place in the world, normalized; `undefined` for a private, loopback, unspecified, link-local,
 * multicast, reserved, carrier-grade-NAT or unparseable one.
 */
export function publicAddress(ip: string): string | undefined {
  const a = parseAddr(ip)
  if (!a) return undefined
  const b = a.b
  if (a.v === 4) {
    const [x, y] = b
    const none =
      x === 0 || // this network
      x === 10 ||
      x === 127 ||
      (x === 100 && y >= 64 && y <= 127) || // carrier-grade NAT
      (x === 169 && y === 254) ||
      (x === 172 && y >= 16 && y <= 31) ||
      (x === 192 && y === 168) ||
      x >= 224 // multicast and reserved
    return none ? undefined : format(a)
  }
  const first = (b[0] << 8) | b[1]
  const allZero = b.every((x) => x === 0)
  const loopback = b.slice(0, 15).every((x) => x === 0) && b[15] === 1
  const none =
    allZero ||
    loopback ||
    (first & 0xffc0) === 0xfe80 || // link-local
    (first & 0xfe00) === 0xfc00 || // unique local
    (first & 0xff00) === 0xff00 // multicast
  return none ? undefined : format(a)
}

const shape = /^[A-Za-z][A-Za-z0-9_+-]*(\/[A-Za-z0-9_+-]+){0,2}$/

/** A zone the runtime's tz database knows by that name; anything else (and "Local") is no zone. */
export function usableZone(name: string): boolean {
  if (!name || name === 'Local' || !shape.test(name)) return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: name })
    return true
  } catch {
    return false
  }
}

// ---- the lookup

function within<T>(run: (signal: AbortSignal) => Promise<T>, ms: number, outer?: AbortSignal): Promise<T> {
  const ctl = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  const onOuter = () => ctl.abort(outer?.reason)
  return new Promise<T>((resolve, reject) => {
    if (outer?.aborted) return reject(outer.reason ?? new Error('aborted'))
    outer?.addEventListener('abort', onOuter, { once: true })
    timer = setTimeout(() => {
      ctl.abort()
      reject(new Error('timeout'))
    }, ms)
    run(ctl.signal).then(resolve, reject)
  }).finally(() => {
    clearTimeout(timer)
    outer?.removeEventListener('abort', onOuter)
  })
}

/**
 * Finds out where the exit behind `get` leaves from. With `ip` empty each service is asked for the zone of the address the request
 * comes from (one request: the address and its zone); with `ip` set it is asked about that address, and an `ip` that has no place
 * (private, loopback, not an address) is not looked up at all. A service that answers for another address than the one asked about,
 * or a zone the runtime does not know, counts as no answer. The first service with a zone wins; when none has one, the result holds
 * the address learned on the way (if any) and no zone. `signal` ends the whole lookup; each service gets `timeoutMs` (default
 * `EXIT_LOOKUP_TIMEOUT_MS`, 3 s).
 */
export async function lookupExit(get: ExitGetter, ip = '', signal?: AbortSignal, timeoutMs = EXIT_LOOKUP_TIMEOUT_MS): Promise<Exit> {
  const wanted = ip.trim()
  const asked = wanted ? publicAddress(wanted) : undefined
  if (wanted && !asked) return { ip: '', zone: '' }
  const out: Exit = { ip: asked ?? '', zone: '' }
  for (const src of sources) {
    if (signal?.aborted) return out
    let reply: GetReply
    try {
      reply = await within((s) => get(asked ? src.at(asked) : src.own, s), timeoutMs, signal)
    } catch {
      continue
    }
    if (reply.status !== 200) continue
    let doc: unknown
    try {
      doc = JSON.parse(typeof reply.body === 'string' ? reply.body : new TextDecoder().decode(reply.body))
    } catch {
      continue
    }
    if (!doc || typeof doc !== 'object' || Array.isArray(doc)) continue
    const [gotIp, zone] = src.read(doc as Record<string, unknown>)
    const seen = publicAddress(gotIp)
    if (seen) {
      if (asked) {
        if (seen !== asked) continue // it answered about another address
      } else {
        out.ip = seen
      }
    } else if (!asked) {
      continue // the exit's own answer without a public address is no answer
    }
    if (usableZone(zone)) {
      out.zone = zone
      return out
    }
  }
  return out
}

/**
 * A client's memory of addresses it has placed: a zone is kept, an address no service could place is kept for five minutes so a burst
 * of sessions does not ask again and again.
 */
export class ExitCache {
  readonly #m = new Map<string, { zone: string; at: number }>()

  get(ip: string): string | undefined {
    const hit = this.#m.get(ip)
    if (!hit || (!hit.zone && Date.now() - hit.at > 300_000)) return undefined
    return hit.zone
  }

  put(ip: string, zone: string): void {
    if (this.#m.size >= 4096) this.#m.clear()
    this.#m.set(ip, { zone, at: Date.now() })
  }
}

/** What a session has resolved: the exit it asked through (key), the address the answer is for and the zone found. */
export interface ExitState {
  done: boolean
  key: unknown
  ip: string
  zone: string
}
