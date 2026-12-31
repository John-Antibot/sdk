// PerimeterX (HUMAN). `sensor` earns a session's cookies and `captcha` answers a block's press-and-hold, each as a job through
// your own proxy: the worker loads the page and the site's PX script through the proxy, runs the served script in a live sandbox
// and answers with the cookies and the user agent the solve earned.
import { JobClient, type CallOptions, type ClientOptions, type Job } from './http.ts'

/** A sensor or captcha job: the page and the proxy (the same fields for either task). */
export interface PerimeterXSensorInput extends CallOptions {
  /** The page the sensor runs on (or the blocked page for a captcha). The site must be approved for your key. */
  pageUrl: string
  /** Any form a provider prints: `http://user:pass@host:port`, `socks5://…`, `host:port`, `host:port:user:pass`, `user:pass@host:port`. A sticky session or a static proxy. */
  proxy: string
  /** The sensor script's URL (init.js or main.min.js), or the block's captcha script URL with its query; omitted, the API reads it off the page. */
  scriptUrl?: string
  /** Your client's user agent, the exact one of a Chrome 156, 157 or 158 on macOS; omit it to get ours in the result. */
  userAgent?: string
  /** The Accept-Language the solve sends (default `en-US,en;q=0.9`). */
  acceptLanguage?: string
  /** The same session is the same device. */
  session?: string
  /** How long the script runs on the page, 1,000 to 90,000 (the API chooses when omitted). */
  dwellMs?: number
  /** Seed the request's jar for the page host (bare name/value pairs). */
  cookies?: Record<string, string>
  /** Seed the page's storage (for example the storage of this device's last result). */
  localStorage?: Record<string, string>
  sessionStorage?: Record<string, string>
  /** The job's time in milliseconds (the API's default is 120,000, the most 300,000). */
  timeoutMs?: number
}

/** A captcha job: the page the block is on (or the block's 412 JSON), the proxy and the block's script URL if you know it. */
export type PerimeterXCaptchaInput = PerimeterXSensorInput

/** What a finished PerimeterX job holds. */
export interface PerimeterXResult {
  task?: string
  /** The cookies a browser on the page would send now, by name: `_px3`, `_pxvid`, `_pxde` and the ones the solve left. */
  cookies: Record<string, string>
  /** The browser the cookies are for: send it in each request to the site, from the same proxy. */
  userAgent: string
  /** The device the solve ran as: send it as `session` in the next job for the same site session. */
  session?: string
  /** The browser's client hints for `userAgent`. */
  headers?: Record<string, string>
  /** What the script wrote to localStorage / sessionStorage: send them in this device's next job. */
  storage?: Record<string, string>
  sessionStorage?: Record<string, string>
  appId?: string
  exitIp?: string
  requests?: number
  ms?: number
}

type Wire = PerimeterXResult & { cookies?: Record<string, string> }

export type PerimeterXJob = Job<Wire>

/** PerimeterX sensor and captcha solves, as jobs run through your proxy. */
export class PerimeterX extends JobClient<Wire, PerimeterXResult> {
  constructor(options: ClientOptions = {}) {
    super('perimeterx', options)
  }

  /** Earns a session's PerimeterX cookies at `pageUrl` and waits for them. */
  async solveSensor(input: PerimeterXSensorInput): Promise<PerimeterXResult> {
    return this.wait(await this.submitSensor(input), { signal: input?.signal })
  }

  /** Answers a block's captcha at `pageUrl` and waits for the result. */
  async solveCaptcha(input: PerimeterXCaptchaInput): Promise<PerimeterXResult> {
    return this.wait(await this.submitCaptcha(input), { signal: input?.signal })
  }

  /** Sends a sensor job and returns it queued. The price is charged now and returned if the job fails or is declined. */
  submitSensor(input: PerimeterXSensorInput): Promise<PerimeterXJob> {
    return this.#submit('sensor', 'a sensor solve', input)
  }

  /** Sends a captcha job and returns it queued. */
  submitCaptcha(input: PerimeterXCaptchaInput): Promise<PerimeterXJob> {
    return this.#submit('captcha', 'a captcha solve', input)
  }

  #submit(task: 'sensor' | 'captcha', what: string, input: PerimeterXSensorInput): Promise<PerimeterXJob> {
    const {
      pageUrl, proxy, scriptUrl, userAgent, acceptLanguage, session, dwellMs, cookies, localStorage, sessionStorage, timeoutMs, signal,
    } = input ?? ({} as never)
    if (!pageUrl || !proxy) throw new Error(`perimeterx: ${what} needs pageUrl and a proxy`)
    const body: Record<string, unknown> = {
      pageUrl, proxy, scriptUrl, userAgent, acceptLanguage, session, dwellMs, timeoutMs,
    }
    if (cookies && Object.keys(cookies).length) body.cookies = cookies
    if (localStorage && Object.keys(localStorage).length) body.localStorage = localStorage
    if (sessionStorage && Object.keys(sessionStorage).length) body.sessionStorage = sessionStorage
    return this.submit(task, body, signal)
  }

  protected result(raw: Wire): PerimeterXResult {
    return { ...raw, cookies: raw.cookies ?? {} }
  }
}
