# John Antibot Python SDK

Python client for the [John Antibot](https://antibot.johnavenue.com) DataDome, Cloudflare, reCAPTCHA, Kasada, Akamai, Amazon, ThreatMetrix and PerimeterX APIs and your account's balance.

```bash
pip install "git+https://github.com/John-Antibot/sdk.git@v0.17.0#subdirectory=python"
```

Python 3.9+. One dependency, `httpx`. Typed.

| Client | |
|---|---|
| `DataDome` | Payloads for tags, the interstitial and the slider. |
| `Cloudflare` | Challenge, JSD and Turnstile solves, as jobs on our side through your proxy. |
| `Recaptcha` | reCAPTCHA v3 tokens, classic and Enterprise, as jobs on our side through your proxy. |
| `Kasada` | Kasada `/tl` payloads from an ips.js your client fetched, and its `x-kpsdk-v` value from p.js. |
| `Akamai` | Akamai sensor, SBSD, telemetry and pixel payloads from the scripts your client fetched; SEC-CPT computed locally. |
| `Amazon` | Amazon's sign-in: the answers to its browser checks (RXC, AWS WAF) and `metadata1`. |
| `ThreatMetrix` | ThreatMetrix sessions, as jobs on our side through your proxy, or in rounds your client sends itself. |
| `PerimeterX` | PerimeterX sensor and captcha requests, in rounds your client sends itself. |
| `Account` | The balance of your key's account. |

Each client takes `api_key`, and optionally `endpoint` (default `https://antibot.johnavenue.com`), `timeout` (seconds per HTTP call) and `http_client` (your own `httpx.Client`). Each is a context manager. Software you distribute under an organization also passes `org_key` (sent as `x-org-key`) next to each user's own `api_key`.

## DataDome

```python
import os
from john_antibot import DataDome

datadome = DataDome(api_key=os.environ["JOHNANTIBOT_API_KEY"])
session = datadome.session(referer="https://www.example.com/")

# Tags: ch, then le. loaded_font_families: the @font-face families the page loaded (document.fonts).
tags = session.generate_tags(event="ch", cookie=cid, site_key=ddk, loaded_font_families=["Inter", "Inter Fallback"])

# Interstitial: the page, the URL you loaded, the script it loads (only its SHA-256 is sent).
inter = session.generate_interstitial(html=html, device_link=link, script=script)

# Slider: same inputs.
slider = session.generate_slider(html=html, captcha_url=link, script=script)
```

| Call | Takes |
|---|---|
| `datadome.session` | `referer`, `session` (to resume one), `device`, `user_agent` (default `LATEST_USER_AGENT`), `timezone`, `timezone_offset`, `ip`. All optional. |
| `generate_tags` | `event` (`"ch"` or `"le"`), `cookie` (the `datadome` cookie), `site_key` (the page's DataDome key); optional `loaded_font_families` (required by the API for most sites), `tags_script_url` (the site's tags.js when it is not `https://datadome.<site>/tags.js`), `version`, `script` (the tags.js source), `referer` (default: the session's). |
| `generate_interstitial` | `html`, `device_link`; `script` when the page loads one; optional `referer`, `fetched_at` (a `datetime`). |
| `generate_slider` | `html`, `captcha_url`; `script` when the page loads one; optional `parent_url`, `fetched_at`. |

**The session has to report the zone of its exit.** The browser a payload describes sits where its exit address is, and a session that is told nothing reports a US zone: a fair story for a US exit and an impossible one for any other (the interstitial answers `t=bv`). Call `session.resolve_exit(get, key)` once per exit: `get(url, timeout)` makes one cookie-free GET through your own exit (your proxy) and returns `(status, body)`, and the SDK asks free geolocation services (get.geojs.io, then ipwho.is, then ipinfo.io; HTTPS, 3 s each) which zone the exit is in. One request answers the address and the zone. The session then sends `timezone` and `ip` with every call; with `AsyncSession` the method is `await`ed and `get` is async. The zone the session reports, in this order: your `timezone` (used as is, nothing is looked up), the zone found for the exit (once per exit; pass `ip=` to ask about that address instead; answers are kept per address for the whole process, see below), none: an exit that could not be placed goes out with its address (the service places it) and never with the zone of an exit the session left, and with no usable address the service takes its default US zone. When the exit changes, change `session.ip`, call `session.exit_changed()` or pass another `key`; the next `resolve_exit` looks it up. Leave `resolve_exit` out to opt out of the extra requests and set `timezone` or `ip` yourself. `lookup_exit(get, ip="")` and `alookup_exit` are the lookup alone.

**The zone of an address is looked up once per process.** The answer is kept per exit *address*, not per proxy, transport or session (a rotating gateway is a different address each session, and one address reached through two proxies is one address), for 24 hours; "no service could place it" is kept for 5 minutes. At most 4096 addresses are held (two generations of 2048, a few hundred KB in all: what is in use stays, what is not falls out), so memory does not grow with the number of sessions, clients or tasks, and sessions that ask about one address at the same time share one request. A lookup that ends because the call was cancelled (an `asyncio` cancellation or deadline) or raised is never kept (it says nothing about the address), and `session.exit_changed()` only makes that session forget its own exit: it does not clear this memory. With `ip=` set the memory is read before any request; without it the address is unknown until the exit says it, so that one request cannot be skipped: its answer is kept for the address it names, and a later session that sets `ip=` to that address asks nothing.

| Result | Use |
|---|---|
| `tags.payload` | Form body for the site's `/js/`. |
| `inter.form_body` | Form body for `https://geo.captcha-delivery.com/interstitial/`. `inter.form_body_for(page_url)` sets its page. |
| `slider.check_url` | GET it. |

Each result also has `session` and `user_agent`; the session keeps both. Use one session per proxy and cookie jar, and send `session.user_agent` on every request.

| Helper (`john_antibot.datadome`) | |
|---|---|
| `challenge_link(body, page_url, cookie)` | The challenge URL in a 403 body and whether it is a slider: `(link, captcha)`, or `None`. |
| `challenge_script_url(html)` | The script a challenge page loads, `""` when inline. Load it right after the page. |
| `parse_dd(html)` | The `var dd` block of a blocked page; `.hard_blocked` is `t=bv`. |
| `build_interstitial_url(dd, referer)`, `build_captcha_url(dd, referer)` | The challenge URL of a `dd` block. |
| `is_hardblock_page(html)` | A captcha page with nothing to solve. |
| `validate_geo(body)` | The reply to the interstitial POST or the slider check: `.cleared`, `.cookie`, `.cookie_max_age`, `.view`, `.url`, `.hard_block`. |
| `LATEST_USER_AGENT`, `chrome_user_agent(major)`, `chrome_major(ua)`, `sec_ch_ua(ua)`, `sec_ch_ua_platform(ua)` | The session's browser headers. |
| `js_offset_minutes(zone)` | `timezone_offset` for an IANA zone. |
| `GEO_ORIGIN` | `https://geo.captcha-delivery.com` |

### Billing and errors

The price is charged when the request is sent and returned if it fails. A non-2xx reply is an `ApiError` with `status` and `message`.

| Check | Meaning |
|---|---|
| `is_hardblock(err)` | The site blocked the session outright: DataDome served its hardblock page, with no slider to solve (`422`, `err.hardblock`). Change the proxy and the session. Free. |
| `is_puzzle_unsupported(err)` | A puzzle captcha, not a slider. Free. |
| `is_rate_limited(err)` | `429`: wait, then try again. |

## Cloudflare

A Cloudflare solve is a job that runs on our side, through your proxy. You send the page and the proxy; the clearance is for the address that proxy exits from.

```python
from john_antibot import Cloudflare

cf = Cloudflare(api_key=os.environ["JOHNANTIBOT_API_KEY"])

# A challenge page: the cf_clearance cookie.
res = cf.solve_challenge(
    url="https://www.example.com/",
    proxy="http://user:pass@host:port",  # any form a provider prints; a public address
    timezone="America/New_York",         # the zone of the proxy's location
)

# JSD: the cf_clearance the page's JavaScript detections grant. The page must load.
res = cf.solve_jsd(url="https://www.example.com/", proxy=proxy)

# A Turnstile widget: the token.
res = cf.solve_turnstile(page_url="https://www.example.com/login", site_key="0x4AAAAAAA…", proxy=proxy)
```

| Call | Takes |
|---|---|
| `solve_challenge`, `solve_jsd` | `url`, `proxy`; optional `user_agent`, `timezone`, `session`, `timeout`, `max_wait`. |
| `solve_turnstile` | `page_url`, `site_key`, `proxy`; optional `action`, `c_data`, `chl_page_data` (the widget's `data-action`, `data-cdata`, `chlPageData`), `user_agent`, `timezone`, `session`, `timeout`, `max_wait`. |

`timeout` is the job's time in seconds (10 to 90; default 60). `max_wait` bounds the wait in seconds (default: until the job ends).

| Result | Use |
|---|---|
| `res.clearance` | The `cf_clearance` value. |
| `res.cookies` | The cookies (`name`, `value`, `domain`, `path`) a browser on the page would send now. |
| `res.token` | The Turnstile token, for the form field `cf-turnstile-response`. |
| `res.user_agent` | Send it in each request to the site, from the same proxy. |
| `res.exit_ip` | The address the site saw. |
| `res.session` | Send it as `session` in the next solve for the same site session. |
| `res.ms` | How long the solve took. |

A solve takes about 7 seconds. `submit_challenge`, `submit_jsd`, `submit_turnstile` (the same inputs, without `max_wait`), `job(id, wait=25)` and `wait(job, max_wait=...)` do the same in steps. A `Job` has `id`, `state` (`queued`, `running`, `done`, `failed`, `declined`), `terminal`, `result`, `error`, `retry`.

### Proxy

- The proxy must keep its address from one connection to the next, because you spend the clearance from a connection of your own. Use a sticky session (the provider's session id in the username) or a static proxy. A proxy that changes its address on each connection is refused and the price is returned.
- Forms: `http://user:pass@host:port`, `https://…`, `socks5://…`, `socks5h://…`, `host:port`, `host:port:user:pass`, `user:pass@host:port`.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `cloudflare`.
- `user_agent` is optional. Set it to your client's user agent to get a clearance for it (the exact user agent of a Chrome build on macOS that the API runs; anything else is refused), or leave it empty and use `res.user_agent`.

### Billing and errors

The price is charged when the job is sent and returned if it fails or is declined.

| Check | Meaning |
|---|---|
| `is_declined(err)` | The site turned this attempt down (a few in a hundred). Send another. |
| `is_rotating_proxy(err)` | The proxy changes its address on each connection. |
| `is_no_challenge(err)` | The page serves no challenge. |
| `is_insufficient_balance(err)` | `402`: the balance is below the price. |
| `is_site_not_approved(err)` | `403`: the site is not approved for your key. |
| `is_rate_limited(err)` | `429`: wait, then try again. |
| `is_bad_request(err)` | `400`: the input was refused. |

## reCAPTCHA

A reCAPTCHA v3 token is a job that runs on our side, through your proxy. The token is for the address that proxy exits from.

```python
from john_antibot import Recaptcha

rc = Recaptcha(api_key=os.environ["JOHNANTIBOT_API_KEY"])

# A page that loads the classic script (api.js).
res = rc.solve_v3(
    url="https://www.example.com/login",  # the page that asks for the token (approved for your key)
    site_key="6Lc…",                      # the site's reCAPTCHA key
    action="login",                       # what the page passes to execute; empty is "submit"
    proxy="http://user:pass@host:port",   # any form a provider prints; a public address
)

# A page that loads reCAPTCHA Enterprise (enterprise.js): the same inputs.
res = rc.solve_v3_enterprise(url="https://www.example.com/login", site_key="6Lc…", proxy=proxy)
```

Optional: `action`, `timeout` (the job's time in seconds, 10 to 60; default 30), `max_wait`.

| Result | Use |
|---|---|
| `res.token` | The `g-recaptcha-response` value, or what the page's `execute` call would have returned. |
| `res.expires_at` | When Google stops accepting it (a `datetime`, or `None`). Send the token before. |
| `res.headers` | `user-agent`, `accept-language` and the client hints of the browser the token was made as. Send them in the request that carries the token. |

Also `res.user_agent`, `res.accept_language`, `res.sec_ua`, `res.sec_ua_mobile`, `res.sec_ua_platform`. `submit_v3`, `submit_v3_enterprise`, `job(id, wait=25)` and `wait(job)` do the same in steps.

- The proxy must have a public address. Send the request that carries the token from the same address.
- If your proxy admits only listed source addresses, admit ours: `GET /api/catalog`, `egressIps` of `recaptcha`.

The price is charged when the job is sent and returned if it fails. Checks: `is_insufficient_balance`, `is_site_not_approved`, `is_rate_limited`, `is_bad_request`, `is_declined`, as for Cloudflare.

## Kasada

Your client fetches the block or `/fp` page and its `ips.js`; we run that script and return the artifact for your client to post to `/tl` from the IP you name.

```python
from john_antibot import Kasada

ks = Kasada(api_key=os.environ["JOHNANTIBOT_API_KEY"])
res = ks.generate_payload(script=ips, html=fp_page, page_url=page_url, user_agent=user_agent, ip=exit_ip, accept_language="en-US,en;q=0.9")
# POST res.payload (bytes) to res.tl_url with res.headers and res.user_agent, from exit_ip.

version = ks.version(script=pjs, page_url=page_url)
# version.version is the x-kpsdk-v value for /fp.
```

`timezone` is the zone of the address you post from: `America/New_York`, `America/Chicago`, `America/Denver`, `America/Los_Angeles` or `America/Phoenix`, the ones a payload runs in. Left out, the client looks `ip` up (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address) and sends the zone when it is one of these; otherwise the API picks one. `Kasada(..., no_exit_zone=True)` turns the lookup off.

## Akamai

Your client fetches the page and its Akamai scripts; we run them and return what your client posts, from the IP you name.

```python
from john_antibot import Akamai
from john_antibot.akamai import parse_sensor_script

akamai = Akamai(api_key=os.environ["JOHNANTIBOT_API_KEY"])
found = parse_sensor_script(html, page_url)  # then fetch found.url
assert found, "no sensor script on the page"
args = dict(
    script=body, page_url=page_url, script_url=found.url,
    user_agent=user_agent, ip=exit_ip, accept_language="en-US,en;q=0.9",
    bmsz=bmsz,  # the bm_sz cookie
)
res = akamai.generate_sensor(**args, abck=abck)
# POST {"sensor_data": res.payload} to found.url as text/plain;charset=UTF-8, with res.user_agent and res.headers.

# While _abck does not contain ~0~, send the next one (three are enough):
res = akamai.generate_sensor(**args, abck=new_abck, context=res.context, session=res.session)
```

| Call | Takes, beside the chain | Send its `payload` |
|---|---|---|
| `generate_sensor` | `ip`, `accept_language`, `abck`, `bmsz`, `version` | `{"sensor_data": payload}` to the script URL, `text/plain;charset=UTF-8` |
| `generate_sbsd` | `ip`, `accept_language`, `uuid` (the `v` parameter), `o` (`sbsd_o`, else `bm_so`) | `{"body": payload}` to the script URL without its query (keep `?t=`), `application/json` |
| `generate_telemetry` | `ip`, `accept_language`, `abck`, `bmsz`, `j`, `version` | as `Akamai-BM-Telemetry` of the protected request (version 3 scripts) |
| `telemetry_params` | `accept_language` | GET the path it returns (free), and pass the `j` of the answer on |
| `generate_pixel` | no chain: `script`, `html_var`, `script_url`, `page_url`, `ip`, `accept_language` | to `post_url`, `application/x-www-form-urlencoded` |

The chain is `page_url`, `script_url` and `script`, `script_hash` or `context`, with `page_html`, `user_agent` (Chrome 157 or 158 on macOS; left out, the result's `user_agent` says which was picked) and `session`. A chained result has `payload`, `context`, `headers`, `session` and `user_agent`.

- The first call of a page load sends `script` (or `script_hash=script_hash(body)`, from `john_antibot.akamai`, once the API has seen that body). Each later call sends the last result's `context`. A new page load, and every SBSD block page, starts a new chain.
- Keep passing `script` on later calls. When the API answers `422 script_required` (free) the client sends the call again with it; without it you get `is_script_required(err)`.
- Send a result's `session` in the next call, also when it starts another chain.
- **Zone.** `timezone` is the IANA zone of the address you post from, which has to match it. Left out, the client looks `ip` up itself (get.geojs.io, then ipwho.is, then ipinfo.io; asked directly from your host, once per address), and the API places the address when it cannot. `Akamai(..., no_exit_zone=True)` turns the lookup off.

| Helper (`john_antibot.akamai`) | |
|---|---|
| `parse_sensor_script(html, page_url)` | The sensor script: `.path`, `.url`, or `None`. |
| `parse_sbsd_script(html, page_url)` | The SBSD script: `.path`, `.url`, `.uuid`, `.t`, or `None`. |
| `parse_pixel(html, page_url)` | The pixel: `.html_var`, `.script_url`, `.post_url`, or `None`. |
| `parse_pixel_script_var(script)` | The pixel script's value, or `None`. |
| `script_hash(script)` | The SHA-256 the API takes as `script_hash`. |

### SEC-CPT

A `428` challenge is a proof of work, computed in the SDK: no API call, no API key, no charge.

```python
from john_antibot.akamai import parse_sec_challenge

challenge = parse_sec_challenge(body)  # the 428 body: JSON, or the HTML iframe form
step = challenge.solve(sec_cpt)        # sec_cpt: the cookie of that reply
# 1. wait step.wait_seconds
# 2. POST step.payload to step.post_path as text/plain;charset=UTF-8 (behavioral has none)
nxt = challenge.next_round(reply)  # the POST's reply: a new token is another round, so solve it and post without waiting
# 3. when step.sensors, post sensors for the script of the page at step.branding_path (a new chain, at most three)
# 4. GET step.verify_path (a new token in this reply is another round too)
# You are through when sec_cpt contains ~3~.
```

In asyncio, `await asyncio.to_thread(challenge.solve, sec_cpt)`. A challenge that asks for more than 32 answers, or more than 3,000,000 as difficulty × answers, is refused.

## Amazon

Your client makes every request to Amazon and reads its pages; we compute what a sign-in needs from us: the answers to Amazon's two browser checks (RXC, and AWS WAF's challenge) and the form's `metadata1`. Your password, 2FA key and email are never sent to us. [What you read from the page](https://antibot.johnavenue.com/#/docs/amazon?section=what-you-read-from-the-page).

```python
from john_antibot import Amazon
from john_antibot.amazon import Field, Goku, Scripts

amazon = Amazon(api_key=os.environ["JOHNANTIBOT_API_KEY"])

# A 202 page (x-amzn-waf-action: challenge): its window.gokuProps, its challenge.js and the reply of the challenge's inputs.
waf = amazon.waf(
    user_agent=user_agent, timezone=zone, page_url="https://www.amazon.com/",
    goku=Goku(key, iv, context), script=challenge_js, inputs=inputs,
)
# Wait waf.wait_ms, then POST waf.body with waf.content_type to <directory of challenge.js>/<waf.path>?region=<inputs.challenge.region>.
# The reply's token is the cookie aws-waf-token. A reply with inputs instead is another round.

# The sign-in URL sends a new browser to a check of Amazon's own (/nojavascript). From that page take its rx.ex64 calls.
rx = amazon.rxc(session=waf.session, user_agent=user_agent, page_url=check_url, script=rx_calls)
# Wait rx.wait_ms after you loaded that page, then GET rx.url with it as the Referer.
# Pages that run the check themselves (home, /ap/signin, /ax/claim) take key and timezone too, and get rx.value: their cookie rxc.
# A page that loads LatencyInteractiveAsset keeps a second cookie, cmc. Ask for it in the same call (from john_antibot.amazon import Cmc):
page = amazon.rxc(
    session=waf.session, user_agent=user_agent, timezone=zone, page_url=url, script=rx_calls,
    key=rx_key,  # rx.h(user_agent + window.rx.sid)
    cmc=Cmc(
        key=cmc_key,  # rx.h("<NONE>" + window.ue.sid), 8 hex digits
        request_id=ue_id,  # the page's ue_id; stays with you
        page_type=ue_pty,  # the page's ue_pty
        previous=cmc,  # the cmc you hold; stays with you
    ),
)
# Set rxc to page.value (unless page.no_value) and cmc to page.cmc, then send your next request page.wait_ms after you loaded the page.

# Every post of a sign-in form takes a new metadata1.
form = amazon.metadata(
    session=waf.session, user_agent=user_agent, timezone=zone, page_url=sign_in_url,
    script=fwcim,  # the page's FWCIMAssets script
    scripts=Scripts(urls, inline_hashes),  # what the page loads
    fields=[Field("ap_email_login", 15, checksum="377172C9"), Field("auth-credential-autofill-hint")],
    loaded_at=loaded_at,  # time.time() when you got the page
)
# Post the form with metadata1 = form.metadata1, form.wait_ms after loaded_at.
```

- The same `session` is the same machine: keep one per account. `timezone` is the zone of your proxy, or give `ip`, its address.
- Keep passing `script`. It is sent once, then only its hash. When the API answers `422 script_required` (free) the client sends it again.
- A result's `headers` are the client hints of its machine: send Amazon the ones its `accept-ch` asked for.
- **`cmc`.** What Amazon's latency script keeps of the mouse, clicks and scrolling on a page. The API draws a visit and answers the value a browser would send on leaving the page; your client puts the page's request id in, which is never sent, and neither is the cookie you hold. `open_ms` says when you will send your next request (without it the wait is 3 to 5 seconds); a page left in under about 3 keeps the cookie you had. Amazon's order list sets no `rxc` (`no_value`) and does write `cmc`. Set it with `Domain=.amazon.com; Path=/; Max-Age=300; Secure; SameSite=Lax`.
- `is_script_unsupported(err)`: Amazon changed a script and the API cannot read it. `is_challenge_unsupported(err)`: it asked for a kind of challenge the API does not answer. Both are `422` and free.

## ThreatMetrix

A profiled ThreatMetrix session is a job that runs on our side, through your proxy. Send your own request to the site from the same address, with what the job returns.

```python
from john_antibot import ThreatMetrix

tmx = ThreatMetrix(api_key=os.environ["JOHNANTIBOT_API_KEY"])
res = tmx.solve_session(
    page_url="https://www.example.com/login",  # the guarded page (approved for your key)
    proxy="http://user:pass@host:port",        # a public address that stays the same
)
# res.session_id, res.cookies["www.example.com"], res.user_agent
```

| Result | Use |
|---|---|
| `res.session_id`, `res.org_id`, `res.host` | The session, as the site knows it. |
| `res.cookies` | The page's and the ThreatMetrix host's cookies, by host then name. |
| `res.user_agent` | The browser the session was made as. Send your requests with it. |
| `res.storage` | Pass it as `local_storage` in this device's next session. |
| `res.stats` | How many requests were sent and accepted. |

`session_id`, `org_id` and `host` in the call profile a session you already hold; the page is then not loaded. Optional: `cookies`, `version`, `user_agent`, `session`, `dwell_ms`, `local_storage`, `timeout` (the job's time in seconds, 10 to 90; default 60), `max_wait`. `submit_session`, `job(id, wait=25)` and `wait(job)` do the same in steps.

A client that sends the profiling requests itself uses `tags` (the profiler script's URL, free) and `profile`: each round answers with the `requests` to send, in order; send the bodies of those with `await_body` back in the next round's `answers` (`john_antibot.threatmetrix.Answer`), with the last `context`, until `done`.

The price of a job is charged when it is sent and returned if it fails. `is_declined(err)` means no ThreatMetrix was found on the page: it is not charged; pass `org_id`, `session_id` and `host` if the page loads it another way.

## PerimeterX

PerimeterX (HUMAN) works in rounds, and your client does every request: through its own proxy, from its own address, with its own cookie jar. `sensor` earns a session's cookies from the site's PerimeterX script (`init.js`); `captcha` answers a block's captcha. Each call answers with the `requests` to send next: send them in order, put the response bodies of those with `await_body` in the next call's `answers` together with the last `context`, and call again until `done`.

```python
from john_antibot import PerimeterX
from john_antibot.perimeterx import Answer

px = PerimeterX(api_key=os.environ["JOHNANTIBOT_API_KEY"])
call = dict(
    page_url="https://www.example.com/",
    script_url="https://www.example.com/px/APPID/init.js",  # where the script was fetched from
    ip="203.0.113.9",                                       # the address your client sends from
    accept_language="en-US,en;q=0.9",
    session="my-session",                                   # keeps one device
)
context, answers = "", []
while True:
    rnd = px.sensor(script=script, context=context, answers=answers, **call)  # script: init.js, as the site served it
    context, answers = rnd.context, []
    for req in rnd.requests:
        status, body = send(req)  # your client: method, url, headers, body, content_type, as rnd.user_agent
        if req.await_body:
            answers.append(Answer(n=req.n, status=status, body=body))
    if rnd.done:
        break
# rnd.cookies: what the script set (such as _px3); put them in your jar
```

`captcha` is the same for a block: `page_url` is the blocked page, `script_url` the block's own captcha script URL with its query, and `script` that script's body. An answer names a request by `n`, or a script the page loads by `url`.

| Result | Use |
|---|---|
| `rnd.requests` | What to send, in order, each `at_ms` milliseconds from the round's start. Those with `await_body`: send their response back in the next round's `answers`. |
| `rnd.context` | The chain's state: send it in the next round. Keep `script` set on every round: it is sent only when the API asks for it. |
| `rnd.done` | The chain is complete. |
| `rnd.cookies` | What the script set that it can read, by name. |
| `rnd.storage` | Pass it as `local_storage` in this device's next chain. |
| `rnd.user_agent`, `rnd.headers` | The browser the rounds are made as (Chrome 156 to 158 on macOS) and its client hints: send every request with them. |
| `rnd.session` | Pass it back to keep one device across calls. |

Optional: `user_agent`, `app_id`, `uuid`, `vid` (read from `script_url` when empty), `page_html`, `session`, `dwell_ms`, `cookies`, `local_storage`. `is_script_required(err)` means the API does not hold the script a round named; keep `script` set and the client sends it. Free.

## Account

Each paid call takes its price from your balance when it starts, and gets a `402` when the balance is less. `balance()` reads it first. It is free.

```python
from john_antibot import Account

balance = Account(api_key=os.environ["JOHNANTIBOT_API_KEY"]).balance()
# balance.balance_micros is in millionths of a dollar, the unit of a price in the catalog: 2000 is $0.002. balance.balance_usd is for display.
```

A key that is not metered has no account: `balance.metered` is `False` and `balance_micros` is `0`. A missing, unknown or revoked key, or the key of a disabled account, is `is_bad_key(err)`. `Account` takes no `org_key`: software under an organization reads the balance of each user's own key.

## Errors

| Error | |
|---|---|
| `ApiError` | A non-2xx reply: `status`, `message`, `hardblock`. |
| `JobError` | A job that ended `failed` or `declined`: `id`, `state`, `message`, `retry`. |
| `JohnAntibotError` | Base of both; raised as is for a reply the client cannot read. |
| `ValueError` | A required input is missing. Raised before any call. |
| `TimeoutError` | `max_wait` passed. The job runs on: `job(id)` reads it. |
| `httpx.HTTPError` | The network, or `timeout` of one HTTP call. |

Every check (`is_hardblock`, `is_puzzle_unsupported`, `is_rate_limited`, `is_declined`, `is_rotating_proxy`, `is_no_challenge`, `is_insufficient_balance`, `is_site_not_approved`, `is_bad_request`, `is_bad_key`, `is_script_required`, `is_script_unsupported`, `is_challenge_unsupported`) is imported from `john_antibot` and takes the exception.

## Async

```python
import asyncio
from john_antibot import AsyncCloudflare

async def main():
    async with AsyncCloudflare(api_key=os.environ["JOHNANTIBOT_API_KEY"]) as cf:
        res = await cf.solve_challenge(url="https://www.example.com/", proxy=proxy)

asyncio.run(main())
```

`AsyncDataDome`, `AsyncCloudflare`, `AsyncRecaptcha`, `AsyncKasada`, `AsyncAkamai`, `AsyncAmazon`, `AsyncThreatMetrix`, `AsyncPerimeterX` and `AsyncAccount` have the same methods, awaited; `http_client` is an `httpx.AsyncClient`. `AsyncDataDome.session()` is not awaited. `asyncio.wait_for` or cancelling the task ends a wait.

## Examples

Set `JOHNANTIBOT_API_KEY` and `PROXY=http://user:pass@host:port`, then:

| Program | Does |
|---|---|
| `FONTS="Inter,Inter Fallback" python examples/datadome_tags.py <page> <site key> [js url]` | Loads a page and posts the `ch` and `le` tags. |
| `python examples/datadome_interstitial.py <page>` | Solves the interstitial and reloads the page. |
| `python examples/datadome_slider.py <page>` | Solves the slider and reloads the page. |
| `python examples/cloudflare_challenge.py <page>` | Clears the challenge, then loads the page with the clearance and the user agent of the result. |
| `python examples/cloudflare_jsd.py <page>` | Earns the JSD clearance, then loads the page with it. |
| `python examples/cloudflare_turnstile.py <page> <site key>` | Solves a widget and prints the token. |
| `python examples/recaptcha_v3.py <page> <site key> [action]` | Makes a token (`ENTERPRISE=1` for Enterprise pages) and prints it with its headers. |
| `python examples/account_balance.py` | Prints the balance in dollars. |
| `python examples/async_cloudflare.py <page>…` | Reads the balance, then clears several pages at once. |

## Tests

```bash
uv run pytest
JOHNANTIBOT_LIVE=1 JOHNANTIBOT_API_KEY=… uv run pytest tests/test_live.py   # against the API
```
