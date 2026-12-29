# John Antibot Rust SDK

Rust client for the [John Antibot](https://antibot.johnavenue.com) DataDome, Cloudflare, reCAPTCHA, Kasada, Akamai, Amazon, ThreatMetrix and PerimeterX APIs and your account's balance.

```toml
[dependencies]
john-antibot = { git = "https://github.com/John-Antibot/sdk", tag = "v0.17.0" }
tokio = { version = "1", features = ["macros", "rt-multi-thread"] }
```

Async on tokio, TLS by rustls. Rust 1.88 or later.

| Module | |
|---|---|
| `datadome` | Tags, interstitial and slider payloads. |
| `cloudflare` | Cloudflare challenge, Turnstile and JSD solves, as jobs through your proxy. |
| `recaptcha` | reCAPTCHA v3 tokens, classic and Enterprise, as jobs through your proxy. |
| `kasada` | Kasada `/tl` payloads from an ips.js your client fetched, and its `x-kpsdk-v` value from p.js. |
| `akamai` | Akamai sensor, SBSD, telemetry and pixel payloads from the scripts your client fetched; SEC-CPT computed locally. |
| `amazon` | Amazon's sign-in: the answers to its browser checks (RXC, AWS WAF) and `metadata1`. |
| `threatmetrix` | ThreatMetrix sessions, as jobs through your proxy, or in rounds your client sends itself. |
| `perimeterx` | PerimeterX sensor and captcha requests, in rounds your client sends itself. |
| `account` | The balance of your key's account. |

Each module has a `Client`: `Client::new(&key)`, or `Client::builder(&key)` with `.org_key(..)`, `.endpoint(..)` (the API root, default `https://antibot.johnavenue.com`), `.timeout(..)` (one HTTP call) and `.http_client(reqwest::Client)`, then `.build()?`. A client is cheap to clone and `Send + Sync`. Inputs are structs: set what you need and end with `..Default::default()`.

Software you distribute under an organization also sets `.org_key(..)` (sent as `x-org-key`) next to each user's own key.

## DataDome

```rust
use john_antibot::datadome;

let key = std::env::var("JOHNANTIBOT_API_KEY")?;
let client = datadome::Client::new(&key);
let mut session = client.session(datadome::SessionOptions {
    referer: Some("https://www.example.com/".into()),
    ..Default::default()
});

// Tags: ch, then le.
let tags = session
    .generate_tags(datadome::TagsInput {
        event: datadome::Event::Ch,
        cookie: cid,
        site_key: ddk,
        loaded_font_families: vec!["Inter".into()], // the @font-face families the page loaded (document.fonts)
        ..Default::default()
    })
    .await?;

// Interstitial: the page, the URL you loaded, the script it loads (only its SHA-256 is sent).
let inter = session
    .generate_interstitial(datadome::InterstitialInput { html, device_link, script, ..Default::default() })
    .await?;

// Slider: same inputs.
let slider = session
    .generate_slider(datadome::SliderInput { html, captcha_url, script, ..Default::default() })
    .await?;
```

| Result | Use |
|---|---|
| `tags.payload` | Form body for the site's `/js/`. |
| `inter.form_body` | Form body for `https://geo.captcha-delivery.com/interstitial/`. |
| `slider.check_url` | GET it. |

Use one `Session` per proxy and cookie jar, and send `session.user_agent()` on every request.

**The session has to report the zone of its exit.** The browser a payload describes sits where its exit address is, and a session that is told nothing reports a US zone: a fair story for a US exit and an impossible one for any other (the interstitial answers `t=bv`). Call `session.resolve_exit(get, key).await` once per exit: `get(url, timeout)` makes one cookie-free GET through your own exit (your proxy) and returns `Result<GetReply, _>` (status and body), and the SDK asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io; HTTPS, 3 s each) which zone the exit is in. One request answers the address and the zone. The session then sends `timezone` and `ip` with every call. The zone the session reports, in this order: your `timezone` (used as is, nothing is looked up), the zone found for the exit (once per exit; set `ip` to ask about that address instead; answers are kept per address for the whole process, see below), none: an exit that could not be placed goes out with its address (the service places it) and never with the zone of an exit the session left, and with no usable address the service takes its default US zone. When the exit changes, `set_ip`, call `exit_changed()` or pass another `key`; the next `resolve_exit` looks it up. Leave `resolve_exit` out to opt out of the extra requests and set `timezone` or `ip` yourself. `lookup_exit(get, ip)` is the lookup alone. A zone is checked for its shape only (the crate ships no tz database).

**The zone of an address is looked up once per process.** The answer is kept per exit *address*, not per proxy, transport or session (a rotating gateway is a different address each session, and one address reached through two proxies is one address), for 24 hours; "no service could place it" is kept for 5 minutes. At most 4096 addresses are held (two generations of 2048, a few hundred KB in all: what is in use stays, what is not falls out), so memory does not grow with the number of sessions, clients or tasks, and sessions that ask about one address at the same time share one request. A lookup that ends because the future was dropped (a timeout, a cancelled task) or panicked is never kept (it says nothing about the address), and `exit_changed()` only makes that session forget its own exit: it does not clear this memory. With `ip` set the memory is read before any request; without it the address is unknown until the exit says it, so that one request cannot be skipped: its answer is kept for the address it names, and a later session that sets `ip` to that address asks nothing.

| Field | |
|---|---|
| `SessionOptions` | `session`, `device`, `user_agent`, `referer`, `timezone`, `timezone_offset`, `ip` |
| `TagsInput` | `event`, `cookie`, `site_key`, `version`, `script`, `referer`, `loaded_font_families`, `tags_script_url` |
| `InterstitialInput` | `html`, `device_link`, `referer`, `fetched_at`, `script` |
| `SliderInput` | `html`, `captcha_url`, `parent_url`, `fetched_at`, `script` |

Helpers: `challenge_link(body, page_url, cookie)` (the challenge a 403 points to), `challenge_script_url(html)` (the script to load, `None` when inline), `parse_dd`, `build_interstitial_url`, `build_captcha_url`, `validate_geo(body)` (the geo reply: `cleared()`, `cookie`, `hard_block`), `inter.form_body_for(page_url)`, `script_hash`, `LATEST_USER_AGENT`, `OLDEST_CHROME_MAJOR`, `is_deprecated_chrome` (Chrome 156 and older are deprecated), `chrome_user_agent`, `sec_ch_ua`, `sec_ch_ua_platform`, `GEO_ORIGIN`.

The price is charged when the request is sent and returned if it fails.

| Check | Meaning |
|---|---|
| `err.is_hardblock()` | The site blocked the session outright: no slider to solve (`422`, `"hardblock": true`). Change the proxy and the session. Free. |
| `err.is_puzzle_unsupported()` | A puzzle captcha, not a slider. Free. |
| `err.is_rate_limited()` | `429`: wait, then try again. |

## Cloudflare

A Cloudflare solve is a job that runs on our side, through your proxy. The clearance is for the address that proxy exits from.

```rust
use john_antibot::cloudflare;

let cf = cloudflare::Client::new(&key);

// A challenge page: the cf_clearance cookie.
let res = cf
    .solve_challenge(cloudflare::ChallengeInput {
        url: "https://www.example.com/".into(),
        proxy: "http://user:pass@host:port".into(), // any form a provider prints; a public address
        timezone: Some("America/New_York".into()), // the zone of the proxy's location
        ..Default::default()
    })
    .await?;

// A Turnstile widget: the token.
let res = cf
    .solve_turnstile(cloudflare::TurnstileInput {
        page_url: "https://www.example.com/login".into(),
        site_key: "0x4AAAAAAA...".into(),
        proxy: proxy.clone(),
        ..Default::default()
    })
    .await?;

// JSD: the cf_clearance a page's JavaScript detections grant.
let res = cf.solve_jsd(cloudflare::JsdInput { url: "https://www.example.com/".into(), proxy, ..Default::default() }).await?;
```

| Result | Use |
|---|---|
| `res.clearance()` | The `cf_clearance` value (`Option<&str>`). |
| `res.cookies` | The cookies a browser on the page would send now (`name`, `value`, `domain`, `path`). |
| `res.token()` | The Turnstile token, for the form field `cf-turnstile-response`. |
| `res.user_agent` | Send it in each request to the site, from the same proxy. |
| `res.exit_ip` | The address the site saw. |
| `res.session` | Send it as `session` in the next solve for the same site session. |

| Field | |
|---|---|
| `ChallengeInput`, `JsdInput` | `url`, `proxy`, `user_agent`, `timezone`, `session`, `timeout` |
| `TurnstileInput` | `page_url`, `site_key`, `proxy`, `action`, `c_data`, `chl_page_data`, `user_agent`, `timezone`, `session`, `timeout` |

A solve takes about 7 seconds. Wrap it in `tokio::time::timeout` to bound the wait; dropping the future ends the wait, not the job. `submit_challenge`, `submit_turnstile`, `submit_jsd`, `job(id, wait)` and `wait(&job)` do the same in steps:

```rust
let job = cf.submit_challenge(input).await?;           // job.id, job.state: queued
let job = cf.job(&job.id, Duration::from_secs(25)).await?; // returns when the job ends, or after up to 25 s
let res = cf.wait(&job).await?;
```

- The proxy must keep its address from one connection to the next. Use a sticky session (the provider's session id in the username) or a static proxy. A proxy that changes its address on each connection is refused and the price is returned.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `cloudflare`.
- `user_agent` is optional. Set it to your client's user agent to get a clearance for it (the exact user agent of a Chrome build on macOS that the API runs; anything else is refused), or leave it out and use `res.user_agent`.

The price is charged when the job is sent and returned if it fails or is declined.

| Check | Meaning |
|---|---|
| `err.is_declined()` | The site turned this attempt down (a few in a hundred). Send another. |
| `err.is_rotating_proxy()` | The proxy changes its address on each connection. |
| `err.is_no_challenge()` | The page serves no challenge. |
| `err.is_insufficient_balance()` | `402`: the balance is below the price. |
| `err.is_site_not_approved()` | `403`: the site is not approved for your key. |
| `err.is_rate_limited()` | `429`: wait, then try again. |
| `err.is_bad_request()` | `400`: the input was refused. |

## reCAPTCHA

A reCAPTCHA v3 token is a job that runs on our side, through your proxy. The token is for the address that proxy exits from.

```rust
use john_antibot::recaptcha;

let rc = recaptcha::Client::new(&key);
let input = recaptcha::Input {
    url: "https://www.example.com/login".into(), // the page that asks for the token (approved for your key)
    site_key: "6Lc...".into(),                    // the site's reCAPTCHA key
    action: Some("login".into()),                 // what the page passes to execute; absent is "submit"
    proxy: "http://user:pass@host:port".into(),   // any form a provider prints; a public address
    ..Default::default()
};

// A page that loads the classic script (api.js).
let res = rc.solve_v3(input.clone()).await?;

// A page that loads reCAPTCHA Enterprise (enterprise.js): the same input.
let res = rc.solve_v3_enterprise(input).await?;
```

| Result | Use |
|---|---|
| `res.token` | The `g-recaptcha-response` value, or what the page's `execute` call would have returned. |
| `res.expires_at` | When Google stops accepting it (RFC 3339). Send the token before. |
| `res.headers()` | `user-agent`, `accept-language` and the client hints of the browser the token was made as (a `reqwest::header::HeaderMap`). Send them in the request that carries the token. |

`Input` fields: `url`, `site_key`, `action`, `proxy`, `timeout` (the job's wall: from 10 seconds to 60; absent is 30). `submit_v3`, `submit_v3_enterprise`, `job(id, wait)` and `wait(&job)` do the same in steps. Send the request that carries the token from the proxy's address. If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `recaptcha`.

The price is charged when the job is sent and returned if it fails.

| Check | Meaning |
|---|---|
| `err.is_insufficient_balance()` | The balance is below the price. |
| `err.is_site_not_approved()` | The site is not approved for your key. |
| `err.is_rate_limited()` | `429`: wait, then try again. |
| `err.is_bad_request()` | The input was refused: the proxy, the site key, a field. |
| `err.is_declined()` | The attempt was turned down and not charged. Send another. |

## Kasada

Your client fetches the block or `/fp` page and its `ips.js`; we run that script and return the artifact for your client to post to `/tl` from the IP you name.

```rust
use john_antibot::kasada;

let ks = kasada::Client::new(&key);
let res = ks.generate_payload(kasada::PayloadInput {
    script: ips, page_url: page_url, user_agent: user_agent,
    ip: exit_ip, accept_language: "en-US,en;q=0.9".into(),
    ..Default::default()
}).await?;
// POST res.payload (bytes) to res.tl_url with res.headers and res.user_agent, from exit_ip.

let version = ks.version(kasada::VersionInput { script: pjs, page_url, ..Default::default() }).await?;
// version.version is the x-kpsdk-v value for /fp.
```

`timezone` is the zone of the address you post from: `America/New_York`, `America/Chicago`, `America/Denver`, `America/Los_Angeles` or `America/Phoenix`, the ones a payload runs in. Left out, the client looks `ip` up (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address) and sends the zone when it is one of these; otherwise the API picks one. `kasada::Client::builder(&key).no_exit_zone()` turns the lookup off.

## Akamai

Your client fetches the page and its Akamai scripts; we run them and return what your client posts, from the IP you name.

```rust
use john_antibot::akamai;

let ak = akamai::Client::new(&key);
let found = akamai::parse_sensor_script(&html, &page_url).ok_or("no sensor script")?; // then fetch found.url
let mut input = akamai::SensorInput {
    script: body,
    page_url,
    script_url: found.url,
    user_agent: Some(user_agent),
    ip: exit_ip,
    accept_language: "en-US,en;q=0.9".into(),
    abck, // the _abck and bm_sz cookies your jar holds now
    bmsz,
    ..Default::default()
};
let res = ak.generate_sensor(input.clone()).await?;
// POST {"sensor_data": res.payload} to the script URL as text/plain;charset=UTF-8, with res.user_agent and res.headers.

// While _abck does not contain ~0~, send the next one (three are enough):
input.context = Some(res.context);
input.session = Some(res.session);
input.abck = new_abck;
let res = ak.generate_sensor(input).await?;
```

| Method | Input | Send its `payload` |
|---|---|---|
| `generate_sensor` | `SensorInput` | `{"sensor_data": payload}` to the script URL, `text/plain;charset=UTF-8` |
| `generate_sbsd` | `SbsdInput` (`uuid`: the `v` parameter; `o`: `sbsd_o`, else `bm_so`) | `{"body": payload}` to the script URL without its query (keep `?t=`), `application/json` |
| `generate_telemetry` | `TelemetryInput` | as `Akamai-BM-Telemetry` of the protected request (version 3 scripts) |
| `telemetry_params` | `TelemetryParamsInput` | GET the path it returns (free), and pass the `j` of the answer on |
| `generate_pixel` | `PixelInput` (no chain) | to `post_url`, `application/x-www-form-urlencoded` |

- The first call of a page load sends `script` (or `script_hash: Some(akamai::script_hash(&body))`, once the API has seen that body). Each later call sends the last result's `context`. A new page load, and every SBSD block page, starts a new chain.
- Keep `script` set on later calls. When the API answers `422 script_required` (free) the client sends the call again with it; without it you get `err.is_script_required()`.
- Send a result's `session` in the next call, also when it starts another chain.
- **Zone.** `timezone` is the IANA zone of the address you post from, which has to match it. Left out, the client looks `ip` up itself (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address), and the API places the address when it cannot. `akamai::Client::builder(&key).no_exit_zone()` turns the lookup off.
- `user_agent` is Chrome 157 or 158 on macOS. `None`: the result's `user_agent` says which was picked.

Page parsing: `parse_sensor_script`, `parse_sbsd_script`, `parse_pixel` (each `(html, page_url)`) and `parse_pixel_script_var(script)`, all `Option`.

### SEC-CPT

A `428` challenge is a proof of work, computed in the SDK: no API call, no API key, no charge.

```rust
let challenge = akamai::parse_sec_challenge(&body)?; // the 428 body: JSON, or the HTML iframe form
let step = challenge.solve(&sec_cpt)?;               // the sec_cpt cookie of that reply
// 1. wait step.wait_seconds
// 2. POST step.payload to step.post_path as text/plain;charset=UTF-8 (behavioral has none)
let next = challenge.next_round(&reply); // the POST's reply: a new token is another round, so solve it and post without waiting
// 3. when step.sensors, post sensors for the script of the page at step.branding_path (a new chain, at most three)
// 4. GET step.verify_path (a new token in this reply is another round too)
// You are through when sec_cpt contains ~3~.
```

`solve` is CPU work: in async code run it with `tokio::task::spawn_blocking`. A challenge that asks for more than 32 answers, or more than 3,000,000 as difficulty × answers, is refused.

## Amazon

Your client makes every request to Amazon and reads its pages; we compute what a sign-in needs from us: the answers to Amazon's two browser checks (RXC, and AWS WAF's challenge) and the form's `metadata1`. Your password, 2FA key and email are never sent to us. [What you read from the page](https://antibot.johnavenue.com/#/docs/amazon?section=what-you-read-from-the-page).

```rust
use john_antibot::amazon;

let am = amazon::Client::new(&key);
// A 202 page (x-amzn-waf-action: challenge): its window.gokuProps, its challenge.js and the reply of the challenge's inputs.
let waf = am
    .waf(amazon::WafInput {
        user_agent: Some(user_agent.clone()),
        timezone: Some(zone.clone()),
        page_url: "https://www.amazon.com/".into(),
        goku, // amazon::Goku { key, iv, context }
        script: challenge_js,
        inputs, // the reply of inputs, as it came
        ..Default::default()
    })
    .await?;
// Wait waf.wait_ms, then POST waf.body with waf.content_type to <directory of challenge.js>/<waf.path>?region=<inputs.challenge.region>.
// The reply's token is the cookie aws-waf-token. A reply with inputs instead is another round.

// The sign-in URL sends a new browser to a check of Amazon's own (/nojavascript). From that page take its rx.ex64 calls.
let rx = am
    .rxc(amazon::RxcInput {
        session: Some(waf.session.clone()),
        user_agent: Some(user_agent.clone()),
        page_url: check_url,
        script: rx_calls,
        ..Default::default()
    })
    .await?;
// Wait rx.wait_ms after you loaded that page, then GET rx.url with it as the Referer.
// Pages that run the check themselves (home, /ap/signin, /ax/claim) take key and timezone too, and get rx.value: their cookie rxc.
// A page that loads LatencyInteractiveAsset keeps a second cookie, cmc. Ask for it in the same call:
let page = am
    .rxc(amazon::RxcInput {
        session: Some(waf.session.clone()),
        user_agent: Some(user_agent.clone()),
        timezone: Some(zone.clone()),
        page_url,
        script: rx_calls,
        key: Some(rx_key), // rx.h(userAgent + window.rx.sid)
        cmc: Some(amazon::Cmc {
            key: cmc_key,       // rx.h("<NONE>" + window.ue.sid), 8 hex digits
            request_id: ue_id,  // the page's ue_id; stays with you
            page_type: ue_pty,  // the page's ue_pty
            previous: cmc,      // the cmc you hold; stays with you
            ..Default::default()
        }),
        ..Default::default()
    })
    .await?;
// Set rxc to page.value (unless page.no_value) and cmc to page.cmc, then send your next request page.wait_ms after you loaded it.

// Every post of a sign-in form takes a new metadata1.
let form = am
    .metadata(amazon::MetadataInput {
        session: Some(waf.session),
        user_agent: Some(user_agent),
        timezone: Some(zone),
        page_url: sign_in_url,
        script: fwcim, // the page's FWCIMAssets script
        scripts, // amazon::Scripts { urls, inline_hashes }: what the page loads
        fields: vec![
            amazon::Field {
                id: "ap_email_login".into(),
                length: 15,
                checksum: Some("377172C9".into()),
                ..Default::default()
            },
            amazon::Field {
                id: "auth-credential-autofill-hint".into(),
                ..Default::default()
            },
        ],
        loaded_at: Some(loaded_at), // SystemTime::now() when you got the page
        ..Default::default()
    })
    .await?;
// Post the form with metadata1 = form.metadata1, form.wait_ms after loaded_at.
```

- The same `session` is the same machine: keep one per account. `timezone` is the zone of your proxy, or give `ip`, its address.
- Keep `script` set. It is sent once, then only its hash (a clone of the client knows what was sent). When the API answers `422 script_required` (free) the client sends it again.
- A result's `headers` are the client hints of its machine: send Amazon the ones its `accept-ch` asked for.
- **`cmc`.** What Amazon's latency script keeps of the mouse, clicks and scrolling on a page. The API draws a visit and answers the value a browser would send on leaving the page; your client puts the page's request id in, which is never sent, and neither is the cookie you hold. `open_ms` says when you will send your next request (without it the wait is 3 to 5 seconds); a page left in under about 3 keeps the cookie you had. Amazon's order list sets no `rxc` (`no_value`) and does write `cmc`. Set it with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.
- `err.is_script_unsupported()`: Amazon changed a script and the API cannot read it. `err.is_challenge_unsupported()`: it asked for a kind of challenge the API does not answer. Both are `422` and free.

## ThreatMetrix

A profiled ThreatMetrix session is a job that runs on our side, through your proxy. Send your own request to the site from the same address, with what the job returns.

```rust
use john_antibot::threatmetrix;

let tmx = threatmetrix::Client::new(&key);
let res = tmx
    .solve_session(threatmetrix::SessionInput {
        page_url: "https://www.example.com/login".into(), // the guarded page (approved for your key)
        proxy: "http://user:pass@host:port".into(),       // a public address that stays the same
        ..Default::default()
    })
    .await?;
// res.session_id, res.cookies["www.example.com"], res.user_agent
```

| Result | Use |
|---|---|
| `res.session_id`, `res.org_id`, `res.host` | The session, as the site knows it. |
| `res.cookies` | The page's and the ThreatMetrix host's cookies, by host then name. |
| `res.user_agent` | The browser the session was made as. Send your requests with it. |
| `res.storage` | Pass it as `local_storage` in this device's next session. |
| `res.stats` | How many requests were sent and accepted. |

`session_id`, `org_id` and `host` in the input profile a session you already hold; the page is then not loaded. Optional: `cookies`, `version`, `user_agent`, `session`, `dwell_ms`, `local_storage`, `timeout` (the job's wall: from 10 seconds to 90; absent is 60). `submit_session`, `job(id, wait)` and `wait(&job)` do the same in steps.

A client that sends the profiling requests itself uses `tags` (the profiler script's URL, free) and `profile`: each round answers with the `requests` to send, in order; send the bodies of those with `await_body` back in the next round's `answers`, with the last `context`, until `done`.

The price of a job is charged when it is sent and returned if it fails. `err.is_declined()` means no ThreatMetrix was found on the page: it is not charged; pass `org_id`, `session_id` and `host` if the page loads it another way.

## PerimeterX

PerimeterX (HUMAN) works in rounds, and your client does every request: through its own proxy, from its own address, with its own cookie jar. `sensor` earns a session's cookies from the site's PerimeterX script (`init.js`); `captcha` answers a block's captcha. Each call answers with the `requests` to send next: send them in order, put the response bodies of those with `await_body` in the next call's `answers` together with the last `context`, and call again until `done`.

```rust
use john_antibot::perimeterx::{self, Answer};

let px = perimeterx::Client::new(&key);
let mut input = perimeterx::RoundInput {
    script,                                                         // init.js, as the site served it
    page_url: "https://www.example.com/".into(),
    script_url: "https://www.example.com/px/APPID/init.js".into(), // where the script was fetched from
    ip: "203.0.113.9".into(),                                       // the address your client sends from
    accept_language: "en-US,en;q=0.9".into(),
    session: Some("my-session".into()),                             // keeps one device
    ..Default::default()
};
loop {
    let round = px.sensor(input.clone()).await?;
    input.context = Some(round.context.clone());
    input.answers.clear();
    for req in &round.requests {
        let (status, body) = send(req).await; // your client: method, url, headers, body, content_type, as round.user_agent
        if req.await_body {
            input.answers.push(Answer { n: Some(req.n), status: Some(status), body, ..Default::default() });
        }
    }
    if round.done {
        break;
    }
}
// round.cookies: what the script set (such as _px3); put them in your jar
```

`captcha` is the same for a block: `page_url` is the blocked page, `script_url` the block's own captcha script URL with its query, and `script` that script's body. An answer names a request by `n`, or a script the page loads by `url`.

| Result | Use |
|---|---|
| `round.requests` | What to send, in order, each `at_ms` milliseconds from the round's start. Those with `await_body`: send their response back in the next round's `answers`. |
| `round.context` | The chain's state: send it in the next round. Keep `script` set on every round: it is sent only when the API asks for it. |
| `round.done` | The chain is complete. |
| `round.cookies` | What the script set that it can read, by name. |
| `round.storage` | Pass it as `local_storage` in this device's next chain. |
| `round.user_agent`, `round.headers` | The browser the rounds are made as (Chrome 156 to 158 on macOS) and its client hints: send every request with them. |
| `round.session` | Pass it back to keep one device across calls. |

Optional: `user_agent`, `app_id`, `uuid`, `vid` (read from `script_url` when absent), `page_html`, `session`, `dwell_ms`, `cookies`, `local_storage`. `err.is_script_required()` means the API does not hold the script a round named; keep `script` set and the client sends it. Free.

## Account

Each paid call takes its price from your balance when it starts, and gets a `402` when the balance is less. `balance()` reads it first. It is free.

```rust
let balance = john_antibot::account::Client::new(&key).balance().await?;
// balance.balance_micros is in millionths of a dollar (2000 is $0.002); balance.balance_usd() is for display.
```

A key that is not metered has no account: `balance.metered` is `false` and `balance_micros` is zero. A missing, unknown or revoked key, or the key of a disabled account, is `err.is_bad_key()`.

## Errors

Every call returns `john_antibot::Result<T>`; the error is `john_antibot::Error`.

| Variant | |
|---|---|
| `Error::Api { status, message, hardblock }` | A non-2xx reply: `message` is the API's text. |
| `Error::Job { id, state, message, retry }` | A job that ended `failed` or `declined`. |
| `Error::Input(String)` | The input was refused before any request was sent. |
| `Error::Transport(reqwest::Error)` | The request did not complete; `err.is_timeout()` for the per-call timeout. |
| `Error::Decode(String)` | The reply could not be read. |

## Examples

Set `JOHNANTIBOT_API_KEY`, then:

```bash
cargo run --example challenge -- https://www.example.com/ http://user:pass@host:port America/New_York
cargo run --example turnstile -- https://www.example.com/login 0x4AAAAAAA... http://user:pass@host:port
cargo run --example jsd -- https://www.example.com/ http://user:pass@host:port
cargo run --example recaptcha_v3 -- https://www.example.com/login 6Lc... http://user:pass@host:port login
cargo run --example balance
cargo run --example tags -- https://www.example.com/ <datadome cookie> <site key> Inter
cargo run --example interstitial -- page.html 'https://geo.captcha-delivery.com/interstitial/?...' script.js
cargo run --example slider -- page.html 'https://geo.captcha-delivery.com/captcha/?...' script.js
```

| Program | Does |
|---|---|
| `challenge` | Clears a challenge page and prints the clearance, the user agent, the exit address and the cookies. |
| `turnstile` | Solves a widget and prints the token. |
| `jsd` | Earns a page's JSD clearance and prints it. |
| `recaptcha_v3` | Makes a token (`--enterprise` for Enterprise pages) and prints it with the headers of the browser it was made as. |
| `balance` | Prints the balance in dollars. |
| `tags` | Prints the `ch` tags payload for a page. |
| `interstitial` | Prints the interstitial form for a page you loaded. |
| `slider` | Prints the check URL for a captcha page you loaded. |

## License

MIT
