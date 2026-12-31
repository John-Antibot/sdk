# Changelog

## 0.18.0 — 2026-12-30

### Changed (breaking)

- **PerimeterX** (Go, TypeScript, Python, Rust): `sensor` and `captcha` are now **jobs through your proxy**, replacing the
  caller-driven rounds API (`context`/`answers`/per-round requests are gone). Submit a page and your proxy; the API loads the
  page and the site's PX script through the proxy, runs the served script in a live sandbox, performs every request through the
  proxy, and returns the earned cookies (`_px3`, `_pxvid`, `_pxde`, ...), the user agent and storage. New calls:
  Go `SolveSensor`/`SolveCaptcha`, `SubmitSensor`/`SubmitCaptcha`, `Job`, `Wait`; TypeScript
  `solveSensor`/`solveCaptcha`/`submit*`/`job`/`wait`; Python `solve_sensor`/`solve_captcha`/`submit_*`/`job`/`wait`; Rust
  `solve_sensor`/`solve_captcha`/`submit_*`/`job`/`wait`. Chrome 156 to 158 on macOS; `session` keeps one device.
  `422 script_required`, rounds `RoundInput`/`RoundResult`, TypeScript `PerimeterXRoundInput`, Python `Answer`/`Request`/`RoundResult`
  and Rust `RoundInput`/`Answer`/`RoundResult` are removed.

## 0.17.0 — 2026-12-28

### Added

- **PerimeterX** (Go, TypeScript, Python, Rust): `sensor` and `captcha` rounds, for a client that sends the requests itself: each
  call answers with the requests to send next, until `done` (one resend on `422 script_required`). Chrome 156 to 158 on macOS;
  `session` keeps one device. Go also passes script/response headers (`RoundInput.ScriptHeaders`, `Answer.Headers`) and `sessionStorage` through rounds.

## 0.16.0 — 2026-12-27

### Added

- **ThreatMetrix** (Go, TypeScript, Python, Rust): `session`, a profiled session as a job through your proxy, and, for a client
  that sends the profiling requests itself, `tags` (the profiler script's URL) and `profile` (the requests to send, in rounds,
  with one resend on `422 script_required`).

## 0.15.0 — 2026-12-26

### Added

- **Akamai** and **Kasada** (Go, TypeScript, Python, Rust): a `timezone` input. Left out, the client now looks up the zone of
  `ip` itself (once per address) and sends it; the API places the address only when the client cannot. `NoExitZone`,
  `noExitZone` or `no_exit_zone` turns the lookup off. Kasada runs only the five US zones: a zone found outside them is not
  sent, and the API picks one as before.
- `datadome.ExitZone`, `exitZone`, `exit_zone`: the zone of an address, from the same lookup.

### Changed

- The zone lookup asks get.geojs.io first: ipwho.is and ipinfo.io put some addresses in the wrong zone (exits in Los Angeles
  read as `America/Toronto`, which a site refused).

## 0.14.0 — 2026-12-26

### Added

- **Amazon** (Go, TypeScript, Python, Rust): `rxc` can give a page's second cookie, `cmc`, in the same call. You pass a key made
  from the session id, the page's request id and type; the request id and the cookie you hold are not sent.
- **Amazon**: a page that sets no `rxc` (the order list) is answered instead of refused; the result says so (`NoValue`).

## 0.13.0 — 2026-12-25

### Added

- **Amazon** (Go, TypeScript, Python, Rust): `rxc`, the answer to Amazon's own browser check (a URL, or a page's `rxc` cookie); `waf`, the answer to the AWS WAF
  challenge; and `metadata`, the `metadata1` of a sign-in form. A script is sent once, then its hash, with one resend on
  `422 script_required`. `422 script_unsupported` and `422 challenge_unsupported` have their own checks.

## 0.12.0 — 2026-12-22

### Added

- **Akamai** (Go, TypeScript, Python, Rust): `sensor`, `sbsd`, `telemetry`, `telemetry-params` and `pixel`, with `script` /
  `scriptHash` / `context` chaining and one resend on `422 script_required`.
- **SEC-CPT** (HTTP 428) solved in the SDK: both challenge forms and follow-up rounds, with bounds on the work.
- Parsers for the Akamai sensor script, SBSD script and pixel references.

## 0.11.1 — 2026-12-10

### Changed

- **The zone of an exit address is looked up once per process** (Go, Python, TypeScript, Rust). The lookup 0.11.0 added kept its
  answers per client and, in Go, Python and TypeScript, forgot all of them when 4096 were held; now one memory serves every client,
  session and task of the process, the same policy in all four languages:
  - *What is kept:* the zone of an exit **address**, never of a proxy or a transport (a rotating gateway is a different address on
    each session, and one address reached through two proxies is one address; `::ffff:1.2.3.4` and `1.2.3.4` are one address).
    A found zone lives 24 hours; "no service could place it" lives 5 minutes, and never replaces a zone that is still fresh.
  - *Memory:* at most 4096 addresses, in two generations of 2048 (when the newer is full it becomes the older and a fresh one
    starts; a hit in the older is promoted, so what is in use stays and what is not falls out), with no list and no per-entry
    bookkeeping. A full cache costs a few hundred KB (measured at 4096 addresses: 408 KB in Go, 392 KB in Rust, 622 KB in Python 3.13, 523 KB
    in Node and 971 KB in Bun) and does not grow with the number of sessions. Zone names are held once, in a table bounded at 1024.
  - *What is not kept:* an answer that came while the call was being ended by the caller (Go `ctx` cancelled or past its deadline,
    TypeScript `signal` aborted, Python `asyncio` cancellation or an exception, Rust future dropped or panicked). It says nothing
    about the address; the session does not remember it either, so the next call asks again. A service that errors or times out
    is "no answer": it is a miss, kept 5 minutes, and nothing escapes.
  - *Concurrency:* sessions that ask about one address at the same time share one request (Python: threads and `asyncio` tasks of any
    loop share it). The record of a request in flight is gone the moment the request ends, whatever way it ends; a waiter whose
    leader was cancelled asks for itself, once, and a waiter honours its own cancellation.
  - *Reading it:* with `Session.IP` / `ip` set, the memory is read before any request. Without an address the SDK asks the exit
    itself, and that request cannot be skipped (the address is unknown until the exit says it); its answer is kept for the address it
    names, so a later session that knows the address (`Session.IP`) asks nothing. `ExitChanged()` / `exit_changed()` still makes the
    session forget its own exit and does not clear the memory. Precedence is unchanged: your `Timezone`, then the SDK's lookup, then
    (the service) the zone of the `ip`, then the service's US default; `flow.SolveOptions{NoExitZone: true}` still turns the lookup
    off, and an explicit `Timezone` still never touches the memory.
- Zone names longer than 64 bytes are refused where the SDK has no tz database to check them against (Rust always; Python without
  a host database; TypeScript); no IANA name is longer than 32.

### Compatibility

- Callers see fewer requests and nothing else. `ExitChanged()` and the other methods keep their signatures. One correction: a
  `ResolveExit` / `resolve_exit` / `resolveExit` call that ended because its context was cancelled no longer marks the session as
  resolved without a zone, so a retry on a live context looks the exit up (before, the session stayed without a zone).
- TypeScript: the exported `ExitCache` (reachable in 0.11.0, accepted by nothing public) now has `get`, `lookup`, `learn` and `size`
  instead of `get` and `put`, and `DataDome` clients share one instance. Go, Python and Rust keep it internal.
- Rust: the `tokio` dependency also enables its `sync` feature (no new crate).

## 0.11.0 — 2026-12-10

### Added

- **The DataDome session reports the zone of its exit, found for you** (Go, Python, TypeScript, Rust). The interstitial answers `t=bv` to a
  payload whose zone does not fit the address that posts it, and a session that is told nothing reports a US zone. `flow.Solve`,
  `flow.SolveInterstitial`, `flow.SolveSlider` and `flow.SendTags` (Go) ask free geolocation services (ipwho.is, then get.geojs.io, then
  ipinfo.io; HTTPS, 3 s each, no cookies) through your own transport which zone the exit is in, once per exit, and send it as `timezone`
  (and the address as `ip`). Python, TypeScript and Rust, where you drive the requests, have the same lookup as
  `session.resolve_exit(get, key)` / `resolveExit` with a request function of yours (and `lookup_exit` / `lookupExit` alone). A new
  `ip` (`Session.IP`, `ip=`, `ip:`) names the exit's address: it is looked up instead of asking the exit, cached per address, and sent so
  that the service can place it when the lookup cannot. `exit_changed()` / `ExitChanged()` drops what the session knows when the exit
  changes. Precedence: your `Timezone`, then the SDK's lookup, then (the service) the zone of the `ip`, then the service's US default;
  an exit that cannot be placed sends no zone, never the zone of an exit the session left. `flow.SolveOptions{NoExitZone: true}` turns the
  lookup off; Python, TypeScript and Rust do nothing unless you call it.
- Compatible with the service as it is: it already honours `timezone`. The `ip` is read by the service once its exit-zone lookup is
  deployed; before that it is ignored.

## 0.10.0 — 2026-12-07

### Changed

- **DataDome sessions default to Chrome 159** (was 156) in the Go, Python, TypeScript and Rust SDKs, and in the Go `flow` package
  (`flow.DefaultBrowser`): `datadome.LatestChromeMajor`, `LATEST_CHROME_MAJOR`. A session that sets no user agent now runs as
  Chrome 159 on macOS and sends the headers of Chrome 159. On exits DataDome has flagged, a Chrome 156 claim is walled on every
  session and its slider answers are accepted rarely, where Chrome 157, 158 and 159 draw no wall (measured 2026-12-07 through the
  production gateway, 12 sessions each).

### Deprecated

- **Chrome 156 and older.** `OldestChromeMajor` / `OLDEST_CHROME_MAJOR` (157) is the oldest Chrome the service recommends, and
  `datadome.DeprecatedChrome(userAgent)` / `is_deprecated_chrome` / `isDeprecatedChrome` / `is_deprecated_chrome` (Rust) report
  whether a user agent is older. The Python SDK raises a `DeprecationWarning` when a session is built on one. The service still
  answers these user agents while it holds a device for them and will refuse them later; set `UserAgent` to Chrome 157 or newer,
  or leave it out.

- **Kasada's `userAgent`** documents Chrome 157, 158 or 159 (156 deprecated), and a request that leaves it out runs as Chrome 159 (the service decides; it was one of 156 to 158 picked by session).

### Upgrading

- Nothing to change if you leave `UserAgent` out: you move to Chrome 159, and the service has devices for it. If you set your own
  user agent, move it to Chrome 157 to 159 and send the headers that go with it (the `SecCHUA` helpers do).
