package datadome

// The browser a DataDome payload describes sits where its exit address is: the zone it reports (Intl's time zone, the clock's UTC
// offset, the date strings) is checked against the address that posts it. A session that leaves from the UK and reports America/Chicago
// is answered t=bv by the interstitial. The service draws a US zone for a session it is told nothing about, so a caller whose exits are
// anywhere else names the zone of its exit: Session.Timezone, or what this file finds out for it.
//
// LookupExit asks free geolocation services (ipwho.is, then get.geojs.io, then ipinfo.io), over HTTPS, THROUGH THE CALLER'S OWN EXIT,
// which zone the exit is in. Called without an address they answer for whoever asks, so one request gives the exit's address and its zone
// and nothing has to be known beforehand; given an address (Session.IP) they are asked about that address instead. Session.ResolveExit
// wraps it: it remembers the answer for the exit it was asked through, never keeps the zone of an exit the session left, and
// flow.Solve, flow.SolveInterstitial, flow.SolveSlider and flow.SendTags call it for the caller. Everything it does is bounded
// (ExitLookupTimeout per service) and optional: an exit that cannot be placed is simply reported without a zone, and the service then
// places the address (when it is known) or takes its default.

import (
	"context"
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // zone names are checked against the tz database, whatever the host ships
)

// ExitLookupTimeout bounds each geolocation request.
const ExitLookupTimeout = 3 * time.Second

// exitTimeout is ExitLookupTimeout, which tests shorten.
var exitTimeout = ExitLookupTimeout

// Getter makes one GET through the caller's exit (the proxy the session's other requests use), without cookies: it returns the status
// and the (decoded) body. A transport error is an error; any status is an answer.
type Getter func(ctx context.Context, url string) (status int, body []byte, err error)

// Exit is what is known about where a session leaves from: the address and the IANA zone of its place, either may be empty.
type Exit struct {
	IP   string
	Zone string
}

// exitSource is one geolocation service. own is its URL for the caller's own address, at is its URL for ip.
type exitSource struct {
	own   string
	at    func(ip string) string
	parse func(body []byte) (ip, zone string)
}

// exitSources are asked in turn; each answers with the address it looked at and its IANA zone.
var exitSources = []exitSource{
	{
		own: "https://ipwho.is/",
		at:  func(ip string) string { return "https://ipwho.is/" + ip },
		parse: func(b []byte) (string, string) {
			var d struct {
				IP       string `json:"ip"`
				Success  *bool  `json:"success"`
				Timezone struct {
					ID string `json:"id"`
				} `json:"timezone"`
			}
			if json.Unmarshal(b, &d) != nil || (d.Success != nil && !*d.Success) {
				return "", ""
			}
			return d.IP, d.Timezone.ID
		},
	},
	{
		own: "https://get.geojs.io/v1/ip/geo.json",
		at:  func(ip string) string { return "https://get.geojs.io/v1/ip/geo/" + ip + ".json" },
		parse: func(b []byte) (string, string) {
			var d struct {
				IP       string `json:"ip"`
				Timezone string `json:"timezone"`
			}
			if json.Unmarshal(b, &d) != nil {
				return "", ""
			}
			return d.IP, d.Timezone
		},
	},
	{
		own: "https://ipinfo.io/json",
		at:  func(ip string) string { return "https://ipinfo.io/" + ip + "/json" },
		parse: func(b []byte) (string, string) {
			var d struct {
				IP       string `json:"ip"`
				Timezone string `json:"timezone"`
			}
			if json.Unmarshal(b, &d) != nil {
				return "", ""
			}
			return d.IP, d.Timezone
		},
	},
}

// publicAddr is ip as an address that has a place in the world: a private, loopback, unspecified, link-local, multicast or
// carrier-grade-NAT address has none.
func publicAddr(ip string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return netip.Addr{}, false
	}
	a = a.Unmap().WithZone("")
	if a.IsPrivate() || a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || cgnat.Contains(a) || thisNet.Contains(a) || reserved.Contains(a) {
		return netip.Addr{}, false
	}
	return a, true
}

var (
	cgnat    = netip.MustParsePrefix("100.64.0.0/10")
	thisNet  = netip.MustParsePrefix("0.0.0.0/8")
	reserved = netip.MustParsePrefix("240.0.0.0/4")
)

// usableZone is a zone the tz database knows by that name; anything else is no zone.
func usableZone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// LookupExit finds out where the exit behind get leaves from. With ip empty it asks each service for the zone of the address the
// request comes from (one request: the address and its zone); with ip set it asks about that address, and an ip that has no place
// (private, loopback, not an address) is not looked up at all. A service that answers for another address than the one asked about, or
// a zone no tz database knows, counts as no answer. The first service with a zone wins; when none has one, the Exit holds the address
// learned on the way (if any) and no zone. ctx bounds the whole lookup, each service gets ExitLookupTimeout.
func LookupExit(ctx context.Context, get Getter, ip string) Exit {
	ip = strings.TrimSpace(ip)
	var asked netip.Addr
	if ip != "" {
		a, ok := publicAddr(ip)
		if !ok {
			return Exit{}
		}
		asked, ip = a, a.String()
	}
	out := Exit{IP: ip}
	for _, src := range exitSources {
		if ctx.Err() != nil {
			return out
		}
		url := src.own
		if ip != "" {
			url = src.at(ip)
		}
		gotIP, zone := func() (string, string) {
			c, cancel := context.WithTimeout(ctx, exitTimeout)
			defer cancel()
			status, body, err := get(c, url)
			if err != nil || status != 200 {
				return "", ""
			}
			return src.parse(body)
		}()
		if a, ok := publicAddr(gotIP); ok {
			if ip != "" && a != asked {
				continue // it answered about another address
			}
			if ip == "" {
				out.IP = a.String()
			}
		} else if ip == "" {
			continue // the exit's own answer without a public address is no answer
		}
		if usableZone(zone) {
			out.Zone = zone
			return out
		}
	}
	return out
}

// exitCache is a Client's memory of addresses it has placed: a zone is kept, an address no service could place is kept for
// exitMissTTL so a burst of sessions does not ask again and again.
type exitCache struct {
	mu sync.Mutex
	m  map[string]exitEntry
}

type exitEntry struct {
	zone string
	at   time.Time
}

const (
	exitMissTTL  = 5 * time.Minute
	exitCacheMax = 4096
)

func (c *exitCache) get(ip string) (zone string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, found := c.m[ip]
	if !found || (e.zone == "" && time.Since(e.at) > exitMissTTL) {
		return "", false
	}
	return e.zone, true
}

func (c *exitCache) put(ip, zone string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= exitCacheMax {
		c.m = map[string]exitEntry{}
	}
	c.m[ip] = exitEntry{zone: zone, at: time.Now()}
}

// exitState is what a Session has resolved: the exit it asked through (key), the address it was for and the zone found.
type exitState struct {
	done bool
	key  any
	ip   string // the address the answer is for: Session.IP when the caller set one, else the one the exit reported
	zone string
}

// ExitChanged tells the session its requests now leave from another exit (a rotated proxy, a new connection): what it knew about the
// old one is dropped, so nothing of it is sent, and the next ResolveExit (flow does it for you) asks again. A session whose IP the
// caller changes needs no call: the zone it found is for the address it found it for. A transport that is not the one the last
// resolution went through counts as a new exit too (flow passes its Transport as the key).
func (s *Session) ExitChanged() { s.exit = exitState{} }

// ResolveExit finds out where this session leaves from, once per exit, and has the session report it: the zone goes out as timezone
// and the address as ip with every later call. get makes a request through the session's exit (see Getter); key names that exit (any
// comparable value, nil when the caller manages it with ExitChanged). It does nothing when Session.Timezone is set (the caller's zone
// wins and nothing is looked up), when the session's exit was already resolved for this key and address, and for an address with no
// place. An exit that cannot be placed leaves the session without a zone, never with the zone of an earlier exit.
func (s *Session) ResolveExit(ctx context.Context, get Getter, key any) {
	if s.Timezone != "" || s.client == nil {
		return
	}
	if !comparable(key) {
		key = nil
	}
	if s.exit.done && s.exit.key == key && (s.IP == "" || s.exit.ip == normalizeIP(s.IP)) {
		return
	}
	s.exit = exitState{}
	ip := strings.TrimSpace(s.IP)
	if ip != "" {
		a, ok := publicAddr(ip)
		if !ok {
			s.exit = exitState{done: true, key: key}
			return
		}
		ip = a.String()
		if zone, hit := s.client.exits.get(ip); hit {
			s.exit = exitState{done: true, key: key, ip: ip, zone: zone}
			return
		}
	}
	e := LookupExit(ctx, get, ip)
	if e.IP != "" {
		s.client.exits.put(e.IP, e.Zone)
	}
	s.exit = exitState{done: true, key: key, ip: e.IP, zone: e.Zone}
}

func normalizeIP(ip string) string {
	if a, ok := publicAddr(ip); ok {
		return a.String()
	}
	return strings.TrimSpace(ip)
}

// exitFor is the zone and address this session reports now. The zone is the caller's Timezone, else the one found for the address the
// session is at now (a changed Session.IP never gets the zone of the old one), else none.
func (s *Session) exitFor() (zone, ip string) {
	if a, ok := publicAddr(s.IP); ok {
		ip = a.String()
	} else if s.IP == "" && s.exit.ip != "" {
		ip = s.exit.ip
	}
	if s.Timezone != "" {
		return s.Timezone, ip
	}
	if s.exit.done && s.exit.zone != "" && (s.IP == "" || s.exit.ip == normalizeIP(s.IP)) {
		return s.exit.zone, ip
	}
	return "", ip
}

// comparable reports whether v can be compared with == without a panic: transports are usually pointers, but a func or a struct
// holding one is not, and then the caller manages the exit with ExitChanged.
func comparable(v any) bool { return v == nil || reflect.TypeOf(v).Comparable() }
