# Changelog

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
