// Akamai Bot Manager. Your client fetches the page and its scripts and posts every payload itself; the API makes the payloads.
// The SEC-CPT (428) challenge is computed locally: see sec-cpt.ts.
import { exitZone } from './exit.ts'
import { Transport, isScriptRequired, type CallOptions, type ClientOptions } from './http.ts'
import { sha256Hex } from './sha256.ts'

/** What every sensor, SBSD, telemetry and telemetry-params call names. */
export interface AkamaiChainInput extends CallOptions {
  /**
   * The script body, exactly as the page served it. Needed on the first call of a chain (unless `scriptHash` is set); keep it set
   * on later calls too: it is sent only when the API asks for it.
   */
  script?: string
  /** Sent in place of `script` on a chain's first call (see `scriptHash`). */
  scriptHash?: string
  /** The last result's `context`. Leave out to start a chain: on a new page load, and on every SBSD block page. */
  context?: string
  /** The URL of the page that loaded the script. The site must be approved for your key. */
  pageUrl: string
  /** That page's HTML. Optional: the script then reads the page it thinks it is on. */
  pageHtml?: string
  /** The absolute `src` of the script tag, query included. */
  scriptUrl: string
  /**
   * The browser fetching and posting as: Chrome 157 or 158 on macOS (156 is deprecated: still served). Optional: left out, the
   * service picks one and the result's `userAgent` says which; use it for every request of the session.
   */
  userAgent?: string
  /** Continue a browser identity from an earlier result. */
  session?: string
}

/** The identity a payload is made for. */
export interface AkamaiPosting {
  /** The address the payload will be posted from. */
  ip: string
  /** That browser's Accept-Language value. */
  acceptLanguage: string
  /**
   * The IANA zone of `ip`'s place, such as `Europe/London`. Optional: left out, the client looks it up (see `noExitZone`), and
   * the API places `ip` when the client cannot.
   */
  timezone?: string
}

export interface AkamaiSensorInput extends AkamaiChainInput, AkamaiPosting {
  /** The value of the `_abck` cookie, as your cookie jar holds it now. */
  abck: string
  /** The value of the `bm_sz` cookie. */
  bmsz: string
  version?: '2' | '3' | '1.75'
}

export interface AkamaiSbsdInput extends AkamaiChainInput, AkamaiPosting {
  /** The `v` parameter of `scriptUrl`. */
  uuid: string
  /** The value of the `sbsd_o` cookie, else of `bm_so`. */
  o: string
}

export interface AkamaiTelemetryInput extends AkamaiChainInput, AkamaiPosting {
  abck: string
  bmsz: string
  /** The `j` value of the site's `get_params` answer, exactly as received. */
  j?: string
  /** Telemetry exists for version 3 scripts only. */
  version?: '3'
}

export interface AkamaiTelemetryParamsInput extends AkamaiChainInput {
  acceptLanguage?: string
}

/** One pixel call. It stands alone: there is no chain. */
export interface AkamaiPixelInput extends CallOptions, AkamaiPosting {
  /** The pixel script body. */
  script: string
  /** The value of `bazadebezolkohpepadr` on the page. */
  htmlVar: string
  /** Accepted and not needed: the script computes it itself. */
  scriptVar?: string
  /** The absolute URL of the pixel script. */
  scriptUrl: string
  pageUrl: string
  userAgent?: string
  session?: string
}

interface AkamaiReply {
  /** The `sec-ch-ua` headers of the device. Send them with your requests to the site. */
  headers: Record<string, string>
  /** Continues this browser identity in the next call, also in another chain. */
  session: string
  /** The browser the payload was made as. Post with it. */
  userAgent: string
}

export interface AkamaiPayloadResult extends AkamaiReply {
  /** The sensor_data value, the SBSD body, the telemetry header value or the get_params path. */
  payload: string
  /** The chain's state: send it in the next call of this chain. */
  context: string
}

export interface AkamaiPixelResult extends AkamaiReply {
  /** The url-encoded form body. */
  payload: string
  /** Where the pixel script posts it. */
  postUrl: string
}

/** A script's SHA-256 as `scriptHash` takes it: the digest of its bytes in lowercase hex. */
export const scriptHash = (script: string): string => sha256Hex(script)

export interface AkamaiOptions extends ClientOptions {
  /**
   * Turns the zone lookup off: by default a call without a `timezone` asks free geolocation services, directly, which zone its `ip`
   * is in (once per address).
   */
  noExitZone?: boolean
}

/** Akamai payloads: your client fetches and posts; this makes what it posts. */
export class Akamai {
  readonly #http: Transport
  readonly #noExitZone: boolean

  constructor(options: AkamaiOptions = {}) {
    this.#http = new Transport('akamai', options, 60_000)
    this.#noExitZone = !!options.noExitZone
  }

  /** The caller's `timezone`, else that of the address the payload is posted from; `undefined` leaves the API to place it. */
  async #zone(timezone: string | undefined, ip: string, signal?: AbortSignal): Promise<string | undefined> {
    if (timezone || this.#noExitZone) return timezone
    return (await exitZone(ip, signal)) || undefined
  }

  get endpoint(): string {
    return this.#http.endpoint
  }

  /** The next `sensor_data`. Post `{"sensor_data": payload}` to `scriptUrl` as `text/plain;charset=UTF-8`. */
  async generateSensor(input: AkamaiSensorInput): Promise<AkamaiPayloadResult> {
    const { ip, acceptLanguage, abck, bmsz, version } = input ?? ({} as never)
    if (!ip || !acceptLanguage || !abck || !bmsz) throw new Error('akamai: a sensor needs ip, acceptLanguage, abck and bmsz')
    return this.#chained('sensor', input, { ip, acceptLanguage, abck, bmsz, version })
  }

  /** The next SBSD body. Post `{"body": payload}` as `application/json` to `scriptUrl` without its query (keep `?t=…`). */
  async generateSbsd(input: AkamaiSbsdInput): Promise<AkamaiPayloadResult> {
    const { ip, acceptLanguage, uuid, o } = input ?? ({} as never)
    if (!ip || !acceptLanguage || !uuid || !o) throw new Error('akamai: sbsd needs ip, acceptLanguage, uuid and o')
    return this.#chained('sbsd', input, { ip, acceptLanguage, uuid, o })
  }

  /** A whole `Akamai-BM-Telemetry` header value. Make one for every protected request. */
  async generateTelemetry(input: AkamaiTelemetryInput): Promise<AkamaiPayloadResult> {
    const { ip, acceptLanguage, abck, bmsz, j, version } = input ?? ({} as never)
    if (!ip || !acceptLanguage || !abck || !bmsz) throw new Error('akamai: telemetry needs ip, acceptLanguage, abck and bmsz')
    return this.#chained('telemetry', input, { ip, acceptLanguage, abck, bmsz, j, version })
  }

  /**
   * The path and query of the script's `get_params` request, as `payload`. GET it on the site and pass the `j` of the answer, with
   * this result's `context`, to `generateTelemetry`. Free.
   */
  async telemetryParams(input: AkamaiTelemetryParamsInput): Promise<AkamaiPayloadResult> {
    return this.#chained('telemetry-params', input ?? ({} as never), { acceptLanguage: input?.acceptLanguage })
  }

  /** The pixel script's post. Post `payload` to `postUrl` as `application/x-www-form-urlencoded`. */
  async generatePixel(input: AkamaiPixelInput): Promise<AkamaiPixelResult> {
    const { script, htmlVar, scriptVar, scriptUrl, pageUrl, userAgent, ip, acceptLanguage, session, signal } = input ?? ({} as never)
    if (!script || !htmlVar || !scriptUrl || !pageUrl || !ip || !acceptLanguage) {
      throw new Error('akamai: a pixel needs script, htmlVar, scriptUrl, pageUrl, ip and acceptLanguage')
    }
    const timezone = await this.#zone(input.timezone, ip, signal)
    const body = present({ script, htmlVar, scriptVar, scriptUrl, pageUrl, userAgent, ip, acceptLanguage, session, timezone })
    const out = await this.#http.call<AkamaiPixelResult>('POST', '/v1/akamai/pixel', body, signal)
    if (!out.payload || !out.postUrl) throw new Error('akamai: the API answered without a payload')
    return out
  }

  /**
   * One call of a chain, naming the script by `context` when there is one, else by `scriptHash`, else by its body. A 422
   * `script_required` is answered once by sending the body: in place of `scriptHash`, or beside `context`.
   */
  async #chained(task: string, input: AkamaiChainInput, fields: Record<string, string | undefined>): Promise<AkamaiPayloadResult> {
    const { script, scriptHash, context, pageUrl, pageHtml, scriptUrl, userAgent, session, signal } = input
    if (!script && !scriptHash && !context) throw new Error('akamai: a call needs script, scriptHash or context')
    if (!pageUrl || !scriptUrl) throw new Error('akamai: a call needs pageUrl and scriptUrl')
    const named = context ? { context } : scriptHash ? { scriptHash } : { script }
    // telemetry-params posts nothing and names no address
    const timezone = fields.ip ? await this.#zone((input as Partial<AkamaiPosting>).timezone, fields.ip, signal) : undefined
    const body = present({ ...fields, ...named, pageUrl, pageHtml, scriptUrl, userAgent, session, timezone })
    const send = (b: Record<string, string>) => this.#http.call<AkamaiPayloadResult>('POST', `/v1/akamai/${task}`, b, signal)
    let out: AkamaiPayloadResult
    try {
      out = await send(body)
    } catch (err) {
      if (!script || 'script' in body || !isScriptRequired(err)) throw err
      const { scriptHash: _, ...rest } = body
      out = await send({ ...rest, script })
    }
    if (!out.payload) throw new Error('akamai: the API answered without a payload')
    return out
  }
}

/** Leaves out the empty optionals. */
function present(fields: Record<string, string | undefined>): Record<string, string> {
  return Object.fromEntries(Object.entries(fields).filter((e): e is [string, string] => !!e[1]))
}

// Page parsing. Pure string work: no script runs here.

const scriptTagRe = /<script\b([^>]*)>/gi
const srcAttrRe = /\bsrc\s*=\s*["']([^"']+)["']/i
const uuidRe = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const pixelPathRe = /\/akam\/\d+\/([A-Za-z0-9_-]+)$/

interface ScriptTag {
  url: URL
  deferred: boolean
}

function scriptTags(html: string, pageUrl: string): ScriptTag[] {
  const out: ScriptTag[] = []
  for (const m of html.matchAll(scriptTagRe)) {
    const src = srcAttrRe.exec(m[1])?.[1]
    if (!src) continue
    try {
      out.push({ url: new URL(src.replaceAll('&amp;', '&'), pageUrl), deferred: m[1].toLowerCase().includes('defer') })
    } catch {
      // an src that resolves to no URL is not one of Akamai's
    }
  }
  return out
}

export interface SensorScript {
  /** Path (and query, normally none). */
  path: string
  /** Absolute. */
  url: string
}

/**
 * The sensor script: a script src with no uuid query, no .js suffix and at least four path segments, pixel excluded. Tags without
 * defer win, and among equals the last. A page can carry a second look-alike script: when the body you fetch is not Akamai's, try
 * the other.
 */
export function parseSensorScript(html: string, pageUrl: string): SensorScript | undefined {
  const found = scriptTags(html, pageUrl).filter(
    ({ url }) =>
      !pixelPathRe.test(url.pathname) &&
      !uuidRe.test(url.searchParams.get('v') ?? '') &&
      !url.pathname.toLowerCase().endsWith('.js') &&
      url.pathname.split('/').filter(Boolean).length >= 4,
  )
  const best = found.filter((t) => !t.deferred).at(-1) ?? found.at(-1)
  return best && { path: best.url.pathname + best.url.search, url: best.url.href }
}

export interface SbsdScript {
  /** Path without query: payloads post here (plus `?t=` on a hard block). */
  path: string
  /** The absolute src, query included. */
  url: string
  /** The `v` parameter. */
  uuid: string
  /** The `t` parameter: non-empty on a hard challenge. */
  t: string
}

/** The SBSD script: its src carries `?v=<uuid>`. */
export function parseSbsdScript(html: string, pageUrl: string): SbsdScript | undefined {
  for (const { url } of scriptTags(html, pageUrl)) {
    const uuid = url.searchParams.get('v') ?? ''
    if (uuidRe.test(uuid)) return { path: url.pathname, url: url.href, uuid, t: url.searchParams.get('t') ?? '' }
  }
  return undefined
}

export interface PixelRefs {
  /** The `bazadebezolkohpepadr` value. */
  htmlVar: string
  /** Absolute `…/akam/<n>/<id>`. */
  scriptUrl: string
  /** Absolute `…/akam/<n>/pixel_<id>`. */
  postUrl: string
}

/** The pixel's HTML var and its script and post URLs. */
export function parsePixel(html: string, pageUrl: string): PixelRefs | undefined {
  const htmlVar = /bazadebezolkohpepadr\s*=\s*"?(\d+)"?/.exec(html)?.[1]
  if (!htmlVar) return undefined
  for (const { url } of scriptTags(html, pageUrl)) {
    const id = pixelPathRe.exec(url.pathname)?.[1]
    if (!id) continue
    const post = new URL(url)
    post.pathname = post.pathname.slice(0, -id.length) + 'pixel_' + id
    return { htmlVar, scriptUrl: url.href, postUrl: post.href }
  }
  return undefined
}

const escapes: Record<string, string> = { n: '\n', r: '\r', t: '\t' }

/** The pixel payload's `u` value, from the pixel script: the string `g=_[N]` takes from `var _=["…",…]`. */
export function parsePixelScriptVar(script: string): string | undefined {
  const index = /\bg=_\[(\d+)\]/.exec(script)?.[1]
  const start = script.indexOf('var _=[')
  if (index === undefined || start < 0) return undefined
  const next = /\s*"((?:[^"\\]|\\.)*)"\s*,?/y
  next.lastIndex = start + 'var _=['.length
  for (let n = Number(index); ; n--) {
    const literal = next.exec(script)?.[1]
    if (literal === undefined) return undefined
    if (n === 0) {
      const value = literal.replace(/\\(?:x([0-9a-fA-F]{2})|u([0-9a-fA-F]{4})|(.))/g, (_, x, u, c) =>
        c === undefined ? String.fromCharCode(parseInt(x ?? u, 16)) : (escapes[c] ?? c),
      )
      return value || undefined
    }
  }
}
