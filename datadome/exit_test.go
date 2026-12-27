package datadome

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// exits is a fake network behind a Getter: each URL answers what the test says, and every request is kept.
type exits struct {
	mu     sync.Mutex
	answer map[string]string // url -> body ("" = 500)
	err    map[string]error
	hang   map[string]bool // url -> blocks until its context ends
	asked  []string
	ctxDL  map[string]time.Duration // url -> time left on its context when it was asked
}

func (e *exits) get(ctx context.Context, url string) (int, []byte, error) {
	e.mu.Lock()
	e.asked = append(e.asked, url)
	if dl, ok := ctx.Deadline(); ok {
		if e.ctxDL == nil {
			e.ctxDL = map[string]time.Duration{}
		}
		e.ctxDL[url] = time.Until(dl)
	}
	body, ok := e.answer[url]
	err := e.err[url]
	hang := e.hang[url]
	e.mu.Unlock()
	if hang {
		<-ctx.Done()
		return 0, nil, ctx.Err()
	}
	if err != nil {
		return 0, nil, err
	}
	if !ok || body == "" {
		return 500, []byte("oops"), nil
	}
	return 200, []byte(body), nil
}

func (e *exits) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.asked)
}

const (
	ownWho  = "https://ipwho.is/"
	ownGeo  = "https://get.geojs.io/v1/ip/geo.json"
	ownInfo = "https://ipinfo.io/json"
)

func who(ip, zone string) string {
	return `{"ip":"` + ip + `","success":true,"timezone":{"id":"` + zone + `"}}`
}
func plain(ip, zone string) string { return `{"ip":"` + ip + `","timezone":"` + zone + `"}` }

func TestLookupExitOwnAddressIsOneRequest(t *testing.T) {
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	got := LookupExit(context.Background(), e.get, "")
	if got != (Exit{IP: "81.2.69.142", Zone: "Europe/London"}) {
		t.Fatalf("exit %+v", got)
	}
	if e.count() != 1 || e.asked[0] != ownGeo {
		t.Fatalf("asked %v", e.asked)
	}
}

func TestLookupExitFallsThroughTheServicesInOrder(t *testing.T) {
	e := &exits{
		answer: map[string]string{ownWho: `{"success":false,"message":"limit"}`, ownInfo: plain("81.2.69.142", "Europe/London")},
		err:    map[string]error{ownGeo: errors.New("connection reset")},
	}
	got := LookupExit(context.Background(), e.get, "")
	if got.Zone != "Europe/London" || got.IP != "81.2.69.142" {
		t.Fatalf("exit %+v", got)
	}
	if strings.Join(e.asked, " ") != ownGeo+" "+ownWho+" "+ownInfo {
		t.Fatalf("asked %v", e.asked)
	}
}

func TestLookupExitByAddress(t *testing.T) {
	e := &exits{answer: map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}}
	got := LookupExit(context.Background(), e.get, " 81.2.69.142 ")
	if got != (Exit{IP: "81.2.69.142", Zone: "Europe/London"}) || e.asked[0] != "https://get.geojs.io/v1/ip/geo/81.2.69.142.json" {
		t.Fatalf("exit %+v asked %v", got, e.asked)
	}
	// The other two services are asked about the address too.
	e = &exits{answer: map[string]string{"https://ipinfo.io/2001:db8:1::5/json": plain("2001:db8:1::5", "Europe/Paris")}}
	got = LookupExit(context.Background(), e.get, "2001:db8:1::5")
	want := []string{"https://get.geojs.io/v1/ip/geo/2001:db8:1::5.json", "https://ipwho.is/2001:db8:1::5", "https://ipinfo.io/2001:db8:1::5/json"}
	if got.Zone != "Europe/Paris" || strings.Join(e.asked, " ") != strings.Join(want, " ") {
		t.Fatalf("exit %+v asked %v", got, e.asked)
	}
}

func TestLookupExitNoPlaceNoRequest(t *testing.T) {
	for _, ip := range []string{"10.0.0.7", "127.0.0.1", "192.168.1.9", "0.0.0.0", "::1", "fe80::1", "169.254.2.2", "100.64.1.1", "224.0.0.1", "not an ip", "999.1.1.1"} {
		e := &exits{answer: map[string]string{}}
		if got := LookupExit(context.Background(), e.get, ip); got != (Exit{}) || e.count() != 0 {
			t.Errorf("%q: exit %+v, asked %v", ip, got, e.asked)
		}
	}
}

func TestLookupExitRefusesWhatItCannotTrust(t *testing.T) {
	// An answer about another address, a zone no tz database knows and an own-address answer without a public address are no answers.
	e := &exits{answer: map[string]string{
		"https://ipwho.is/81.2.69.142":                    who("8.8.8.8", "America/Chicago"),
		"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Mars/Olympus"),
		"https://ipinfo.io/81.2.69.142/json":              plain("81.2.69.142", ""),
	}}
	if got := LookupExit(context.Background(), e.get, "81.2.69.142"); got != (Exit{IP: "81.2.69.142"}) {
		t.Errorf("by address: %+v", got)
	}
	e = &exits{answer: map[string]string{ownWho: who("10.0.0.1", "Europe/London"), ownGeo: plain("127.0.0.1", "Europe/London"), ownInfo: plain("", "Europe/London")}}
	if got := LookupExit(context.Background(), e.get, ""); got != (Exit{}) {
		t.Errorf("own, no public address: %+v", got)
	}
	// The address is learned on the way even when no service names a zone.
	e = &exits{answer: map[string]string{ownWho: who("81.2.69.142", "Mars/Olympus"), ownGeo: plain("81.2.69.142", "")}}
	if got := LookupExit(context.Background(), e.get, ""); got != (Exit{IP: "81.2.69.142"}) {
		t.Errorf("address without a zone: %+v", got)
	}
}

func TestLookupExitIsBounded(t *testing.T) {
	if exitTimeout != 3*time.Second || ExitLookupTimeout != 3*time.Second {
		t.Fatalf("each service must get 3 s, has %v / %v", exitTimeout, ExitLookupTimeout)
	}
	defer func(d time.Duration) { exitTimeout = d }(exitTimeout)
	exitTimeout = 150 * time.Millisecond
	e := &exits{hang: map[string]bool{ownWho: true, ownGeo: true}, answer: map[string]string{ownInfo: plain("81.2.69.142", "Europe/London")}}
	// Each service gets its own deadline, so a hung one costs at most the timeout and the next is still asked.
	start := time.Now()
	got := LookupExit(context.Background(), e.get, "")
	if got.Zone != "Europe/London" {
		t.Fatalf("exit %+v", got)
	}
	if took := time.Since(start); took < 2*exitTimeout-20*time.Millisecond || took > 2*time.Second {
		t.Fatalf("returned in %v: two hung services should cost two timeouts", took)
	}
	for _, u := range []string{ownWho, ownGeo, ownInfo} {
		if dl := e.ctxDL[u]; dl <= 0 || dl > exitTimeout {
			t.Errorf("%s was given %v, want at most %v", u, dl, exitTimeout)
		}
	}
	// A caller's context ends the whole lookup at once.
	exitTimeout = 10 * time.Second
	e = &exits{hang: map[string]bool{ownWho: true, ownGeo: true, ownInfo: true}}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start = time.Now()
	if got := LookupExit(ctx, e.get, ""); got != (Exit{}) || time.Since(start) > time.Second || e.count() != 1 {
		t.Errorf("ended context: %+v after %v, asked %d", got, time.Since(start), e.count())
	}
}

// wireOf makes the session post a tags request to a fake service and returns the body it sent.
func wireOf(t *testing.T, s *Session, srv *captured) map[string]any {
	t.Helper()
	srv.reset()
	if _, err := s.GenerateTags(context.Background(), &TagsInput{Event: EventCH, Cookie: "c", SiteKey: "k", Referer: "https://www.seatgeek.com/"}); err != nil {
		t.Fatal(err)
	}
	return srv.last()
}

type captured struct {
	mu   sync.Mutex
	body map[string]any
	ts   *httptest.Server
}

func (c *captured) reset() { c.mu.Lock(); c.body = nil; c.mu.Unlock() }
func (c *captured) last() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.body
}

func newService(t *testing.T) (*Client, *captured) {
	t.Helper()
	c := &captured{}
	c.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		c.mu.Lock()
		c.body = m
		c.mu.Unlock()
		_, _ = io.WriteString(w, `{"payload":"jspl=x","session":"sess-1","userAgent":"UA"}`)
	}))
	t.Cleanup(c.ts.Close)
	cl, err := New(Config{Endpoint: c.ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	cl.exits = newExitZoneCache(exitCacheCapacity) // a memory of its own: the process-wide one would carry answers from test to test
	return cl, c
}

func TestSessionReportsTheExitsZoneAndAddress(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{})
	// Nothing resolved: nothing sent.
	if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != nil {
		t.Fatalf("before resolving: %v %v", w["timezone"], w["ip"])
	}
	s.ResolveExit(context.Background(), e.get, "exit-1")
	w := wireOf(t, s, srv)
	if w["timezone"] != "Europe/London" || w["ip"] != "81.2.69.142" {
		t.Fatalf("after resolving: %v %v", w["timezone"], w["ip"])
	}
	// Resolved once per exit: asking again for the same exit is free.
	s.ResolveExit(context.Background(), e.get, "exit-1")
	if e.count() != 1 {
		t.Fatalf("looked up %d times", e.count())
	}
}

func TestAnExplicitTimezoneWinsAndNothingIsLookedUp(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{Timezone: "Asia/Tokyo", IP: "81.2.69.142"})
	s.ResolveExit(context.Background(), e.get, "exit-1")
	if e.count() != 0 {
		t.Fatalf("looked up %v", e.asked)
	}
	// Both go out: the service uses the timezone and skips its own lookup.
	if w := wireOf(t, s, srv); w["timezone"] != "Asia/Tokyo" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
}

func TestSessionIPIsLookedUpByAddressAndCachedPerAddress(t *testing.T) {
	cl, srv := newService(t)
	url := "https://get.geojs.io/v1/ip/geo/81.2.69.142.json"
	e := &exits{answer: map[string]string{url: plain("81.2.69.142", "Europe/London")}}
	a := cl.Session(Session{IP: "81.2.69.142"})
	a.ResolveExit(context.Background(), e.get, "t-a")
	if w := wireOf(t, a, srv); w["timezone"] != "Europe/London" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
	// Another session of the same client at the same address: no second lookup.
	b := cl.Session(Session{IP: "81.2.69.142"})
	b.ResolveExit(context.Background(), e.get, "t-b")
	if e.count() != 1 {
		t.Fatalf("looked up %d times: %v", e.count(), e.asked)
	}
	if w := wireOf(t, b, srv); w["timezone"] != "Europe/London" {
		t.Fatalf("cached zone not reported: %v", w["timezone"])
	}
}

// The session follows its exit: a new address gets its own lookup, and the old zone is gone from the wire the moment the address changes.
func TestTheZoneFollowsTheAddress(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{
		"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London"),
		"https://ipwho.is/87.2.3.4":                       who("87.2.3.4", "America/New_York"),
	}}
	s := cl.Session(Session{IP: "81.2.69.142"})
	s.ResolveExit(context.Background(), e.get, nil)
	if w := wireOf(t, s, srv); w["timezone"] != "Europe/London" {
		t.Fatalf("first exit: %v", w["timezone"])
	}
	// The caller moves the session; before anything is resolved the old zone is not sent for the new address.
	s.IP = "87.2.3.4"
	if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != "87.2.3.4" {
		t.Fatalf("new address, not resolved yet: zone %v ip %v", w["timezone"], w["ip"])
	}
	s.ResolveExit(context.Background(), e.get, nil)
	if w := wireOf(t, s, srv); w["timezone"] != "America/New_York" || w["ip"] != "87.2.3.4" {
		t.Fatalf("second exit: %v %v", w["timezone"], w["ip"])
	}
	// An address no service can place: no zone at all, and the address goes for the service to place.
	s.IP = "198.51.100.7"
	s.ResolveExit(context.Background(), e.get, nil)
	if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != "198.51.100.7" {
		t.Fatalf("unplaceable exit: zone %v ip %v", w["timezone"], w["ip"])
	}
}

func TestExitChangedAndANewKeyAskAgain(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{})
	s.ResolveExit(context.Background(), e.get, "t1")
	// Another transport: asked again, never the old exit's zone while that goes on.
	e.mu.Lock()
	e.answer[ownGeo] = plain("87.2.3.4", "America/New_York")
	e.mu.Unlock()
	s.ResolveExit(context.Background(), e.get, "t2")
	if e.count() != 2 {
		t.Fatalf("asked %d times", e.count())
	}
	if w := wireOf(t, s, srv); w["timezone"] != "America/New_York" || w["ip"] != "87.2.3.4" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
	// ExitChanged drops what is known at once ...
	s.ExitChanged()
	if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != nil {
		t.Fatalf("after ExitChanged: %v %v", w["timezone"], w["ip"])
	}
	// ... and the next resolution asks again, and when that fails the session reports no zone: not New York.
	e.mu.Lock()
	e.answer = map[string]string{}
	e.mu.Unlock()
	s.ResolveExit(context.Background(), e.get, "t2")
	if e.count() != 5 { // the three services
		t.Fatalf("asked %d times in all", e.count())
	}
	if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != nil {
		t.Fatalf("after a failed lookup: %v %v", w["timezone"], w["ip"])
	}
	// The failure is remembered for this exit: no new requests on every call.
	s.ResolveExit(context.Background(), e.get, "t2")
	if e.count() != 5 {
		t.Fatalf("a failed exit was asked again: %d", e.count())
	}
}

func TestPrivateAndUnparseableSessionIPsAreNeitherLookedUpNorSent(t *testing.T) {
	cl, srv := newService(t)
	for _, ip := range []string{"10.1.2.3", "127.0.0.1", "::1", "fe80::2", "garbage"} {
		e := &exits{}
		s := cl.Session(Session{IP: ip})
		s.ResolveExit(context.Background(), e.get, nil)
		w := wireOf(t, s, srv)
		if e.count() != 0 || w["ip"] != nil || w["timezone"] != nil {
			t.Errorf("%q: asked %v, wire ip %v zone %v", ip, e.asked, w["ip"], w["timezone"])
		}
	}
}

func TestUncomparableKeyIsOnceUntilExitChanged(t *testing.T) {
	cl, _ := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{})
	key := func() {} // a func is not comparable: it must not panic and counts as "no key"
	s.ResolveExit(context.Background(), e.get, key)
	s.ResolveExit(context.Background(), e.get, key)
	if e.count() != 1 {
		t.Fatalf("asked %d times", e.count())
	}
	s.ExitChanged()
	s.ResolveExit(context.Background(), e.get, key)
	if e.count() != 2 {
		t.Fatalf("after ExitChanged asked %d times", e.count())
	}
}

func TestDefaultsCarryTheIP(t *testing.T) {
	cl, err := New(Config{Defaults: Session{IP: "81.2.69.142"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := cl.Session(Session{}); s.IP != "81.2.69.142" {
		t.Errorf("default ip %q", s.IP)
	}
	if s := cl.Session(Session{IP: "87.2.3.4"}); s.IP != "87.2.3.4" {
		t.Errorf("override ip %q", s.IP)
	}
}

// ExitZone asks only for an address with a place, and answers from the process-wide memory.
func TestExitZoneOfAnAddress(t *testing.T) {
	for _, ip := range []string{"", "nonsense", "10.0.0.1", "127.0.0.1", "100.64.0.1"} {
		if zone := ExitZone(context.Background(), ip); zone != "" {
			t.Fatalf("%q was placed in %q", ip, zone)
		}
	}
	addr := netip.MustParseAddr("93.184.216.99")
	sharedExitZones.learn(context.Background(), addr, "America/Los_Angeles")
	if zone := ExitZone(nil, "::ffff:93.184.216.99"); zone != "America/Los_Angeles" {
		t.Fatalf("remembered zone: %q", zone)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"ip":"1.2.3.4"}`)) }))
	defer srv.Close()
	if status, body, err := directGet(context.Background(), srv.URL); err != nil || status != 200 || string(body) != `{"ip":"1.2.3.4"}` {
		t.Fatalf("direct get: %d %s %v", status, body, err)
	}
}
