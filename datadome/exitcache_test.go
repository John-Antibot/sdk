package datadome

import (
	"context"
	"errors"
	"net/netip"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
)

// addrN is the n-th distinct public IPv4 address.
func addrN(n int) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(1 + n>>24&0x7f), byte(n >> 16), byte(n >> 8), byte(n)})
}

type fakeClock struct{ t atomic.Int64 }

func (c *fakeClock) now() time.Time          { return time.Unix(c.t.Load(), 0) }
func (c *fakeClock) advance(d time.Duration) { c.t.Add(int64(d / time.Second)) }

// size is the number of addresses kept.
func (c *exitZoneCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.cur) + len(c.old)
}

func (c *exitZoneCache) inFlight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.flights)
}

func TestExitCacheAnswersFromMemoryAndExpires(t *testing.T) {
	clock := &fakeClock{}
	clock.t.Store(1_700_000_000)
	c := newExitZoneCache(64)
	c.now = clock.now
	asked := 0
	ask := func(zone string) func() string { return func() string { asked++; return zone } }
	ctx := context.Background()
	a, b := addrN(1), addrN(2)

	if got := c.lookup(ctx, a, ask("Europe/London")); got != "Europe/London" || asked != 1 {
		t.Fatalf("first lookup = %q after %d asks", got, asked)
	}
	if got := c.lookup(ctx, a, ask("never")); got != "Europe/London" || asked != 1 {
		t.Fatalf("second lookup = %q after %d asks, want the kept answer", got, asked)
	}
	// "no service could place it" is kept, but only minutes
	if got := c.lookup(ctx, b, ask("")); got != "" || asked != 2 {
		t.Fatalf("miss = %q after %d asks", got, asked)
	}
	c.lookup(ctx, b, ask("Asia/Tokyo"))
	if asked != 2 {
		t.Fatalf("a miss was asked again at once (%d asks)", asked)
	}
	clock.advance(exitMissTTL - time.Second)
	c.lookup(ctx, b, ask("Asia/Tokyo"))
	if asked != 2 {
		t.Fatalf("a miss was asked again before its TTL (%d asks)", asked)
	}
	clock.advance(2 * time.Second)
	if got := c.lookup(ctx, b, ask("Asia/Tokyo")); got != "Asia/Tokyo" || asked != 3 {
		t.Fatalf("after the miss TTL: %q after %d asks, want a new ask", got, asked)
	}
	// a found zone lasts a day, not an hour
	clock.advance(time.Hour)
	if got := c.lookup(ctx, a, ask("never")); got != "Europe/London" || asked != 3 {
		t.Fatalf("an hour later: %q after %d asks", got, asked)
	}
	clock.advance(exitFoundTTL - time.Hour - 10*time.Minute)
	if got := c.lookup(ctx, a, ask("never")); got != "Europe/London" || asked != 3 {
		t.Fatalf("just inside the TTL: %q after %d asks", got, asked)
	}
	clock.advance(15 * time.Minute)
	if got := c.lookup(ctx, a, ask("Europe/Dublin")); got != "Europe/Dublin" || asked != 4 {
		t.Fatalf("after the TTL: %q after %d asks, want a new ask", got, asked)
	}
}

// An expired entry is dropped when it is met, in either generation.
func TestExitCacheDropsExpiredEntriesInBothGenerations(t *testing.T) {
	clock := &fakeClock{}
	clock.t.Store(1_700_000_000)
	c := newExitZoneCache(4) // two generations of 2
	c.now = clock.now
	ctx := context.Background()
	for i := 0; i < 3; i++ { // the third rotates: addresses 0 and 1 are in old, 2 in cur
		c.lookup(ctx, addrN(i), func() string { return "Europe/Rome" })
	}
	clock.advance(exitFoundTTL + time.Second)
	asked := 0
	for i := 0; i < 3; i++ {
		c.lookup(ctx, addrN(i), func() string { asked++; return "Europe/Rome" })
	}
	if asked != 3 {
		t.Fatalf("%d of 3 expired answers were asked again", asked)
	}
	if c.size() > 4 {
		t.Fatalf("size %d over capacity 4", c.size())
	}
}

// The memory is bounded by construction: a few hundred thousand addresses leave at most the capacity behind, in bytes that do not grow.
func TestExitCacheStaysWithinItsCapacityWhateverPassesThrough(t *testing.T) {
	c := newExitZoneCache(exitCacheCapacity)
	ctx := context.Background()
	zones := []string{"America/New_York", "Europe/London", "Asia/Tokyo", "America/Chicago"}
	run := func(from, n int) {
		for i := from; i < from+n; i++ {
			c.lookup(ctx, addrN(i), func() string { return string([]byte(zones[i%len(zones)])) }) // a fresh string each time, as a decoder gives
		}
	}
	runtime.GC()
	var empty, warm, after runtime.MemStats
	runtime.ReadMemStats(&empty)
	run(0, 20_000)
	runtime.GC()
	runtime.ReadMemStats(&warm)
	run(20_000, 200_000)
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("a full cache of %d addresses retains about %d KB", c.size(), (int64(after.HeapAlloc)-int64(empty.HeapAlloc))/1024)
	if got := c.size(); got > exitCacheCapacity {
		t.Fatalf("%d addresses kept, capacity %d", got, exitCacheCapacity)
	}
	if grew := int64(after.HeapAlloc) - int64(warm.HeapAlloc); grew > 1<<20 {
		t.Fatalf("the heap grew by %d bytes over 200000 more addresses", grew)
	}
	if held := int64(after.HeapAlloc) - int64(empty.HeapAlloc); held > 1<<20 {
		t.Fatalf("a full cache retains %d bytes, want well under 1 MB", held)
	}
	if got := c.inFlight(); got != 0 {
		t.Fatalf("%d flights left behind", got)
	}
	if got := len(c.names); got > len(zones) {
		t.Fatalf("%d interned names for %d zones", got, len(zones))
	}
}

func TestExitCacheKeepsWhatIsUsedAndDropsWhatIsNot(t *testing.T) {
	c := newExitZoneCache(8) // two generations of 4
	ctx := context.Background()
	asked := map[netip.Addr]int{}
	look := func(a netip.Addr) string {
		return c.lookup(ctx, a, func() string { asked[a]++; return "Europe/Paris" })
	}
	hot := addrN(100)
	look(hot)
	for i := 0; i < 40; i++ { // many rotations; the hot address is used all along
		look(addrN(i))
		look(hot)
	}
	if asked[hot] != 1 {
		t.Fatalf("the address in use was asked %d times", asked[hot])
	}
	look(addrN(0)) // long gone
	if asked[addrN(0)] != 2 {
		t.Fatalf("an address nobody used since was kept (asked %d times)", asked[addrN(0)])
	}
	if c.size() > 8 {
		t.Fatalf("size %d over capacity 8", c.size())
	}
}

func TestExitCacheOneRequestForConcurrentSessionsOfOneAddress(t *testing.T) {
	c := newExitZoneCache(64)
	var asked atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	got := make([]string, 60)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = c.lookup(context.Background(), addrN(7), func() string {
				asked.Add(1)
				<-release
				return "Australia/Sydney"
			})
		}()
	}
	for asked.Load() == 0 {
		runtime.Gosched()
	}
	time.Sleep(20 * time.Millisecond) // the others arrive and wait on the flight
	close(release)
	wg.Wait()
	if asked.Load() != 1 {
		t.Fatalf("%d requests for one address", asked.Load())
	}
	for i, z := range got {
		if z != "Australia/Sydney" {
			t.Fatalf("caller %d got %q", i, z)
		}
	}
	if c.inFlight() != 0 {
		t.Fatal("a flight outlived its request")
	}
}

// An answer that arrives while its caller is being cancelled says nothing about the address: it is not kept, and a caller that waited
// on it asks for itself.
func TestExitCacheDoesNotKeepACancelledAnswerAndAWaiterAsksItself(t *testing.T) {
	c := newExitZoneCache(64)
	leaderCtx, cancel := context.WithCancel(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	var leaderGot string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		leaderGot = c.lookup(leaderCtx, addrN(9), func() string { close(started); <-release; return "Europe/Oslo" })
	}()
	<-started
	waiterDone := make(chan string, 1)
	var asked atomic.Int32
	go func() {
		waiterDone <- c.lookup(context.Background(), addrN(9), func() string { asked.Add(1); return "America/Denver" })
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	close(release)
	wg.Wait()
	if leaderGot != "" {
		t.Fatalf("a cancelled leader returned %q", leaderGot)
	}
	if got := <-waiterDone; got != "America/Denver" || asked.Load() != 1 {
		t.Fatalf("the waiter got %q after %d asks of its own", got, asked.Load())
	}
	if got := c.lookup(context.Background(), addrN(9), func() string { return "never" }); got != "America/Denver" {
		t.Fatalf("kept %q: the waiter's real answer should be what stays", got)
	}
}

// A cancelled lookup alone leaves nothing behind, a miss included.
func TestExitCacheKeepsNothingOfACancelledLookup(t *testing.T) {
	c := newExitZoneCache(64)
	ctx, cancel := context.WithCancel(context.Background())
	if got := c.lookup(ctx, addrN(4), func() string { cancel(); return "" }); got != "" {
		t.Fatalf("got %q", got)
	}
	if c.size() != 0 || c.inFlight() != 0 {
		t.Fatalf("size %d, flights %d after a cancelled lookup", c.size(), c.inFlight())
	}
	asked := 0
	c.lookup(context.Background(), addrN(4), func() string { asked++; return "Asia/Seoul" })
	if asked != 1 {
		t.Fatal("a cancelled lookup was remembered as an answer")
	}
	// a deadline of the caller is the same
	dctx, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	c.lookup(dctx, addrN(5), func() string { <-dctx.Done(); return "" })
	if c.size() != 1 {
		t.Fatalf("size %d: a caller's deadline was kept as an answer", c.size())
	}
}

// A waiter honours its own cancellation: it does not wait on a request that never ends.
func TestExitCacheWaiterLeavesWhenItsOwnContextEnds(t *testing.T) {
	c := newExitZoneCache(64)
	started, release := make(chan struct{}), make(chan struct{})
	go c.lookup(context.Background(), addrN(6), func() string { close(started); <-release; return "Asia/Tokyo" })
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if got := c.lookup(ctx, addrN(6), func() string { return "never" }); got != "" || time.Since(begin) > 2*time.Second {
		t.Fatalf("waiter got %q after %v", got, time.Since(begin))
	}
	close(release)
}

func TestExitCacheEndsTheFlightWhenTheRequestPanics(t *testing.T) {
	c := newExitZoneCache(64)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic was swallowed")
			}
		}()
		c.lookup(context.Background(), addrN(3), func() string { panic("boom") })
	}()
	if c.inFlight() != 0 {
		t.Fatal("the flight of a panicked request is still there")
	}
	if c.size() != 0 {
		t.Fatal("a panicked request left an answer")
	}
	done := make(chan string, 1)
	go func() { done <- c.lookup(context.Background(), addrN(3), func() string { return "Asia/Seoul" }) }()
	select {
	case got := <-done:
		if got != "Asia/Seoul" {
			t.Fatalf("after the panic: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a later lookup of that address is stuck behind the dead flight")
	}
}

func TestExitCacheKeepsOneCopyOfAName(t *testing.T) {
	c := newExitZoneCache(64)
	mk := func() string { return string([]byte("Europe/Berlin")) } // a fresh allocation each time, as a JSON decoder gives
	a := c.lookup(context.Background(), addrN(1), mk)
	b := c.lookup(context.Background(), addrN(2), mk)
	if unsafe.StringData(a) != unsafe.StringData(b) {
		t.Fatal("two addresses of one zone hold two copies of its name")
	}
}

// The name table cannot grow past its limit, whatever is fed to it.
func TestExitCacheNameTableIsBounded(t *testing.T) {
	c := newExitZoneCache(64)
	for i := 0; i < 3*exitNameLimit; i++ {
		c.lookup(context.Background(), addrN(i), func() string {
			return "Zone/" + string(rune('A'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676%26))
		})
	}
	if len(c.names) > exitNameLimit {
		t.Fatalf("%d names, limit %d", len(c.names), exitNameLimit)
	}
}

// A hit is the common case on every session: it must not allocate.
func TestExitCacheHitAllocatesNothing(t *testing.T) {
	c := newExitZoneCache(64)
	c.lookup(context.Background(), addrN(5), func() string { return "Europe/Rome" })
	ctx := context.Background()
	ask := func() string { return "unused" }
	if n := testing.AllocsPerRun(1000, func() { c.lookup(ctx, addrN(5), ask) }); n != 0 {
		t.Fatalf("a hit allocates %v times", n)
	}
}

func TestExitCacheIsSafeUnderConcurrentUse(t *testing.T) {
	c := newExitZoneCache(256)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				ctx := context.Background()
				if i%50 == 0 { // some callers give up part-way
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				}
				c.lookup(ctx, addrN((g*7+i)%700), func() string { return "Europe/Madrid" })
				c.learn(context.Background(), addrN((g*13+i)%700), "")
			}
		}()
	}
	wg.Wait()
	if c.size() > 256 || c.inFlight() != 0 {
		t.Fatalf("size %d, flights %d", c.size(), c.inFlight())
	}
}

// What asking the exit itself found is kept for the address it names, and a miss never erases a fresh zone.
func TestExitCacheLearnKeepsTheAnswerAndAMissNeverErasesAZone(t *testing.T) {
	clock := &fakeClock{}
	clock.t.Store(1_700_000_000)
	c := newExitZoneCache(64)
	c.now = clock.now
	ctx := context.Background()
	a := addrN(11)
	if got := c.learn(ctx, a, "Europe/Paris"); got != "Europe/Paris" {
		t.Fatalf("learned %q", got)
	}
	if got := c.lookup(ctx, a, func() string { t.Fatal("asked about a learned address"); return "" }); got != "Europe/Paris" {
		t.Fatalf("lookup after learn: %q", got)
	}
	if got := c.learn(ctx, a, ""); got != "Europe/Paris" {
		t.Fatalf("a failed lookup erased the zone: %q", got)
	}
	// once the zone is stale, a miss is a miss
	clock.advance(exitFoundTTL + time.Second)
	if got := c.learn(ctx, a, ""); got != "" {
		t.Fatalf("a stale zone survived a miss: %q", got)
	}
	// a cancelled caller keeps nothing
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	b := addrN(12)
	c.learn(cancelled, b, "Asia/Tokyo")
	if got := c.lookup(ctx, b, func() string { return "Asia/Seoul" }); got != "Asia/Seoul" {
		t.Fatalf("an answer learned after cancellation was kept: %q", got)
	}
}

func BenchmarkExitCacheHit(b *testing.B) {
	c := newExitZoneCache(exitCacheCapacity)
	c.lookup(context.Background(), addrN(5), func() string { return "Europe/Rome" })
	ctx, ask := context.Background(), func() string { return "unused" }
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		c.lookup(ctx, addrN(5), ask)
	}
}

func BenchmarkExitCacheHitParallel(b *testing.B) {
	c := newExitZoneCache(exitCacheCapacity)
	for i := 0; i < 1000; i++ {
		c.lookup(context.Background(), addrN(i), func() string { return "Europe/Rome" })
	}
	ask := func() string { return "unused" }
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		ctx, i := context.Background(), 0
		for pb.Next() {
			c.lookup(ctx, addrN(i%1000), ask)
			i++
		}
	})
}

// ---- through the session

// Two clients of one process leave from one address: the second asks nothing. (New gives every client the same memory.)
func TestEveryClientOfTheProcessSharesOneMemory(t *testing.T) {
	a, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(Config{Endpoint: "http://other.test"})
	if err != nil {
		t.Fatal(err)
	}
	if a.exits != sharedExitZones || b.exits != sharedExitZones || a.WithContext(context.Background()).exits != sharedExitZones {
		t.Fatal("clients do not share the process-wide memory")
	}
	cache := newExitZoneCache(64)
	a.exits, b.exits = cache, cache
	e := &exits{answer: map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}}
	first := a.Session(Session{IP: "81.2.69.142"})
	first.ResolveExit(context.Background(), e.get, "t-a")
	second := b.Session(Session{IP: " ::ffff:81.2.69.142 "}) // the same address written another way
	second.ResolveExit(context.Background(), e.get, "t-b")
	if e.count() != 1 {
		t.Fatalf("asked %d times: %v", e.count(), e.asked)
	}
	if z, ip := second.exitFor(); z != "Europe/London" || ip != "81.2.69.142" {
		t.Fatalf("second session reports %q %q", z, ip)
	}
}

// The address is the key: one address reached through different transports (keys) is looked up once, and the memory does not follow
// the session when it changes exit.
func TestTheMemoryIsPerAddressNotPerTransportOrSession(t *testing.T) {
	cl, _ := newService(t)
	e := &exits{answer: map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}}
	for i, key := range []any{"proxy-1", "proxy-2", nil, 42} {
		s := cl.Session(Session{IP: "81.2.69.142"})
		s.ResolveExit(context.Background(), e.get, key)
		if z, _ := s.exitFor(); z != "Europe/London" {
			t.Fatalf("session %d: zone %q", i, z)
		}
	}
	if e.count() != 1 {
		t.Fatalf("asked %d times for one address", e.count())
	}
}

// Asking the exit itself cannot skip the request, but what it finds is kept for the address: a later session that knows the address
// asks nothing and reports the same zone.
func TestDiscoveryByTheExitIsKeptForTheAddressItNames(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	a := cl.Session(Session{})
	a.ResolveExit(context.Background(), e.get, "t1")
	b := cl.Session(Session{})
	b.ResolveExit(context.Background(), e.get, "t2") // still unknown: asks the exit again
	if e.count() != 2 {
		t.Fatalf("discovery asked %d times, want one per session", e.count())
	}
	c := cl.Session(Session{IP: "81.2.69.142"})
	c.ResolveExit(context.Background(), e.get, "t3")
	if e.count() != 2 {
		t.Fatalf("a session that knows the address asked again: %v", e.asked)
	}
	if w := wireOf(t, c, srv); w["timezone"] != "Europe/London" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
}

// A discovery that finds the address but no zone does not erase the zone an earlier answer found.
func TestDiscoveryThatFindsNoZoneKeepsTheKnownOne(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}}
	cl.Session(Session{IP: "81.2.69.142"}).ResolveExit(context.Background(), e.get, nil)
	blind := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Mars/Olympus")}}
	s := cl.Session(Session{})
	s.ResolveExit(context.Background(), blind.get, nil)
	if w := wireOf(t, s, srv); w["timezone"] != "Europe/London" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
}

// ExitChanged is the session's own forgetting; the process-wide memory keeps what it knows.
func TestExitChangedDoesNotClearTheMemory(t *testing.T) {
	cl, _ := newService(t)
	e := &exits{answer: map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{IP: "81.2.69.142"})
	s.ResolveExit(context.Background(), e.get, nil)
	s.ExitChanged()
	if z, _ := s.exitFor(); z != "" {
		t.Fatalf("the session still reports %q after ExitChanged", z)
	}
	s.ResolveExit(context.Background(), e.get, nil)
	if e.count() != 1 {
		t.Fatalf("the memory was dropped with the session's exit: %d requests", e.count())
	}
	if z, _ := s.exitFor(); z != "Europe/London" {
		t.Fatalf("zone %q", z)
	}
}

// A lookup that ends because the caller's context did is kept nowhere: not in the memory, not in the session.
func TestACancelledLookupIsKeptNowhere(t *testing.T) {
	cl, _ := newService(t)
	url := "https://get.geojs.io/v1/ip/geo/81.2.69.142.json"
	ctx, cancel := context.WithCancel(context.Background())
	dying := func(c context.Context, u string) (int, []byte, error) {
		cancel()
		<-c.Done()
		return 0, nil, c.Err()
	}
	s := cl.Session(Session{IP: "81.2.69.142"})
	s.ResolveExit(ctx, dying, nil)
	if z, ip := s.exitFor(); z != "" || ip != "81.2.69.142" || s.exit.done {
		t.Fatalf("the session kept a cancelled lookup: zone %q done %v", z, s.exit.done)
	}
	e := &exits{answer: map[string]string{url: plain("81.2.69.142", "Europe/London")}}
	s.ResolveExit(context.Background(), e.get, nil)
	if z, _ := s.exitFor(); z != "Europe/London" || e.count() != 1 {
		t.Fatalf("the retry got %q after %d requests", z, e.count())
	}
	// asking the exit itself, cancelled part-way, keeps nothing either
	d := cl.Session(Session{})
	ctx2, cancel2 := context.WithCancel(context.Background())
	late := &exits{answer: map[string]string{ownGeo: plain("87.2.3.4", "America/New_York")}}
	d.ResolveExit(ctx2, func(c context.Context, u string) (int, []byte, error) {
		st, body, err := late.get(c, u)
		cancel2() // the answer arrives, and the caller is gone
		return st, body, err
	}, nil)
	if d.exit.done {
		t.Fatal("the session kept an answer that came after its context ended")
	}
	probe := &exits{}
	cl.Session(Session{IP: "87.2.3.4"}).ResolveExit(context.Background(), probe.get, nil)
	if probe.count() == 0 {
		t.Fatal("an answer that came after the caller's context ended was kept for its address")
	}
}

// Errors of the services are "no answer": nothing escapes, the miss is kept five minutes, and the next lookup after that asks again.
func TestServiceErrorsAreAMissKeptFiveMinutes(t *testing.T) {
	cl, srv := newService(t)
	clock := &fakeClock{}
	clock.t.Store(1_700_000_000)
	cl.exits.now = clock.now
	e := &exits{err: map[string]error{
		"https://ipwho.is/81.2.69.142":                    errors.New("connection reset"),
		"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": errors.New("timeout"),
		"https://ipinfo.io/81.2.69.142/json":              errors.New("refused"),
	}}
	for i := 0; i < 3; i++ {
		s := cl.Session(Session{IP: "81.2.69.142"})
		s.ResolveExit(context.Background(), e.get, nil)
		if w := wireOf(t, s, srv); w["timezone"] != nil || w["ip"] != "81.2.69.142" {
			t.Fatalf("session %d: zone %v ip %v", i, w["timezone"], w["ip"])
		}
	}
	if e.count() != 3 {
		t.Fatalf("%d requests for three failing services and three sessions", e.count())
	}
	clock.advance(exitMissTTL + time.Second)
	e.answer = map[string]string{"https://get.geojs.io/v1/ip/geo/81.2.69.142.json": plain("81.2.69.142", "Europe/London")}
	e.err = nil
	s := cl.Session(Session{IP: "81.2.69.142"})
	s.ResolveExit(context.Background(), e.get, nil)
	if z, _ := s.exitFor(); z != "Europe/London" {
		t.Fatalf("after the miss TTL: %q", z)
	}
}

// Precedence is untouched: an explicit Timezone is used as it is, nothing is looked up and the memory is not read or written.
func TestAnExplicitTimezoneNeverTouchesTheMemory(t *testing.T) {
	cl, srv := newService(t)
	e := &exits{answer: map[string]string{ownGeo: plain("81.2.69.142", "Europe/London")}}
	s := cl.Session(Session{Timezone: "Asia/Tokyo", IP: "81.2.69.142"})
	s.ResolveExit(context.Background(), e.get, nil)
	if e.count() != 0 || cl.exits.size() != 0 {
		t.Fatalf("asked %d times, %d addresses kept", e.count(), cl.exits.size())
	}
	if w := wireOf(t, s, srv); w["timezone"] != "Asia/Tokyo" || w["ip"] != "81.2.69.142" {
		t.Fatalf("wire %v %v", w["timezone"], w["ip"])
	}
}

// Many sessions of one address at once: one request.
func TestConcurrentSessionsOfOneAddressShareOneLookup(t *testing.T) {
	cl, _ := newService(t)
	var asked atomic.Int32
	release := make(chan struct{})
	get := func(ctx context.Context, url string) (int, []byte, error) {
		asked.Add(1)
		<-release
		return 200, []byte(plain("81.2.69.142", "Europe/London")), nil
	}
	var wg sync.WaitGroup
	sessions := make([]*Session, 50)
	for i := range sessions {
		sessions[i] = cl.Session(Session{IP: "81.2.69.142"})
		wg.Add(1)
		go func() { defer wg.Done(); sessions[i].ResolveExit(context.Background(), get, nil) }()
	}
	for asked.Load() == 0 {
		runtime.Gosched()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if asked.Load() != 1 {
		t.Fatalf("%d requests for 50 sessions of one address", asked.Load())
	}
	for i, s := range sessions {
		if z, _ := s.exitFor(); z != "Europe/London" {
			t.Fatalf("session %d reports %q", i, z)
		}
	}
}
