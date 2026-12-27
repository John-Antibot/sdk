// Where a DataDome session leaves from: the zone of its exit, found through the caller's own transport.
//
// The browser a payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC offset, the date
// strings) is checked against the address that posts it, and a session that leaves from the UK and reports America/Chicago is answered
// t=bv by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are anywhere
// else names the zone of its exit: `timezone`, or what `Session.resolveExit` finds out for it.
//
// `lookupExit` asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN EXIT,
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

// geojs is first: ipwho.is and ipinfo.io put some addresses in the wrong zone (America/Toronto for exits in Los Angeles, which
// sites refused).
const sources: Source[] = [
  {
    own: 'https://get.geojs.io/v1/ip/geo.json',
    at: (ip) => 'https://get.geojs.io/v1/ip/geo/' + ip + '.json',
    read: (d) => [str(d.ip), str(d.timezone)],
  },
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
const ZONE_NAME_MAX = 64 // the longest IANA name is 32 bytes; also bounds what a service can make the process hold

/** A zone the runtime's tz database knows by that name; anything else (and "Local") is no zone. */
export function usableZone(name: string): boolean {
  if (!name || name === 'Local' || name.length > ZONE_NAME_MAX || !shape.test(name)) return false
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

const CAPACITY = 4096 // addresses, two generations of half each
const FOUND_TTL_MS = 24 * 3600 * 1000
const MISS_TTL_MS = 5 * 60 * 1000
const NAME_LIMIT = 1024 // interned zone names: the tz database has about 600

interface Entry {
  zone: string // '' = looked up, no service placed it
  expires: number // ms
}

const ABORTED = Symbol('aborted')

/** `p`, or ABORTED the moment `signal` aborts (the listener never outlives the wait). */
function until<T>(p: Promise<T>, signal?: AbortSignal): Promise<T | typeof ABORTED> {
  if (!signal) return p
  if (signal.aborted) return Promise.resolve(ABORTED)
  return new Promise((resolve, reject) => {
    const onAbort = () => resolve(ABORTED)
    signal.addEventListener('abort', onAbort, { once: true })
    p.then(resolve, reject).finally(() => signal.removeEventListener('abort', onAbort))
  })
}

/**
 * The memory of addresses this process has placed, shared by every client and session. An address does not move between time
 * zones, and a lookup is a request through the caller's own exit to up to three free services, so the zone of an exit address is
 * looked up once.
 *
 * - The key is the exit ADDRESS, normalized (`publicAddress`), never the proxy or the transport: a rotating gateway is a different
 *   address per session.
 * - Memory is bounded by construction: `capacity` addresses (4096) in two generations of half each. New answers go into the current
 *   one; when it is full it becomes the old one and a fresh one starts. A lookup reads the current one, then the old one, and a hit
 *   in the old one is promoted, so what is used stays and what is not falls out after one more half. No list, nothing that grows
 *   with the number of sessions. A full cache holds a few hundred KB.
 * - An answer is kept 24 hours, "no service could place it" five minutes (a service that was down must not blind the address for
 *   long, and a miss never replaces a zone that is still fresh).
 * - An answer that came after the caller's `signal` aborted is never kept: it says nothing about the address.
 * - Concurrent lookups of one address share one request. The flight ends the moment its request does, whatever way it ends; a
 *   waiter whose leader ended early asks for itself, once, and a waiter leaves when its own signal aborts.
 * - Zone names are interned in a table bounded by 1024, so a thousand addresses in one zone hold one string.
 *
 * `get` is the hit path: a map read, no promise and no new object.
 */
export class ExitCache {
  readonly #half: number
  readonly #now: () => number
  #cur = new Map<string, Entry>()
  #old = new Map<string, Entry>()
  readonly #names = new Map<string, string>()
  readonly #flights = new Map<string, Promise<string | undefined>>() // resolves to the zone it kept, undefined when it ended early

  constructor(capacity = CAPACITY, now: () => number = Date.now) {
    this.#half = Math.max(Math.floor(capacity / 2), 1)
    this.#now = now
  }

  /** How many addresses are held (never more than the capacity). */
  get size(): number {
    return this.#cur.size + this.#old.size
  }

  /** The fresh answer for `addr` (`''`: no service could place it), `undefined` when nothing fresh is known. */
  get(addr: string): string | undefined {
    const now = this.#now()
    let e = this.#cur.get(addr)
    if (e) {
      if (e.expires > now) return e.zone
      this.#cur.delete(addr)
      return undefined
    }
    e = this.#old.get(addr)
    if (e) {
      this.#old.delete(addr)
      if (e.expires > now) {
        this.#put(addr, e) // used: it stays
        return e.zone
      }
    }
    return undefined
  }

  #put(addr: string, e: Entry): void {
    if (!this.#cur.has(addr) && this.#cur.size >= this.#half) {
      this.#old = this.#cur
      this.#cur = new Map()
    }
    this.#cur.set(addr, e)
  }

  /** Keeps `zone` ('' = nothing placed it) for `addr` and returns the zone held for it afterwards: a miss does not replace a fresh zone. */
  #store(addr: string, zone: string): string {
    let ttl = FOUND_TTL_MS
    if (!zone) {
      const known = this.get(addr)
      if (known) return known
      ttl = MISS_TTL_MS
    }
    zone = this.#intern(zone)
    this.#put(addr, { zone, expires: this.#now() + ttl })
    return zone
  }

  #intern(zone: string): string {
    const shared = this.#names.get(zone)
    if (shared !== undefined) return shared
    if (zone && this.#names.size < NAME_LIMIT) this.#names.set(zone, zone)
    return zone
  }

  /**
   * Keeps what asking the exit itself found out about `addr` (the address was unknown until the exit said it, so no lookup could have
   * been skipped, but the next session that knows the address can). Returns the zone to report: the one found, or, when none was, the
   * one an earlier answer found. An answer that came after `signal` aborted is not kept.
   */
  learn(addr: string, zone: string, signal?: AbortSignal): string {
    return signal?.aborted ? zone : this.#store(addr, zone)
  }

  /**
   * The zone of `addr` from memory, else what `ask()` finds, run once for every concurrent caller of `addr` and kept (unless `signal`
   * aborted meanwhile). A caller whose `signal` aborts while it waits for another's request gets `''`.
   */
  async lookup(addr: string, ask: () => Promise<string>, signal?: AbortSignal): Promise<string> {
    for (let attempt = 0; ; attempt++) {
      const known = this.get(addr)
      if (known !== undefined) return known
      const running = this.#flights.get(addr)
      if (!running) return this.#lead(addr, ask, signal)
      const kept = await until(running, signal)
      if (kept === ABORTED) return ''
      if (kept !== undefined || attempt > 0) return kept ?? ''
      // the leader ended early: ask for ourselves (once)
    }
  }

  /** Runs the one request of a flight and ends the flight whatever happens (a throw included). */
  async #lead(addr: string, ask: () => Promise<string>, signal?: AbortSignal): Promise<string> {
    let settle!: (kept: string | undefined) => void
    const done = new Promise<string | undefined>((resolve) => (settle = resolve))
    this.#flights.set(addr, done) // before the first await: a caller of the same tick sees it
    let kept: string | undefined
    try {
      const answer = await ask()
      if (signal?.aborted) return ''
      kept = this.#store(addr, answer)
      return kept
    } finally {
      if (this.#flights.get(addr) === done) this.#flights.delete(addr)
      settle(kept)
    }
  }
}

/** The one memory of the process: every client and session uses it unless it is handed another. */
export const sharedExitCache = new ExitCache()

/** What a session has resolved: the exit it asked through (key), the address the answer is for and the zone found. */
export interface ExitState {
  done: boolean
  key: unknown
  ip: string
  zone: string
}

// exitZone's requests go straight from this host, with nothing in between, so each gets less than a lookup through a proxy.
const DIRECT_TIMEOUT_MS = 1500

const directGet: ExitGetter = async (url, signal) => {
  const res = await fetch(url, { signal })
  return { status: res.status, body: await res.text() }
}

/**
 * The IANA zone of the address `ip`, `''` when it has no place or no service can say: `lookupExit`'s services asked about that
 * address directly from this host (for a caller that knows the address and not a way through the exit), remembered with the
 * sessions' lookups. The Akamai and Kasada clients use it for an input without a `timezone`.
 */
export async function exitZone(ip: string, signal?: AbortSignal): Promise<string> {
  const address = publicAddress(ip)
  if (!address) return ''
  return sharedExitCache.lookup(address, async () => (await lookupExit(directGet, address, signal, DIRECT_TIMEOUT_MS)).zone, signal)
}
