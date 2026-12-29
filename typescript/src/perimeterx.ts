// PerimeterX (HUMAN). `sensor` and `captcha` are for a client that sends the requests itself: each call is one round and answers
// with the requests to send next.
import { Transport, isScriptRequired, type CallOptions, type ClientOptions } from './http.ts'

/**
 * One round, whichever the task. The first sends `script` (or `scriptHash`); each later one the last result's `context` and, in
 * `answers`, the bodies of the requests marked `await`. Keep `script` set: it is sent only when the API asks.
 */
export interface PerimeterXRoundInput extends CallOptions {
  /** The PerimeterX script, as the site served it. */
  script?: string
  /** The SHA-256 of `script` in lowercase hex, for a script the API already holds. */
  scriptHash?: string
  /** The last result's `context`; omitted: starts a chain. */
  context?: string
  /** The page the script runs on. The site must be approved for your key. */
  pageUrl: string
  /** That page's HTML. */
  pageHtml?: string
  /** The URL `script` was fetched from. */
  scriptUrl: string
  /** Read from `scriptUrl` when omitted: the app id from its path, the block's uuid and vid from its query. */
  appId?: string
  uuid?: string
  vid?: string
  /** Chrome 156 to 158 on macOS; omitted: the API picks one, and the result's `userAgent` says which. Send every request with it. */
  userAgent?: string
  /** The address your client sends the requests from. */
  ip: string
  acceptLanguage: string
  /** Keeps the same device across rounds and calls. */
  session?: string
  /** How long the script runs on the page, 1,000 to 90,000 (the API chooses when omitted). */
  dwellMs?: number
  answers?: PerimeterXAnswer[]
  /** Those a script can read, by name: the first round only, the context carries them after. */
  cookies?: Record<string, string>
  /** The `storage` of this device's last result: the first round only, the context carries it after. */
  localStorage?: Record<string, string>
}

/** A round of the regular session: the site's sensor script (`init.js`, or `main.min.js` from the PerimeterX cloud). */
export interface PerimeterXSensorInput extends PerimeterXRoundInput {
  /** The URL the sensor script was fetched from. */
  scriptUrl: string
}

/** A round of a block's captcha: the captcha script of the block page. */
export interface PerimeterXCaptchaInput extends PerimeterXRoundInput {
  /** The block's own script URL, with its query. `uuid` is read from it (or sent as `uuid`). */
  scriptUrl: string
  /** The blocked page. */
  pageUrl: string
}

/** The response to a request marked `await`, or the body of a script the page loads. */
export interface PerimeterXAnswer {
  /** The request's `n`. Omitted for the body of a script, which `url` names. */
  n?: number
  /** The script's URL, when it is not a request of a round. */
  url?: string
  status?: number
  /** An empty body with no `status` says the fetch failed: the round asks for the request again. */
  body: string
  contentType?: string
}

/** One request for your client to send. */
export interface PerimeterXRequest {
  id: string
  /** The request's number: `n` of its answer. */
  n: number
  role: string
  kind: 'script' | 'iframe' | 'img' | 'xhr' | 'fetch' | 'beacon' | 'webrtc'
  method: string
  url: string
  body?: string
  contentType?: string
  headers?: Record<string, string>
  /** When to send it, in milliseconds from the round's start. */
  atMs: number
  /** Send its response body in the next round. */
  await?: boolean
}

/** Send `requests` in order, then, unless `done`, call again. */
export interface PerimeterXRoundResult {
  requests: PerimeterXRequest[]
  done: boolean
  suspended?: boolean
  /** The chain's state: send it in the next round. */
  context: string
  /** What the page's script set that it can read, such as `_px3`: put them in your jar. */
  cookies?: Record<string, string>
  /** What the script wrote to localStorage: send it as `localStorage` in this device's next chain. */
  storage?: Record<string, string>
  /** The client hints of the device. */
  headers: Record<string, string>
  session: string
  userAgent: string
  appId: string
}

export class PerimeterX {
  readonly #http: Transport

  constructor(options: ClientOptions = {}) {
    this.#http = new Transport('perimeterx', options, 60_000)
  }

  /** The API base URL. */
  get endpoint(): string {
    return this.#http.endpoint
  }

  /** One round of the regular session: the requests to send next. A 422 `script_required` is answered once by sending `script`. */
  sensor(input: PerimeterXSensorInput): Promise<PerimeterXRoundResult> {
    return this.#round('sensor', input)
  }

  /** One round of a block's captcha: the requests to send next. A 422 `script_required` is answered once by sending `script`. */
  captcha(input: PerimeterXCaptchaInput): Promise<PerimeterXRoundResult> {
    return this.#round('captcha', input)
  }

  async #round(task: 'sensor' | 'captcha', input: PerimeterXRoundInput): Promise<PerimeterXRoundResult> {
    const { signal, script, scriptHash, context, ...rest } = input ?? ({} as never)
    if (!script && !scriptHash && !context) throw new Error('perimeterx: a round needs script, scriptHash or context')
    if (!rest.pageUrl || !rest.scriptUrl || !rest.ip || !rest.acceptLanguage) {
      throw new Error('perimeterx: a round needs pageUrl, scriptUrl, ip and acceptLanguage')
    }
    // the script is named by the context when there is one, else by its hash, else by its body
    const named = context ? { context } : scriptHash ? { scriptHash } : { script }
    const send = (body: object) => this.#http.call<PerimeterXRoundResult>('POST', `/v1/perimeterx/${task}`, body, signal)
    let out: PerimeterXRoundResult
    try {
      out = await send({ ...rest, ...named })
    } catch (err) {
      if (!script || 'script' in named || !isScriptRequired(err)) throw err
      out = await send({ ...rest, ...(context ? { context } : {}), script })
    }
    if (!out.context) throw new Error('perimeterx: the API answered without a context')
    return out
  }
}
