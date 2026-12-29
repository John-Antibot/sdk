# John Antibot SDKs

Clients for the [John Antibot](https://antibot.johnavenue.com) DataDome, Cloudflare, reCAPTCHA, Kasada, Akamai, Amazon, ThreatMetrix and PerimeterX APIs and your account's balance.

| Language | Install | Docs |
|---|---|---|
| Go | `go get github.com/John-Antibot/sdk@latest` | below |
| TypeScript | `npm install https://github.com/John-Antibot/sdk/releases/download/v0.17.0/john-antibot-sdk-0.17.0.tgz` | [typescript](typescript) |
| Python | `pip install "git+https://github.com/John-Antibot/sdk.git@v0.17.0#subdirectory=python"` | [python](python) |
| Rust | `cargo add john-antibot --git https://github.com/John-Antibot/sdk --tag v0.17.0` | [rust](rust) |

# Go

Moved from `github.com/John-Avenue/john-antibot-sdk` in v0.6.0: change the import path to `github.com/John-Antibot/sdk`; v0.5.x stays at the old path.

| Package | |
|---|---|
| `datadome` | Generators for tags, interstitial and slider payloads. |
| `cloudflare` | Cloudflare challenge, Turnstile and JSD solves, as jobs on our side through your proxy. |
| `recaptcha` | reCAPTCHA v3 tokens, classic and Enterprise, as jobs on our side through your proxy. |
| `kasada` | Kasada `/tl` payloads from an ips.js your client fetched, and its `x-kpsdk-v` value from p.js. |
| `akamai` | Akamai sensor, SBSD, telemetry and pixel payloads from the scripts your client fetched, and SEC-CPT computed locally. |
| `amazon` | Amazon's sign-in: the answers to its browser checks (RXC, AWS WAF) and `metadata1`. |
| `threatmetrix` | ThreatMetrix sessions, as jobs on our side through your proxy, or in rounds your client sends itself. |
| `perimeterx` | PerimeterX sensor and captcha requests, in rounds your client sends itself. |
| `account` | The balance of your key's account. |
| `flow` | Complete DataDome flows over your own HTTP transport. |
| `examples` | Runnable programs for each of the above. |

Each client takes `APIKey`. Software you distribute under an organization also sets `OrgKey` (sent as `x-org-key`) next to each user's own `APIKey`.

## DataDome

```go
client, _ := datadome.New(datadome.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})
session := client.Session(datadome.Session{Referer: "https://seatgeek.com/"})

// Tags: ch, then le.
// LoadedFontFamilies: the page's @font-face families (required, except for sites the service already knows).
tags, err := session.GenerateTags(ctx, &datadome.TagsInput{Event: datadome.EventCH, Cookie: cid, SiteKey: ddk, LoadedFontFamilies: fonts})

// Interstitial: the page, the URL you loaded, the script it loads (only its SHA-256 is sent).
inter, err := session.GenerateInterstitial(ctx, &datadome.InterstitialInput{HTML: html, DeviceLink: link, Script: script})

// Slider: same inputs.
slider, err := session.GenerateSlider(ctx, &datadome.SliderInput{HTML: html, CaptchaURL: link, Script: script})
```

| Result | Use |
|---|---|
| `tags.Payload` | Form body for the site's `/js/`. |
| `inter.FormBody` | Form body for `https://geo.captcha-delivery.com/interstitial/`. |
| `slider.CheckURL` | GET it. |

Use one `Session` per proxy and cookie jar, and send `session.UserAgent` on every request.

**The session has to report the zone of its exit.** The browser a payload describes sits where its exit address is, and a session that is told nothing reports a US zone: a fair story for a US exit and an impossible one for any other (from a UK mobile exit the interstitial answered every payload that reported a US zone with `captcha` and `t=bv`, 12 of 12, and accepted the same exits with `Europe/London`, 12 of 12). `flow.Solve`, `flow.SolveInterstitial`, `flow.SolveSlider` and `flow.SendTags` see to it for you: before the first call they ask free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io; HTTPS, 3 s each, no cookies) through your own transport, so through your exit, which zone it is in, and the session sends it as `timezone` (and the exit's address as `ip`). One request answers both, so nothing has to be known beforehand. Which zone the session reports, in this order:

1. `Session.Timezone`, if you set it: used as it is, nothing is looked up.
2. The zone the SDK found for the exit (once per exit; set `Session.IP` to your proxy's public address to ask about that address instead; answers are kept per address for the whole process, see below).
3. The zone of the `ip` the service places itself, when the SDK found none: an exit it could not place still goes out with its address, never with the zone of an exit the session left.
4. The service's default US zone: no zone and no usable address.

When the session moves to another exit, pass the new transport (the SDK notices), change `Session.IP`, or call `session.ExitChanged()`; the next call looks the new exit up. If you drive the requests yourself, call `session.ResolveExit(ctx, get, key)` with a function that makes one cookie-free GET through your exit (`datadome.Getter`), or `datadome.LookupExit`. `flow.SolveOptions{NoExitZone: true}` turns the lookup off (the extra requests); `Session.Timezone` or `Session.IP` alone then does the job.

**The zone of an address is looked up once per process.** The answer is kept per exit *address*, not per proxy, transport or session (a rotating gateway is a different address each session, and one address reached through two proxies is one address), for 24 hours; "no service could place it" is kept for 5 minutes. At most 4096 addresses are held (two generations of 2048, a few hundred KB in all: what is in use stays, what is not falls out), so memory does not grow with the number of sessions, clients or tasks, and sessions that ask about one address at the same time share one request. A lookup that ends because your `ctx` did (cancelled, or its deadline passed) is never kept (it says nothing about the address), and `session.ExitChanged()` only makes that session forget its own exit: it does not clear this memory. With `Session.IP` set the memory is read before any request; without it the address is unknown until the exit says it, so that one request cannot be skipped: its answer is kept for the address it names, and a later session that sets `Session.IP` to that address asks nothing.

A session runs as Chrome `datadome.LatestChromeMajor` (159) on macOS unless you set `UserAgent`. Chrome 157, 158 and 159 are supported. **Chrome 156 and older are deprecated** (`datadome.OldestChromeMajor` is 157, `datadome.DeprecatedChrome(userAgent)` tells): on exits DataDome has flagged it walls a 156 claim on every session and accepts the answers to its slider rarely. The service still answers them while it holds a device for them, and will refuse them later.

### Billing and errors

The price is charged when the request is sent and returned if it fails. A non-200 reply is a `*datadome.APIError` with `StatusCode` and `Message`.

| Check | Meaning |
|---|---|
| `datadome.IsHardblock(err)` | The site blocked the session outright: DataDome served its hardblock page, with no slider to solve (`422`, `"hardblock": true`). Change the proxy and the session. Free, and not counted in your statistics. |
| `IsPuzzleUnsupported` | A puzzle captcha, not a slider. Free. |
| `IsRateLimited` | `429`: wait, then try again. |

`flow.Solve` refuses a hard block in the 403 itself (`t=bv`) before it sends anything.

### Flows

`flow.Solve` takes a 403 body and runs the whole challenge on your transport. `flow.SendTags` posts tags. The examples have httpcloak and tls-client transports.

### HTTP/1.1

`geo.captcha-delivery.com` uses HTTP/1.1 only. Header sets are in HTTP/2 form. When your transport sends a request over HTTP/1.1, send `req.HTTP1()` in its order. It adds `Host` and `Connection: keep-alive` first and `Content-Length` on a POST. It writes names as Chrome does (`User-Agent`, lowercase `sec-ch-ua`) and removes `priority`. Both example transports do this for `geo.captcha-delivery.com` and for each host that replied over HTTP/1.1.

## Cloudflare

A Cloudflare solve is a job that runs on our side, through your proxy. You send the page and the proxy; the clearance is for the address that proxy exits from.

```go
cf, _ := cloudflare.New(cloudflare.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})

// A challenge page: the cf_clearance cookie.
res, err := cf.SolveChallenge(ctx, &cloudflare.ChallengeInput{
	URL:      "https://www.example.com/",
	Proxy:    "http://user:pass@host:port", // any form a provider prints; a public address
	Timezone: "America/New_York",           // the zone of the proxy's location
})

// A Turnstile widget: the token.
res, err = cf.SolveTurnstile(ctx, &cloudflare.TurnstileInput{PageURL: "https://www.example.com/login", SiteKey: "0x4AAAAAAA…", Proxy: proxy})

// The clearance a page's detection script (jsd) grants, for sites that want it on top of a cleared challenge.
res, err = cf.SolveJSD(ctx, &cloudflare.JSDInput{URL: "https://www.example.com/", Proxy: proxy})
```

| Result | Use |
|---|---|
| `res.Clearance()` | The `cf_clearance` value. |
| `res.Cookies` | The cookies a browser on the page would send now. |
| `res.Token()` | The Turnstile token, for the form field `cf-turnstile-response`. |
| `res.UserAgent` | Send it in each request to the site, from the same proxy. |
| `res.ExitIP` | The address the site saw. |

A solve takes about 7 seconds. `ctx` bounds the wait, not the job. `SubmitChallenge`, `SubmitTurnstile`, `SubmitJSD`, `Job` and `Wait` do the same in steps. An account runs 50 jobs at once; jobs past that wait queued for one of the account's own to finish, so under a burst a solve takes longer rather than failing — bound the wait with `ctx`.

### Proxy

- The proxy must keep its address from one connection to the next, because you spend the clearance from a connection of your own. Use a sticky session (the provider's session id in the username) or a static proxy. A proxy that changes its address on each connection is refused and the price is returned.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `cloudflare`.
- `UserAgent` is optional. Set it to your client's user agent to get a clearance for it (the exact user agent of a Chrome build on macOS that the API runs; anything else is refused), or leave it empty and use `res.UserAgent`.

### Billing and errors

The price is charged when the job is sent and returned if it fails or is declined.

| Check | Meaning |
|---|---|
| `cloudflare.IsDeclined(err)` | The site turned this attempt down (a few in a hundred). Send another. |
| `IsRotatingProxy` | The proxy changes its address on each connection. |
| `IsNoChallenge` | The page serves no challenge. |
| `IsInsufficientBalance` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | Kept for compatibility: jobs are no longer refused for concurrency (they queue), so a solve does not meet this. |
| `IsBadRequest` | The input was refused. |

## reCAPTCHA

A reCAPTCHA v3 token is a job that runs on our side, through your proxy. You send the page, the site key and the proxy; we run the reCAPTCHA client of the site, so the token is for the address that proxy exits from.

```go
rc, _ := recaptcha.New(recaptcha.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})

// A page that loads the classic script (api.js).
res, err := rc.SolveV3(ctx, &recaptcha.Input{
	URL:     "https://www.example.com/login", // the page that asks for the token (approved for your key)
	SiteKey: "6Lc…",                          // the site's reCAPTCHA key
	Action:  "login",                         // what the page passes to execute; empty is "submit"
	Proxy:   "http://user:pass@host:port",    // any form a provider prints; a public address
})

// A page that loads reCAPTCHA Enterprise (enterprise.js): the same input.
res, err = rc.SolveEnterprise(ctx, &recaptcha.Input{URL: "https://www.example.com/login", SiteKey: "6Lc…", Proxy: proxy})
```

| Result | Use |
|---|---|
| `res.Token` | The token: the `g-recaptcha-response` value, or what the page's `execute` call would have returned. |
| `res.ExpiresAt` | When Google stops accepting it. Send the token before. |
| `res.Headers()` | `user-agent`, `accept-language` and the client hints of the browser the token was made as. Send them in the request that carries the token. |

A solve takes a few seconds. `ctx` bounds the wait, not the job. `SubmitV3`, `SubmitEnterprise`, `Job` and `Wait` do the same in steps. `Timeout` is the job's wall: from 10 seconds to the most the API allows (60 on the hosted API); empty is 30.

- The proxy must have a public address. Send the request that carries the token from the same address.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `recaptcha`.

### Billing and errors

The price is charged when the job is sent and returned if it fails. A job that ends without a token is a `*recaptcha.JobError` with the API's text; a refusal is a `*recaptcha.APIError` with `StatusCode` and `Message`.

| Check | Meaning |
|---|---|
| `recaptcha.IsInsufficientBalance(err)` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | Kept for compatibility: jobs are no longer refused for concurrency (they queue), so a solve does not meet this. |
| `IsBadRequest` | The input was refused: the proxy, the site key, a field. |
| `IsDeclined` | The API turned the attempt down and did not charge it. Send another. |

## Kasada

You fetch the block or `/fp` page and its `ips.js`; we run that script as a collected browser and return the `/tl` artifact for your client to post from the IP you name.

```go
ks, _ := kasada.New(kasada.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})
res, err := ks.GeneratePayload(ctx, &kasada.PayloadInput{
    Script: ips, HTML: fpPage, PageURL: pageURL,
    UserAgent: userAgent, IP: exitIP, AcceptLanguage: "en-US,en;q=0.9",
})
// POST res.Payload to res.TlURL with res.Headers and res.UserAgent, from exitIP.

version, err := ks.Version(ctx, &kasada.VersionInput{Script: pjs, PageURL: pageURL})
// version.Version is the x-kpsdk-v value for /fp.
```

`Timezone` is the zone of the address you post from: `America/New_York`, `America/Chicago`, `America/Denver`, `America/Los_Angeles` or `America/Phoenix`, the ones a payload runs in. Left out, the client looks `IP` up (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address) and sends the zone when it is one of these; otherwise the API picks one. `Config.NoExitZone` turns the lookup off.

## Akamai

You fetch the page and its Akamai scripts; we run them as a collected browser and return what your client posts, from the IP you name.

```go
ak, _ := akamai.New(akamai.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})

script, ok := akamai.ParseSensorScript(html, pageURL) // then fetch script.URL
in := &akamai.SensorInput{
    Script: body, PageURL: pageURL, ScriptURL: script.URL,
    UserAgent: userAgent, IP: exitIP, AcceptLanguage: "en-US,en;q=0.9",
    Abck: abck, Bmsz: bmsz, // the _abck and bm_sz cookies your jar holds now
}
res, err := ak.GenerateSensor(ctx, in)
// POST {"sensor_data": res.Payload} to script.URL as text/plain;charset=UTF-8, with res.UserAgent and res.Headers.

// While _abck does not contain ~0~, send the next one (three are enough):
in.Context, in.Session = res.Context, res.Session
in.Abck = newAbck
res, err = ak.GenerateSensor(ctx, in)
```

| Call | Makes | Send it |
|---|---|---|
| `GenerateSensor` | `sensor_data` for `_abck` | `{"sensor_data": payload}` to the script URL, `text/plain;charset=UTF-8` |
| `GenerateSBSD` | the SBSD body | `{"body": payload}` to the script URL without its query (keep `?t=`), `application/json` |
| `GenerateTelemetry` | an `Akamai-BM-Telemetry` value (version 3 scripts) | as that header of the protected request, a new one each time |
| `TelemetryParams` | the script's `get_params` path (free) | GET it, and pass the `j` of the answer to `GenerateTelemetry` |
| `GeneratePixel` | the pixel's form body | to `res.PostURL`, `application/x-www-form-urlencoded` |

- **Chains.** The first call of a page load sends `Script` (or `ScriptHash`, from `akamai.ScriptHash`, once the API has seen that body). Each later call sends the last result's `Context`. A new page load, and every SBSD block page, starts a new chain: leave `Context` empty.
- **Keep `Script` set.** When the API no longer holds a script it answers `422 script_required`, which is free, and the client sends the call again with `Script` (beside `Context` when there is one). Without it you get `akamai.IsScriptRequired(err)`.
- **Session.** Send a result's `Session` in the next call, also when it starts another chain (sensor, then SBSD): it keeps the same browser.
- **SBSD.** `ParseSBSDScript` gives the `UUID` and the script URL. `O` is the `sbsd_o` cookie, else `bm_so`. A page load posts twice.
- **Pixel.** `ParsePixel` gives `HTMLVar` and the script URL.
- **Zone.** `Timezone` is the IANA zone of the address you post from, which has to match it. Left out, the client looks `IP` up itself (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address), and the API places the address when it cannot. `Config.NoExitZone` turns the lookup off.
- `UserAgent` is Chrome 157 or 158 on macOS (156 is deprecated: still served). Left empty, the service picks one and `res.UserAgent` says which; use it for every request of the session.
- The page (`PageURL`) must be on a site approved for your key. `PageHTML` is optional: the script then reads the page it thinks it is on.

### SEC-CPT

A `428` challenge is a proof of work, computed in the SDK: no API call, no API key, no charge.

```go
ch, err := akamai.ParseSecChallenge(body) // the 428 body: JSON, or the HTML iframe form
step, err := ch.Solve(ctx, secCpt)        // secCpt: the sec_cpt cookie of that reply
// 1. wait step.WaitSeconds
// 2. POST step.Payload to step.PostPath as text/plain;charset=UTF-8 (behavioral has none)
next, ok := ch.NextRound(reply) // the POST's reply: a new token is another round, so Solve next and post it without waiting
// 3. when step.Sensors, post sensors for the script of the page at step.BrandingPath (a new chain, at most three)
// 4. GET step.VerifyPath (a new token in this reply is another round too)
// You are through when sec_cpt contains ~3~.
```

A challenge that asks for more than 32 answers, or more than 3,000,000 as difficulty × answers, is refused.

### Billing and errors

Sensor, SBSD, telemetry and pixel calls are charged, and the price is returned when a call fails. `TelemetryParams` is free. A non-200 reply is an `*akamai.APIError` with `StatusCode` and `Message`.

| Check | Meaning |
|---|---|
| `akamai.IsScriptRequired(err)` | The API does not hold the script you named (`422`). Free. Send `Script`. |
| `IsInsufficientBalance` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | `429`: wait, then try again. |
| `IsBadRequest` | The input was refused: a field, the user agent. |
| `IsNotAvailable` | Akamai is not available on the API you call. |

## Amazon

Your client makes every request to Amazon and reads its pages; we compute what a sign-in needs from us: the answers to Amazon's two browser checks (RXC, and AWS WAF's challenge) and the form's `metadata1`. Your password, 2FA key and email are never sent to us. [What you read from the page](https://antibot.johnavenue.com/#/docs/amazon?section=what-you-read-from-the-page).

```go
am, _ := amazon.New(amazon.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})

// A first request is answered 202 (x-amzn-waf-action: challenge). From that page take window.gokuProps and the address of
// challenge.js, then GET challenge.js and the challenge's inputs.
waf, err := am.WAF(ctx, amazon.WAFInput{
	UserAgent: userAgent, Timezone: "America/Los_Angeles", // the zone of your proxy (or IP, its address)
	PageURL: "https://www.amazon.com/",
	Goku:    amazon.Goku{Key: gokuKey, IV: gokuIV, Context: gokuContext},
	Script:  challengeJS,
	Inputs:  inputs, // the reply of inputs, as it came
})
// Wait waf.WaitMs, then POST waf.Body with waf.ContentType to <directory of challenge.js>/<waf.Path>?region=<inputs.challenge.region>.
// The reply's token is the cookie aws-waf-token: set it and load the page again. A reply with inputs instead is another round.

// The sign-in URL sends a new browser to a check of Amazon's own (/nojavascript). From that page take its rx.ex64 calls.
rx, err := am.RXC(ctx, amazon.RXCInput{Session: waf.Session, UserAgent: userAgent, PageURL: checkURL, Script: rxCalls})
// Wait rx.WaitMs after you loaded that page, then GET rx.URL with it as the Referer.
// Pages that run the check themselves (home, /ap/signin, /ax/claim) take Key and Timezone too, and get rx.Value: their cookie rxc.
// A page that loads LatencyInteractiveAsset keeps a second cookie, cmc. Ask for it in the same call:
rx, err = am.RXC(ctx, amazon.RXCInput{
	Session: waf.Session, UserAgent: userAgent, Timezone: "America/Los_Angeles", PageURL: pageURL, Script: rxCalls,
	Key: rxKey, // rx.h(userAgent + window.rx.sid)
	CMC: &amazon.CMC{
		Key:       cmcKey,   // rx.h("<NONE>" + window.ue.sid), 8 hex digits
		RequestID: ueID,     // the page's ue_id; stays with you
		PageType:  ueType,   // the page's ue_pty
		Previous:  cmc,      // the cmc you hold; stays with you
	},
})
// Set rxc to rx.Value (unless rx.NoValue) and cmc to rx.CMC, then send your next request rx.WaitMs after you loaded the page.

// On the sign-in page, every post of the form takes a new metadata1.
res, err := am.Metadata(ctx, amazon.MetadataInput{
	Session: waf.Session, UserAgent: userAgent, Timezone: "America/Los_Angeles",
	PageURL: signInURL, Referrer: "https://www.amazon.com/",
	Script:  fwcim,   // the page's FWCIMAssets script
	Scripts: scripts, // amazon.Scripts: what the page loads
	Fields: []amazon.Field{ // the form's inputs: how many characters were typed, never what
		{ID: "ap_email_login", Length: 15, Checksum: "377172C9"},
		{ID: "auth-credential-autofill-hint"},
	},
	LoadedAt: loadedAt,
})
// Post the form with metadata1 = res.Metadata1, res.WaitMs after loadedAt.
```

- **Session.** The same `Session` is the same machine. Keep one per account and send the result's `Session` in the next call.
- **Keep `Script` set.** It is sent once, then only its hash (`amazon.ScriptHash`). When the API no longer holds it, it answers `422 script_required`, which is free, and the client sends the call again with it.
- **Client hints.** `Headers` of a result are those of its machine: send Amazon the ones its `accept-ch` asked for.
- **`cmc`.** What Amazon's latency script keeps of the mouse, clicks and scrolling on a page. The API draws a visit and answers the value a browser would send on leaving the page; your client puts the page's request id in, which is never sent, and neither is the cookie you hold. `OpenMs` says when you will send your next request (without it the wait is 3 to 5 seconds); a page left in under about 3 keeps the cookie you had. Amazon's order list sets no `rxc` (`NoValue`) and does write `cmc`. Set it with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.

### Billing and errors

The price is charged when the request is sent and returned if it fails. A non-200 reply is an `*amazon.APIError` with `StatusCode` and `Message`.

| Check | Meaning |
|---|---|
| `amazon.IsScriptRequired(err)` | The API does not hold the script you named (`422`). Free. Send `Script`. |
| `IsScriptUnsupported` | Amazon changed a script and the API cannot read it (`422`). Free. Do not send it again. |
| `IsChallengeUnsupported` | Amazon asked for a kind of challenge the API does not answer (`422`). Free. |
| `IsInsufficientBalance` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | `429`: wait, then try again. |
| `IsBadRequest` | The input was refused: a field, the user agent. |
| `IsNotAvailable` | Amazon is not available on the API you call. |

## ThreatMetrix

A profiled ThreatMetrix session is a job that runs on our side, through your proxy. Send your own request to the site from the same address, with what the job returns.

```go
tmx, _ := threatmetrix.New(threatmetrix.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})
res, err := tmx.SolveSession(ctx, &threatmetrix.SessionInput{
    PageURL: "https://www.example.com/login", // the guarded page (approved for your key)
    Proxy:   "http://user:pass@host:port",    // a public address that stays the same
})
// res.SessionID, res.Cookies["www.example.com"], res.UserAgent
```

| Result | Use |
|---|---|
| `SessionID`, `OrgID`, `Host` | The session, as the site knows it. |
| `Cookies` | The page's and the ThreatMetrix host's cookies, by host then name. |
| `UserAgent` | The browser the session was made as. Send your requests with it. |
| `Storage` | Pass it as `LocalStorage` in this device's next session. |
| `Stats` | How many requests were sent and accepted. |

`SessionID`, `OrgID` and `Host` in the input profile a session you already hold; the page is then not loaded. Optional: `Cookies`, `Version`, `UserAgent`, `Session`, `DwellMs`, `LocalStorage`, `Timeout` (10 to 90 seconds; default 60). `SubmitSession`, `Job` and `Wait` do the same in steps.

A client that sends the profiling requests itself uses `Tags` (the profiler script's URL, free) and `Profile`: each round answers with the `Requests` to send, in order; send the bodies of those marked `Await` back in the next round's `Answers`, with the last `Context`, until `Done`.

### Billing and errors

The price of a job is charged when it is sent and returned if it fails.

| Check | Meaning |
|---|---|
| `IsDeclined` | No ThreatMetrix was found on the page. Not charged. Pass `OrgID`, `SessionID` and `Host` if the page loads it another way. |
| `IsScriptRequired` | The API does not hold the script a round named; keep `Script` set and the client sends it. Free. |
| `IsInsufficientBalance` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | `429`: wait, then try again. |
| `IsBadRequest` | The input was refused: the proxy, a field. |
| `IsNotAvailable` | ThreatMetrix is not available on the API you call. |

## PerimeterX

PerimeterX (HUMAN) works in rounds, and your client does every request: through its own proxy, from its own address, with its own cookie jar. `Sensor` earns a session's cookies from the site's PerimeterX script (`init.js`); `Captcha` answers a block's captcha. Each call answers with the `Requests` to send next: send them in order, put the response bodies of those marked `Await` in the next call's `Answers` together with the last `Context`, and call again until `Done`.

```go
px, _ := perimeterx.New(perimeterx.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})
in := &perimeterx.RoundInput{
    Script:         script,                                     // init.js, as the site served it
    PageURL:        "https://www.example.com/",
    ScriptURL:      "https://www.example.com/px/APPID/init.js", // where Script was fetched from
    IP:             "203.0.113.9",                              // the address your client sends from
    AcceptLanguage: "en-US,en;q=0.9",
    Session:        "my-session",                               // keeps one device
}
for {
    round, err := px.Sensor(ctx, in)
    if err != nil {
        return err
    }
    in.Context, in.Answers = round.Context, nil
    for _, req := range round.Requests {
        status, body := send(req) // your client: Method, URL, Headers, Body, ContentType, as round.UserAgent
        if req.Await {
            in.Answers = append(in.Answers, perimeterx.Answer{N: &req.N, Status: status, Body: body})
        }
    }
    if round.Done {
        break
    }
}
// round.Cookies: what the script set (such as _px3); put them in your jar
```

`Captcha` is the same for a block: `PageURL` is the blocked page, `ScriptURL` the block's own captcha script URL with its query, and `Script` that script's body. An answer names a request by `N`, or a script the page loads by `URL`.

| Result | Use |
|---|---|
| `Requests` | What to send, in order, each `AtMs` milliseconds from the round's start. Those marked `Await`: send their response back in the next round's `Answers`. |
| `Context` | The chain's state: send it in the next round. Keep `Script` set on every round: it is sent only when the API asks for it. |
| `Done` | The chain is complete. |
| `Cookies` | What the script set that it can read, by name. |
| `Storage` | Pass it as `LocalStorage` in this device's next chain. |
| `UserAgent`, `Headers` | The browser the rounds are made as (Chrome 156 to 158 on macOS) and its client hints: send every request with them. |
| `Session` | Pass it back to keep one device across calls. |

Optional: `UserAgent`, `AppID`, `UUID`, `VID` (read from `ScriptURL` when empty), `PageHTML`, `Session`, `DwellMs`, `Cookies`, `LocalStorage`.

### Errors

| Check | Meaning |
|---|---|
| `IsScriptRequired` | The API does not hold the script a round named; keep `Script` set and the client sends it. Free. |
| `IsInsufficientBalance` | The balance is below the price. |
| `IsSiteNotApproved` | The site is not approved for your key. |
| `IsRateLimited` | `429`: wait, then try again. |
| `IsBadRequest` | The input was refused: a field, the script. |
| `IsNotAvailable` | PerimeterX is not available on the API you call. |

## Account

Each paid call takes its price from your balance when it starts, and gets a `402` when the balance is less. `Balance` reads it first. It is free.

```go
acct, _ := account.New(account.Config{APIKey: os.Getenv("JOHNANTIBOT_API_KEY")})
balance, err := acct.Balance(ctx)
// balance.Micros is in millionths of a dollar, the unit of a price in the catalog: 2000 is $0.002. balance.Dollars() is for display.
```

A key that is not metered (one of the service's own) has no account: `balance.Metered` is `false` and `Micros` is zero. A missing, unknown or revoked key, or the key of a disabled account, is `account.IsBadKey(err)`. Software under an organization reads the balance of each user's own key.

## Examples

`examples` is its own module. Set `JOHNANTIBOT_API_KEY`, then:

```bash
cd examples
export CF_PROXY=http://user:pass@host:port   # a sticky session or a static proxy

go run ./cloudflare_challenge -url https://www.example.com/
go run ./cloudflare_turnstile -url https://www.example.com/login -sitekey 0x4AAAAAAA…
go run ./recaptcha_v3 -url https://www.example.com/login -sitekey 6Lc… -proxy http://user:pass@host:port
go run ./account_balance
go run ./datadome_interstitial -transport httpcloak -proxy http://user:pass@host:port
```

| Program | Does |
|---|---|
| `cloudflare_challenge` | Loads a page (403), clears it through the proxy, loads it again with the clearance and the user agent of the result. |
| `cloudflare_turnstile` | Solves a widget and prints the token. |
| `recaptcha_v3` | Makes a reCAPTCHA v3 token (`-enterprise` for Enterprise pages) and prints it with the headers of the browser it was made as. |
| `kasada_payload` | Makes a Kasada payload from a saved ips.js and page, and prints the `/tl` URL and headers to post it with. |
| `account_balance` | Prints the balance of your key's account in dollars. |
| `datadome_tags` | Loads a page and posts the `ch` and `le` tags. |
| `datadome_interstitial` | Solves the interstitial and reloads the page. |
| `datadome_slider` | Solves an interstitial or slider until the page loads. |
