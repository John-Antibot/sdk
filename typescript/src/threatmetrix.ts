// ThreatMetrix. `solveSession` is a job: the API profiles a session through your proxy. `tags` and `profile` are for a client that
// sends the profiling requests itself.
import { JobClient, isScriptRequired, type CallOptions, type ClientOptions, type Job } from './http.ts'

/** One held profiling session: the API loads the page through your proxy and populates the session for you. */
export interface ThreatMetrixSessionInput extends CallOptions {
  /** The guarded page the session is for, for example the sign-in page. The site must be approved for your key. */
  pageUrl: string
  /** Any form a provider prints; a public address that stays the same. Send your request to the site from it. */
  proxy: string
  /** With `orgId` and `host`, profiles a session you already hold. Leave all three out and they are read off the page. */
  sessionId?: string
  /** The 8 character organization id. */
  orgId?: string
  /** The site's ThreatMetrix host, such as `tmx.example.com`. */
  host?: string
  /** The site's profiler generation; omitted: read off the page, else 5. */
  version?: 3 | 5
  /** The Chrome on macOS to run as; omitted: the API picks one, and the result's `userAgent` says which. */
  userAgent?: string
  /** Keeps the same collected device across jobs. */
  session?: string
  /** How long the profiler runs on the page, 1,000 to 60,000 (default 4,000). */
  dwellMs?: number
  /** The page's cookies your client already holds, by name. */
  cookies?: Record<string, string>
  /** The `storage` of this device's last result. */
  localStorage?: Record<string, string>
  /** The job's time, in milliseconds, from 10,000 (the API's default is 60,000). */
  timeoutMs?: number
}

/** The profiled session, and the browser it was made as. Use it from the same proxy. */
export interface ThreatMetrixSession {
  sessionId: string
  orgId: string
  host: string
  userAgent: string
  /** Where the page load landed, when the job loaded the page. */
  finalUrl?: string
  /** The page's and the ThreatMetrix host's cookies, by host then name. */
  cookies: Record<string, Record<string, string>>
  /** Send it as `localStorage` in this device's next session. */
  storage?: Record<string, string>
  sessionParams?: string
  stats: { requests: number; accepted: number; webrtcSkipped: number; collector: boolean; rounds: number; families?: string[] }
}

export type ThreatMetrixJob = Job<ThreatMetrixSession>

/** The profiler script's URL: name it by `host`, `orgId` and `sessionId`, give the page's HTML, or a `url` to read back. */
export interface ThreatMetrixTagsInput extends CallOptions {
  /** The page that profiles. The site must be approved for your key. */
  pageUrl: string
  host?: string
  orgId?: string
  sessionId?: string
  /** The third argument some sites pass to `profile()`. */
  extra?: string
  version?: 3 | 5
  /** The `.htm` document form. */
  iframe?: boolean
  pageHtml?: string
  url?: string
  session?: string
}

export interface ThreatMetrixTagsResult {
  url: string
  host: string
  orgId: string
  sessionId: string
  version: number
  session: string
}

/** The response to a request marked `await`. */
export interface ThreatMetrixAnswer {
  id?: string
  url: string
  status?: number
  body: string
  contentType?: string
}

/**
 * One round of a session your client walks itself. The first sends `script` (or `scriptHash`); each later one the last result's
 * `context` and, in `answers`, the bodies of the requests marked `await`. Keep `script` set: it is sent only when the API asks.
 */
export interface ThreatMetrixProfileInput extends CallOptions {
  script?: string
  scriptHash?: string
  context?: string
  pageUrl: string
  pageHtml?: string
  /** The URL `script` was fetched from. */
  scriptUrl: string
  /** Read from `scriptUrl` when omitted, as is `sessionId`. */
  orgId?: string
  sessionId?: string
  userAgent?: string
  /** The address your client sends the requests from. */
  ip: string
  acceptLanguage: string
  session?: string
  dwellMs?: number
  answers?: ThreatMetrixAnswer[]
  /** Those a script can read: not `thx_guid` or `tmx_guid`, which stay in your cookie jar. */
  cookies?: Record<string, string>
  /** The first round only; the context carries it after. */
  localStorage?: Record<string, string>
}

/** One request for your client to send. */
export interface ThreatMetrixRequest {
  id: string
  role: string
  kind: 'script' | 'iframe' | 'img' | 'xhr' | 'fetch' | 'beacon' | 'webrtc'
  method: string
  url: string
  body?: string
  contentType?: string
  headers?: Record<string, string>
  /** When to send it, in milliseconds from the session's start. */
  atMs: number
  /** Send its response body in the next round. */
  await?: boolean
}

/** Send `requests` in order, then, unless `done`, call again. */
export interface ThreatMetrixProfileResult {
  requests: ThreatMetrixRequest[]
  done: boolean
  suspended?: boolean
  context: string
  sessionParams?: string
  /** The client hints of the device. */
  headers: Record<string, string>
  session: string
  userAgent: string
  orgId: string
  sessionId: string
}

export class ThreatMetrix extends JobClient<ThreatMetrixSession, ThreatMetrixSession> {
  constructor(options: ClientOptions = {}) {
    super('threatmetrix', options, 60_000)
  }

  /** Profiles a session through your proxy and waits for it. */
  async solveSession(input: ThreatMetrixSessionInput): Promise<ThreatMetrixSession> {
    return this.wait(await this.submitSession(input), input)
  }

  /** Sends a session job and returns it queued. The price is charged now and returned if the job fails. */
  async submitSession(input: ThreatMetrixSessionInput): Promise<ThreatMetrixJob> {
    const { signal, ...fields } = input ?? ({} as never)
    if (!fields.pageUrl || !fields.proxy) throw new Error('threatmetrix: a session needs pageUrl and proxy')
    return this.submit('session', fields, signal)
  }

  /** The URL of the profiler script for a page. Free. */
  async tags(input: ThreatMetrixTagsInput): Promise<ThreatMetrixTagsResult> {
    const { signal, ...body } = input ?? ({} as never)
    if (!body.pageUrl) throw new Error('threatmetrix: tags needs pageUrl')
    const out = await this.http.call<ThreatMetrixTagsResult>('POST', '/v1/threatmetrix/tags', body, signal)
    if (!out.url) throw new Error('threatmetrix: the API answered without a URL')
    return out
  }

  /** One round: the requests to send next. A 422 `script_required` is answered once by sending `script`. */
  async profile(input: ThreatMetrixProfileInput): Promise<ThreatMetrixProfileResult> {
    const { signal, script, scriptHash, context, ...rest } = input ?? ({} as never)
    if (!script && !scriptHash && !context) throw new Error('threatmetrix: a round needs script, scriptHash or context')
    if (!rest.pageUrl || !rest.scriptUrl || !rest.ip || !rest.acceptLanguage) {
      throw new Error('threatmetrix: a round needs pageUrl, scriptUrl, ip and acceptLanguage')
    }
    // the script is named by the context when there is one, else by its hash, else by its body
    const named = context ? { context } : scriptHash ? { scriptHash } : { script }
    const send = (body: object) => this.http.call<ThreatMetrixProfileResult>('POST', '/v1/threatmetrix/profile', body, signal)
    let out: ThreatMetrixProfileResult
    try {
      out = await send({ ...rest, ...named })
    } catch (err) {
      if (!script || 'script' in named || !isScriptRequired(err)) throw err
      out = await send({ ...rest, ...(context ? { context } : {}), script })
    }
    if (!out.context) throw new Error('threatmetrix: the API answered without a context')
    return out
  }

  protected result(raw: ThreatMetrixSession): ThreatMetrixSession {
    return raw
  }
}
