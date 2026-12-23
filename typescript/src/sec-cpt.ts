// SEC-CPT is Akamai's HTTP 428 challenge. Its proof of work is computed here: no API call, no API key, no charge.
//
// For answer i, SHA-256(sec + timestamp + nonce + (difficulty+i) + answer), read as a big-endian number, is divisible by
// difficulty+i, where sec is the sec_cpt cookie up to its first "~".
import { sha256Words } from './sha256.ts'

/** The fields of a parsed challenge. */
export interface SecChallengeFields {
  /** `crypto`, `behavioral` or `adaptive`; `''` for a later round parsed on its own. */
  provider: string
  token: string
  timestamp: number
  nonce: string
  difficulty: number
  /** How many answers are asked for; 0 when the challenge does not say (ten are made). */
  count: number
  timeout: number
  /** How long the site makes a browser wait before it posts (`chlg_duration`). */
  durationSec: number
  /** The challenge page: `branding_cust_url`, else `branding_url_content`, else the iframe's `src`. */
  brandingUrl: string
  /** The `verify_url` of a behavioral challenge. */
  verifyUrl: string
}

/** What to do about one round of a challenge. */
export interface SecCptStep {
  provider: string
  /** The body to post as `text/plain;charset=UTF-8`; `''` for behavioral, which posts none. */
  payload: string
  /** Where `payload` posts, on the site; `''` when there is none. */
  postPath: string
  /** What to GET afterwards. */
  verifyPath: string
  /** The challenge page, when the challenge names one. */
  brandingPath: string
  /** How long to wait before posting. */
  waitSeconds: number
  /** Whether a sensor chain is needed before verifying (behavioral and adaptive). */
  sensors: boolean
}

// What Akamai's own challenge script sends.
const SCRIPT_ANSWERS = 10
// The work is the server's choice of input, so it is bounded. Expected hashes are about answers × difficulty: 150,000 for the
// observed difficulty of 15,000.
const MAX_ANSWERS = 32
const MAX_WORK = 3_000_000
/** Hashes between two turns of the event loop. */
const SLICE = 4096

/** How many answers to make, refusing a challenge that asks for more work than a real one does. */
export function answerCount(difficulty: number, count: number): number {
  const answers = count > 0 ? count : SCRIPT_ANSWERS
  if (!Number.isInteger(difficulty) || difficulty <= 0) throw new Error('akamai: challenge has no difficulty')
  if (answers > MAX_ANSWERS || difficulty > Math.floor(MAX_WORK / answers)) {
    throw new Error(`akamai: sec-cpt difficulty ${difficulty} × ${answers} answers is over the limit`)
  }
  return answers
}

/** Whether `message`'s SHA-256, read big-endian, is divisible by `d`. */
export function powHit(message: string, d: number): boolean {
  let rem = 0
  // (half a word at a time, so that rem * 65536 stays exact)
  for (const word of sha256Words(message)) rem = (((rem * 65536 + (word >>> 16)) % d) * 65536 + (word & 0xffff)) % d
  return rem === 0
}

/** The body to post, spaced as the challenge script writes it. */
export const powPayload = (token: string, answers: string[]): string =>
  `{"token": ${JSON.stringify(token)}, "answers": ${JSON.stringify(answers)}}`

async function solveAnswers(c: SecChallengeFields, secCpt: string, signal?: AbortSignal): Promise<string[]> {
  const tilde = secCpt.indexOf('~')
  if (tilde <= 0) throw new Error('akamai: secCpt must be the sec_cpt cookie value (with its ~ fields)')
  if (!c.token || !c.nonce || !(c.timestamp > 0)) throw new Error('akamai: challenge has no token, timestamp and nonce')
  const count = answerCount(c.difficulty, c.count)
  const prefix = secCpt.slice(0, tilde) + c.timestamp + c.nonce
  const answers: string[] = []
  for (let tries = 0; answers.length < count; tries++) {
    if (tries % SLICE === 0) {
      if (tries > 0) await new Promise((resolve) => setTimeout(resolve, 0))
      signal?.throwIfAborted()
    }
    const d = c.difficulty + answers.length
    // exactly what the challenge script tries (0 has no fraction to send)
    const answer = Math.random().toString(16)
    if (answer.length > 2 && powHit(prefix + d + answer, d)) answers.push(answer)
  }
  return answers
}

/** The final GET: the challenge's own for behavioral, else static. */
function verifyPath(c: SecChallengeFields): string {
  if (c.provider === 'behavioral' && c.verifyUrl) return c.verifyUrl.startsWith('/') ? c.verifyUrl : '/' + c.verifyUrl
  return '/_sec/cp_challenge/verify'
}

/** A parsed 428 body, or the next round a reply carries (see {@link parseSecChallenge}). */
export class SecChallenge implements SecChallengeFields {
  provider = ''
  token = ''
  timestamp = 0
  nonce = ''
  difficulty = 0
  count = 0
  timeout = 0
  durationSec = 0
  brandingUrl = ''
  verifyUrl = ''

  constructor(fields: Partial<SecChallengeFields> = {}) {
    Object.assign(this, fields)
  }

  /**
   * Does the proof of work for this session's `sec_cpt` cookie and says what to do with it. It takes a fraction of a second at the
   * difficulties seen, giving the event loop a turn as it goes; `signal` ends it early. A behavioral challenge has no work, and
   * needs no cookie.
   */
  async solve(secCpt = '', options: { signal?: AbortSignal } = {}): Promise<SecCptStep> {
    const { provider } = this
    if (!provider) throw new Error("akamai: this sec-cpt round names no provider: set provider to the first challenge's (nextRound does)")
    if (provider !== 'crypto' && provider !== 'behavioral' && provider !== 'adaptive') {
      throw new Error(`akamai: unknown sec-cpt provider ${JSON.stringify(provider)}`)
    }
    const pow = provider !== 'behavioral'
    return {
      provider,
      payload: pow ? powPayload(this.token, await solveAnswers(this, secCpt, options.signal)) : '',
      postPath: pow ? `/_sec/verify?provider=${provider}` : '',
      verifyPath: verifyPath(this),
      brandingPath: this.brandingUrl,
      waitSeconds: this.durationSec,
      sensors: provider !== 'crypto',
    }
  }

  /**
   * Reads the reply to a posted proof of work, or to the verify request. A reply with a new token is another round: it keeps this
   * challenge's provider and is solved and posted without waiting. `undefined` when the reply carries none.
   */
  nextRound(reply: string): SecChallenge | undefined {
    let next: SecChallenge
    try {
      next = parseSecChallenge(reply)
    } catch {
      return undefined
    }
    if (!next.token || next.token === this.token) return undefined
    next.provider ||= this.provider
    next.brandingUrl ||= this.brandingUrl
    next.verifyUrl ||= this.verifyUrl
    return next
  }
}

// The HTML form: <iframe id="sec-cpt-if" provider="crypto" challenge="<base64 JSON>" data-duration=5 src="…">. Attributes may be
// unquoted, and the provider is on the tag, not in the JSON.
const iframeTagRe = /<iframe\b[^>]*\bchallenge\s*=[^>]*>/i
const iframeAttrRe = /([^\s"'<>/=]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'<>]+))/g

const notSecCpt = () => new Error('akamai: body is not a sec-cpt challenge')

/** Parses a 428 body in either form (JSON, or the HTML iframe), or a reply that carries the next round (a token, no provider). */
export function parseSecChallenge(body: string): SecChallenge {
  let raw = body
  const attrs: Record<string, string> = {}
  const tag = iframeTagRe.exec(body)?.[0]
  if (tag) {
    for (const m of tag.matchAll(iframeAttrRe)) attrs[m[1].toLowerCase()] = m[2] ?? m[3] ?? m[4] ?? ''
    try {
      raw = new TextDecoder().decode(Uint8Array.from(atob(attrs.challenge ?? ''), (ch) => ch.charCodeAt(0)))
    } catch {
      throw new Error('akamai: sec-cpt iframe challenge is not base64 JSON')
    }
  }
  let j: Record<string, unknown>
  try {
    j = JSON.parse(raw)
  } catch {
    throw notSecCpt()
  }
  if (typeof j !== 'object' || j === null || Array.isArray(j)) throw notSecCpt()
  const str = (key: string): string => (typeof j[key] === 'string' ? (j[key] as string) : '')
  const int = (key: string): number => (Number.isInteger(j[key]) ? (j[key] as number) : 0)
  const c = new SecChallenge({
    provider: str('provider') || attrs.provider || '',
    token: str('token'),
    timestamp: int('timestamp'),
    nonce: str('nonce'),
    difficulty: int('difficulty'),
    count: int('count'),
    timeout: int('timeout'),
    durationSec: int('chlg_duration') || (/^\d+$/.test(attrs['data-duration'] ?? '') ? Number(attrs['data-duration']) : 0),
    brandingUrl: str('branding_cust_url') || str('branding_url_content') || attrs.src || '',
    verifyUrl: str('verify_url'),
  })
  if (str('sec-cp-challenge') !== 'true' && !c.provider && (!c.token || !c.nonce || c.difficulty <= 0)) throw notSecCpt()
  return c
}
