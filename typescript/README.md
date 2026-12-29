# John Antibot TypeScript SDK

TypeScript client for the [John Antibot](https://antibot.johnavenue.com) DataDome, Cloudflare, reCAPTCHA, Kasada, Akamai, Amazon, ThreatMetrix and PerimeterX APIs and your account's balance. No dependencies: Node 18.17+ and Bun.

```bash
npm install https://github.com/John-Antibot/sdk/releases/download/v0.17.0/john-antibot-sdk-0.17.0.tgz
```

| Class | |
|---|---|
| `DataDome` | Generators for tags, interstitial and slider payloads. |
| `Cloudflare` | Cloudflare challenge, JSD and Turnstile solves, as jobs on our side through your proxy. |
| `Recaptcha` | reCAPTCHA v3 tokens, classic and Enterprise, as jobs on our side through your proxy. |
| `Kasada` | Kasada `/tl` payloads from an ips.js your client fetched, and its `x-kpsdk-v` value from p.js. |
| `Akamai` | Akamai sensor, SBSD, telemetry and pixel payloads from the scripts your client fetched; SEC-CPT computed locally. |
| `Amazon` | Amazon's sign-in: the answers to its browser checks (RXC, AWS WAF) and `metadata1`. |
| `ThreatMetrix` | ThreatMetrix sessions, as jobs on our side through your proxy, or in rounds your client sends itself. |
| `PerimeterX` | PerimeterX sensor and captcha requests, in rounds your client sends itself. |
| `Account` | The balance of your key's account. |

Each client takes `{ apiKey, orgKey?, endpoint?, timeoutMs?, fetch? }`. Software you distribute under an organization also sets `orgKey` (sent as `x-org-key`) next to each user's own `apiKey`. `endpoint` is the API base URL, `https://antibot.johnavenue.com` by default. `timeoutMs` bounds one HTTP call (DataDome, Kasada, Akamai, Amazon, ThreatMetrix and PerimeterX 60 s, Cloudflare and reCAPTCHA 40 s, Account 20 s). Every call takes a `signal` (an `AbortSignal`) in its input or options.

## DataDome

```ts
import { DataDome } from '@john-antibot/sdk'

const datadome = new DataDome({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const session = datadome.session({ referer: 'https://www.example.com/' })

// Tags: ch, then le. loadedFontFamilies: the @font-face families the page loaded (document.fonts).
const tags = await session.generateTags({ event: 'ch', cookie: cid, siteKey: ddk, loadedFontFamilies: ['…'] })

// Interstitial: the page, the URL you loaded, the script it loads (only its SHA-256 is sent).
const inter = await session.generateInterstitial({ html, deviceLink, script })

// Slider: same inputs.
const slider = await session.generateSlider({ html, captchaUrl, script })
```

| Result | Use |
|---|---|
| `tags.payload` | Form body for the site's `/js/`. |
| `inter.formBody` | Form body for `https://geo.captcha-delivery.com/interstitial/`. |
| `slider.checkUrl` | GET it. |
| `session` | Each result's session token; the session keeps it. |

Use one session per proxy and cookie jar, and send `session.userAgent` on every request. `challengeScriptUrl(html)` is the script to load right after the page and pass as `script` (`""`: the page inlines it).

**The session has to report the zone of its exit.** The browser a payload describes sits where its exit address is, and a session that is told nothing reports a US zone: a fair story for a US exit and an impossible one for any other (the interstitial answers `t=bv`). Call `await session.resolveExit(get, key)` once per exit: `get(url, signal)` makes one cookie-free GET through your own exit (your proxy) and returns `{ status, body }`, and the SDK asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io; HTTPS, 3 s each) which zone the exit is in. One request answers the address and the zone. The session then sends `timezone` and `ip` with every call. The zone the session reports, in this order: your `timezone` (used as is, nothing is looked up), the zone found for the exit (once per exit; set `ip` to ask about that address instead; answers are kept per address for the whole process, see below), none: an exit that could not be placed goes out with its address (the service places it) and never with the zone of an exit the session left, and with no usable address the service takes its default US zone. When the exit changes, change `session.ip`, call `session.exitChanged()` or pass another `key`; the next `resolveExit` looks it up. Leave `resolveExit` out to opt out of the extra requests and set `timezone` or `ip` yourself. `lookupExit(get, ip?)` is the lookup alone.

**The zone of an address is looked up once per process.** The answer is kept per exit *address*, not per proxy, transport or session (a rotating gateway is a different address each session, and one address reached through two proxies is one address), for 24 hours; "no service could place it" is kept for 5 minutes. At most 4096 addresses are held (two generations of 2048, a few hundred KB in all: what is in use stays, what is not falls out), so memory does not grow with the number of sessions, clients or tasks, and sessions that ask about one address at the same time share one request. A lookup that ends because your `signal` aborted is never kept (it says nothing about the address), and `session.exitChanged()` only makes that session forget its own exit: it does not clear this memory. With `ip` set the memory is read before any request; without it the address is unknown until the exit says it, so that one request cannot be skipped: its answer is kept for the address it names, and a later session that sets `ip` to that address asks nothing.

| Input | Fields |
|---|---|
| `datadome.session(…)` | `referer`, `session`, `device`, `userAgent`, `timezone`, `timezoneOffset`, `ip`; all optional |
| `generateTags` | `event` (`'ch'` or `'le'`), `cookie`, `siteKey`, `loadedFontFamilies?`, `tagsScriptUrl?` (when not `https://datadome.<site>/tags.js`), `version?`, `script?`, `referer?` |
| `generateInterstitial` | `html`, `deviceLink`, `script?`, `referer?`, `fetchedAt?` |
| `generateSlider` | `html`, `captchaUrl`, `script?`, `parentUrl?`, `fetchedAt?` |

Helpers: `challengeLink(body, pageUrl, cookie?)` (the challenge URL in a 403 body, `{ link, captcha }`), `parseDD(html)`, `buildInterstitialUrl(dd, referer)`, `buildCaptchaUrl(dd, referer)`, `isHardblockPage(html)`, `validateGeo(body)` (the reply to the form or the check: `cleared`, `cookie`, `hardBlock`), `formBodyFor(inter, pageUrl)`, `jsOffsetMinutes(zone, at?)`, `secChUa(userAgent)`, `secChUaPlatform(userAgent)`, `chromeMajor(userAgent)`, `chromeUserAgent(major)`, `LATEST_USER_AGENT`, `LATEST_CHROME_MAJOR`, `GEO_ORIGIN`.

### Billing and errors

The price is charged when the request is sent and returned if it fails. A non-2xx reply is an `ApiError` with `status` and `message`.

| Check | Meaning |
|---|---|
| `isHardblock(err)` | The site blocked the session outright, with no slider to solve (`422`, `hardblock: true`). Change the proxy and the session. Free. |
| `isPuzzleUnsupported(err)` | A puzzle captcha, not a slider. Free. |
| `isRateLimited(err)` | `429`: wait, then try again. |

## Cloudflare

A Cloudflare solve is a job that runs on our side, through your proxy. You send the page and the proxy; the clearance is for the address that proxy exits from.

```ts
import { Cloudflare } from '@john-antibot/sdk'

const cloudflare = new Cloudflare({ apiKey: process.env.JOHNANTIBOT_API_KEY })

// A challenge page: the cf_clearance cookie.
const res = await cloudflare.solveChallenge({
  url: 'https://www.example.com/',
  proxy: 'http://user:pass@host:port', // any form a provider prints; a public address
  timezone: 'America/New_York', // the zone of the proxy's location
})

// A page that loads the JavaScript detections: the cf_clearance their report is granted.
const jsd = await cloudflare.solveJsd({ url: 'https://www.example.com/', proxy })

// A Turnstile widget: the token.
const ts = await cloudflare.solveTurnstile({ pageUrl: 'https://www.example.com/login', siteKey: '0x4AAAAAAA…', proxy })
```

| Result | Use |
|---|---|
| `res.clearance` | The `cf_clearance` value. |
| `res.cookies` | The cookies a browser on the page would send now: `name`, `value`, `domain`, `path`. |
| `ts.token` | The Turnstile token, for the form field `cf-turnstile-response`. |
| `res.userAgent` | Send it in each request to the site, from the same proxy. |
| `res.exitIp` | The address the site saw. |
| `res.session` | Send it as `session` in the next solve for the same site session. |
| `res.payload`, `res.ms` | `cf_clearance=…` (or the token), and how long the solve took. |

| Input | Fields |
|---|---|
| `solveChallenge`, `solveJsd` | `url`, `proxy`, `userAgent?`, `timezone?`, `session?`, `timeoutMs?` |
| `solveTurnstile` | `pageUrl`, `siteKey`, `proxy`, `action?`, `cData?`, `chlPageData?`, `userAgent?`, `timezone?`, `session?`, `timeoutMs?` |

`timeoutMs` is the job's time. `signal` bounds the wait, not the job. `submitChallenge`, `submitJsd`, `submitTurnstile`, `job` and `wait` do the same in steps:

```ts
const job = await cloudflare.submitChallenge({ url, proxy }) // { id, state: 'queued' }
const now = await cloudflare.job(job.id, { waitSeconds: 25 }) // when it ends, or after 25 s with its state
const done = await cloudflare.wait(job) // until it ends
```

Job states: `queued`, `running`, `done`, `failed`, `declined`.

### Proxy

- The proxy must keep its address from one connection to the next, because you spend the clearance from a connection of your own. Use a sticky session (the provider's session id in the username) or a static proxy. A proxy that changes its address on each connection is refused and the price is returned.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `cloudflare`.
- `userAgent` is optional. Set it to your client's user agent to get a clearance for it (the exact user agent of a Chrome build on macOS that the API runs; anything else is refused), or leave it out and use `res.userAgent`.

### Billing and errors

The price is charged when the job is sent and returned if it fails or is declined. A refusal is an `ApiError` with `status` and `message`; a job that ends without a result is a `JobError` with `id`, `state`, `message` and `retry`.

| Check | Meaning |
|---|---|
| `isDeclined(err)` | The site turned this attempt down. Send another. |
| `isRotatingProxy(err)` | The proxy changes its address on each connection. |
| `isNoChallenge(err)` | The page serves no challenge. |
| `isInsufficientBalance(err)` | `402`: the balance is below the price. |
| `isSiteNotApproved(err)` | `403`: the site is not approved for your key. |
| `isRateLimited(err)` | `429`: wait, then try again. |
| `isBadRequest(err)` | `400`: the input was refused. |

## reCAPTCHA

A reCAPTCHA v3 token is a job that runs on our side, through your proxy, so the token is for the address that proxy exits from.

```ts
import { Recaptcha } from '@john-antibot/sdk'

const recaptcha = new Recaptcha({ apiKey: process.env.JOHNANTIBOT_API_KEY })

// A page that loads the classic script (api.js).
const res = await recaptcha.solveV3({
  url: 'https://www.example.com/login', // the page that asks for the token
  siteKey: '6Lc…',
  action: 'login', // what the page passes to execute; omitted: "submit"
  proxy: 'http://user:pass@host:port',
})

// A page that loads reCAPTCHA Enterprise (enterprise.js): the same input.
const ent = await recaptcha.solveV3Enterprise({ url: 'https://www.example.com/login', siteKey: '6Lc…', proxy })
```

| Result | Use |
|---|---|
| `res.token` | The `g-recaptcha-response` value, or what the page's `execute` call would have returned. |
| `res.expiresAt` | When Google stops accepting it (a `Date`, or `null`). Send the token before. |
| `res.headers` | `user-agent`, `accept-language` and the client hints of the browser the token was made as. Send them in the request that carries the token. |
| `res.userAgent`, `res.acceptLanguage`, `res.secUa`, `res.secUaMobile`, `res.secUaPlatform` | The same values, one by one. |

Input: `url`, `siteKey`, `proxy`, `action?`, `timeoutMs?` (the job's time: from 10,000 to the most the API allows, 60,000 on the hosted API; omitted: 30,000). `submitV3`, `submitV3Enterprise`, `job` and `wait` do the same in steps. If your proxy admits only listed source addresses, admit `egressIps` of `recaptcha` in `GET /api/catalog`.

The price is charged when the job is sent and returned if it fails. The checks are Cloudflare's: `isInsufficientBalance`, `isSiteNotApproved`, `isRateLimited`, `isBadRequest`, `isDeclined`.

## Kasada

Your client fetches the block or `/fp` page and its `ips.js`; we run that script and return the artifact for your client to post to `/tl` from the IP you name.

```ts
import { Kasada } from '@john-antibot/sdk'

const kasada = new Kasada({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const res = await kasada.generatePayload({ script: ips, html: fpPage, pageUrl, userAgent, ip: exitIp, acceptLanguage: 'en-US,en;q=0.9' })
// POST res.payload (bytes) to res.tlUrl with res.headers and res.userAgent, from exitIp.

const version = await kasada.version({ script: pjs, pageUrl })
// version.version is the x-kpsdk-v value for /fp.
```

`timezone` is the zone of the address you post from: `America/New_York`, `America/Chicago`, `America/Denver`, `America/Los_Angeles` or `America/Phoenix`, the ones a payload runs in. Left out, the client looks `ip` up (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address) and sends the zone when it is one of these; otherwise the API picks one. `noExitZone: true` turns the lookup off.

## Akamai

Your client fetches the page and its Akamai scripts; we run them and return what your client posts, from the IP you name.

```ts
import { Akamai, parseSensorScript } from '@john-antibot/sdk'

const akamai = new Akamai({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const found = parseSensorScript(html, pageUrl)! // then fetch found.url
const input = {
  script: body, pageUrl, scriptUrl: found.url,
  userAgent, ip: exitIp, acceptLanguage: 'en-US,en;q=0.9',
  abck, bmsz, // the _abck and bm_sz cookies your jar holds now
}
let res = await akamai.generateSensor(input)
// POST {"sensor_data": res.payload} to found.url as text/plain;charset=UTF-8, with res.userAgent and res.headers.

// While _abck does not contain ~0~, send the next one (three are enough):
res = await akamai.generateSensor({ ...input, abck: newAbck, context: res.context, session: res.session })
```

| Call | Takes, beside the chain | Send its `payload` |
|---|---|---|
| `generateSensor` | `ip`, `acceptLanguage`, `abck`, `bmsz`, `version?` | `{"sensor_data": payload}` to the script URL, `text/plain;charset=UTF-8` |
| `generateSbsd` | `ip`, `acceptLanguage`, `uuid` (the `v` parameter), `o` (`sbsd_o`, else `bm_so`) | `{"body": payload}` to the script URL without its query (keep `?t=`), `application/json` |
| `generateTelemetry` | `ip`, `acceptLanguage`, `abck`, `bmsz`, `j?`, `version?` | as `Akamai-BM-Telemetry` of the protected request (version 3 scripts) |
| `telemetryParams` | `acceptLanguage?` | GET the path it returns (free), and pass the `j` of the answer on |
| `generatePixel` | no chain: `script`, `htmlVar`, `scriptUrl`, `pageUrl`, `ip`, `acceptLanguage` | to `postUrl`, `application/x-www-form-urlencoded` |

The chain is `pageUrl`, `scriptUrl` and `script`, `scriptHash` or `context`, with `pageHtml?`, `userAgent?` (Chrome 157 or 158 on macOS; left out, the result's `userAgent` says which was picked) and `session?`.

- The first call of a page load sends `script` (or `scriptHash(script)` as `scriptHash`, once the API has seen that body). Each later call sends the last result's `context`. A new page load, and every SBSD block page, starts a new chain.
- Keep `script` set on later calls. When the API answers `422 script_required` (free) the client sends the call again with it; without it you get `isScriptRequired(err)`.
- Send a result's `session` in the next call, also when it starts another chain.
- **Zone.** `timezone` is the IANA zone of the address you post from, which has to match it. Left out, the client looks `ip` up itself (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address), and the API places the address when it cannot. `new Akamai({ noExitZone: true })` turns the lookup off.

Page parsing: `parseSensorScript`, `parseSbsdScript`, `parsePixel` (each `(html, pageUrl)`) and `parsePixelScriptVar(script)`; `undefined` when the page has none.

### SEC-CPT

A `428` challenge is a proof of work, computed in the SDK: no API call, no API key, no charge.

```ts
import { parseSecChallenge } from '@john-antibot/sdk'

const challenge = parseSecChallenge(body) // the 428 body: JSON, or the HTML iframe form
const step = await challenge.solve(secCpt, { signal }) // secCpt: the sec_cpt cookie of that reply
// 1. wait step.waitSeconds
// 2. POST step.payload to step.postPath as text/plain;charset=UTF-8 (behavioral has none)
const next = challenge.nextRound(reply) // the POST's reply: a new token is another round, so solve it and post without waiting
// 3. when step.sensors, post sensors for the script of the page at step.brandingPath (a new chain, at most three)
// 4. GET step.verifyPath (a new token in this reply is another round too)
// You are through when sec_cpt contains ~3~.
```

`solve` gives the event loop a turn as it works. A challenge that asks for more than 32 answers, or more than 3,000,000 as difficulty × answers, is refused.

## Amazon

Your client makes every request to Amazon and reads its pages; we compute what a sign-in needs from us: the answers to Amazon's two browser checks (RXC, and AWS WAF's challenge) and the form's `metadata1`. Your password, 2FA key and email are never sent to us. [What you read from the page](https://antibot.johnavenue.com/#/docs/amazon?section=what-you-read-from-the-page).

```ts
import { Amazon } from '@john-antibot/sdk'

const amazon = new Amazon({ apiKey: process.env.JOHNANTIBOT_API_KEY })

// A 202 page (x-amzn-waf-action: challenge): its window.gokuProps, its challenge.js and the reply of the challenge's inputs.
const waf = await amazon.waf({ userAgent, timezone, pageUrl: 'https://www.amazon.com/', goku, script: challengeJs, inputs })
// Wait waf.waitMs, then POST waf.body with waf.contentType to <directory of challenge.js>/<waf.path>?region=<inputs.challenge.region>.
// The reply's token is the cookie aws-waf-token. A reply with inputs instead is another round.

// The sign-in URL sends a new browser to a check of Amazon's own (/nojavascript). From that page take its rx.ex64 calls.
const rx = await amazon.rxc({ session: waf.session, userAgent, pageUrl: checkUrl, script: rxCalls })
// Wait rx.waitMs after you loaded that page, then GET rx.url with it as the Referer.
// Pages that run the check themselves (home, /ap/signin, /ax/claim) take key and timezone too, and get rx.value: their cookie rxc.
// A page that loads LatencyInteractiveAsset keeps a second cookie, cmc. Ask for it in the same call:
const page = await amazon.rxc({
  session: waf.session, userAgent, timezone, pageUrl, script: rxCalls,
  key: rxKey, // rx.h(userAgent + window.rx.sid)
  cmc: {
    key: cmcKey, // rx.h("<NONE>" + window.ue.sid), 8 hex digits
    requestId: ueId, // the page's ue_id; stays with you
    pageType: uePty, // the page's ue_pty
    previous: cmc, // the cmc you hold; stays with you
  },
})
// Set rxc to page.value (unless page.noValue) and cmc to page.cmc, then send your next request page.waitMs after you loaded the page.

// Every post of a sign-in form takes a new metadata1.
const form = await amazon.metadata({
  session: waf.session, userAgent, timezone, pageUrl: signInUrl,
  script: fwcim, // the page's FWCIMAssets script
  scripts, // { urls, inlineHashes }: what the page loads
  fields: [{ id: 'ap_email_login', length: 15, checksum: '377172C9' }, { id: 'auth-credential-autofill-hint', length: 0 }],
  loadedAt, // Date.now() when you got the page
})
// Post the form with metadata1 = form.metadata1, form.waitMs after loadedAt.
```

- The same `session` is the same machine: keep one per account. `timezone` is the zone of your proxy, or give `ip`, its address.
- Keep `script` set. It is sent once, then only its hash. When the API answers `422 script_required` (free) the client sends it again.
- A result's `headers` are the client hints of its machine: send Amazon the ones its `accept-ch` asked for.
- **`cmc`.** What Amazon's latency script keeps of the mouse, clicks and scrolling on a page. The API draws a visit and answers the value a browser would send on leaving the page; your client puts the page's request id in, which is never sent, and neither is the cookie you hold. `openMs` says when you will send your next request (without it the wait is 3 to 5 seconds); a page left in under about 3 keeps the cookie you had. Amazon's order list sets no `rxc` (`noValue`) and does write `cmc`. Set it with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.
- `isScriptUnsupported(err)`: Amazon changed a script and the API cannot read it. `isChallengeUnsupported(err)`: it asked for a kind of challenge the API does not answer. Both are `422` and free.

## ThreatMetrix

A profiled ThreatMetrix session is a job that runs on our side, through your proxy. Send your own request to the site from the same address, with what the job returns.

```ts
import { ThreatMetrix } from '@john-antibot/sdk'

const tmx = new ThreatMetrix({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const res = await tmx.solveSession({
  pageUrl: 'https://www.example.com/login', // the guarded page (approved for your key)
  proxy: 'http://user:pass@host:port', // a public address that stays the same
})
// res.sessionId, res.cookies['www.example.com'], res.userAgent
```

| Result | Use |
|---|---|
| `res.sessionId`, `res.orgId`, `res.host` | The session, as the site knows it. |
| `res.cookies` | The page's and the ThreatMetrix host's cookies, by host then name. |
| `res.userAgent` | The browser the session was made as. Send your requests with it. |
| `res.storage` | Pass it as `localStorage` in this device's next session. |
| `res.stats` | How many requests were sent and accepted. |

`sessionId`, `orgId` and `host` in the input profile a session you already hold; the page is then not loaded. Optional: `cookies`, `version`, `userAgent`, `session`, `dwellMs`, `localStorage`, `timeoutMs` (10,000 to 90,000; omitted: 60,000). `submitSession`, `job` and `wait` do the same in steps.

A client that sends the profiling requests itself uses `tags` (the profiler script's URL, free) and `profile`: each round answers with the `requests` to send, in order; send the bodies of those marked `await` back in the next round's `answers`, with the last `context`, until `done`.

The price of a job is charged when it is sent and returned if it fails. `isDeclined(err)` means no ThreatMetrix was found on the page: it is not charged; pass `orgId`, `sessionId` and `host` if the page loads it another way.

## PerimeterX

PerimeterX (HUMAN) works in rounds, and your client does every request: through its own proxy, from its own address, with its own cookie jar. `sensor` earns a session's cookies from the site's PerimeterX script (`init.js`); `captcha` answers a block's captcha. Each call answers with the `requests` to send next: send them in order, put the response bodies of those marked `await` in the next call's `answers` together with the last `context`, and call again until `done`.

```ts
import { PerimeterX, type PerimeterXAnswer } from '@john-antibot/sdk'

const px = new PerimeterX({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const call = {
  pageUrl: 'https://www.example.com/',
  scriptUrl: 'https://www.example.com/px/APPID/init.js', // where the script was fetched from
  ip: '203.0.113.9', // the address your client sends from
  acceptLanguage: 'en-US,en;q=0.9',
  session: 'my-session', // keeps one device
}
let context: string | undefined
let answers: PerimeterXAnswer[] = []
for (;;) {
  const round = await px.sensor({ ...call, script, context, answers }) // script: init.js, as the site served it
  context = round.context
  answers = []
  for (const req of round.requests) {
    const { status, body } = await send(req) // your client: method, url, headers, body, contentType, as round.userAgent
    if (req.await) answers.push({ n: req.n, status, body })
  }
  if (round.done) break
}
// round.cookies: what the script set (such as _px3); put them in your jar
```

`captcha` is the same for a block: `pageUrl` is the blocked page, `scriptUrl` the block's own captcha script URL with its query, and `script` that script's body. An answer names a request by `n`, or a script the page loads by `url`.

| Result | Use |
|---|---|
| `round.requests` | What to send, in order, each `atMs` milliseconds from the round's start. Those marked `await`: send their response back in the next round's `answers`. |
| `round.context` | The chain's state: send it in the next round. Keep `script` set on every round: it is sent only when the API asks for it. |
| `round.done` | The chain is complete. |
| `round.cookies` | What the script set that it can read, by name. |
| `round.storage` | Pass it as `localStorage` in this device's next chain. |
| `round.userAgent`, `round.headers` | The browser the rounds are made as (Chrome 156 to 158 on macOS) and its client hints: send every request with them. |
| `round.session` | Pass it back to keep one device across calls. |

Optional: `userAgent`, `appId`, `uuid`, `vid` (read from `scriptUrl` when omitted), `pageHtml`, `session`, `dwellMs`, `cookies`, `localStorage`. `isScriptRequired(err)` means the API does not hold the script a round named; keep `script` set and the client sends it. Free.

## Account

Each paid call takes its price from your balance when it starts, and gets a `402` when the balance is less. `balance()` reads it first. It is free.

```ts
import { Account } from '@john-antibot/sdk'

const account = new Account({ apiKey: process.env.JOHNANTIBOT_API_KEY })
const { metered, balanceMicros, balanceUsd } = await account.balance()
```

`balanceMicros` is in millionths of a dollar, the unit of a price in the catalog: 2000 is $0.002. `balanceUsd` is for display. A key that is not metered has `metered: false` and no balance. A missing, unknown or revoked key, or the key of a disabled account, is `isBadKey(err)` (`401`).

## Examples

```bash
npm install && npm run build
export JOHNANTIBOT_API_KEY=…
node examples/challenge.ts https://www.example.com/ http://user:pass@host:port
```

| Program | Does |
|---|---|
| `tags.ts <page> <cookie> <siteKey> <fonts>` | Prints the `ch` tags payload. |
| `interstitial.ts <page> <link> <html file> [script file]` | Prints the interstitial form body. |
| `slider.ts <page> <link> <html file> [script file]` | Prints the slider check URL. |
| `challenge.ts <url> <proxy>` | Clears a challenge page (a declined job is sent again) and prints the clearance. |
| `jsd.ts <url> <proxy>` | Prints the JSD clearance. |
| `turnstile.ts <pageUrl> <siteKey> <proxy>` | Prints the Turnstile token. |
| `recaptcha-v3.ts <url> <siteKey> <proxy> [action]` | Prints a reCAPTCHA v3 token and its headers. |
| `balance.ts` | Prints the balance in dollars. |

## API

```ts
new DataDome({ apiKey?, orgKey?, endpoint?, timeoutMs?, fetch?, defaults? })
  .session(options?) → Session { session, device, userAgent, referer, timezone, timezoneOffset, ip }
    .resolveExit(get, key?) / .exitChanged()
    .generateTags(input) → { payload, session, userAgent, generatedAt }
    .generateInterstitial(input) → { formBody, payload, session, userAgent }
    .generateSlider(input) → { checkUrl, payload, session, userAgent }
new Cloudflare(options)
  .solveChallenge(input) / .solveJsd(input) / .solveTurnstile(input) → { payload, clearance, token, userAgent, session?, cookies, exitIp?, ms? }
  .submitChallenge(input) / .submitJsd(input) / .submitTurnstile(input) → Job
  .job(id, { waitSeconds?, signal? }) → Job { id, state, task?, error?, retry?, result?, resultExpired?, createdAt?, startedAt?, finishedAt?, proxy? }
  .wait(job, { signal? }) → result
new Recaptcha(options)
  .solveV3(input) / .solveV3Enterprise(input) → { token, expiresAt, userAgent, acceptLanguage, secUa?, secUaMobile?, secUaPlatform?, headers }
  .submitV3(input) / .submitV3Enterprise(input) → Job; .job(id, options?); .wait(job, options?)
new Kasada(options)
  .generatePayload(input) / .version(input) → payload/version results
new Akamai(options)
  .generateSensor(input) / .generateSbsd(input) / .generateTelemetry(input) / .telemetryParams(input) → { payload, context, headers, session, userAgent }
  .generatePixel(input) → { payload, postUrl, headers, session, userAgent }
parseSecChallenge(body) → SecChallenge { solve(secCpt, { signal? }), nextRound(reply) }
parseSensorScript / parseSbsdScript / parsePixel (html, pageUrl); parsePixelScriptVar(script); scriptHash(script)
new Amazon(options)
  .rxc(input) → { url?, value?, noValue?, cmc?, waitMs, session }
  .waf(input) → { path, contentType, body, waitMs, session, headers }
  .metadata(input) → { metadata1, waitMs, session, headers }
new ThreatMetrix(options)
  .solveSession(input) → { sessionId, orgId, host, userAgent, finalUrl?, cookies, storage?, sessionParams?, stats }
  .submitSession(input) → Job; .job(id, options?); .wait(job, options?)
  .tags(input) → { url, host, orgId, sessionId, version, session }
  .profile(input) → { requests, done, suspended?, context, sessionParams?, headers, session, userAgent, orgId, sessionId }
new PerimeterX(options)
  .sensor(input) / .captcha(input) → { requests, done, suspended?, context, cookies?, storage?, headers, session, userAgent, appId }
new Account(options).balance({ signal? }) → { metered, balanceMicros, balanceUsd }
ApiError { status, message, hardblock }; JobError { id, state, message, retry }
isHardblock, isPuzzleUnsupported, isRateLimited, isDeclined, isRotatingProxy, isNoChallenge,
isInsufficientBalance, isSiteNotApproved, isBadRequest, isBadKey, isScriptRequired, isScriptUnsupported, isChallengeUnsupported (err) → boolean
```

## Development

```bash
npm run build && npm run typecheck && npm test   # bun test runs the same tests
JOHNANTIBOT_LIVE=1 JOHNANTIBOT_API_KEY=… npm test # against the hosted API
```
