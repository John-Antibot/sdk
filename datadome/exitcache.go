package datadome

// The zone of an exit address is looked up once and kept for every session of the process that leaves from it: an address does not move
// between time zones, and a lookup is a request through the caller's own exit to up to three free services. The cache is made for a
// long-running program: its memory is bounded by construction, a hit allocates nothing, and nothing in it grows with the number of
// sessions, clients or tasks.
//
//   - The key is the exit ADDRESS (netip.Addr: 16 bytes, comparable, no string per key), normalised: an IPv4-mapped IPv6 address is the
//     IPv4 one, a zone id and white space are gone. Never the proxy or the transport: a rotating gateway is a different address per
//     session, and an address reached through two proxies is one address.
//   - Two generations: new answers go into cur; when cur holds half the capacity it becomes old and a fresh map starts. A lookup reads
//     cur, then old, and a hit in old is promoted to cur, so what is used stays and what is not falls out after one more half. The
//     total never exceeds the capacity (4096 addresses, a few hundred KB), with no list and no per-entry bookkeeping.
//   - An answer is kept for a day; "no service could place it" for five minutes (a service that was down must not blind the address for
//     long, and a miss never replaces a zone that is still fresh). An answer that came while the caller's context ended is never kept: it
//     says nothing about the address.
//   - Zone names are interned: at most the tz database's few hundred names exist, however many addresses point at them.
//   - Concurrent lookups of one address share one request (single flight). The flight is gone the moment its request ends, whatever
//     way it ends, and a waiter whose leader was cancelled asks for itself, once.

import (
	"context"
	"net/netip"
	"sync"
	"time"
)

const (
	// exitCacheCapacity is the most addresses kept, two generations of half each.
	exitCacheCapacity = 4096
	exitFoundTTL      = 24 * time.Hour
	exitMissTTL       = 5 * time.Minute
	// exitNameLimit bounds the interned names: the tz database has about 600, and only names the database knows get here.
	exitNameLimit = 1024
)

type exitEntry struct {
	zone    string // "" = looked up, no service placed it
	expires int64  // unix seconds
}

// exitFlight is one request in progress for one address.
type exitFlight struct {
	done chan struct{}
	zone string
	kept bool // the answer was a real one and is in the cache; false: the leader ended early, a waiter asks for itself
}

type exitZoneCache struct {
	mu      sync.Mutex
	cur     map[netip.Addr]exitEntry
	old     map[netip.Addr]exitEntry
	half    int
	names   map[string]string // interned zone names
	flights map[netip.Addr]*exitFlight
	now     func() time.Time
}

func newExitZoneCache(capacity int) *exitZoneCache {
	return &exitZoneCache{
		cur:     make(map[netip.Addr]exitEntry),
		half:    max(capacity/2, 1),
		names:   map[string]string{},
		flights: map[netip.Addr]*exitFlight{},
		now:     time.Now,
	}
}

// sharedExitZones is the cache every Client of the process uses.
var sharedExitZones = newExitZoneCache(exitCacheCapacity)

// getLocked reports the fresh answer for addr: ok false = nothing fresh is known. An expired entry is dropped; one found in old is
// promoted.
func (c *exitZoneCache) getLocked(addr netip.Addr) (zone string, ok bool) {
	now := c.now().Unix()
	if e, hit := c.cur[addr]; hit {
		if e.expires > now {
			return e.zone, true
		}
		delete(c.cur, addr)
		return "", false
	}
	if e, hit := c.old[addr]; hit {
		delete(c.old, addr)
		if e.expires > now {
			c.putLocked(addr, e) // used: it stays
			return e.zone, true
		}
	}
	return "", false
}

func (c *exitZoneCache) putLocked(addr netip.Addr, e exitEntry) {
	if _, present := c.cur[addr]; !present && len(c.cur) >= c.half {
		c.old, c.cur = c.cur, make(map[netip.Addr]exitEntry, min(c.half, 256))
	}
	c.cur[addr] = e
}

// storeLocked keeps zone as the answer for addr ("" = nothing placed it) and returns the zone the cache holds for it afterwards: a
// miss does not replace a zone that is still fresh (services failing now do not erase what an earlier answer found).
func (c *exitZoneCache) storeLocked(addr netip.Addr, zone string) string {
	ttl := exitFoundTTL
	if zone == "" {
		if known, ok := c.getLocked(addr); ok && known != "" {
			return known
		}
		ttl = exitMissTTL
	}
	zone = c.intern(zone)
	c.putLocked(addr, exitEntry{zone: zone, expires: c.now().Add(ttl).Unix()})
	return zone
}

// intern returns the one copy of a zone name the cache keeps. Names reach it validated (usableZone), so the table is bounded by the tz
// database; past exitNameLimit a name is simply not shared.
func (c *exitZoneCache) intern(zone string) string {
	if zone == "" {
		return ""
	}
	if s, ok := c.names[zone]; ok {
		return s
	}
	if len(c.names) < exitNameLimit {
		c.names[zone] = zone
	}
	return zone
}

// lookup answers from the cache, else runs ask once for every concurrent caller of addr and keeps its answer, unless ctx ended
// meanwhile (the services may not have been able to say: that is not an answer about the address). A caller whose ctx ends while it
// waits for another's request gets "".
func (c *exitZoneCache) lookup(ctx context.Context, addr netip.Addr, ask func() string) string {
	for attempt := 0; ; attempt++ {
		c.mu.Lock()
		if zone, ok := c.getLocked(addr); ok {
			c.mu.Unlock()
			return zone
		}
		if f, running := c.flights[addr]; running {
			c.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return ""
			}
			if f.kept || attempt > 0 {
				return f.zone
			}
			continue // the leader ended early: ask for ourselves (once)
		}
		f := &exitFlight{done: make(chan struct{})}
		c.flights[addr] = f
		c.mu.Unlock()

		return c.lead(ctx, addr, f, ask)
	}
}

// lead runs the one request of a flight and ends the flight whatever happens (a panic included: it is re-raised after the flight is
// gone, so a later lookup of the address is never stuck behind it).
func (c *exitZoneCache) lead(ctx context.Context, addr netip.Addr, f *exitFlight, ask func() string) (zone string) {
	defer func() {
		r := recover()
		c.mu.Lock()
		f.kept = ctx.Err() == nil && r == nil
		if f.kept {
			zone = c.storeLocked(addr, zone)
		} else {
			zone = ""
		}
		f.zone = zone
		delete(c.flights, addr)
		c.mu.Unlock()
		close(f.done)
		if r != nil {
			panic(r)
		}
	}()
	return ask()
}

// learn keeps what asking the exit itself found out about addr (the address was unknown until the exit said it, so no lookup could
// have been skipped, but the next session that knows the address can). It returns the zone to report: the one found, or, when none
// was, the one an earlier answer found. An answer that came after ctx ended is not kept.
func (c *exitZoneCache) learn(ctx context.Context, addr netip.Addr, zone string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		return zone
	}
	return c.storeLocked(addr, zone)
}
