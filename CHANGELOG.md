# Changelog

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
