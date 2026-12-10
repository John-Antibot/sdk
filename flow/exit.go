package flow

import (
	"context"

	"github.com/John-Antibot/sdk/datadome"
)

// CookieFreeTransport is an optional capability of a Transport: DoWithoutCookies sends req and reads the answer without touching the
// jar (nothing sent from it, no Set-Cookie stored). The exit-zone lookup uses it when there is one; otherwise it sends the lookup
// with no cookie header and lets the jar keep what the geolocation service sets for itself.
type CookieFreeTransport interface {
	DoWithoutCookies(ctx context.Context, req *Request) (*Response, error)
}

// Lookup is the header set of the exit-zone lookup: a page's fetch() of a JSON API, without cookies.
func (b Browser) Lookup() Headers {
	return Headers{
		{"user-agent", b.UserAgent},
		{"accept", "application/json, text/plain, */*"},
		{"accept-encoding", acceptEncoding},
		{"accept-language", b.AcceptLanguage},
	}
}

// exitGetter is a datadome.Getter that rides t (the caller's exit).
func exitGetter(t Transport, b Browser) datadome.Getter {
	do := t.Do
	if free, ok := t.(CookieFreeTransport); ok {
		do = free.DoWithoutCookies
	}
	return func(ctx context.Context, url string) (int, []byte, error) {
		res, err := do(ctx, &Request{Method: "GET", URL: url, Headers: b.Lookup()})
		if err != nil || res == nil {
			return 0, nil, err
		}
		return res.Status, []byte(res.Body), nil
	}
}

// resolveExit has s report the zone of the exit t leaves from (datadome.Session.ResolveExit), once per exit: a call after the first
// is free, a new transport or a changed Session.IP asks again, and nothing is asked when the caller named a Timezone or opted out.
func resolveExit(ctx context.Context, t Transport, s *datadome.Session, b Browser, opts *SolveOptions) {
	if s == nil || t == nil || (opts != nil && opts.NoExitZone) {
		return
	}
	s.ResolveExit(ctx, exitGetter(t, b), t)
}
