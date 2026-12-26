// Amazon sign-in: the parts that need John Antibot's compute, the answers to Amazon's two browser checks (RXC, and AWS WAF's
// challenge) and the sign-in form's metadata1. Your client makes every request to Amazon and reads its pages; the password, the 2FA key and the email are never sent
// to the API.
import { Transport, isScriptRequired, type CallOptions, type ClientOptions } from './http.ts'
import { sha256Hex } from './sha256.ts'

/** What a page loads: the script URLs and the hash of each inline script. */
export interface AmazonScripts {
  urls: string[]
  inlineHashes: number[]
}

/** One input of a form. It carries no value: the number of characters typed, and for the email their checksum. */
export interface AmazonField {
  /** The input's id on the page. */
  id: string
  /** The input's type attribute, when it is not `text`, `password` or `email`: `tel`. */
  type?: string
  /** The number of characters typed, 0 for an input you did not touch. */
  length: number
  /** The CRC32 of the email, in 8 hex digits. Send one for no other input. */
  checksum?: string
}

export interface AmazonMetadataInput extends CallOptions {
  /**
   * Keeps one machine: the same `session` has the same screen, GPU, canvas, lsUbid and time zone. Leave it out for a new one and
   * send the result's `session` from then on. Up to 256 characters.
   */
  session?: string
  /** The browser you fetch and post as. */
  userAgent?: string
  /** The zone of the exit, for example `America/Los_Angeles`. Or set `ip`, the exit's address, and it is looked up. */
  timezone?: string
  ip?: string
  /** The URL of the page with the form. */
  pageUrl: string
  /** The page before it. */
  referrer?: string
  /** The page's FWCIMAssets script. Keep it set: it is sent once, then only its hash. */
  script?: string
  /** Sent in place of `script` when set (see `scriptHash`). */
  scriptHash?: string
  /** What the page loads. */
  scripts?: AmazonScripts
  /** The form's inputs, in page order. */
  fields?: AmazonField[]
  /** When you loaded the page, in Unix milliseconds. Optional. */
  loadedAt?: number
}

interface AmazonReply {
  /** The machine the answer was made as. Send it in the next call. */
  session: string
  /** The client hints of that machine. Send them with your requests to Amazon. */
  headers: Record<string, string>
  /** How long to wait before you post. */
  waitMs: number
}

export interface AmazonMetadataResult extends AmazonReply {
  /** The value of the form's `metadata1` field. */
  metadata1: string
}

/** `window.gokuProps` of a challenge page (status 202). */
export interface AmazonGoku {
  key: string
  iv: string
  context: string
}

export interface AmazonWafInput extends CallOptions {
  session?: string
  userAgent?: string
  timezone?: string
  ip?: string
  /** The page that was answered with the challenge. */
  pageUrl: string
  /** The page's `window.gokuProps`. */
  goku: AmazonGoku
  /** The page's challenge.js. */
  script?: string
  scriptHash?: string
  /** The reply of the challenge's `/inputs`, as it came. */
  inputs: object
  /** The aws-waf-token cookie you hold, when you hold one. */
  existingToken?: string
}

/**
 * What to post to `<directory of challenge.js>/<path>?region=<inputs.challenge.region>`. The reply of that post is
 * `{"token": …}`, the aws-waf-token cookie; when it has `inputs` instead, call `waf` with them.
 */
export interface AmazonWafResult extends AmazonReply {
  path: string
  contentType: string
  body: Uint8Array<ArrayBuffer>
}

/**
 * One run of Amazon's own browser check (window.rx). A new browser is sent through a page of its own (/nojavascript) before the
 * sign-in form, and some pages run the check themselves and keep its answer in the cookie `rxc`.
 */
export interface AmazonRxcInput extends CallOptions {
  session?: string
  userAgent?: string
  /** The zone of the exit, or set `ip`, its address. For a page that runs the check itself. */
  timezone?: string
  ip?: string
  /** The whole URL of the page. */
  pageUrl: string
  /**
   * For a page that runs the check itself: rx.h(userAgent + window.rx.sid) as 8 hex digits, computed by you, so that the session
   * id stays with you. Leave it out for /nojavascript.
   */
  key?: string
  /**
   * Every rx.ex64("…","load") call of the page, as written, in page order, joined by "\n", and nothing else of the page. Keep it
   * set: it is sent once, then only its hash.
   */
  script?: string
  scriptHash?: string
  /** Asks for the page's cookie `cmc` too: for a page that loads LatencyInteractiveAsset. */
  cmc?: AmazonCmcInput
}

/**
 * A page whose cookie `cmc` you want: what Amazon's latency script keeps of the visitor's mouse, clicks and scrolling on it.
 * Set the result's `cmc` with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.
 */
export interface AmazonCmcInput {
  /** rx.h("<NONE>" + window.ue.sid) as 8 hex digits, computed by you. */
  key: string
  /** The page's `ue_id`, 20 characters. It is not sent: the client puts it into the cookie. */
  requestId: string
  /** The page's `ue_pty`. */
  pageType?: string
  /** How long after loading the page you will send your next request. Left out: a few seconds, see the result's `waitMs`. */
  openMs?: number
  /** The `cmc` you hold. It is not sent; the result keeps it when the page would not rewrite it. */
  previous?: string
}

/** `url` for /nojavascript, `value` for a page that runs the check itself. */
export interface AmazonRxcResult {
  /** Where to go from /nojavascript, with that page as Referer. */
  url?: string
  /** The page's cookie `rxc` (path=/; max-age=86400, on the page's host). */
  value?: string
  /** The page sets no cookie `rxc` (Amazon's order list). */
  noValue?: boolean
  /** The cookie `cmc` to hold when you leave the page, when you asked: a new one, or the `previous` you gave. */
  cmc?: string
  /** How long after you loaded the page to go to `url`, to set `value` or to send your next request. */
  waitMs: number
  session: string
}

/** Amazon's sign-in: your client fetches and posts; this makes the answers to its browser checks and `metadata1`. */
export class Amazon {
  readonly #http: Transport
  /** The hashes of the scripts the API has taken. A script changes a few times a day at most. */
  readonly #held = new Set<string>()

  constructor(options: ClientOptions = {}) {
    this.#http = new Transport('amazon', options, 60_000)
  }

  get endpoint(): string {
    return this.#http.endpoint
  }

  /** Amazon's own browser check: the URL that passes it, or the value of a page's `rxc` cookie. */
  async rxc(input: AmazonRxcInput): Promise<AmazonRxcResult> {
    const { script, scriptHash, signal, cmc, ...rest } = input ?? ({} as never)
    if (!rest.pageUrl || (!script && !scriptHash)) throw new Error('amazon: rxc needs pageUrl and script or scriptHash')
    if (cmc && cmc.requestId?.length !== 20) throw new Error("amazon: rxc needs the page's request id (ue_id), 20 characters, for its cmc")
    // The request id and the cookie held stay here.
    const page = cmc && { key: cmc.key, pageType: cmc.pageType || undefined, openMs: cmc.openMs || undefined, had: !!cmc.previous || undefined }
    const out = await this.#send<AmazonRxcResult>('rxc', { ...rest, cmc: page }, script, scriptHash, signal)
    if (!out.url && !out.value && !out.noValue) throw new Error('amazon: the API answered without a url or a value')
    if (cmc) out.cmc = out.cmc ? withRequestId(out.cmc, cmc.requestId) : cmc.previous
    return out
  }

  /** The `metadata1` of one post of a sign-in form. */
  async metadata(input: AmazonMetadataInput): Promise<AmazonMetadataResult> {
    const { script, scriptHash, signal, scripts, fields, ...rest } = input ?? ({} as never)
    if (!rest.pageUrl || (!script && !scriptHash)) throw new Error('amazon: metadata needs pageUrl and script or scriptHash')
    const body = { ...rest, scripts: scripts ?? { urls: [], inlineHashes: [] }, fields: fields ?? [] }
    const out = await this.#send<AmazonMetadataResult>('metadata', body, script, scriptHash, signal)
    if (!out.metadata1) throw new Error('amazon: the API answered without metadata1')
    return out
  }

  /** The answer to an AWS WAF challenge. */
  async waf(input: AmazonWafInput): Promise<AmazonWafResult> {
    const { script, scriptHash, signal, ...rest } = input ?? ({} as never)
    if (!rest.pageUrl || (!script && !scriptHash) || !rest.goku?.key || !rest.goku.iv || !rest.goku.context || !rest.inputs) {
      throw new Error('amazon: waf needs pageUrl, goku, inputs and script or scriptHash')
    }
    const out = await this.#send<Omit<AmazonWafResult, 'body'> & { body: string }>('waf', rest, script, scriptHash, signal)
    if (!out.path || !out.body) throw new Error('amazon: the API answered without a body')
    return { ...out, body: fromBase64(out.body) }
  }

  /**
   * Posts a call, naming the script by `scriptHash`, else by its own hash once the API has taken it, else by its text. A 422
   * `script_required` is answered once by sending the text.
   */
  async #send<T>(task: string, fields: object, script?: string, scriptHash?: string, signal?: AbortSignal): Promise<T> {
    // (empty optionals are left out)
    const body = Object.fromEntries(Object.entries(fields).filter(([, v]) => v !== '' && v !== undefined))
    const sum = script ? sha256Hex(script) : ''
    let hash = scriptHash || (this.#held.has(sum) ? sum : '')
    const call = (named: object) => this.#http.call<T>('POST', `/v1/amazon/${task}`, { ...body, ...named }, signal)
    let out: T
    try {
      out = await call(hash ? { scriptHash: hash } : { script })
    } catch (err) {
      if (!hash || !script || !isScriptRequired(err)) throw err
      this.#held.delete(sum)
      hash = ''
      out = await call({ script })
    }
    if (!hash) this.#held.add(sum)
    return out
  }
}

const fromBase64 = (text: string): Uint8Array<ArrayBuffer> => Uint8Array.from(atob(text), (c) => c.charCodeAt(0))

/** A cmc with the page's request id put into the 20 bytes the API left blank, after the time and "1|". */
function withRequestId(cmc: string, requestId: string): string {
  const bytes = fromBase64(cmc)
  if (bytes.length < 26) throw new Error('amazon: the API answered with a cmc that is none')
  for (let i = 0; i < 20; i++) bytes[6 + i] = bytes[6 + i]! ^ requestId.charCodeAt(i)
  return btoa(String.fromCharCode(...bytes))
}
